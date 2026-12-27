package env

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// codeTools are the four tools whose migrations are code: the file that makes
// insights recognize each, the history it keeps, and what its command writes.
var codeTools = []struct {
	name         string
	tool         insights.Tool
	tree         fstest.MapFS
	ledger, next string
	want         map[string]bool
}{
	{"Rails", insights.ToolRails, fstest.MapFS{"db/migrate/1_a.rb": {Data: []byte("x")}},
		"CREATE TABLE schema_migrations (version varchar); INSERT INTO schema_migrations VALUES ('1')",
		"INSERT INTO schema_migrations VALUES ('2')", map[string]bool{"1": true, "2": true}},
	{"Django", insights.ToolDjango, fstest.MapFS{"manage.py": {Data: []byte("import django")}},
		"CREATE TABLE django_migrations (app varchar, name varchar); INSERT INTO django_migrations VALUES ('shop', '1')",
		"INSERT INTO django_migrations VALUES ('shop', '2')", map[string]bool{"shop.1": true, "shop.2": true}},
	{"Alembic", insights.ToolAlembic, fstest.MapFS{"alembic.ini": {Data: []byte("x")}},
		"CREATE TABLE alembic_version (version_num varchar); INSERT INTO alembic_version VALUES ('a1')",
		"UPDATE alembic_version SET version_num = 'b2'", map[string]bool{"b2": true}},
	{"Knex", insights.ToolKnex, fstest.MapFS{"knexfile.js": {Data: []byte("x")}},
		"CREATE TABLE knex_migrations (id serial, name varchar, batch int, migration_time timestamptz); INSERT INTO knex_migrations (name) VALUES ('1.js')",
		"INSERT INTO knex_migrations (name) VALUES ('2.js')", map[string]bool{"1.js": true, "2.js": true}},
}

// underRig is a running previous release: a real Postgres, a page that looks at
// the database when somebody opens it, and an image that has psql, so a migrate
// command is a real process in a real container.
type underRig struct {
	env  *orderEnv
	s    *session
	up   *stagedRelease
	conn *pgx.Conn
	// opened counts requests that found the old column, and late the others.
	opened, late atomic.Int32
}

func newUnderRig(t *testing.T) *underRig {
	t.Helper()
	cli := chaosInvDocker(t)
	if runtime.GOOS != "linux" {
		t.Skip("skipped: the test and the migrate container reach the database by one address, which only Linux gives")
	}
	name := "x6-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	chaosInvDatabase(t, cli, name)
	host := ""
	list, err := cli.ContainerList(t.Context(), client.ContainerListOptions{})
	require.NoError(t, err)
	for _, c := range list.Items {
		if c.Labels["dev.antifailure.env"] == name {
			for _, n := range c.NetworkSettings.Networks {
				host = n.IPAddress.String()
			}
		}
	}
	require.NotEmpty(t, host, "the database container has no address")
	url := "postgres://" + chaosInvUser + ":" + chaosInvPass + "@" + host + ":5432/" + chaosInvDB

	r := &underRig{}
	r.conn, err = pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.conn.Close(context.Background()) })
	_, err = r.conn.Exec(t.Context(), "CREATE TABLE shop (id int, note text)")
	require.NoError(t, err)

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		c, err := pgx.Connect(q.Context(), url)
		if err != nil {
			return
		}
		defer func() { _ = c.Close(context.Background()) }()
		if _, err := c.Exec(q.Context(), "SELECT note FROM shop"); err != nil {
			r.late.Add(1)
			return
		}
		r.opened.Add(1)
	}))
	t.Cleanup(page.Close)

	r.env = orderFixture(t, &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}})
	r.env.o.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		return build.Result{Service: req.Service, ImageRef: chaosInvImage}, nil
	}
	r.s, err = r.env.o.open(t.Context(), "test")
	require.NoError(t, err)
	t.Cleanup(r.s.close)
	r.up = &stagedRelease{
		envID: "previous", url: page.URL, workflows: []workflowDoc{{Name: "a", StartPath: "/orders"}, {Name: "b", StartPath: "/orders"}},
		branch: provider.Branch{EnvID: "previous"}, direct: secret.New(url),
	}
	return r
}

