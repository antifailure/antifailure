package personas_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/personas"
)

// The account whose pages are worth opening is one that owns something.
func TestBusiestUser_IsTheAccountTheMostRowsPointAt(t *testing.T) {
	conn, done := requireDatabase(t)
	defer done()
	ctx := context.Background()
	drop := func() { _, _ = conn.Exec(ctx, `DROP SCHEMA IF EXISTS "Busy" CASCADE`) }
	drop()
	defer drop()
	_, err := conn.Exec(ctx, `CREATE SCHEMA "Busy";
		CREATE TABLE "Busy"."User" (id serial PRIMARY KEY, email text, role text, boss int REFERENCES "Busy"."User"(id));
		CREATE TABLE "Busy"."Order" (id serial PRIMARY KEY, "userId" int REFERENCES "Busy"."User"(id));
		CREATE TABLE "Busy".note (id serial PRIMARY KEY, author int REFERENCES "Busy"."User"(id));
		INSERT INTO "Busy"."User" (email, role) VALUES ('few@x.test','member'), ('Known@x.test','member'), ('many@x.test','member'), ('admin@x.test','admin'), (NULL,'member');
		UPDATE "Busy"."User" SET boss = 1;
		INSERT INTO "Busy"."Order" ("userId") VALUES (1), (2), (2), (2), (2), (2), (3), (4), (4), (4), (4), (NULL), (5), (5), (5), (5), (5), (5);
		INSERT INTO "Busy".note (author) VALUES (3), (3);`)
	require.NoError(t, err)
	at := func(role string) string {
		a := personas.NewSQLAdapter(conn, personas.GenericScheme(personas.Table{Schema: "Busy", Name: "User", Role: "role"}, nil), "")
		email, err := a.BusiestUser(ctx, role, []string{"known@x.test"})
		require.NoError(t, err)
		return email
	}
	require.Equal(t, "many@x.test", at("member"))
	require.Equal(t, "admin@x.test", at(""))
	require.Empty(t, at("nobody has this"))
	lone := personas.NewSQLAdapter(conn, personas.GenericScheme(personas.Table{Schema: "Busy", Name: "note"}, nil), "")
	email, err := lone.BusiestUser(ctx, "", nil)
	require.NoError(t, err)
	require.Empty(t, email, "nothing points at this table")
}
