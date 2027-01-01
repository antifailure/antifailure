package cli_test

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
	"github.com/antifailure/antifailure/engine/internal/cli/cilive"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/env"
)

// af test and af ci on a real Postgres, through the command line. The project is
// one web service, one table, and a migration directory with a ledger.

const orderManifest = `version: 1
name: PROJECT
services:
  - name: api
    kind: web
    path: .
    port: 3000
    health_path: /index.html
    command: exec busybox-extras httpd -f -p 3000 -h /www
    migrate: sh /app/migrate.sh
    build: {strategy: dockerfile, dockerfile: Dockerfile}
database:
  provider: docker
  version: 17
  seed: psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q -f seed.sql
  migrations: {dir: migrations, table: schema_migrations}
terminal_workflows:
  - name: shop-answers
    description: Open the shop and read its first line.
    command: sh
    args: ["-c", "curl -s $AF_BASE_URL/index.html"]
    expect: ['"the shop is open"']
invariants:
  - name: every-order-has-a-total
    description: An order without a total was never paid for.
    sql: SELECT id FROM orders WHERE total_cents IS NULL
policy:
  migration_lock: {warn_ms: 500, fail_ms: 1500}
ui: {enabled: false}
`

const orderDockerfile = `FROM alpine:3.25
RUN apk add --no-cache postgresql-client busybox-extras
COPY index.html /www/index.html
COPY migrate.sh /app/migrate.sh
COPY migrations /app/migrations
WORKDIR /app
`

const orderMigrate = `set -eu
for f in migrations/*.sql; do
  n=$(basename "$f" | cut -c1-4)
  done=$(psql "$DATABASE_URL" -tAc "SELECT count(*) FROM schema_migrations WHERE version = '$n'")
  [ "$done" = 0 ] || continue
  psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q -f "$f"
  psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -q -c "INSERT INTO schema_migrations VALUES ('$n')"
done
`

const orderSchema = `CREATE TABLE orders (id serial PRIMARY KEY, total_cents integer NOT NULL, state text NOT NULL DEFAULT 'paid');
`

const orderSeed = `CREATE TABLE schema_migrations (version text PRIMARY KEY);
` + orderSchema + `INSERT INTO orders (total_cents) SELECT 100 + n FROM generate_series(1, 5000) n;
INSERT INTO schema_migrations VALUES ('0001');
`

// lockingMigration holds the strongest lock on orders for two seconds, which is
// what rewriting a large table does to everybody else.
const lockingMigration = `DO $$ BEGIN
  LOCK TABLE orders IN ACCESS EXCLUSIVE MODE;
  PERFORM pg_sleep(2);
  ALTER TABLE orders ADD COLUMN note text;
END $$;
`

// shop is the project in a repository of its own, with one commit on main.
type shop struct {
	t      *testing.T
	dir    string
	runner string
}

func newShop(t *testing.T) *shop {
	t.Helper()
	cilive.NeedDaemon(t)
	for _, tool := range []string{"node", "psql", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("AF_REQUIRE_RUNNER") != "" {
				t.Fatalf("%s is not on PATH", tool)
			}
			t.Skipf("skipped: %s is not on PATH; set AF_REQUIRE_RUNNER to make this a failure", tool)
		}
	}
	runner, err := filepath.Abs(filepath.Join("..", "..", "..", "runner", "src", "main.ts"))
	require.NoError(t, err)
	// Without its packages the runner cannot start, and every run here would end
	// with no answer.
	if _, err := os.Stat(filepath.Join(filepath.Dir(runner), "..", "node_modules")); err != nil {
		if os.Getenv("AF_REQUIRE_RUNNER") != "" {
			t.Fatal("the runner has no packages: run npm ci in runner")
		}
		t.Skip("skipped: the runner has no packages; set AF_REQUIRE_RUNNER to make this a failure")
	}
	s := &shop{t: t, dir: t.TempDir(), runner: runner}
	s.git("init", "-q", "-b", "main")
	// A name of its own, so that no copy made by another test is reused here.
	name := fmt.Sprintf("af-test-live-%d", time.Now().UnixNano()%1_000_000_000)
	s.write("antifailure.yaml", strings.Replace(orderManifest, "PROJECT", name, 1))
	t.Cleanup(s.remove)
	s.write("Dockerfile", orderDockerfile)
	s.write("index.html", "the shop is open\n")
	s.write("migrate.sh", orderMigrate)
	s.write("seed.sql", orderSeed)
	s.write("migrations/0001_orders.sql", orderSchema)
	s.write(".gitignore", ".antifailure/\n")
	s.git("add", "-A")
	s.git("commit", "-qm", "base")
	s.git("checkout", "-qb", "feature")
	return s
}

