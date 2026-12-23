package personas_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/signin"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The tables of linked accounts as Auth.js's own adapters make them: the one for
// Postgres, the one for Prisma, and Prisma's with its names mapped.
var linkTables = map[string]struct{ users, accounts, read string }{
	"postgres adapter": {
		`CREATE TABLE link_users (id SERIAL PRIMARY KEY, email text UNIQUE, "emailVerified" timestamptz)`,
		`CREATE TABLE link_accounts (id SERIAL PRIMARY KEY, "userId" integer NOT NULL, type varchar(255) NOT NULL, provider varchar(255) NOT NULL, "providerAccountId" varchar(255) NOT NULL, refresh_token text)`,
		`SELECT "userId"::text, "providerAccountId", type FROM link_accounts WHERE provider = $1`,
	},
	"prisma": {
		`CREATE TABLE link_users (id text PRIMARY KEY DEFAULT md5(random()::text), email text UNIQUE)`,
		`CREATE TABLE link_accounts (id text PRIMARY KEY, "userId" text NOT NULL REFERENCES link_users(id) ON DELETE CASCADE, type text NOT NULL, provider text NOT NULL, "providerAccountId" text NOT NULL, "updatedAt" timestamp NOT NULL, UNIQUE (provider, "providerAccountId"))`,
		`SELECT "userId", "providerAccountId", type FROM link_accounts WHERE provider = $1`,
	},
	"mapped names": {
		`CREATE TABLE link_users (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), email text UNIQUE)`,
		`CREATE TABLE link_accounts (user_id uuid NOT NULL, provider text NOT NULL, provider_account_id text NOT NULL, PRIMARY KEY (provider, provider_account_id))`,
		`SELECT user_id::text, provider_account_id, 'oidc' FROM link_accounts WHERE provider = $1`,
	},
}

func TestAPersonasAccountIsLinkedToItsProvider(t *testing.T) {
	conn, done := requireDatabase(t)
	defer done()
	ctx := context.Background()
	for name, tables := range linkTables {
		t.Run(name, func(t *testing.T) {
			drop := func() { _, _ = conn.Exec(ctx, "DROP TABLE IF EXISTS link_accounts, link_users CASCADE") }
			drop()
			t.Cleanup(drop)
			for _, make := range []string{tables.users, tables.accounts} {
				_, err := conn.Exec(ctx, make)
				require.NoError(t, err)
			}
			a := personas.NewSQLAdapter(conn, personas.GenericScheme(personas.Table{Name: "link_users", ID: "id", Email: "email"}, nil), "test")
			owner := schema.Persona{Name: "owner", Email: "owner@example.test", Login: schema.LoginGoogle}
			// Twice, because every af test does it again.
			for range 2 {
				account, err := a.Provision(ctx, owner, personas.Credentials{})
				require.NoError(t, err)
				table, err := a.LinkProvider(ctx, account)
				require.NoError(t, err)
				require.Contains(t, table, "link_accounts")
				rows, err := conn.Query(ctx, tables.read, "google")
				require.NoError(t, err)
				n := 0
				for rows.Next() {
					var user, subject, kind string
					require.NoError(t, rows.Scan(&user, &subject, &kind))
					require.Equal(t, account.Subject, user)
					require.Equal(t, signin.Subject(schema.LoginGoogle, owner.Email), subject)
					require.Equal(t, "oidc", kind)
					n++
				}
				require.NoError(t, rows.Err())
				require.Equal(t, 1, n)
			}
			typed, err := a.LinkProvider(ctx, &personas.Account{Name: "x", Login: schema.LoginPassword, Subject: "1"})
			require.NoError(t, err)
			require.Empty(t, typed, "somebody who types a password is linked to nobody")
		})
	}
}

func TestAnApplicationWithNoTableOfLinkedAccountsNeedsNone(t *testing.T) {
	conn, done := requireDatabase(t)
	defer done()
	a := personas.NewSQLAdapter(conn, personas.Scheme{Name: "x"}, "test")
	table, err := a.LinkProvider(context.Background(), &personas.Account{Name: "owner", Email: "owner@example.test", Login: schema.LoginGitHub, Subject: "1"})
	require.NoError(t, err)
	require.Empty(t, table)
}

func TestAProviderPersonaNeedsNoUsersTable(t *testing.T) {
	list := []schema.Persona{{Name: "owner", Login: schema.LoginGoogle}}
	require.True(t, personas.NoAccountNeeded(personas.ErrNoUsersTable, list))
	require.False(t, personas.NoAccountNeeded(personas.ErrNoUsersTable, append(list, schema.Persona{Name: "typed", Login: schema.LoginPassword})))
}
