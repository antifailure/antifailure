package masking

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Materialized views after a rewrite.
//
// A materialized view stores the rows its query returned the last time it was
// refreshed. It is not a table, so no rule reaches it, and what it holds after
// the tables were rewritten is what they held before.
//
// What a view reads is not known. Its query names some relations, and a function
// in it can read any other, itself included, without the catalog saying so. An
// earlier version refreshed such views again until nothing changed, and that is
// no proof: a view that keeps its own history returns the same real rows every
// time. So nothing is guessed here. Every view is emptied first, and only then is
// one filled. Postgres refuses to read a view that is empty, so whatever a view is
// filled from, it was computed from masked tables. One that reads itself finds no
// row of its own while it is filled.
//
// The refusal decides the order as well. A view that could not be filled is tried
// again once others are.

// matView is one materialized view as pg_class describes it.
type matView struct {
	oid       int64
	schema    string
	name      string
	populated bool
	// calls says that the query uses a function that may read a view its text does
	// not name: see readViewCalls.
	calls bool
	// statistics says why it can read the planner's statistics, which hold values.
	// It is empty when it cannot.
	statistics string
}

func (v matView) String() string { return v.schema + "." + v.name }

// refreshOrder returns the populated materialized views in an order that
// refreshes each one after every materialized view its query reads, directly or
// through ordinary views. reads maps a view or a materialized view to the
// relations its query names.
//
// Postgres would refuse any other order, and each refusal costs another pass.
//
// A populated view can read one that was emptied since (REFRESH ... WITH NO
// DATA), and Postgres refuses to query that. So an unpopulated view another one
// reads is in the order as well, and the caller empties it again.
//
// A relation is visited once, so a pair of views redefined to read each other,
// which Postgres accepts and only refuses to query, ends the walk and does not
// hang it.
func refreshOrder(views []matView, reads map[int64][]int64) []matView {
	byOID := make(map[int64]matView, len(views))
	for _, v := range views {
		byOID[v.oid] = v
	}
	seen := map[int64]bool{}
	var out []matView
	var visit func(oid int64)
	visit = func(oid int64) {
		if seen[oid] {
			return
		}
		seen[oid] = true
		for _, under := range reads[oid] {
			visit(under)
		}
		if v, ok := byOID[oid]; ok {
			out = append(out, v)
		}
	}
	for _, v := range views {
		if v.populated {
			visit(v.oid)
		}
	}
	return out
}

// callersLast puts the views that call a function after all others. A function can
// catch the refusal of an empty view and return nothing, so its view is better filled
// late. What it reads is most often a plain view. See settle for the rest.
func callersLast(order []matView) []matView {
	var out, callers []matView
	for _, v := range order {
		if v.calls {
			callers = append(callers, v)
		} else {
			out = append(out, v)
		}
	}
	return append(out, callers...)
}