func (s *shop) write(name, body string) {
	s.t.Helper()
	path := filepath.Join(s.dir, name)
	require.NoError(s.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(s.t, os.WriteFile(path, []byte(body), 0o755))
}

func (s *shop) git(args ...string) {
	s.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", s.dir, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(s.t, err, string(out))
}

// af runs one command to its end and returns its exit code and its output.
func (s *shop) af(ctx context.Context, args ...string) (int, string, string) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	// af ci starts the environment of the base beside its phases, and both write.
	var out, errs cilive.Buffer
	code := cli.Execute(ctx, args, cli.Options{
		Stdout: &out, Stderr: &errs, Stdin: strings.NewReader(""),
		Getenv: func(k string) string {
			if strings.HasPrefix(k, "GITHUB_") {
				return ""
			}
			return os.Getenv(k)
		}, Clock: clock.New(), WorkDir: s.dir,
	})
	return code, out.String(), errs.String()
}

// remove takes away the environment and the masked copies this project made.
func (s *shop) remove() {
	code, out, errs := s.af(context.Background(), "down")
	require.Zero(s.t, code, out+errs)
	code, out, errs = s.af(context.Background(), "golden", "gc", "--all", "--yes")
	require.Zero(s.t, code, out+errs)
}

type liveFinding struct {
	Rule, Level, Title, Detail, Where string
}

// document is the part of af test -o json these tests read.
type document struct {
	Answer     string
	Because    string
	Started    bool
	URL        string
	Passed     int
	Failed     int
	Findings   []liveFinding
	Skipped    []struct{ Check, Why string }
	NotChecked []string `json:"not_checked"`
	Restarted  []string
	Phases     []struct{ Phase string }
}

func (d document) ran(phase string) bool {
	for _, p := range d.Phases {
		if p.Phase == phase {
			return true
		}
	}
	return false
}

func (s *shop) test(args ...string) (int, document) {
	s.t.Helper()
	code, out, errs := s.af(context.Background(), append([]string{"test", "--runner", s.runner, "-o", "json"}, args...)...)
	var doc document
	require.NoError(s.t, json.Unmarshal([]byte(out), &doc), out+errs)
	return code, doc
}

func (s *shop) commit(msg string) {
	s.t.Helper()
	s.git("add", "-A")
	s.git("commit", "-qm", msg)
}

func (s *shop) envID() string {
	s.t.Helper()
	code, out, errs := s.af(context.Background(), "status", "-o", "json")
	require.Zero(s.t, code, out+errs)
	var doc struct {
		EnvID string `json:"env_id"`
	}
	require.NoError(s.t, json.Unmarshal([]byte(out), &doc))
	return doc.EnvID
}

// container is one container of a copy.
type container struct {
	id, kind string
	// address is where the application was told it can be reached.
	address string
}

// containers are what exists for this project's branch, by name.
func (s *shop) containers() map[string]container {
	s.t.Helper()
	all, err := containersOf(s.envID())
	require.NoError(s.t, err)
	return all
}

func containersOf(envID string) (map[string]container, error) {
	docker, err := dockerutil.Client()
	if err != nil {
		return nil, err
	}
	defer func() { _ = docker.Close() }()
	ctx := context.Background()
	list, err := docker.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: dockerutil.EnvFilter(envID)})
	if err != nil {
		return nil, err
	}
	out := map[string]container{}
	for _, c := range list.Items {
		one := container{id: c.ID, kind: c.Labels[dockerutil.LabelKind]}
		if full, err := docker.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{}); err == nil && full.Container.Config != nil {
			for _, v := range full.Container.Config.Env {
				if address, ok := strings.CutPrefix(v, "AF_PUBLIC_URL="); ok {
					one.address = address
				}
			}
		}
		out[dockerutil.FirstName(c.Names)] = one
	}
	return out, nil
}

