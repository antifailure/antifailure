package env

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/migratelive"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

const liveManifest = `version: 1
name: shop
services:
  - name: web
    kind: web
    port: 3000
    command: start
    build:
      strategy: image
      image: registry.invalid/shop:1
database:
  provider: acmedb
  source_url_env: SHOP_PRODUCTION_URL
  migrations:
    dir: migrations
runtime:
  provider: acmert
personas:
  - name: reader
workflows:
  - name: orders
    description: Open the orders and check that the list is shown.
    start_path: /orders
  - name: home
    description: Open the start page and check that it is shown.
    start_path: /
`

// liveDB hands out one real database as the copy. log keeps what was made and removed.
type liveDB struct {
	*fakeDB
	envID, url string
	golden     provider.GoldenVersion
	made, gone []string
}

func (d *liveDB) Inventory(context.Context) ([]provider.Resource, error) {
	return []provider.Resource{{EnvID: d.envID, Labels: map[string]string{"golden": d.golden.ID}}}, nil
}

func (d *liveDB) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	return []provider.GoldenVersion{d.golden}, nil
}

func (d *liveDB) Branch(_ context.Context, version, envID string) (provider.Branch, error) {
	d.made = append(d.made, envID)
	return provider.Branch{EnvID: envID, From: version, ProviderRef: "branch-" + envID}, nil
}

func (d *liveDB) Destroy(ctx context.Context, b provider.Branch) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.gone = append(d.gone, b.EnvID)
	return nil
}

func (d *liveDB) ConnString(context.Context, provider.Branch, provider.ConnMode) (secret.Value, error) {
	return secret.New(d.url), nil
}

// liveRT starts nothing: the application is a server of the test.
type liveRT struct {
	*fakeRT
	url string
}

func (r *liveRT) Name() string { return r.name }

func (r *liveRT) Open(context.Context, extension.RuntimeConfig) (provider.Runtime, error) {
	return r, nil
}

func (r *liveRT) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	env, err := r.fakeRT.Up(ctx, spec)
	for i := range env.Services {
		env.Services[i].URL = r.url
	}
	return env, err
}

func (r *liveRT) Down(ctx context.Context, envID string) (provider.Teardown, error) {
	if err := ctx.Err(); err != nil {
		return provider.Teardown{}, err
	}
	return r.fakeRT.Down(ctx, envID)
}

type liveRig struct {
	t    *testing.T
	o    *Orchestrator
	db   *liveDB
	rt   *liveRT
	repo checkout
	pool *pgxpool.Pool
	said []string
}