// readMatViews reads every materialized view in the database, in name order,
// except a temporary one.
//
// A temporary view (CREATE MATERIALIZED VIEW pg_temp.name) belongs to the
// session that made it: it is never dumped, so it is not part of the copy, and
// it goes when that session ends. Its pages are kept in that session's local
// buffers, and Postgres does not refuse a refresh of it from another session,
// so refreshing it from here would rewrite a relation whose current pages only
// its own session can see.
func readMatViews(ctx context.Context, conn *pgx.Conn) ([]matView, error) {
	rows, err := conn.Query(ctx, `
		SELECT c.oid::int8, ns.nspname, c.relname, c.relispopulated
		FROM pg_class c
		JOIN pg_namespace ns ON ns.oid = c.relnamespace
		WHERE c.relkind = 'm' AND c.relpersistence <> 't'
		ORDER BY ns.nspname, c.relname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []matView
	for rows.Next() {
		var v matView
		if err := rows.Scan(&v.oid, &v.schema, &v.name, &v.populated); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// readViewReads reads, for every view and materialized view, the relations its
// query names, from the dependencies of its rewrite rule.
func readViewReads(ctx context.Context, conn *pgx.Conn) (map[int64][]int64, error) {
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT r.ev_class::int8, d.refobjid::int8
		FROM pg_rewrite r
		JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = r.oid
		WHERE d.refclassid = 'pg_class'::regclass AND d.refobjid <> r.ev_class
		ORDER BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]int64{}
	for rows.Next() {
		var view, under int64
		if err := rows.Scan(&view, &under); err != nil {
			return nil, err
		}
		out[view] = append(out[view], under)
	}
	return out, rows.Err()
}

// firstNormalObject is the first oid Postgres gives to what is made after initdb.
// The schema does not tell: a superuser can put a function into pg_catalog.
const firstNormalObject = 16384

// readViewCalls is the views and the materialized views whose query uses a function
// that did not come with Postgres, or with an extension as part of a type.
func readViewCalls(ctx context.Context, conn *pgx.Conn) (map[int64]bool, error) {
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT r.ev_class::int8
		FROM pg_rewrite r
		JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = r.oid
		LEFT JOIN pg_operator o ON d.refclassid = 'pg_operator'::regclass AND o.oid = d.refobjid
		JOIN pg_proc p ON p.oid = CASE WHEN d.refclassid = 'pg_proc'::regclass THEN d.refobjid ELSE o.oprcode::oid END
		JOIN pg_language l ON l.oid = p.prolang
		WHERE p.oid >= `+fmt.Sprint(firstNormalObject)+` AND NOT `+ofAType)
	if err != nil {
		return nil, err
	}
	oids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(oids))
	for _, oid := range oids {
		out[oid] = true
	}
	return out, nil
}

// reaching is the views that are in some, or read one that is.
func reaching(views []matView, reads map[int64][]int64, some map[int64]bool) map[int64]bool {
	out := map[int64]bool{}
	for _, v := range views {
		seen := map[int64]bool{}
		var reaches func(oid int64) bool
		reaches = func(oid int64) bool {
			if seen[oid] {
				return false
			}
			seen[oid] = true
			return some[oid] || slices.ContainsFunc(reads[oid], reaches)
		}
		out[v.oid] = reaches(v.oid)
	}
	return out
}

// describeViews reads every materialized view and what it is built on.
func describeViews(ctx context.Context, conn *pgx.Conn) ([]matView, map[int64][]int64, error) {
	views, err := readMatViews(ctx, conn)
	if err != nil || len(views) == 0 {
		return nil, nil, err
	}
	reads, err := readViewReads(ctx, conn)
	if err != nil {
		return nil, nil, err
	}
	calls, err := readViewCalls(ctx, conn)
	if err != nil {
		return nil, nil, err
	}
	statistics, err := viewsOfStatistics(ctx, conn)
	if err != nil {
		return nil, nil, err
	}
	calls = reaching(views, reads, calls)
	for i, v := range views {
		views[i].calls, views[i].statistics = calls[v.oid], statistics[v.oid]
	}
	return views, reads, nil
}

// AfterRewriteError is a run that failed once every table had been rewritten.
//
// It is a type of its own because of what to do next. The usual answer to a
// failed run is to put the cause right and run it again, and here that would
// mask every value a second time.
type AfterRewriteError struct{ Cause error }

func (e *AfterRewriteError) Error() string { return e.Cause.Error() }

func (e *AfterRewriteError) Unwrap() error { return e.Cause }

// refreshMaterializedViews recomputes every populated materialized view from
// the tables as the run left them. emptied runs once every view is empty and none
// is filled, and gets them as they were before. failed is what becomes of an error, and
// where it happened.
//
// A view that cannot be refreshed fails the run. The error names the view and the
// SQLSTATE, never a value.
//
// Emptying and filling is a transaction for each view. A function in a language such as
// PL/Python can read through another connection, and that one would wait for ever for a
// view this one had not committed. settle holds all of its views in one, and only there
// can that still happen.
func refreshMaterializedViews(ctx context.Context, conn *pgx.Conn, emptied func([]matView) error, failed func(err error, at string) error) error {
	views, reads, err := describeViews(ctx, conn)
	if err != nil {
		return failed(fmt.Errorf("masking: reading the materialized views after masking: %s", sqlState(err)),
			"the materialized views")
	}
	return refreshViews(ctx, conn, views, reads, emptied, failed)
}