func lockFinding(all []liveFinding) (liveFinding, bool) {
	for _, f := range all {
		if f.Rule == "migration_lock" {
			return f, true
		}
	}
	return liveFinding{}, false
}

// The first benefit the README names. Nobody ran af up first.
func TestLive_ALockingMigrationFailsAfTestAndAfCI(t *testing.T) {
	s := newShop(t)
	// Not committed: this is what a person has when they first ask.
	s.write("migrations/0002_note.sql", lockingMigration)
	testCode, doc := s.test()
	require.True(t, doc.Started)
	require.Equal(t, 1, doc.Passed, "the workflow itself is fine: %+v", doc)
	inTest, found := lockFinding(doc.Findings)
	require.True(t, found, "%+v", doc)
	require.Equal(t, "fail", inTest.Level)
	require.Equal(t, "Not ready to merge", doc.Answer)
	for _, f := range doc.Findings {
		require.NotEqual(t, "security.side_effect.comparison_unverified", f.Rule, "it is compared with the commit it stands on: %+v", f)
	}

	s.commit("a note on an order")
	file := filepath.Join(t.TempDir(), "report.json")
	ciCode, out, errs := s.af(context.Background(), "ci", "--runner", s.runner, "--report-json", file)
	raw, err := os.ReadFile(file)
	require.NoError(t, err, out+errs)
	var rep struct{ Findings []liveFinding }
	require.NoError(t, json.Unmarshal(raw, &rep))
	inCI, found := lockFinding(rep.Findings)
	require.True(t, found, out)
	require.Equal(t, inCI.Level, inTest.Level)
	require.Equal(t, inCI.Where, inTest.Where)
	require.NotZero(t, testCode)
	require.Equal(t, ciCode, testCode)
	require.Empty(t, s.containers(), "af ci removed the copy")
}

// A pull request that deletes a database in the setup files, beside an app that works.
func TestLive_ASetupChangeThatDeletesADatabaseFailsAfCI(t *testing.T) {
	const setup = "resource \"aws_db_instance\" \"orders\" {\n  engine              = \"postgres\"\n  deletion_protection = true\n}\n"
	s := newShop(t)
	s.git("checkout", "-q", "main")
	s.write("infra/main.tf", setup)
	s.commit("the setup")
	s.git("checkout", "-q", "feature")
	s.git("merge", "-q", "main")
	ci := func() (int, []liveFinding, string) {
		file := filepath.Join(t.TempDir(), "report.json")
		code, out, errs := s.af(context.Background(), "ci", "--runner", s.runner, "--report-json", file)
		raw, err := os.ReadFile(file)
		require.NoError(t, err, out+errs)
		var rep struct{ Findings []liveFinding }
		require.NoError(t, json.Unmarshal(raw, &rep))
		var mine []liveFinding
		for _, f := range rep.Findings {
			if strings.HasPrefix(f.Rule, "security.cloud_setup.") {
				mine = append(mine, f)
			}
		}
		return code, mine, out + errs
	}

	s.write("infra/main.tf", "# Renamed.\n"+strings.Replace(setup, "\"orders\"", "\"shop\"", 1)+
		"\nmoved {\n  from = aws_db_instance.orders\n  to   = aws_db_instance.shop\n}\n")
	s.commit("another name")
	code, found, out := ci()
	require.Zero(t, code, out)
	require.Empty(t, found)

	s.write("infra/main.tf", strings.Replace(setup, "\"orders\"", "\"shop\"", 1))
	s.commit("without the block")
	code, found, out = ci()
	require.NotZero(t, code)
	require.Len(t, found, 1, out)
	require.Equal(t, "security.cloud_setup.data_loss", found[0].Rule)
	require.Equal(t, "fail", found[0].Level)
	require.Contains(t, found[0].Detail, "aws_db_instance.orders is now called aws_db_instance.shop")
	t.Log(out)
}