// newLiveRig is a project with one released migration, a real copy, and an application that
// reads it.
func newLiveRig(t *testing.T) *liveRig {
	t.Helper()
	base := os.Getenv("AF_TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("AF_REQUIRE_DATABASE") != "" {
			t.Fatal("AF_REQUIRE_DATABASE is set and AF_TEST_DATABASE_URL is not")
		}
		t.Skip("AF_TEST_DATABASE_URL names no Postgres")
	}
	name := "af_live_" + strings.ToLower(strings.NewReplacer("/", "_", "-", "_").Replace(t.Name()))
	name = name[:min(len(name), 60)]
	admin, err := pgx.Connect(t.Context(), base)
	require.NoError(t, err)
	for _, sql := range []string{"DROP DATABASE IF EXISTS " + name + " WITH (FORCE)", "CREATE DATABASE " + name} {
		_, err = admin.Exec(t.Context(), sql)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	address, err := neturl.Parse(base)
	require.NoError(t, err)
	address.Path = "/" + name
	url := address.String()

	r := &liveRig{t: t, repo: checkout{t: t, root: t.TempDir()}}
	r.pool, err = pgxpool.New(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(r.pool.Close)
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("/orders", func(w http.ResponseWriter, q *http.Request) {
		var n int
		if err := r.pool.QueryRow(q.Context(), "SELECT count(note) FROM orders").Scan(&n); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	app := httptest.NewServer(mux)
	t.Cleanup(app.Close)

	r.repo.git("init", "-q", "-b", "main")
	// Check out the previous release with the same line endings as the SQL written below.
	r.repo.write(".gitattributes", "*.sql text eol=lf\n")
	r.repo.write("antifailure.yaml", liveManifest)
	r.repo.write("migrations/0001_orders.sql", "CREATE TABLE orders (id int, note text);\nINSERT INTO orders VALUES (1, 'canary-row');\n")
	r.repo.commit()
	r.repo.git("checkout", "-q", "-b", "work")

	m, err := manifest.Load(filepath.Join(r.repo.root, "antifailure.yaml"))
	require.NoError(t, err)
	r.db = &liveDB{fakeDB: newFakeDB("acmedb"), url: url}
	r.rt = &liveRT{fakeRT: &fakeRT{name: "acmert"}, url: app.URL}
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: r.db})
	reg.AddRuntimeProvider(r.rt)
	r.o, err = New(Options{
		Root: r.repo.root, Manifest: m, Branch: "work", Clock: clock.New(), Redactor: redact.New(),
		Progress: func(line string) { r.said = append(r.said, line) }, Extensions: reg,
		Getenv: func(string) string { return "" },
	})
	require.NoError(t, err)
	r.o.buildWith = func(_ context.Context, req build.Request) (build.Result, error) {
		return build.Result{Service: req.Service, ImageRef: "registry.invalid/shop:1"}, nil
	}
	r.db.envID = r.o.envID
	prov, err := r.o.provenanceOf()
	require.NoError(t, err)
	r.db.golden = provider.GoldenVersion{ID: "copy-1", Verified: true, Provenance: prov.digest()}
	return r
}

// app replaces the application.
func (r *liveRig) app(answer http.HandlerFunc) {
	app := httptest.NewServer(answer)
	r.t.Cleanup(app.Close)
	r.rt.url = app.URL
}

// meanwhile calls do when the migration begins.
func (r *liveRig) meanwhile(do func()) {
	r.o.progress = func(line string) {
		if strings.HasPrefix(line, "applying the migration while") {
			do()
		}
	}
}

// manifest changes antifailure.yaml in the release that runs today and in this change.
func (r *liveRig) manifest(yaml string) {
	r.t.Helper()
	r.repo.git("checkout", "-q", "main")
	r.repo.write("antifailure.yaml", yaml)
	r.repo.commit()
	r.repo.git("checkout", "-q", "-B", "work")
	m, err := manifest.Load(filepath.Join(r.repo.root, "antifailure.yaml"))
	require.NoError(r.t, err)
	r.o.opts.Manifest = m
	prov, err := r.o.provenanceOf()
	require.NoError(r.t, err)
	r.db.golden.Provenance = prov.digest()
}

// released gives the release that runs today other migrations, and the copy what they made.
func (r *liveRig) released(files map[string]string, history string) {
	r.t.Helper()
	r.repo.git("checkout", "-q", "main")
	r.repo.git("rm", "-q", "migrations/0001_orders.sql")
	r.write(files)
	r.repo.git("checkout", "-q", "-B", "work")
	if history != "" {
		_, err := r.pool.Exec(r.t.Context(), "CREATE TABLE orders (id int, note text); "+history)
		require.NoError(r.t, err)
	}
}

// write commits files in migrations.
func (r *liveRig) write(files map[string]string) {
	r.t.Helper()
	for name, sql := range files {
		r.repo.write("migrations/"+name, sql)
	}
	r.repo.commit()
}

// change commits a migration on the branch.
func (r *liveRig) change(sql string) {
	r.t.Helper()
	r.repo.write("migrations/0002_change.sql", sql)
	r.repo.commit()
}

func (r *liveRig) run(opts LiveOptions) migratelive.Result {
	r.t.Helper()
	opts.settle = 1500 * time.Millisecond
	got, err := r.o.RunInsightsLive(r.t.Context(), opts)
	require.NoError(r.t, err)
	return got
}

// clean is that nothing of the run is left.
func (r *liveRig) clean() {
	r.t.Helper()
	require.Equal(r.t, []string{r.o.envID + rollingSuffix}, r.db.made)
	require.Equal(r.t, r.db.made, r.db.gone, "the copy of the database is still there")
	require.Equal(r.t, r.db.made, r.rt.down, "the release is still running")
	require.Len(r.t, strings.Split(r.repo.gitOut("worktree", "list"), "\n"), 1, "the old commit is still checked out")
	var left int
	require.NoError(r.t, r.pool.QueryRow(context.Background(), "SELECT count(*) FROM pg_event_trigger").Scan(&left))
	require.Zero(r.t, left)
}

func TestInsightsLive_AClosedTableHoldsUpThePageThatReadsIt(t *testing.T) {
	r := newLiveRig(t)
	r.change("BEGIN;\nALTER TABLE orders ADD COLUMN paid boolean;\nSELECT pg_sleep(2.6);\nCOMMIT;\n")
	got := r.run(LiveOptions{})
	require.Equal(t, migratelive.Failed, got.Status, got.Answer)
	require.Contains(t, got.Answer, "Visitors have to wait. /orders stood still for 2.")
	require.Contains(t, got.Answer, "while orders was closed")
	require.Len(t, got.Stalled, 1)
	require.Equal(t, "/", got.Kept[0].Path)
	require.Len(t, got.Tables, 1)
	require.Contains(t, got.Tables[0].Detail, "migrations/0002_change.sql, line 2: ALTER TABLE orders ADD COLUMN paid boolean")
	require.Equal(t, []string{"0002_change.sql"}, got.Applied)
	r.clean()
	// The release that ran is the old one, behind its own rules and without test users.
	require.Len(t, r.rt.ups, 1)
	require.Equal(t, r.o.envID+rollingSuffix, r.rt.ups[0].EnvID)
	require.NotContains(t, strings.Join(r.said, "\n"), "test users")
}

func TestInsightsLive_AQuickMigrationPasses(t *testing.T) {
	r := newLiveRig(t)
	r.change("ALTER TABLE orders ADD COLUMN paid boolean;\n")
	got := r.run(LiveOptions{})
	require.Equalf(t, migratelive.Passed, got.Status, "%s %v", got.Answer, got.Reasons)
	require.Equal(t, "2 pages still answered while the migration ran.", got.Answer)
	r.clean()
}

func TestInsightsLive_AMigrationThatIsNotCommittedYetRuns(t *testing.T) {
	r := newLiveRig(t)
	r.repo.write("migrations/0002_change.sql", "ALTER TABLE orders ADD COLUMN paid boolean;\n")
	got := r.run(LiveOptions{})
	require.Equalf(t, migratelive.Passed, got.Status, "%s %v", got.Answer, got.Reasons)
	require.Equal(t, []string{"0002_change.sql"}, got.Applied)
}

func TestInsightsLive_TheOldReleaseBreaksOnTheNewSchema(t *testing.T) {
	r := newLiveRig(t)
	r.change("ALTER TABLE orders DROP COLUMN note;\n")
	got := r.run(LiveOptions{})
	require.Equal(t, migratelive.Failed, got.Status, got.Answer)
	require.Contains(t, got.Answer, "/orders: it answered 200 before the migration, and still answers 500 after it")
}

func TestInsightsLive_AFailedMigrationIsToldWithoutTheRow(t *testing.T) {
	r := newLiveRig(t)
	r.change("ALTER TABLE orders ALTER COLUMN note TYPE int USING note::int;\n")
	got := r.run(LiveOptions{})
	require.Equal(t, migratelive.Failed, got.Status, got.Answer)
	require.Contains(t, got.Migration, "0002_change.sql statement 1 failed with SQLSTATE 22P02")
	require.NotContains(t, got.Migration+got.Answer+strings.Join(got.Reasons, ""), "canary-row")
	r.clean()
}

// The application closes its own table while the migration runs, and did not before. The page
// that waits is told, and nobody blames the migration.
func TestInsightsLive_TheApplicationsOwnLocksAreNotTheMigrations(t *testing.T) {
	r := newLiveRig(t)
	r.change("CREATE TABLE unrelated (id int);\nSELECT pg_sleep(2.8);\n")
	app, err := pgx.Connect(t.Context(), r.db.url)
	require.NoError(t, err)
	done := make(chan struct{})
	r.o.progress = func(line string) {
		if !strings.HasPrefix(line, "applying the migration while") {
			return
		}
		go func() {
			defer close(done)
			_, _ = app.Exec(context.Background(), "BEGIN; LOCK TABLE orders IN ACCESS EXCLUSIVE MODE; SELECT pg_sleep(2.6); COMMIT")
			_ = app.Close(context.Background())
		}()
	}
	got := r.run(LiveOptions{})
	<-done
	require.Equal(t, migratelive.NoResult, got.Status, got.Answer)
	require.Empty(t, got.Tables)
	require.Contains(t, got.Answer, "no closed table explains it")
}

func TestInsightsLive_WhatNobodyKnowsIsNotAPass(t *testing.T) {
	const add = "ALTER TABLE orders ADD COLUMN paid boolean;\n"
	for name, c := range map[string]struct {
		before func(r *liveRig)
		opts   LiveOptions
		why    string
		idle   bool // nothing was started
	}{
		"the copy is not all of production": {before: func(r *liveRig) { r.change(add); r.db.golden.Provenance = "another" },
			why: "does not hold all rows of production"},
		"a page that was asked for needs a login": {before: func(r *liveRig) { r.change(add) },
			opts: LiveOptions{Routes: []string{"/orders", "/missing"}}, why: "You asked for /missing, and it could not be judged: it answers 404"},
		"the copy has the migration already": {before: func(r *liveRig) {
			r.change(add)
			_, err := r.pool.Exec(r.t.Context(), "CREATE TABLE schema_migrations (version text); INSERT INTO schema_migrations VALUES ('0002_change.sql')")
			require.NoError(r.t, err)
		}, why: "None of the new migrations ran"},
		"a second tool": {before: func(r *liveRig) {
			r.change(add)
			r.repo.write("prisma/migrations/1_x/migration.sql", "DROP TABLE orders;")
			r.repo.commit()
		}, why: "did not run: prisma/migrations/1_x/migration.sql"},
		"only a second tool": {before: func(r *liveRig) {
			r.repo.write("prisma/migrations/1_x/migration.sql", "DROP TABLE orders;")
			r.repo.commit()
		}, why: "cannot run: prisma/migrations/1_x/migration.sql", idle: true},
		"no copy": {before: func(r *liveRig) { r.change(add); r.db.golden.Verified = false }, why: "Run af up first", idle: true},
		"af up was forgotten": {before: func(r *liveRig) { r.change(add); r.db.envID = "another" },
			why: "no app copy of this branch has a database here. Run af up first", idle: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLiveRig(t)
			c.before(r)
			got := r.run(c.opts)
			require.Equal(t, migratelive.NoResult, got.Status, got.Answer)
			require.Contains(t, strings.Join(got.Reasons, "\n"), c.why)
			if c.idle {
				require.Empty(t, r.rt.ups)
				require.Empty(t, r.db.made)
				return
			}
			r.clean()
		})
	}

	r := newLiveRig(t)
	r.repo.write("README.md", "words")
	r.repo.commit()
	got := r.run(LiveOptions{})
	require.Equal(t, migratelive.Nothing, got.Status, got.Answer)
	require.Empty(t, r.rt.ups)
}

