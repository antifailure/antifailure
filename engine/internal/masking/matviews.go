package masking

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Materialized views after a rewrite.
//
// A materialized view stores the rows its query returned the last time it was
// refreshed. It is not a table, so no rule reaches it.
//
// Once the tables are rewritten, every populated materialized view is
// refreshed, which recomputes it from what the tables hold now. All of them and
// not only the ones whose query names a rewritten table, because a view can
// reach a table through a function, and Postgres does not record what a
// function written as PL/pgSQL or as a quoted SQL string reads. One that was
// never populated holds no rows and is left as it is.
//
// The same gap decides how often. Which view has to come first is known from
// what their queries name, and what a function reads is not, so the views that
// reach one are refreshed again until nothing changes: see unsureOf.

// matView is one materialized view as pg_class describes it.
type matView struct {
	oid       int64
	schema    string
	name      string
	populated bool
	// calls says that the query uses a function or an operator that is not
	// Postgres's own, so what it reads is not all known.
	calls bool
}

// refreshOrder returns the populated materialized views in an order that
// refreshes each one after every materialized view its query reads, directly or
// through ordinary views. reads maps a view or a materialized view to the
// relations its query names.
//
// The order matters because a refresh reads what the views under it hold at
// that moment: refreshed first, a view built on another would be recomputed
// from the other's rows as they were before masking, and keep them.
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