func TestLive_AChangeToProseStartsNothing(t *testing.T) {
	s := newShop(t)
	s.write("README.md", "# The shop\n")
	// The one file here that is not a script. An executable is never plain prose.
	require.NoError(t, os.Chmod(filepath.Join(s.dir, "README.md"), 0o644))
	code, doc := s.test()
	require.Zero(t, code)
	require.False(t, doc.Started)
	require.Equal(t, "Ready to merge", doc.Answer)
	require.Contains(t, doc.Because, "this change touches only documentation")
	require.False(t, doc.ran("db-insights"), "no migration rehearsal")
	require.Empty(t, s.containers())
}

// Copy down, then up, then up with other code.
func TestLive_TheSameCopyIsUsedWithTheCodeAsItIsNow(t *testing.T) {
	s := newShop(t)
	s.write("index.html", "the shop is open, come in\n")
	s.commit("a warmer welcome")
	code, first := s.test()
	require.Zero(t, code, "%+v", first)
	require.True(t, first.Started)
	require.NotEqual(t, "Not ready to merge", first.Answer, "%+v", first)
	require.NotContains(t, strings.Join(first.NotChecked, " "), "baseline")
	up := s.containers()
	require.NotEmpty(t, up)

	code, second := s.test()
	require.Zero(t, code, "%+v", second)
	require.False(t, second.Started)
	require.Equal(t, first.URL, second.URL)
	require.Equal(t, first.Answer, second.Answer)
	again := s.containers()
	for name, was := range up {
		if again[name].id == was.id {
			continue
		}
		// Another program can take the port between the moment it is chosen and the
		// moment it is opened. The app then runs with an address that is not its own,
		// and the next start puts that right. Nothing else is a reason.
		require.Equal(t, dockerutil.KindService, was.kind, "%s was replaced and nothing changed", name)
		require.NotEqual(t, first.URL, was.address, "%s was replaced and nothing changed", name)
	}
	require.Len(t, again, len(up))

	s.write("index.html", "the shop is closed\n")
	s.commit("closing time")
	code, third := s.test()
	require.NotZero(t, code)
	require.Equal(t, 1, third.Failed, "the workflow met the new page: %+v", third)
	require.Equal(t, []string{"api"}, third.Restarted)
	for name, now := range s.containers() {
		if now.kind == dockerutil.KindService {
			require.NotEqual(t, again[name].id, now.id, "%s runs the new code", name)
		} else {
			require.Equal(t, again[name].id, now.id, "%s was replaced for a change to the app", name)
		}
	}
}

// Interrupted at the first moment something exists, and again once the app is
// up. Whatever is there afterwards, af down finds.
func TestLive_AnInterruptLeavesNothingAfDownCannotFind(t *testing.T) {
	for name, enough := range map[string]func(all map[string]container) bool{
		"while it starts": func(all map[string]container) bool { return len(all) > 0 },
		"once it is up": func(all map[string]container) bool {
			for _, c := range all {
				if c.kind == dockerutil.KindService {
					return true
				}
			}
			return false
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newShop(t)
			s.write("index.html", "the shop is open, come in\n")
			s.commit("a warmer welcome")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			env := s.envID()
			go func() {
				for ctx.Err() == nil {
					if all, err := containersOf(env); err == nil && enough(all) {
						cancel()
						return
					}
					time.Sleep(50 * time.Millisecond)
				}
			}()
			code, out, errs := s.af(ctx, "test", "--runner", s.runner)
			require.ErrorIs(t, ctx.Err(), context.Canceled, "the run ended before anything was up: "+out)
			require.NotZero(t, code)
			require.NotContains(t, out+errs, "eady to merge")
			if len(s.containers()) > 0 {
				require.Contains(t, out, "af down", "what is still up is said")
			}

			code, out, errs = s.af(context.Background(), "down")
			require.Zero(t, code, out+errs)
			require.Empty(t, s.containers())
			code, again := s.test()
			require.Zero(t, code, "%+v", again)
			require.True(t, again.Started)
		})
	}
}

