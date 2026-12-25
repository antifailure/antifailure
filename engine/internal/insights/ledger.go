package insights

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Recorded is what a project's own tool has written to its history table on
// this database. Nil means that nobody knows: the tool keeps none, or none was
// found.
//
// Rails and Django always use one name. Alembic and Knex have a usual one, which is
// read first, and let a project choose. Another name is found by the columns only
// that tool gives a table.
func Recorded(ctx context.Context, conn *pgx.Conn, t Tool) map[string]bool {
	var query string
	switch t {
	case ToolAlembic:
		table, ok := historyTable(ctx, conn, "alembic_version", "version_num")
		if !ok {
			return nil
		}
		query = "SELECT version_num FROM " + table
	case ToolKnex:
		table, ok := historyTable(ctx, conn, "knex_migrations", "id", "name", "batch", "migration_time")
		if !ok {
			return nil
		}
		query = "SELECT name FROM " + table
	default:
		q, ok := historyQuery(t)
		if !ok {
			return nil
		}
		query = q
	}
	rows, err := conn.Query(ctx, query)
	if err != nil {
		return nil
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

// historyTable is the table under the tool's usual name, where the tool itself would
// find it, and else the one table with its columns. A project with a history for
// each tenant has several, and the usual name still says which one its command reads.
func historyTable(ctx context.Context, conn *pgx.Conn, usual string, columns ...string) (string, bool) {
	var there bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, usual).Scan(&there); err == nil && there {
		return usual, true
	}
	return tableWith(ctx, conn, columns...)
}

// tableWith finds the one table that has exactly these columns, quoted and with
// its schema. Two such tables are two histories, and choosing one is a guess.
func tableWith(ctx context.Context, conn *pgx.Conn, columns ...string) (string, bool) {
	rows, err := conn.Query(ctx, `
SELECT quote_ident(table_schema) || '.' || quote_ident(table_name)
FROM information_schema.columns
WHERE table_schema NOT IN ('pg_catalog', 'information_schema')
GROUP BY table_schema, table_name
HAVING count(*) = cardinality($1::text[])
   AND count(*) FILTER (WHERE column_name = ANY ($1::text[])) = cardinality($1::text[])`, columns)
	if err != nil {
		return "", false
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(found) != 1 {
		return "", false
	}
	return found[0], true
}