// What undoes a migration does not run on a deploy with a tool, and it can with a script.
func TestInsightsLive_WhatUndoesAMigration(t *testing.T) {
	const create, add = "CREATE TABLE orders (id int, note text);\n", "ALTER TABLE orders ADD COLUMN paid boolean;\n"
	const up1, down1, up2, down2 = "0001_orders.up.sql", "0001_orders.down.sql", "0002_change.up.sql", "0002_change.down.sql"
	const byName = "CREATE TABLE schema_migrations (name text); INSERT INTO schema_migrations VALUES "
	const mayRun = "What undoes a migration was not run, and nothing here shows that your deploy leaves it out: "
	lines := func(up, down string) string { return "-- migrate:up\n" + up + "-- migrate:down\n" + down }
	both := map[string]string{up2: add, down2: "ALTER TABLE orders DROP COLUMN IF EXISTS paid;\n"}
	for name, c := range map[string]struct {
		release map[string]string
		history string
		change  map[string]string
		status  migratelive.Status
		applied string
		why     string
	}{
		"golang-migrate leaves it out": {map[string]string{up1: create, down1: "DROP TABLE orders;"},
			"CREATE TABLE schema_migrations (version bigint, dirty boolean); INSERT INTO schema_migrations VALUES (1, false)", both,
			migratelive.Passed, up2, ""},
		"a part of the file, and no history": {map[string]string{"0001_orders.sql": lines(create, "DROP TABLE orders;\n")}, "",
			map[string]string{"0002_change.sql": lines(add, "ALTER TABLE orders DROP COLUMN note;\n")},
			migratelive.NoResult, "0002_change.sql", mayRun + "0002_change.sql and 1 more."},
		"a script sends the whole file": {map[string]string{"0001_orders.sql": "-- migrate:up\n" + create}, byName + "('0001_orders.sql')",
			map[string]string{"0002_change.sql": lines(add, "ALTER TABLE orders DROP COLUMN paid;\n")},
			migratelive.NoResult, "0002_change.sql", "A migration ran together with the part that undoes it: 0002_change.sql, because"},
		"a script runs every file": {map[string]string{up1: create}, byName + "('" + up1 + "')", both,
			migratelive.Passed, down2 + " " + up2, ""},
		"a script that passed over one": {map[string]string{up1: create, down1: "DROP TABLE orders;"}, byName + "('" + up1 + "')", both,
			migratelive.NoResult, up2, mayRun + down2 + "."},
		"nothing else is new": {map[string]string{up1: create}, byName + "('" + up1 + "')", map[string]string{down1: "DROP TABLE orders;"},
			migratelive.NoResult, "", mayRun + down1 + "."},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLiveRig(t)
			r.released(c.release, c.history)
			r.write(c.change)
			got := r.run(LiveOptions{})
			reasons := strings.Join(got.Reasons, "\n")
			require.Equalf(t, c.status, got.Status, "%s %s", got.Answer, reasons)
			require.Equal(t, c.applied, strings.Join(got.Applied, " "))
			require.Contains(t, reasons, c.why)
			if c.why == "" {
				require.Empty(t, got.Reasons)
			}
			require.NotContains(t, reasons, "did not run")
		})
	}
}