func TestLive_InvariantPrivacy(t *testing.T) {
	// Return an empty value so InCI visits every marker without stopping.
	env.InCI(func(key string) string {
		t.Setenv(key, "")
		return ""
	})
	s := newShop(t)
	src, err := os.ReadFile(filepath.Join(s.dir, "antifailure.yaml"))
	require.NoError(t, err)
	before, after, _ := strings.Cut(string(src), "invariants:")
	_, policy, _ := strings.Cut(after, "policy:")
	s.write("antifailure.yaml", before+"policy:"+policy)
	t.Run("empty", func(t *testing.T) {
		code, out, _ := s.af(t.Context(), "invariants", "-o", "json")
		require.Zero(t, code)
		var result map[string]any
		require.NoError(t, json.Unmarshal([]byte(out), &result))
		require.Equal(t, false, result["held"])
		require.NotEmpty(t, result["skipped"])
	})
	s.write("antifailure.yaml", strings.NewReplacer("SELECT id FROM orders WHERE total_cents IS NULL", "SELECT 'privatecell' AS privatecolumn", "An order without a total was never paid for.", "privatedescription").Replace(string(src)))
	code, out, errs := s.af(t.Context(), "up")
	require.Zero(t, code, out+errs)
	for _, v := range []string{"1", "build", "false", "0", ""} {
		t.Run(v, func(t *testing.T) {
			t.Setenv("CI", v)
			for _, args := range [][]string{{"invariants"}, {"invariants", "-o", "json"}} {
				code, out, errs := s.af(t.Context(), args...)
				require.NotZero(t, code)
				require.Contains(t, out, "every-order-has-a-total")
				if v == "1" || v == "build" {
					require.NotContains(t, out+errs, "private")
					require.Contains(t, out, "1 row")
				} else {
					require.Contains(t, out, "privatecell")
				}
			}
		})
	}
}

func TestLive_SharedConfiguration(t *testing.T) {
	s := newShop(t)
	data, err := os.ReadFile(filepath.Join(s.dir, "antifailure.yaml"))
	require.NoError(t, err)
	s.write("antifailure.yaml", strings.NewReplacer(
		"An order without a total was never paid for.", "privatewords",
		"SELECT id FROM orders WHERE total_cents IS NULL", "SELECT 'privatequery'\n  - name: plain\n    sql: SELECT 1").Replace(string(data)))
	t.Setenv("CI", "1")
	for _, args := range [][]string{{"explain"}, {"explain", "-o", "json"}} {
		code, out, _ := s.af(t.Context(), args...)
		require.Zero(t, code)
		require.Contains(t, out, "every-order-has-a-total")
		require.Contains(t, out, "hidden here")
		if len(args) == 1 {
			require.Contains(t, out, "no description")
		}
		require.NotContains(t, out, "privatewords")
		require.NotContains(t, out, "privatequery")
	}
	path := filepath.Join(t.TempDir(), "support.zip")
	code, _, _ := s.af(t.Context(), "support", "bundle", "--archive", path)
	require.Zero(t, code)
	z, err := zip.OpenReader(path)
	require.NoError(t, err)
	defer z.Close()
	for _, name := range []string{"manifest.json", "explain.txt"} {
		data, err := fs.ReadFile(&z.Reader, name)
		require.NoError(t, err)
		require.Contains(t, string(data), "every-order-has-a-total")
		require.Contains(t, string(data), "hidden here")
		require.NotContains(t, string(data), "privatewords")
		require.NotContains(t, string(data), "privatequery")
	}
}

func TestLive_NoChaos(t *testing.T) {
	s := newShop(t)
	code, out, _ := s.af(t.Context(), "chaos", "-o", "json")
	require.Zero(t, code)
	var result cli.ChaosJSON
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	require.NotEmpty(t, result.Skipped)
	require.False(t, result.Held || result.Verified)
}

func TestLive_MigrationStopsTheChangeBeforeWorkflows(t *testing.T) {
	s := newShop(t)
	const file = "migrations/0002_duplicate.sql"
	s.write(file, "INSERT INTO orders (id, total_cents) SELECT id, total_cents FROM orders LIMIT 1;\n")
	s.commit("duplicate an order")
	path := filepath.Join(t.TempDir(), "result.json")
	code, out, errs := s.af(t.Context(), "ci", "--runner", s.runner, "--report-json", path)
	require.Equal(t, 8, code, out+errs)
	require.Contains(t, out, "Not ready to merge")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var run struct {
		Conclusion struct{ Answer string }
		Findings   []liveFinding
	}
	require.NoError(t, json.Unmarshal(raw, &run))
	require.Equal(t, "not_ready", run.Conclusion.Answer)
	require.NotEmpty(t, run.Findings)
	require.Equal(t, "migration_failed", run.Findings[0].Rule)
	require.Equal(t, file+":1", run.Findings[0].Where)
	require.Contains(t, run.Findings[0].Detail, `duplicate key value violates unique constraint "orders_pkey"`)
	require.NotContains(t, string(raw), "Key (id)=")
	require.NotContains(t, string(raw), "af mask decide")
	require.Empty(t, s.containers())
}

