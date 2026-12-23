package insights

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Recorded is what a project's own tool has written to its history table on
// this database. Nil means that nobody knows: the tool keeps none, or none was
// found.
//
// Rails and Django always use one name. Alembic and Knex let a project choose
// it, so theirs is found by the columns only that tool gives a table.
func Recorded(ctx context.Context, conn *pgx.Conn, t Tool) map[string]bool {
	var query string
	switch t {
	case ToolAlembic:
		table, ok := tableWith(ctx, conn, "version_num")
		if !ok {
			return nil
		}
		query = "SELECT version_num FROM " + table
	case ToolKnex:
		table, ok := tableWith(ctx, conn, "id", "name", "batch", "migration_time")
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