// The advice for a migration that removes a column is wrong when only its undo part does.
func TestInsightsLive_ARemovalInTheUndoPartIsNotTheMigrations(t *testing.T) {
	r := newLiveRig(t)
	r.released(map[string]string{"0001_orders.sql": "-- migrate:up\n"}, "CREATE TABLE schema_migrations (version varchar); INSERT INTO schema_migrations VALUES ('0001')")
	r.write(map[string]string{"0002_change.sql": "-- migrate:up\nCREATE SCHEMA archive;\nALTER TABLE orders SET SCHEMA archive;\n" +
		"-- migrate:down\nALTER TABLE archive.orders DROP COLUMN note;\n"})
	got := r.run(LiveOptions{})
	require.Equal(t, migratelive.Failed, got.Status, got.Answer)
	require.Len(t, got.Failed, 1)
	require.False(t, got.Removed)
	require.Empty(t, got.Reasons, "dbmate keeps this history, so its deploy leaves that part out")
}

func TestInsightsLive_AStoppedRunLeavesNothing(t *testing.T) {
	r := newLiveRig(t)
	r.change("BEGIN;\nALTER TABLE orders ADD COLUMN paid boolean;\nSELECT pg_sleep(60);\nCOMMIT;\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	began := time.Now()
	r.o.progress = func(line string) {
		if strings.HasPrefix(line, "applying the migration while") {
			time.AfterFunc(500*time.Millisecond, cancel)
		}
	}
	_, err := r.o.RunInsightsLive(ctx, LiveOptions{settle: 500 * time.Millisecond})
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, time.Since(began), 30*time.Second)
	r.clean()
}