func TestLive_MigrationEvidenceAfterRollback(t *testing.T) {
	for _, tc := range []struct {
		name, sql, detail string
		exit              int
	}{
		{"unique", "UPDATE orders SET total_cents=7;\nALTER TABLE orders ADD CONSTRAINT once_only UNIQUE(total_cents);", "once_only", 8},
		{"foreign key", "ALTER TABLE orders ADD CONSTRAINT needs_order FOREIGN KEY(total_cents) REFERENCES orders;", "needs_order", 8},
		{"cast", "UPDATE orders SET state='private-row';\nUPDATE orders SET total_cents=state::int;", "invalid input syntax", 8},
		{"cast masked", "UPDATE orders SET customer_name='private-row';\nUPDATE orders SET total_cents=customer_name::int;", "Could not tell", 1},
		{"check original", "ALTER TABLE orders ADD CONSTRAINT payment CHECK (total_cents < 1);", "payment", 8},
		{"check kept", "ALTER TABLE orders ADD CONSTRAINT short_state CHECK (length(state) <= 2);", "short_state", 8},
		{"check catalog", "ALTER TABLE orders VALIDATE CONSTRAINT short_state;", "short_state", 8},
		{"check state", "ALTER TABLE orders ADD CONSTRAINT specific_state CHECK (state = 'one_specific_state');", "specific_state", 8},
		{"check lost", "ALTER TABLE orders ADD CONSTRAINT specific_name CHECK (customer_name = 'one_specific_name');", "Could not tell", 1},
		{"check function", "CREATE FUNCTION allowed(int) RETURNS boolean LANGUAGE sql AS 'SELECT $1 < (SELECT min(id) FROM orders)';\nALTER TABLE orders ADD CONSTRAINT valid_total CHECK (allowed(total_cents));", "Could not tell", 1},
		{"partial", "UPDATE orders SET total_cents=7;\nCREATE UNIQUE INDEX only_paid ON orders(total_cents) WHERE total_cents>0;", "Could not tell", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newShop(t)
			if strings.Contains(tc.sql, "customer_name") {
				// A copy keeps the ordinary words in state and replaces a name.
				s.git("checkout", "-q", "main")
				named := strings.Replace(orderSchema, "'paid'", "'paid', customer_name text NOT NULL DEFAULT 'Sam Example'", 1)
				s.write("seed.sql", strings.Replace(orderSeed, orderSchema, named, 1))
				s.write("migrations/0001_orders.sql", named)
				s.commit("record who ordered")
				s.git("checkout", "-qB", "feature")
			}
			s.write("migrate.sh", strings.Replace(orderMigrate, "-q -f", "-q -1 -f", 1))
			file := "migrations/0002_change.sql"
			if tc.name == "check catalog" {
				s.write(file, "ALTER TABLE orders ADD CONSTRAINT short_state CHECK (length(state) <= 2) NOT VALID;\n")
				file = "migrations/0003_validate.sql"
			}
			s.write(file, tc.sql+"\n")
			s.commit("try the migration in one transaction")
			path := filepath.Join(t.TempDir(), "result.json")
			code, out, errs := s.af(t.Context(), "ci", "--runner", s.runner, "--report-json", path)
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NotContains(t, out+errs+string(raw), "private-row")
			require.Equal(t, tc.exit, code, out+errs)
			if tc.exit == 8 {
				require.Contains(t, out, "Not ready to merge")
				require.Contains(t, string(raw), "migration_failed")
				require.Contains(t, string(raw), file)
				require.Contains(t, string(raw), tc.detail)
			} else {
				require.Contains(t, out, tc.detail)
				require.NotContains(t, string(raw), "migration_failed")
			}
			require.Empty(t, s.containers())
		})
	}
}
