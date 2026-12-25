package insights_test

import (
	"context"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// A hosted database does not let this role install an event trigger, so the
// server cannot say what a Rails or Django migration changed. "Nothing was
// pending" and "nobody could see it" then looked the same in the report. The
// tool's own ledger tells them apart.
func TestRehearse_SaysWhenNobodySawWhatTheToolChanged(t *testing.T) {
	for _, c := range []struct {
		tool          insights.Tool
		ledger, write string
	}{
		{insights.ToolRails, "CREATE TABLE schema_migrations (version varchar)", "INSERT INTO schema_migrations VALUES ('2')"},
		{insights.ToolDjango, "CREATE TABLE django_migrations (app varchar, name varchar)", "INSERT INTO django_migrations VALUES ('shop', '0002')"},
		{insights.ToolAlembic, "CREATE TABLE alembic_version (version_num varchar); INSERT INTO alembic_version VALUES ('a')", "UPDATE alembic_version SET version_num = 'b'"},
		{insights.ToolKnex, "CREATE TABLE knex_migrations (id serial, name varchar, batch int, migration_time timestamptz)", "INSERT INTO knex_migrations (name) VALUES ('2.js')"},
	} {
		t.Run(string(c.tool), func(t *testing.T) {
			db, done := requireDatabase(t, "unseen_"+string(c.tool))
			defer done()
			ctx := context.Background()

			// The role a hosted provider hands out: it owns the tables and is no
			// superuser.
			role := "af_unseen_" + string(c.tool)
			_, err := db.conn.Exec(ctx, "DROP ROLE IF EXISTS "+role+"; CREATE ROLE "+role+" LOGIN PASSWORD 'unseen'; GRANT ALL ON SCHEMA public TO "+role)
			require.NoError(t, err)
			defer func() {
				_, _ = db.conn.Exec(ctx, "DROP OWNED BY "+role+"; DROP ROLE "+role)
			}()
			u, err := url.Parse(db.url.Reveal())
			require.NoError(t, err)
			u.User = url.UserPassword(role, "unseen")
			conn, err := pgx.Connect(ctx, u.String())
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()

			run := func(sql ...string) insights.Rehearsal {
				r, err := insights.Rehearse(ctx, conn, db.watch, db.url,
					insights.MigrationSet{Tool: c.tool},
					&opaqueApplier{url: secrets.New(u.String()), sql: sql}, insights.LargeTableRows)
				require.NoError(t, err)
				require.False(t, r.Failed, r.Error)
				require.Empty(t, r.Statements, "this role must not be able to watch the server")
				return r
			}

			// No ledger under the usual name, before or after: nobody knows.
			require.True(t, run("SELECT 1").Unseen)
			_, err = conn.Exec(ctx, c.ledger)
			require.NoError(t, err)
			// The tool ran and recorded nothing, which is most pull requests.
			require.False(t, run("SELECT 1").Unseen)
			// The tool applied something.
			require.True(t, run(c.write).Unseen)
		})
	}
}

// Alembic and Knex let a project name the table. Two tables of that shape are
// two histories, and then nobody can say which one the command wrote.
func TestRecorded_FindsATableTheProjectNamed(t *testing.T) {
	db, done := requireDatabase(t, "recorded")
	defer done()
	ctx := context.Background()
	for _, c := range []struct {
		tool              insights.Tool
		like, make, again string
	}{
		{insights.ToolAlembic, "CREATE TABLE device (id int, version_num text)", `CREATE SCHEMA "Shop"; CREATE TABLE "Shop".revision (version_num varchar(32)); INSERT INTO "Shop".revision VALUES ('b2')`,
			"CREATE TABLE other (version_num text)"},
		{insights.ToolKnex, "CREATE TABLE shipment (id int, name text, batch int, migration_time timestamptz, weight int)", "CREATE TABLE done (id serial, name varchar, batch int, migration_time timestamptz); INSERT INTO done (name) VALUES ('b2')",
			"CREATE TABLE done2 (id serial, name varchar, batch int, migration_time timestamptz)"},
	} {
		_, err := db.conn.Exec(ctx, c.like)
		require.NoError(t, err)
		require.Nil(t, insights.Recorded(ctx, db.conn, c.tool), "a table of the app's own is not a history, and none is not an empty one")
		_, err = db.conn.Exec(ctx, c.make)
		require.NoError(t, err)
		require.Equal(t, map[string]bool{"b2": true}, insights.Recorded(ctx, db.conn, c.tool))
		_, err = db.conn.Exec(ctx, c.again)
		require.NoError(t, err)
		require.Nil(t, insights.Recorded(ctx, db.conn, c.tool))
	}
}

// One history for each tenant. The one under the usual name is the one the command
// reads, so a pull request without a migration has nothing nobody saw.
func TestRecorded_TheUsualNameWinsOverAnotherTenants(t *testing.T) {
	db, done := requireDatabase(t, "recorded_tenants")
	defer done()
	ctx := context.Background()
	for tool, sql := range map[insights.Tool]string{
		insights.ToolAlembic: `CREATE SCHEMA a; CREATE TABLE a.alembic_version (version_num text); INSERT INTO a.alembic_version VALUES ('old');
			CREATE TABLE alembic_version (version_num text); INSERT INTO alembic_version VALUES ('mine')`,
		insights.ToolKnex: `CREATE SCHEMA k; CREATE TABLE k.knex_migrations (id serial, name varchar, batch int, migration_time timestamptz);
			CREATE TABLE knex_migrations (id serial, name varchar, batch int, migration_time timestamptz); INSERT INTO knex_migrations (name) VALUES ('mine')`,
	} {
		_, err := db.conn.Exec(ctx, sql)
		require.NoError(t, err)
		require.Equal(t, map[string]bool{"mine": true}, insights.Recorded(ctx, db.conn, tool), tool)
		r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, insights.MigrationSet{Tool: tool},
			&opaqueApplier{url: db.url, sql: []string{"SELECT 1"}}, insights.LargeTableRows)
		require.NoError(t, err)
		require.True(t, r.Unmoved)
		require.False(t, r.Unseen)
	}
}