// unsureOf is the part of order that has to be refreshed again: the views that
// call a function, which may have been refreshed before a view the function
// reads, and every view that reads one of those.
func unsureOf(order []matView, reads map[int64][]int64) []matView {
	// One view has nothing it could have been refreshed before.
	if len(order) < 2 {
		return nil
	}
	unsure := map[int64]bool{}
	for _, v := range order {
		if v.calls {
			unsure[v.oid] = true
		}
	}
	for grew := len(unsure) > 0; grew; {
		grew = false
		for view, under := range reads {
			for _, u := range under {
				if unsure[u] && !unsure[view] {
					unsure[view], grew = true, true
				}
			}
		}
	}
	var out []matView
	for _, v := range order {
		if unsure[v.oid] {
			out = append(out, v)
		}
	}
	return out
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
		SELECT c.oid::int8, ns.nspname, c.relname, c.relispopulated, false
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
		if err := rows.Scan(&v.oid, &v.schema, &v.name, &v.populated, &v.calls); err != nil {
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

// readViewCalls reads which views and materialized views use a function that
// could read a table without the catalog saying so.
//
// A function in C that an extension brought does not, and leaving those out is
// what keeps a schema full of citext columns or of geometry at one refresh for
// each view. dblink and tablefunc are the exceptions: they run a query they are
// given. So do some of Postgres's own functions, which the catalog records no
// dependency on, so those are looked for in the view's text.
func readViewCalls(ctx context.Context, conn *pgx.Conn) (map[int64]bool, error) {
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT r.ev_class::int8
		FROM pg_rewrite r
		JOIN pg_depend d ON d.classid = 'pg_rewrite'::regclass AND d.objid = r.oid
		LEFT JOIN pg_operator o ON d.refclassid = 'pg_operator'::regclass AND o.oid = d.refobjid
		JOIN pg_proc p ON p.oid = CASE WHEN d.refclassid = 'pg_proc'::regclass THEN d.refobjid ELSE o.oprcode::oid END
		JOIN pg_language l ON l.oid = p.prolang
		LEFT JOIN pg_depend member ON member.classid = 'pg_proc'::regclass AND member.objid = p.oid
			AND member.refclassid = 'pg_extension'::regclass AND member.deptype = 'e'
		LEFT JOIN pg_extension e ON e.oid = member.refobjid
		WHERE p.pronamespace <> 'pg_catalog'::regnamespace
			AND NOT (l.lanname IN ('c', 'internal') AND e.extname IS NOT NULL AND e.extname NOT IN ('dblink', 'tablefunc'))
		UNION
		SELECT c.oid::int8 FROM pg_class c
		WHERE c.relkind IN ('v', 'm') AND pg_get_viewdef(c.oid) ~* '((query|table|schema|database|cursor)_to_xml|ts_stat|ts_rewrite)'`)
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

// markCalls sets calls on every materialized view that uses such a function
// itself or through ordinary views. Not through another materialized view: that
// one is refreshed like any other, and reading it reads its rows.
func markCalls(views []matView, reads map[int64][]int64, calls map[int64]bool) {
	stored := make(map[int64]bool, len(views))
	for _, v := range views {
		stored[v.oid] = true
	}
	for i := range views {
		seen := map[int64]bool{}
		var reaches func(oid int64) bool
		reaches = func(oid int64) bool {
			if seen[oid] {
				return false
			}
			seen[oid] = true
			if calls[oid] {
				return true
			}
			for _, under := range reads[oid] {
				if !stored[under] && reaches(under) {
					return true
				}
			}
			return false
		}
		views[i].calls = reaches(views[i].oid)
	}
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
// the tables as the run left them. It does nothing for a plan that rewrote
// nothing, because the views then hold what the tables hold. rows is how many
// rows the run wrote before it got here.
//
// A view that cannot be refreshed fails the run. It still holds rows computed
// before masking, and a run that reported success over it would hand them on.
// The error names the view and the SQLSTATE, never a value.
//
// A refresh runs the view's whole query, so on a large view it is where a
// control C lands once the tables are done. That is an InterruptedError, as it
// is inside a table: reported as a view that could not be refreshed, it would
// tell the person to change roles or rules when all they did was stop the run,
// and it would exit as a configuration error that is never retried.
func (e *Executor) refreshMaterializedViews(ctx context.Context, conn *pgx.Conn, plan Plan, res *Result) error {
	// A view can also show a large object, or what stood behind a way to another server.
	if len(rewrittenColumns(plan)) == 0 && res.Left.LargeObjects == 0 && len(res.Left.Removed) == 0 {
		return nil
	}
	// Everything from here on fails after the tables were rewritten.
	failed := func(err error, at string) error {
		if err := interruption(ctx, err, at, res.Rows, false); ctx.Err() != nil {
			return err
		}
		return &AfterRewriteError{Cause: err}
	}
	views, err := readMatViews(ctx, conn)
	if err != nil {
		return failed(fmt.Errorf("masking: reading the materialized views after masking: %s", sqlState(err)),
			"the materialized views")
	}
	if len(views) == 0 {
		return nil
	}
	reads, err := readViewReads(ctx, conn)
	if err != nil {
		return failed(fmt.Errorf("masking: reading what the materialized views are built on: %s", sqlState(err)),
			"the materialized views")
	}
	calls, err := readViewCalls(ctx, conn)
	if err != nil {
		return failed(fmt.Errorf("masking: reading what the materialized views call: %s", sqlState(err)),
			"the materialized views")
	}
	markCalls(views, reads, calls)

	refresh := func(v matView) error {
		_, err := conn.Exec(ctx, "REFRESH MATERIALIZED VIEW "+qualifiedName(v.schema, v.name))
		return err
	}
	order := refreshOrder(views, reads)
	filled := map[int64]matView{}
	for _, v := range order {
		if !v.populated {
			filled[v.oid] = v
		}
	}
	each := func(some []matView) error {
		for _, v := range some {
			err := refresh(v)
			// A function can read a view that is empty in the copy, and nothing
			// says which. The empty ones are filled for it, and emptied below.
			if notPopulated(err) && v.calls {
				for _, empty := range views {
					if _, done := filled[empty.oid]; !empty.populated && !done && refresh(empty) == nil {
						filled[empty.oid] = empty
					}
				}
				err = refresh(v)
			}
			if err != nil {
				// The remedy names both causes rather than guessing from the SQLSTATE:
				// only a role that may maintain the view can refresh it, and a refresh
				// runs the view's query over the masked rows, which can refuse a value
				// masking wrote (a cast, or a unique index over a column that now
				// repeats).
				return failed(fmt.Errorf("masking: the materialized view %s.%s could not be refreshed "+
					"from the masked tables (%s), so it still holds rows computed before masking; run masking as a "+
					"role that owns the view, and if it already does, give each column the view's query reads a rule "+
					"whose masked values the query accepts", v.schema, v.name, sqlState(err)),
					v.schema+"."+v.name)
			}
		}
		return nil
	}
	if err := each(order); err != nil {
		return err
	}
	// Again until a round changes nothing: then every view holds what its query
	// returns from the others as they are. What was filled for a function goes
	// first, because it was filled before the views it reads were refreshed.
	var unsure []matView
	for _, v := range refreshOrder(asPopulated(filled), reads) {
		if _, ok := filled[v.oid]; ok {
			unsure = append(unsure, v)
		}
	}
	atMost := len(unsure)
	for _, v := range unsureOf(order, reads) {
		if _, ok := filled[v.oid]; !ok {
			unsure = append(unsure, v)
		}
		if v.calls {
			atMost++
		}
	}
	if err := e.settle(ctx, conn, unsure, atMost, each); err != nil {
		return err
	}
	for _, v := range filled {
		if _, err := conn.Exec(ctx, "REFRESH MATERIALIZED VIEW "+qualifiedName(v.schema, v.name)+" WITH NO DATA"); err != nil {
			return failed(fmt.Errorf("masking: the materialized view %s.%s could not be emptied again (%s)",
				v.schema, v.name, sqlState(err)), v.schema+"."+v.name)
		}
	}
	return nil
}

// settle refreshes these views again and again until nothing changes. A chain
// through n functions takes n rounds, so that is the most there are.
//
// All in one transaction, where now() stands still: a view that notes when it was
// refreshed is otherwise different every time, and never settles.
func (e *Executor) settle(ctx context.Context, conn *pgx.Conn, views []matView, atMost int, each func([]matView) error) error {
	if len(views) == 0 || atMost == 0 {
		return nil
	}
	if _, err := conn.Exec(ctx, "BEGIN"); err != nil {
		return each(views) // reports what is wrong with the connection, by name
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), "ROLLBACK") }()
	before := ""
	for range atMost + 1 {
		if err := each(views); err != nil {
			return err
		}
		after := contents(ctx, conn, views)
		if after == before {
			break
		}
		before = after
	}
	if _, err := conn.Exec(ctx, "COMMIT"); err != nil {
		return each(views)
	}
	return nil
}

// asPopulated is the filled views as what they are for now.
func asPopulated(filled map[int64]matView) []matView {
	out := make([]matView, 0, len(filled))
	for _, v := range filled {
		v.populated = true
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b matView) int { return cmp.Compare(a.oid, b.oid) })
	return out
}

// notPopulated is whether a query was refused because a view it reads is empty.
func notPopulated(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "55000"
}

// contents is a number for the rows of every view, in no order, to compare one
// round with the next. The whole row by its alias, which no column can be
// called.
func contents(ctx context.Context, conn *pgx.Conn, views []matView) string {
	var out strings.Builder
	for _, v := range views {
		var sum string
		if err := conn.QueryRow(ctx, "SELECT count(*) || ':' || coalesce(sum(hashtextextended(ROW(held.*)::text, 0)), 0) FROM "+
			qualifiedName(v.schema, v.name)+" AS held").Scan(&sum); err != nil {
			return "unread " + v.name + err.Error()
		}
		out.WriteString(sum + " ")
	}
	return out.String()
}