// RefreshViewsOver fills the materialized views again that read one of these tables,
// straight or through other views. The rows of the tables were removed after the copy was
// masked, and a view still holds what they were.
//
// A view that calls a function of the application can reach a table through it, and nothing
// says so. The function is not run here, and the view keeps its rows. One that can store the
// planner's statistics has their old values, its own among them, so filling it again proves
// nothing. Both are returned by name when they have rows. A refresh of the masked copy fills
// all views.
//
// Then the planner's statistics of the tables and the views are taken again, and what still
// can hold a value is an error.
func RefreshViewsOver(ctx context.Context, conn *pgx.Conn, tables []uint32) (unsure []string, err error) {
	if len(tables) == 0 {
		return nil, nil
	}
	views, reads, err := describeViews(ctx, conn)
	if err != nil {
		return nil, fmt.Errorf("reading the materialized views: %s", sqlState(err))
	}
	// A view can name a partition of such a table, or what it is a partition of.
	var family []uint32
	if err := conn.QueryRow(ctx, `WITH RECURSIVE down AS (SELECT unnest($1::oid[]) AS o UNION SELECT i.inhrelid FROM pg_inherits i JOIN down ON i.inhparent = o),
		up AS (SELECT o FROM down UNION SELECT i.inhparent FROM pg_inherits i JOIN up ON i.inhrelid = o)
		SELECT array_agg(o) FROM up`, tables).Scan(&family); err != nil {
		return nil, fmt.Errorf("reading the materialized views: %s", sqlState(err))
	}
	some := map[int64]bool{}
	for _, oid := range family {
		some[int64(oid)] = true
	}
	over := reaching(views, reads, some)
	var doubted []matView
	for _, v := range views {
		if over[v.oid] {
			family = append(family, uint32(v.oid))
		}
		if v.populated && (v.calls && !over[v.oid] || v.statistics != "") {
			doubted = append(doubted, v)
		}
	}
	// One without rows stays in the list, because another can need it for a moment.
	views = slices.DeleteFunc(views, func(v matView) bool { return v.populated && !over[v.oid] })
	if err := refreshViews(ctx, conn, views, reads, func([]matView) error { return nil }, func(err error, _ string) error {
		return fmt.Errorf("%w. It can hold the sessions that were removed from the tables it reads: drop that view on the source, "+
			"or leave it without rows there (REFRESH MATERIALIZED VIEW ... WITH NO DATA)", err)
	}); err != nil {
		return nil, err
	}
	for _, v := range doubted {
		rows := true // One that cannot be read counts as having some.
		if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+qualifiedName(v.schema, v.name)+")").Scan(&rows); err != nil || rows {
			unsure = append(unsure, v.String())
		}
	}
	return unsure, renewStatisticsOf(ctx, conn, family)
}