func TestInsightsLive_AReleaseThatDoesNotStartLeavesNothing(t *testing.T) {
	r := newLiveRig(t)
	r.change("ALTER TABLE orders ADD COLUMN paid boolean;\n")
	r.rt.url = ""
	got := r.run(LiveOptions{})
	require.Equal(t, migratelive.NoResult, got.Status, got.Answer)
	require.Contains(t, got.Answer, "The release that runs today did not start on the copy")
	r.clean()
}

// A migration that waits for its turn makes everybody wait who comes after it. That is what
// users notice, however quick the statement is.
func TestInsightsLive_AMigrationBehindASlowQueryHoldsUpThePage(t *testing.T) {
	r := newLiveRig(t)
	r.change("ALTER TABLE orders ADD COLUMN paid boolean;\n")
	reader, err := pgx.Connect(t.Context(), r.db.url)
	require.NoError(t, err)
	done := make(chan struct{})
	r.o.progress = func(line string) {
		if !strings.HasPrefix(line, "applying the migration while") {
			return
		}
		tx, err := reader.Begin(context.Background())
		require.NoError(t, err)
		_, err = tx.Exec(context.Background(), "SELECT count(*) FROM orders WHERE note = 'canary-row'")
		require.NoError(t, err)
		time.AfterFunc(2900*time.Millisecond, func() {
			defer close(done)
			_ = tx.Rollback(context.Background())
			_ = reader.Close(context.Background())
		})
	}
	got := r.run(LiveOptions{})
	<-done
	require.Equal(t, migratelive.Failed, got.Status, got.Answer)
	require.Equal(t, "/orders", got.Stalled[0].Path)
	require.Contains(t, got.Tables[0].Detail, "it was waiting for its turn itself")
	require.NotContains(t, got.Tables[0].Detail, "canary-row")
}

