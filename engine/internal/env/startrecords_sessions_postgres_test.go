package env

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/personas"
)

// One start of a change on a copy with real sessions: count, empty, the change, empty again,
// count. What Antifailure removed is not blamed on the change, and what the change itself
// lost in the same tables is found.
func TestWhatAChangeLosesBesideTheSessionsIsFound(t *testing.T) {
	const (
		logins = `CREATE TABLE logins (id int PRIMARY KEY, tok text); INSERT INTO logins SELECT g, 't' FROM generate_series(1,3) g;`
		users  = logins + `CREATE TABLE users (id int PRIMARY KEY, phone text, last_login int REFERENCES logins ON DELETE SET NULL);
			INSERT INTO users SELECT g, 'p', CASE WHEN g < 3 THEN g END FROM generate_series(1,50) g;`
		carts = logins + `CREATE TABLE carts (id int PRIMARY KEY, note text, total int, login int REFERENCES logins ON DELETE CASCADE);
			INSERT INTO carts SELECT g, 'n', 1, CASE WHEN g < 3 THEN g END FROM generate_series(1,50) g;`
		orders = carts + `CREATE TABLE orders (id int PRIMARY KEY, cart int DEFAULT 50 REFERENCES carts ON DELETE SET `
		filled = `); INSERT INTO orders SELECT g, g FROM generate_series(1,50) g;`

		account = `CREATE TABLE account (id int PRIMARY KEY, "providerId" text, "accountId" text, "accessToken" text, password text);
			INSERT INTO account SELECT g, 'x', 'y', CASE WHEN g < 5 THEN 't' END, 'hash' FROM generate_series(1,50) g;`

		gone      = "Not checked: lost records in public.logins, because " + goneWithSession + "."
		cartsGone = "Not checked: lost records in public.carts, because " + goneWithSession + "."
		taken     = " of public.users, because Antifailure takes the reference to a session off at every start."
		further   = "Not checked: column cart of public.orders, because Antifailure takes the reference to a record that goes with a session off at every start."
		cleared   = "Not checked: column accessToken of public.account, because Antifailure clears the tokens of real people at every start."
	)
	is := func(s ...string) []string { return s }
	for name, c := range map[string]struct {
		has, change  string
		finds, notes []string
	}{
		"the change touches neither":             {users, "", nil, is(gone, "Not checked: column last_login"+taken)},
		"the reference forbids the delete":       {strings.Replace(users, " ON DELETE SET NULL", "", 1), "", nil, is(gone, "Not checked: column last_login"+taken)},
		"the change empties the sessions too":    {logins, `DELETE FROM logins`, nil, is(gone)},
		"the reference has a new name":           {users, `ALTER TABLE users RENAME COLUMN last_login TO seen`, nil, is(gone, "Not checked: column last_login"+taken)},
		"other values of that table are gone":    {users, `UPDATE users SET phone = NULL`, is("column phone of public.users has 50 fewer filled values"), is(gone, "Not checked: column last_login"+taken)},
		"other values in those rows are changed": {users, `UPDATE users SET phone = 'x' WHERE id < 3`, is("2 values in column phone of public.users were changed to another value"), is(gone, "Not checked: column last_login"+taken)},
		"another column is dropped":              {users, `ALTER TABLE users DROP COLUMN phone`, is("column phone of public.users is gone"), is(gone, "Not checked: column last_login"+taken)},
		"the table is renamed as well":           {users, `ALTER TABLE users RENAME TO people; UPDATE people SET phone = NULL`, is("column phone of public.users has 50 fewer"), is(gone, "Not checked: column last_login"+taken)},
		"rows went with a session":               {carts, "", nil, is(cartsGone, gone)},
		"one row more":                           {carts, `DELETE FROM carts WHERE id = 50`, is("public.carts lost 3 records"), is(gone)},
		"values in the rows that are left":       {carts, `UPDATE carts SET note = NULL`, is("column note of public.carts has 50 fewer"), is(cartsGone, gone)},
		"changed in the rows that are left":      {carts, `UPDATE carts SET note = 'x' WHERE id > 48`, is("2 values in column note of public.carts were changed"), is(cartsGone, gone)},
		"a column of the rows that are left":     {carts, `ALTER TABLE carts DROP COLUMN total`, is("column total of public.carts is gone"), is(cartsGone, gone)},
		"a reference two steps away":             {orders + "NULL" + filled, "", nil, is(cartsGone, gone, further)},
		"a default two steps away":               {orders + "DEFAULT" + filled, "", nil, is(cartsGone, gone, further)},
		"and one more is changed there":          {orders + "DEFAULT" + filled, `UPDATE orders SET cart = 7 WHERE id = 9`, is("3 values in column cart of public.orders were changed"), is(cartsGone, gone)},
		"both kinds of reference in one table": {logins + `CREATE TABLE users (id int PRIMARY KEY, a int REFERENCES logins ON DELETE CASCADE, last_login int REFERENCES logins ON DELETE SET NULL);
			INSERT INTO users VALUES (1,1,NULL),(2,NULL,2),(3,NULL,3),(4,NULL,1),(5,NULL,NULL)`, "", nil,
			is(gone, "Not checked: lost records in public.users, because "+goneWithSession+".", "Not checked: column last_login"+taken)},
		"tokens cleared":                   {account, "", nil, is(cleared)},
		"tokens cleared, passwords gone":   {account, `UPDATE account SET password = NULL WHERE id > 46`, is("column password of public.account has 4 fewer"), is(cleared)},
		"tokens cleared, passwords new":    {account, `UPDATE account SET password = 'x' WHERE id < 5`, is("4 values in column password of public.account were changed"), is(cleared)},
		"another table takes the old name": {logins + `CREATE TABLE plans (id int PRIMARY KEY); INSERT INTO plans SELECT generate_series(1,50)`, `ALTER TABLE logins RENAME TO old_logins; DELETE FROM plans WHERE id > 47; ALTER TABLE plans RENAME TO logins`, is("public.plans lost 50 records"), is(gone)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			url := seedCandidate(t)
			runSQL(t, url, c.has)
			conn, err := pgx.Connect(ctx, url)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()
			copies, err := pgx.Connect(ctx, url)
			require.NoError(t, err)
			defer func() { _ = copies.Close(ctx) }()

			was, values := insights.ReadRecords(ctx, conn, 0), insights.NewValues(copies)
			values.Keep(ctx, was)
			up := &SessionsReport{}
			rules := personas.SessionRules{Named: []string{"public.logins"}}
			up.Branch, err = personas.EmptySessions(ctx, conn, rules)
			require.NoError(t, err)
			_, err = conn.Exec(ctx, c.change)
			require.NoError(t, err)
			up.Migrated, err = personas.EmptySessions(ctx, conn, rules)
			require.NoError(t, err)
			after := insights.ReadRecords(ctx, conn, 0)
			values.Compare(ctx, after)
			after.Emptied = emptiedAt(&Result{Sessions: up})
			r := insights.CompareStarts([]*insights.Records{was, was, was}, after, values, nil)

			require.Len(t, r.Records, len(c.finds), "%v", r.Records)
			for i, says := range c.finds {
				require.Contains(t, r.Records[i].Detail, says)
			}
			var notes []string
			for _, note := range r.RecordNotes {
				if strings.Contains(note, "Antifailure") {
					notes = append(notes, note)
				}
			}
			require.ElementsMatch(t, c.notes, notes)
		})
	}
}
