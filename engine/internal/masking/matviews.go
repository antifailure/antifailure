package masking

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Materialized views after a rewrite.
//
// A materialized view stores the rows its query returned the last time it was
// refreshed. The copy refreshes each one production had populated, from the
// tables as production had them, and masking then rewrites the tables and not
// the view: it is not a table, so the catalog does not list it and no rule
// reaches it. Left alone it keeps every value the rewrite just replaced, in a
// relation the application reads like any other, so a golden held a directory
// of real addresses beside a table of masked ones.
//
// So once the tables are rewritten, every populated materialized view is
// refreshed, which recomputes it from what the tables hold now. All of them and
// not only the ones whose query names a rewritten table, because a view can
// reach a table through a function, and Postgres does not record what a
// function written as PL/pgSQL or as a quoted SQL string reads. One that was
// never populated holds no rows and is left as it is.

// matView is one materialized view as pg_class describes it.
type matView struct {
	oid       int64
	schema    string
	name      string
	populated bool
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
		if v, ok := byOID[oid]; ok && v.populated {
			out = append(out, v)
		}
	}
	for _, v := range views {
		visit(v.oid)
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
func (e *Executor) refreshMaterializedViews(ctx context.Context, conn *pgx.Conn, plan Plan, rows int64) error {
	if len(rewrittenColumns(plan)) == 0 {
		return nil
	}
	views, err := readMatViews(ctx, conn)
	if err != nil {
		return fmt.Errorf("masking: reading the materialized views after masking: %s", sqlState(err))
	}
	if len(views) == 0 {
		return nil
	}
	reads, err := readViewReads(ctx, conn)
	if err != nil {
		return fmt.Errorf("masking: reading what the materialized views are built on: %s", sqlState(err))
	}
	for _, v := range refreshOrder(views, reads) {
		if _, err := conn.Exec(ctx, "REFRESH MATERIALIZED VIEW "+qualifiedName(v.schema, v.name)); err != nil {
			// The remedy names both causes rather than guessing from the SQLSTATE:
			// only a role that may maintain the view can refresh it, and a refresh
			// runs the view's query over the masked rows, which can refuse a value
			// masking wrote (a cast, or a unique index over a column that now
			// repeats).
			return interruption(ctx, fmt.Errorf("masking: the materialized view %s.%s could not be refreshed "+
				"from the masked tables (%s), so it still holds rows computed before masking; run masking as a "+
				"role that owns the view, and if it already does, give each column the view's query reads a rule "+
				"whose masked values the query accepts", v.schema, v.name, sqlState(err)),
				v.schema+"."+v.name, rows, false)
		}
	}
	return nil
}