// refreshViews is refreshMaterializedViews for some of them.
func refreshViews(
	ctx context.Context, conn *pgx.Conn, views []matView, reads map[int64][]int64,
	emptied func([]matView) error, failed func(err error, at string) error,
) error {
	empty := func(v matView) error {
		if _, err := conn.Exec(ctx, "REFRESH MATERIALIZED VIEW "+qualifiedName(v.schema, v.name)+" WITH NO DATA"); err != nil {
			return failed(fmt.Errorf("masking: the materialized view %s could not be emptied (%s), so it may still hold rows "+
				"computed before masking; run masking as a role that owns the view", v, sqlState(err)), v.String())
		}
		return nil
	}
	for _, v := range views {
		if v.populated {
			if err := empty(v); err != nil {
				return err
			}
		}
	}
	if err := emptied(views); err != nil {
		return err
	}

	// borrowed are the views that production had empty and another one needs.
	var borrowed []matView
	// fill refreshes what it can of these, and returns the rest with the first error.
	fill := func(some []matView) (rest []matView, first error) {
		for _, v := range some {
			_, err := conn.Exec(ctx, "REFRESH MATERIALIZED VIEW "+qualifiedName(v.schema, v.name))
			if err == nil {
				if !v.populated {
					borrowed = append(borrowed, v)
				}
				continue
			}
			rest = append(rest, v)
			if first == nil {
				first = err
			}
			if ctx.Err() != nil || conn.IsClosed() {
				return rest, err
			}
		}
		return rest, first
	}
	todo := callersLast(refreshOrder(views, reads))
	var spare []matView
	for _, v := range views {
		if !v.populated && !slices.ContainsFunc(todo, func(o matView) bool { return o.oid == v.oid }) {
			spare = append(spare, v)
		}
	}
	for len(todo) > 0 {
		// Any error is a reason to try again, not only the refusal of an empty view:
		// a function can turn that one into an error of its own.
		rest, err := fill(todo)
		if len(rest) < len(todo) {
			todo = rest
			continue
		}
		if ctx.Err() == nil && !conn.IsClosed() {
			// Nothing says which view a function reads, so the ones that were empty in
			// production are filled for it, and emptied below.
			if left, _ := fill(spare); len(left) < len(spare) {
				spare = left
				continue
			}
		}
		v := rest[0]
		return failed(fmt.Errorf("masking: the materialized view %s could not be refreshed from the masked tables (%s), "+
			"so the copy would lack its rows; run masking as a role that owns the view, and if it already does, give each "+
			"column the view's query reads a rule whose masked values the query accepts; views that read each other through "+
			"functions cannot be masked, because none of them can be filled first", v, sqlState(err)), v.String())
	}
	if v, err := settle(ctx, conn, views, borrowed, reads); err != nil {
		return failed(fmt.Errorf("masking: the materialized view %s could not be refreshed again (%s), so the copy may lack "+
			"rows of it", v, sqlState(err)), v.String())
	}
	for _, v := range borrowed {
		if err := empty(v); err != nil {
			return err
		}
	}
	return nil
}

// settle refreshes the views that call a function again until nothing changes.
//
// A function can catch the refusal of an empty view and return nothing, and then its
// view was filled too early and lacks rows. No real row is left by now, so this can
// only add what is missing. A chain through n functions takes n rounds, and that is
// the most there are.
//
// All in one transaction, where now() stands still: a view that notes when it was
// refreshed is otherwise different every time, and never settles.
func settle(ctx context.Context, conn *pgx.Conn, views, borrowed []matView, reads map[int64][]int64) (matView, error) {
	full := slices.Clone(views)
	for i, v := range full {
		full[i].populated = v.populated || slices.ContainsFunc(borrowed, func(b matView) bool { return b.oid == v.oid })
	}
	callers := slices.DeleteFunc(refreshOrder(full, reads), func(v matView) bool { return !v.calls || !v.populated })
	if len(callers) < 2 {
		return matView{}, nil // One alone was filled after everything it can read.
	}
	// A role can be allowed to refresh a view and not to read it. Then nothing can be
	// compared, and every round is run.
	before, err := contents(ctx, conn, callers)
	compare := err == nil
	if ctx.Err() != nil {
		return callers[0], err
	}
	if _, err := conn.Exec(ctx, "BEGIN"); err != nil {
		return callers[0], err
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), "ROLLBACK") }()
	for range callers {
		for _, v := range callers {
			if _, err := conn.Exec(ctx, "REFRESH MATERIALIZED VIEW "+qualifiedName(v.schema, v.name)); err != nil {
				return v, err
			}
		}
		if !compare {
			continue
		}
		after, err := contents(ctx, conn, callers)
		if err != nil {
			return callers[0], err
		}
		if after == before {
			break
		}
		before = after
	}
	_, err = conn.Exec(ctx, "COMMIT")
	return callers[0], err
}

// contents is a number for the rows of every view, in no order, to compare one
// round with the next. The whole row by its alias, which no column can be called.
func contents(ctx context.Context, conn *pgx.Conn, views []matView) (string, error) {
	var out strings.Builder
	for _, v := range views {
		var sum string
		if err := conn.QueryRow(ctx, "SELECT count(*) || ':' || coalesce(sum(hashtextextended(ROW(held.*)::text, 0)), 0) FROM "+
			qualifiedName(v.schema, v.name)+" AS held").Scan(&sum); err != nil {
			return "", err
		}
		out.WriteString(sum + " ")
	}
	return out.String(), nil
}