// A project's own command says nothing of what it did, so the database is asked.
func TestInsightsLive_ACommandThatDidNothingIsSeen(t *testing.T) {
	r := newLiveRig(t)
	command, err := pgx.ParseConfig(r.db.url)
	require.NoError(t, err)
	command.RuntimeParams["application_name"] = insights.MigrationSession
	exec := func(sql string) error {
		conn, err := pgx.ConnectConfig(t.Context(), command)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close(context.Background()) }()
		_, err = conn.Exec(t.Context(), sql)
		return err
	}
	require.NoError(t, exec("CREATE TABLE schema_migrations (version varchar)"))
	up := &stagedRelease{url: r.rt.url, direct: secret.New(r.db.url)}
	for name, c := range map[string]struct {
		tool insights.Tool
		sql  string
		want bool
	}{
		"nothing":             {insights.ToolRails, "SELECT 1", false},
		"a row in its list":   {insights.ToolRails, "INSERT INTO schema_migrations VALUES ('2')", true},
		"not in its list":     {insights.ToolRails, "CREATE TABLE half (id int)", false},
		"a tool with no list": {insights.ToolCommand, "CREATE TABLE cart (id int)", true},
		"no list, nothing":    {insights.ToolCommand, "SELECT 1", false},
	} {
		_, moved, err := r.o.underTraffic(t.Context(), up, c.tool, []string{"/"}, 100*time.Millisecond,
			func() ([]insights.Migration, error) { return nil, exec(c.sql) })
		require.NoError(t, err)
		require.Equal(t, c.want, moved, name)
	}
}

// The application changes the schema itself while a command without a list does nothing.
func TestInsightsLive_ASchemaChangeOfTheApplicationIsNotTheCommands(t *testing.T) {
	r := newLiveRig(t)
	up := &stagedRelease{url: r.rt.url, direct: secret.New(r.db.url)}
	seen, moved, err := r.o.underTraffic(t.Context(), up, insights.ToolCommand, []string{"/"}, 100*time.Millisecond,
		func() ([]insights.Migration, error) {
			_, err := r.pool.Exec(t.Context(), "CREATE TABLE cart (id int)")
			return nil, err
		})
	require.NoError(t, err)
	require.False(t, moved)
	require.Equal(t, 1, seen.Locks.Unclaimed)
}

// The application opens a connection while the migration runs and closes a table with it.
func TestInsightsLive_ANewConnectionOfTheApplicationIsNotTheMigration(t *testing.T) {
	r := newLiveRig(t)
	_, err := r.pool.Exec(t.Context(), "CREATE TABLE jobs (id int)")
	require.NoError(t, err)
	r.change("CREATE TABLE unrelated (id int);\nSELECT pg_sleep(3);\n")
	r.app(func(http.ResponseWriter, *http.Request) {})
	done := make(chan struct{})
	r.meanwhile(func() {
		time.AfterFunc(200*time.Millisecond, func() {
			defer close(done)
			c, err := pgx.Connect(context.Background(), r.db.url)
			if err != nil {
				return
			}
			_, _ = c.Exec(context.Background(), "BEGIN; LOCK TABLE jobs IN ACCESS EXCLUSIVE MODE; SELECT pg_sleep(2.4); COMMIT")
			_ = c.Close(context.Background())
		})
	})
	got := r.run(LiveOptions{})
	<-done
	require.Equalf(t, migratelive.Passed, got.Status, "%s %v", got.Answer, got.Reasons)
	require.Empty(t, got.Tables)
}

