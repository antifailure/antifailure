package personas

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/signin"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// SignsInWithProvider reports whether a persona comes in through Google, GitHub or
// an issuer.
func SignsInWithProvider(s schema.LoginStrategy) bool {
	return s == schema.LoginGoogle || s == schema.LoginGitHub || s == schema.LoginOIDC
}

// linkColumns are what a table of linked accounts has. Auth.js names them this way
// in every one of its adapters, and the second spelling is the same table mapped to
// the names a database usually has.
var linkColumns = [][3]string{
	{"userId", "provider", "providerAccountId"},
	{"user_id", "provider", "provider_account_id"},
}

// LinkProvider writes the row that says a persona's account belongs to its provider.
//
// Auth.js refuses a provider's sign in for an address that already has an account
// and no such row, because otherwise whoever holds the address elsewhere could take
// the account. The persona's account is made before anybody signs in, so without the
// row every one of them would be refused and the application would look broken.
//
// It returns the table it wrote to, or nothing when the application has none, which
// is an application that goes by the address. For oidc the provider's name is one the
// application made up, so there is nothing to write it as.
func (a *SQLAdapter) LinkProvider(ctx context.Context, account *Account) (string, error) {
	if account.Login != schema.LoginGoogle && account.Login != schema.LoginGitHub {
		return "", nil
	}
	for _, names := range linkColumns {
		table, columns, err := a.linkTable(ctx, names)
		if err != nil {
			return "", err
		}
		if table == nil {
			continue
		}
		return table.qualified(), a.link(ctx, *table, names, columns, account)
	}
	return "", nil
}

// linkColumn is a column's type, and whether a row has to bring a value for it.
type linkColumn struct {
	kind   string
	needed bool
}

func (a *SQLAdapter) linkTable(ctx context.Context, names [3]string) (*Table, map[string]linkColumn, error) {
	var t Table
	err := a.conn.QueryRow(ctx, `
		SELECT c.table_schema, c.table_name FROM information_schema.columns c
		JOIN information_schema.tables t USING (table_schema, table_name)
		WHERE t.table_type = 'BASE TABLE' AND c.table_schema NOT IN ('pg_catalog', 'information_schema')
		  AND c.column_name = ANY($1)
		GROUP BY 1, 2 HAVING count(*) = 3 ORDER BY 1, 2 LIMIT 1`, names[:]).Scan(&t.Schema, &t.Name)
	if isNoRows(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("looking for a table of linked accounts: %w", err)
	}
	rows, err := a.conn.Query(ctx, `
		SELECT column_name, udt_schema, udt_name, is_nullable = 'NO' AND column_default IS NULL AND is_identity = 'NO'
		FROM information_schema.columns WHERE table_schema = $1 AND table_name = $2`, t.Schema, t.Name)
	if err != nil {
		return nil, nil, fmt.Errorf("reading the columns of %s: %w", t.Name, err)
	}
	defer rows.Close()
	columns := map[string]linkColumn{}
	for rows.Next() {
		var name, space, kind string
		var needed bool
		if err := rows.Scan(&name, &space, &kind, &needed); err != nil {
			return nil, nil, fmt.Errorf("reading the columns of %s: %w", t.Name, err)
		}
		columns[name] = linkColumn{kind: pgx.Identifier{space, kind}.Sanitize(), needed: needed}
	}
	return &t, columns, rows.Err()
}

func (a *SQLAdapter) link(ctx context.Context, t Table, names [3]string, columns map[string]linkColumn, account *Account) error {
	subject := signin.Subject(account.Login, account.Email)
	values := map[string]string{names[0]: account.Subject, names[1]: string(account.Login), names[2]: subject}
	if _, ok := columns["type"]; ok {
		values["type"] = map[bool]string{true: "oidc", false: "oauth"}[account.Login == schema.LoginGoogle]
	}
	if id, ok := columns["id"]; ok && id.needed {
		// Prisma makes this value in the application, so the database has no default.
		values["id"] = "antifailure-" + string(account.Login) + "-" + subject
	}

	// Taken away first rather than on conflict, because not every one of these tables
	// has the unique key, and the account may have been made again under a new id.
	if _, err := a.conn.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE %s::text = $1 AND %s::text = $2", t.qualified(),
		pgx.Identifier{names[1]}.Sanitize(), pgx.Identifier{names[2]}.Sanitize()), string(account.Login), subject); err != nil {
		return fmt.Errorf("linking %q to %s in %s: %w", account.Name, account.Login, t.Name, err)
	}
	var cols, marks []string
	var args []any
	for _, name := range sortedKeys(values) {
		args = append(args, values[name])
		cols = append(cols, pgx.Identifier{name}.Sanitize())
		marks = append(marks, fmt.Sprintf("CAST($%d::text AS %s)", len(args), columns[name].kind))
	}
	// A time the application fills in itself has no default either.
	for _, name := range []string{"createdAt", "updatedAt", "created_at", "updated_at"} {
		if c, ok := columns[name]; ok && c.needed {
			cols, marks = append(cols, pgx.Identifier{name}.Sanitize()), append(marks, "now()")
		}
	}
	if _, err := a.conn.Exec(ctx, fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		t.qualified(), strings.Join(cols, ", "), strings.Join(marks, ", ")), args...); err != nil {
		return fmt.Errorf("linking %q to %s in %s: %w", account.Name, account.Login, t.Name, err)
	}
	return nil
}
