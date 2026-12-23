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
		{insights.ToolKnex, "CREATE TABLE knex_migrations (id serial, name varchar)", "INSERT INTO knex_migrations (name) VALUES ('2.js')"},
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