// The whole step, with the project's own command as a process in a container.
func TestMigrateUnder_RunsTheProjectsCommandUnderTheRunningRelease(t *testing.T) {
	for _, c := range codeTools {
		t.Run(c.name, func(t *testing.T) {
			r := newUnderRig(t)
			_, err := r.conn.Exec(t.Context(), c.ledger)
			require.NoError(t, err)
			in := rollingInputs{Set: insights.Discover(c.tree), Rehearsal: &insights.Rehearsal{Tool: c.tool, Recorded: c.want}}
			svc := &r.env.o.opts.Manifest.Services[0]

			// A command that ends well and applies nothing is not an answer.
			svc.Migrate = "true"
			got := r.env.o.migrateUnder(t.Context(), r.s, r.up, in)
			require.NotNil(t, got)
			require.Equal(t, insights.RollingBlocked, got.Verdict)
			require.Contains(t, got.Reason, "the new "+c.name+" migrations were not applied")
			require.Contains(t, got.Reason, "did not record")

			// One that fails is not one either. Its own words stay on this computer.
			svc.Migrate = "echo no such revision >&2; exit 3"
			for _, ci := range []string{"", "1"} {
				r.env.o.opts.Getenv = func(k string) string { return map[string]string{"CI": ci}[k] }
				got = r.env.o.migrateUnder(t.Context(), r.s, r.up, in)
				require.Equal(t, insights.RollingBlocked, got.Verdict)
				require.Equal(t, ci == "", strings.Contains(got.Reason, "no such revision"), got.Reason)
				require.Contains(t, got.Reason, "migration command exited 3")
			}

			svc.Migrate = `psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "ALTER TABLE shop DROP COLUMN note" -c "` + c.next + `"`
			r.opened.Store(0)
			require.Nil(t, r.env.o.migrateUnder(t.Context(), r.s, r.up, in))
			require.EqualValues(t, warmRequests, r.opened.Load(), "the release was not used before the migration")
			require.Zero(t, r.late.Load(), "the release was first used after the migration")
			_, err = r.conn.Exec(t.Context(), "SELECT note FROM shop")
			require.Error(t, err, "the migration did not reach the previous release's database")

			// Everything is there now, so there is nothing for the release to meet.
			svc.Migrate = "exit 9"
			got = r.env.o.migrateUnder(t.Context(), r.s, r.up, in)
			require.Equal(t, insights.RollingOff, got.Verdict)

			// Unless the history did not move in the rehearsal either. Then the command
			// changed something its tool does not write down, and it has to run here.
			svc.Migrate = `psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "CREATE TABLE unrecorded (id int)"`
			require.Nil(t, r.env.o.migrateUnder(t.Context(), r.s, r.up, rollingInputs{Set: in.Set,
				Rehearsal: &insights.Rehearsal{Tool: c.tool, Recorded: c.want, Unmoved: true}}))
			_, err = r.conn.Exec(t.Context(), "SELECT id FROM unrecorded")
			require.NoError(t, err)

			// A rehearsal that found no history has nothing to compare with.
			got = r.env.o.migrateUnder(t.Context(), r.s, r.up, rollingInputs{Set: in.Set, Rehearsal: &insights.Rehearsal{Tool: c.tool}})
			require.Equal(t, insights.RollingBlocked, got.Verdict)
			require.Contains(t, got.Reason, "history in was not found")
		})
	}
}

// SQL files are replayed without writing to the tool's history. A file the
// previous release brought must not run a second time.
func TestMigrateUnder_SQLFilesTheReleaseBroughtRunOnce(t *testing.T) {
	r := newUnderRig(t)
	first := insights.Migration{Version: "0001", Name: "0001_a.sql", SQL: "CREATE TABLE cart (id int)"}
	set := insights.MigrationSet{Tool: insights.ToolPrisma, Migrations: []insights.Migration{first}}
	var err error
	r.up.applied, err = r.env.o.applyPending(t.Context(), r.s, set, r.up.branch, r.up.direct, nil)
	require.NoError(t, err)
	require.Len(t, r.up.applied, 1)

	got := r.env.o.migrateUnder(t.Context(), r.s, r.up, rollingInputs{Set: set})
	require.NotNil(t, got)
	require.Equal(t, insights.RollingOff, got.Verdict, got.Reason)

	set.Migrations = append(set.Migrations, insights.Migration{Version: "0002", Name: "0002_b.sql", SQL: "ALTER TABLE shop DROP COLUMN note"})
	require.Nil(t, r.env.o.migrateUnder(t.Context(), r.s, r.up, rollingInputs{Set: set}))
	require.Zero(t, r.late.Load())
	require.Empty(t, r.up.cold)
	_, err = r.conn.Exec(t.Context(), "SELECT note FROM shop")
	require.Error(t, err)

	// The same step when nobody answers: the migrations run, and it is said.
	r.up.url = "http://127.0.0.1:1"
	set.Migrations = append(set.Migrations, insights.Migration{Version: "0003", Name: "0003_c.sql", SQL: "CREATE TABLE c (id int)"})
	r.up.applied = set.Migrations[:2]
	require.Nil(t, r.env.o.migrateUnder(t.Context(), r.s, r.up, rollingInputs{Set: set}))
	require.Contains(t, r.up.cold, "none of its start pages opened")
}