func TestInsightsLive_ALimitUnderAQuarterOfASecondCounts(t *testing.T) {
	r := newLiveRig(t)
	r.manifest(liveManifest + "policy:\n  migration_lock:\n    warn_ms: 50\n    fail_ms: 100\n")
	r.change("BEGIN;\nALTER TABLE orders ADD COLUMN paid boolean;\nSELECT pg_sleep(0.25);\nCOMMIT;\n")
	got := r.run(LiveOptions{})
	require.Equal(t, migratelive.Failed, got.Status, got.Answer)
	require.Contains(t, got.Answer, "The limit is 100 milliseconds.")
}

func TestInsightsLive_APageThatAnswers200WithAnErrorIsNotAPass(t *testing.T) {
	r := newLiveRig(t)
	r.change("ALTER TABLE orders DROP COLUMN note;\n")
	r.app(func(w http.ResponseWriter, q *http.Request) {
		if _, err := r.pool.Exec(q.Context(), "SELECT count(note) FROM orders"); err != nil {
			_, _ = w.Write([]byte("<h1>Something went wrong</h1>"))
			return
		}
		_, _ = w.Write([]byte(strings.Repeat("<li>an order</li>", 200)))
	})
	got := r.run(LiveOptions{Routes: []string{"/orders"}})
	require.Equal(t, migratelive.NoResult, got.Status, got.Answer)
	require.Contains(t, got.Answer, "with another content than before: 29 bytes of text/html and not 3400 bytes of text/plain")
	require.NotContains(t, got.Answer, "went wrong")
}

// The page gives up on the database after 200 ms, or only some requests need the column.
func TestInsightsLive_OneAnswerWithAnErrorIsNotAPass(t *testing.T) {
	for name, c := range map[string]struct {
		change string
		needs  func(n int32) string
	}{
		"while the table is closed": {"BEGIN;\nALTER TABLE orders ADD COLUMN paid boolean;\nSELECT pg_sleep(1.5);\nCOMMIT;\n",
			func(int32) string { return "note" }},
		"two of five": {"ALTER TABLE orders DROP COLUMN note;\n",
			func(n int32) string { return map[bool]string{true: "note", false: "id"}[n%5 < 2] }},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLiveRig(t)
			r.change(c.change)
			var n atomic.Int32
			r.app(func(w http.ResponseWriter, q *http.Request) {
				ctx, cancel := context.WithTimeout(q.Context(), 200*time.Millisecond)
				defer cancel()
				if _, err := r.pool.Exec(ctx, "SELECT count("+c.needs(n.Add(1))+") FROM orders"); err != nil {
					_, _ = w.Write([]byte("<h1>Something went wrong</h1>"))
					return
				}
				_, _ = w.Write([]byte(strings.Repeat("<li>an order</li>", 200)))
			})
			got := r.run(LiveOptions{Routes: []string{"/orders"}})
			require.Equal(t, migratelive.NoResult, got.Status, got.Answer)
			require.Contains(t, got.Answer, "with another content than before")
		})
	}
}

// The file does its work in another session, which nobody can tell from the application's.
func TestInsightsLive_AFileThatOpensItsOwnSessionIsNotAPass(t *testing.T) {
	for name, sql := range map[string]string{
		"dblink":       "SELECT dblink_exec('URL', 'ALTER TABLE stock ADD COLUMN n int; DO $x$ BEGIN PERFORM pg_sleep(3); END $x$');\n",
		"postgres_fdw": "BEGIN;\nUPDATE far SET id = 2;\nSELECT pg_sleep(3);\nCOMMIT;\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := newLiveRig(t)
			at, err := neturl.Parse(r.db.url)
			require.NoError(t, err)
			// The server calls itself. In a container its own port is not the one that is open outside.
			var port string
			require.NoError(t, r.pool.QueryRow(t.Context(), "SHOW port").Scan(&port))
			at.Host = net.JoinHostPort("127.0.0.1", port)
			_, err = r.pool.Exec(t.Context(), fmt.Sprintf(`CREATE TABLE stock (id int); INSERT INTO stock VALUES (1);
CREATE EXTENSION %s`, name))
			require.NoError(t, err)
			if name == "postgres_fdw" {
				_, err = r.pool.Exec(t.Context(), fmt.Sprintf(`
CREATE SERVER here FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host '%s', port '%s', dbname '%s');
CREATE USER MAPPING FOR CURRENT_USER SERVER here OPTIONS (user '%s', password 'test');
-- What it writes there takes a lock that stops everybody.
CREATE FUNCTION shut() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN LOCK TABLE public.stock IN ACCESS EXCLUSIVE MODE; RETURN NEW; END $$;
CREATE TRIGGER shut BEFORE UPDATE ON stock FOR EACH ROW EXECUTE FUNCTION shut();
CREATE FOREIGN TABLE far (id int) SERVER here OPTIONS (table_name 'stock')`,
					at.Hostname(), at.Port(), strings.TrimPrefix(at.Path, "/"), at.User.Username()))
				require.NoError(t, err)
			}
			r.change(strings.ReplaceAll(sql, "URL", strings.ReplaceAll(at.String(), "'", "''")))
			r.app(func(http.ResponseWriter, *http.Request) {})
			got := r.run(LiveOptions{})
			require.Equal(t, migratelive.NoResult, got.Status, got.Answer)
			require.Contains(t, got.Answer, "stock was closed")
			require.Contains(t, got.Answer, "nobody can tell if the migration did it or the application")
		})
	}
}

