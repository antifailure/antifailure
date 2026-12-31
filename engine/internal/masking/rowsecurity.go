package masking

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// refuseHiddenRows refuses a plan when row security would keep rows of a table
// it rewrites from the role that is connected.
//
// A policy filters what a role reads and says nothing when it does. A superuser,
// a role with BYPASSRLS and a table's owner are exempt, as on a database the
// engine starts itself. On a server somebody else runs, the masking role can be
// none of those for some table: an owner whose table says FORCE ROW LEVEL
// SECURITY is subject to its own policies, and a policy written for the
// application is commonly keyed on a setting only the application makes. Such
// a table is refused by name, so masking runs only as a role that is shown and
// may rewrite every row of what it masks.
//
// row_security_active is the server's own answer to whether a policy would
// apply to this role on this table, so nothing here has to repeat the rule. It
// runs before the first write, so a refusal leaves the copy untouched.
func refuseHiddenRows(ctx context.Context, conn *pgx.Conn, plan Plan) error {
	if len(plan.Tables) == 0 {
		return nil
	}
	qualified := make([]string, 0, len(plan.Tables))
	shown := make(map[string]string, len(plan.Tables))
	for _, tp := range append(slices.Clone(plan.Tables), plan.Unreached...) {
		q := tp.Table.dialect().Qualify(tp.Table)
		qualified = append(qualified, q)
		shown[q] = tp.Table.String()
	}
	rows, err := conn.Query(ctx,
		`SELECT t FROM unnest($1::text[]) AS t WHERE row_security_active(t::regclass)`, qualified)
	if err != nil {
		return fmt.Errorf("masking: reading whether row security applies to this role: %s", sqlState(err))
	}
	defer rows.Close()
	var hidden []string
	for rows.Next() {
		var q string
		if err := rows.Scan(&q); err != nil {
			return fmt.Errorf("masking: reading whether row security applies to this role: %s", sqlState(err))
		}
		hidden = append(hidden, shown[q])
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("masking: reading whether row security applies to this role: %s", sqlState(err))
	}
	if len(hidden) == 0 {
		return nil
	}
	sort.Strings(hidden)
	return fmt.Errorf("masking: row security applies to the role this run is connected as on %s, so a policy decides "+
		"which rows it may read and rewrite, and a row it cannot reach would stay as production had it; nothing was written. "+
		"Run masking as a superuser or as a role with BYPASSRLS", strings.Join(hidden, ", "))
}

// refuseMissingRights refuses a run that would stop at a table this login may not read or
// update, after others were written. An empty table needs no right to update.
func refuseMissingRights(ctx context.Context, conn *pgx.Conn, plan Plan) error {
	var tables, columns []string
	var written []bool
	at := map[string]Table{}
	for _, tp := range plan.Tables {
		q := tp.Table.dialect().Qualify(tp.Table)
		at[q] = tp.Table
		for _, c := range tp.Columns {
			tables, columns, written = append(tables, q), append(columns, c.Column.Name), append(written, true)
		}
		address := tp.OrderBy
		if len(address) == 0 {
			address = []string{"tableoid", "ctid"}
		}
		for _, c := range address {
			tables, columns, written = append(tables, q), append(columns, c), append(written, false)
		}
	}
	rows, err := conn.Query(ctx, `SELECT DISTINCT t FROM unnest($1::text[], $2::text[], $3::bool[]) AS u(t, c, w)
		WHERE NOT has_column_privilege(t, c, 'SELECT') OR w AND NOT has_column_privilege(t, c, 'UPDATE') ORDER BY 1`, tables, columns, written)
	if err != nil {
		return fmt.Errorf("masking: reading what this login may write: %s", sqlState(err))
	}
	closed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("masking: reading what this login may write: %s", sqlState(err))
	}
	for _, q := range closed {
		var filled bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+alone(at[q])+q+")").Scan(&filled); err == nil && !filled {
			continue
		}
		return fmt.Errorf(nothingWritten+"this login may not read and update the rows of %s. "+
			"Grant it SELECT on the table and UPDATE on every column that is masked, or run masking as the owner of the table", at[q])
	}
	return nil
}