func TestInsightsLive_AFileNameThatIsHiddenStillRan(t *testing.T) {
	r := newLiveRig(t)
	r.repo.write("migrations/0002_größe.sql", "ALTER TABLE orders ADD COLUMN paid boolean;\n")
	r.repo.commit()
	got := r.run(LiveOptions{})
	require.Equalf(t, migratelive.Passed, got.Status, "%s %v", got.Answer, got.Reasons)

	// One that did not run is told, and without its name.
	set := insights.Locate(os.DirFS(r.repo.root), r.o.opts.Manifest)
	require.Equal(t, []string{"migrations/(name hidden)"}, notRun(set, []string{"migrations/0002_größe.sql"}, nil, nil))
}

func TestInsightsLive_AStartPageThatIsNotSafeIsNotOpened(t *testing.T) {
	r := newLiveRig(t)
	r.manifest(strings.Replace(liveManifest, "start_path: /orders", "start_path: /logout?all=1", 1) + "load:\n  unsafe_routes: [\"GET /logout\"]\n")
	r.change("ALTER TABLE orders ADD COLUMN paid boolean;\n")
	var out atomic.Int32
	r.app(func(_ http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/logout" {
			out.Add(1)
		}
	})
	got := r.run(LiveOptions{})
	require.Zero(t, out.Load())
	require.Equalf(t, migratelive.Passed, got.Status, "%s %v", got.Answer, got.Reasons)
	require.Equal(t, []migratelive.Page{{Path: "/logout?all=1", Why: migratelive.Barred}}, got.Unknown)
}

func TestInsightsLive_ATokenInARedirectIsNotPrinted(t *testing.T) {
	r := newLiveRig(t)
	r.change("ALTER TABLE orders ADD COLUMN paid boolean;\n")
	r.app(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/start" {
			http.Redirect(w, q, "/s/sessiontoken1/home?x=1", http.StatusFound)
		}
	})
	got := r.run(LiveOptions{Routes: []string{"/start"}})
	require.NotContains(t, fmt.Sprintf("%+v", got)+strings.Join(r.said, ""), "sessiontoken1")
	require.Equal(t, "/s/…", got.Kept[0].Path)
}

// Only the lock of a folder says that nobody else uses what a killed run left, and in CI the
// owner is the repository.
func TestAFolderIsAloneOnlyWithItsOwnLock(t *testing.T) {
	r := newLiveRig(t)
	s, err := r.o.open(t.Context(), "a test")
	require.NoError(t, err)
	defer s.close()
	require.True(t, r.o.alone(s, r.o.Owner()))
	require.False(t, r.o.alone(&session{}, r.o.Owner()))
	prev := r.o.previousOrchestrator(r.o.envID+rollingSuffix, t.TempDir(), r.o.opts.Manifest)
	require.False(t, prev.alone(s, prev.Owner()))
	r.o.opts.Getenv = func(name string) string {
		return map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "acme/shop", "GITHUB_REF": "refs/heads/work"}[name]
	}
	require.False(t, r.o.alone(s, r.o.Owner()))
}
