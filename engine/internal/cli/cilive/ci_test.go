package cilive_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
	"github.com/antifailure/antifailure/engine/internal/cli/cilive"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
)

// Every test here is one run of the whole of af ci, and it looks at as much as one run
// can show. A case that needs no run of its own belongs into one of these.

const (
	callsHost = "while true; do wget -q -T 2 -O /dev/null http://HOST/; sleep 1; done\n"
	runsSQL   = "for f in /app/*.sql; do psql -q \"$DATABASE_URL\" -v ON_ERROR_STOP=1 -f $f; done\n"
	stays     = "tail -f /dev/null\n"
	// A port that answers when the script is through. A service without one is given twenty
	// seconds after each of its starts.
	answers = "while true; do printf 'HTTP/1.1 200 OK\\r\\nContent-Length: 2\\r\\nConnection: close\\r\\n\\r\\nok' | nc -l -p 8080 >/dev/null; done &\n"
	newLine = "# a new line\n"
	noSQL   = "SELECT 1;\n"
	// The second table loses one record and gets new times at every start.
	tables = "CREATE TABLE IF NOT EXISTS orders(id int PRIMARY KEY, note text);\n" +
		"INSERT INTO orders SELECT n, 'x' FROM generate_series(1, 5) n WHERE NOT EXISTS (SELECT FROM orders);\n" +
		"CREATE TABLE IF NOT EXISTS visits(id int PRIMARY KEY, seen timestamptz);\n" +
		"INSERT INTO visits SELECT n FROM generate_series(1, 50) n WHERE NOT EXISTS (SELECT FROM visits);\n" +
		"UPDATE visits SET seen = clock_timestamp();\n" +
		"DELETE FROM visits WHERE id = (SELECT max(id) FROM visits);\n"
	loses     = "DELETE FROM orders WHERE id > 3;\n"
	lost      = "public.orders lost 2 records (5 before, 3 after)"
	clean     = "No lost record was found in"
	ownLosses = "public.visits, because the version before this change loses as many there by itself"
	// Antifailure empties this table at every start, and the app signs people in after that.
	// A version that signs fewer in has lost nobody's records.
	signsIn = "psql -q \"$DATABASE_URL\" -c 'CREATE TABLE IF NOT EXISTS logins(token text)' -c \"INSERT INTO logins VALUES ('s')\"\n" +
		"(while [ \"$(psql -tAc 'SELECT count(*) FROM logins' \"$DATABASE_URL\")\" != 0 ]; do sleep 0.2; done\n" +
		"psql -q \"$DATABASE_URL\" -c \"INSERT INTO logins SELECT 's' || n FROM generate_series(1, 5) n\") &\n"
	emptied = "lost records in public.logins, because Antifailure removes real people's sessions and what belongs to them at every start"
)

// One worker calls a host in both versions, so the call is older than the change. One
// calls another host since the change. And one loses records in its start script, where
// no file looks like a migration, so only the databases can tell.
func TestCI_NewCallsAndALossInAStartScript(t *testing.T) {
	worker, service := runsSQL+signsIn+answers+stays, func(name string) string {
		return strings.Replace(script(name), "kind: worker", "kind: web\n    port: 8080", 1)
	}
	r := onChange(t, files{
		"antifailure.yaml": project("calls-live", service("worker"), service("steady"), service("moved")) + "auth:\n  sessions: [logins]\n",
		"worker.sh":        worker, "1.sql": tables, "2.sql": noSQL,
		"steady.sh": answers + calls("old.corp"), "moved.sh": answers + calls("old.corp"),
	}, files{
		"worker.sh": strings.NewReplacer(answers, "psql -q \"$DATABASE_URL\" -c 'DELETE FROM orders WHERE id > 3'\n"+answers, "(1, 5) n\"", "(1, 2) n\"").Replace(worker),
		"steady.sh": answers + calls("old.corp") + newLine, "moved.sh": answers + calls("new.corp"),
	})
	require.Equal(t, []string{"fail new.corp", "warn old.corp"}, r.found("egress_surprise"), r.out)
	require.Contains(t, r.detail("egress_surprise", "new.corp"), "did not try new.corp")
	require.Contains(t, r.detail("egress_surprise", "old.corp"), "The version before this change makes the same calls")

	require.Equal(t, []string{"migration_record_loss fail"}, r.records(), r.out)
	require.Contains(t, r.detail("migration_record_loss", "public.orders"), lost)
	require.Contains(t, r.out, ownLosses)
	require.Contains(t, r.out, emptied)
	require.NotContains(t, r.out, clean)
	require.NotContains(t, r.out, "Did you mean to?")
	r.copies(t, true, 1)
}

// The second version runs with the settings of the change, so its call to the host that
// only they name says nothing about its age.
func TestCI_ACallThatOnlyTheNewSettingsMake(t *testing.T) {
	with := func(host string) string {
		return project("settings-live", script("worker")+"    env: [{name: HOOK, value: "+host+"}]\n")
	}
	r := onChange(t, files{"antifailure.yaml": with("old.corp"), "worker.sh": calls("$HOOK")},
		files{"antifailure.yaml": with("new.corp")})
	require.Equal(t, []string{"fail new.corp"}, r.found("egress_surprise"), r.out)
	require.Contains(t, r.detail("egress_surprise", "new.corp"), "antifailure.yaml is different in this change")
}

// An app that goes on writing by itself is not a change to the records. One of its
// services is a published image, which is the same code in both versions, so its call
// is not known to be older.
func TestCI_AnAppThatWritesItselfAndOneImageInBothVersions(t *testing.T) {
	image := "  - name: caller\n    kind: worker\n    path: .\n    command: " + strings.TrimSpace(calls("old.corp")) +
		"\n    build: {strategy: image, image: 'busybox:1.36'}\n"
	beats := runsSQL + "psql -q \"$DATABASE_URL\" -c 'CREATE TABLE beats(n int)'\n" +
		"while true; do psql -q \"$DATABASE_URL\" -c 'INSERT INTO beats VALUES (1)'; sleep 0.3; done\n"
	r := onChange(t, files{"antifailure.yaml": project("writes-live", script("worker"), image),
		"worker.sh": beats, "1.sql": tables, "2.sql": noSQL}, files{"worker.sh": beats + newLine})
	require.Equal(t, []string{"fail old.corp"}, r.found("egress_surprise"), r.out)
	require.Contains(t, r.detail("egress_surprise", "old.corp"), "caller ran the same published image in both versions")

	require.Empty(t, r.records(), r.out)
	require.Contains(t, r.out, "Not checked: lost records in public.beats, because")
	require.NotContains(t, r.out, "Not compared")
	r.copies(t, false, 1)
}

// One worker asks its database in a loop, and one can no longer use an index. One asks
// the same as before, and one asks with another condition that costs nothing. The
// records are the same in both versions, and nothing is said about them.
func TestCI_ALoopAndALostIndexAreFoundWithoutASavedReport(t *testing.T) {
	asks := func(query string) string {
		return "while true; do psql -q \"$DATABASE_URL\" -c \"" + query + "\" >/dev/null; sleep 1; done\n"
	}
	many := func(table string) string {
		return "psql -q \"$DATABASE_URL\" -c 'CREATE TABLE IF NOT EXISTS " + table + " (id serial, answer text) WITH (autovacuum_enabled = off)' " +
			"-c \"INSERT INTO " + table + " (answer) SELECT 'u' || i || repeat('x', 100) FROM generate_series(1, 20000) i\" " +
			"-c 'CREATE INDEX IF NOT EXISTS " + table + "_by_answer ON " + table + " (answer)' -c 'ANALYZE " + table + "'\n"
	}
	often := func(query string) string {
		return "while true; do psql -q \"$DATABASE_URL\" $(for i in $(seq 50); do echo '-c " + strings.ReplaceAll(query, " ", "/**/") + "'; done) >/dev/null; sleep 1; done\n"
	}
	same := often("SELECT length(version())")
	r := onChange(t, files{
		"antifailure.yaml": project("queries-live", script("worker"), script("loop"), script("same"), script("index"), script("other")),
		"worker.sh":        runsSQL + stays, "1.sql": tables, "2.sql": noSQL,
		"loop.sh": asks("SELECT 40 + 2 AS answer"), "same.sh": same,
		"index.sh": many("mails") + asks("SELECT id FROM mails WHERE answer = 'u7'"),
		"other.sh": many("letters") + asks("SELECT id FROM letters WHERE answer = 'u7'"),
	}, files{
		"worker.sh": runsSQL + stays + newLine, "loop.sh": often("SELECT 40+2 AS answer"), "same.sh": same + newLine,
		"index.sh": many("mails") + asks("SELECT id FROM mails WHERE lower(answer) = 'u7'"),
		"other.sh": many("letters") + asks("SELECT id FROM letters WHERE id > 0 AND answer = 'u7'"),
	})
	// Both are in one finding, and its title counts them.
	require.Equal(t, []string{"warn "}, r.found("query_regression"), r.out)
	found := r.detail("query_regression", "")
	require.Contains(t, found, "Against the baseline, 1 statement reads much more each time, 1 statement is new.")
	require.Regexp(t, `times as much of the database as before, [^:]*: SELECT id FROM mails WHERE lower\(answer\)`, found)
	require.Regexp(t, `new, [^:]*: SELECT\W.*answer`, found)
	require.NotContains(t, found, "letters")
	require.NotContains(t, found, "length")
	require.NotContains(t, r.out, "query counts are not compared")

	require.Empty(t, r.records(), r.out)
	require.NotContains(t, r.out, "Not compared")
	r.copies(t, false, 1)
}

// Both the seed and the app run the first two files, so both versions hold the same
// records and the version before the change has to fill a database of its own. The change
// removes records that it says are old, and loses others. Only the app runs the last two,
// because masking empties the columns that a seed filled: there the change adds a column
// to one table and changes the type of a column in another. It empties values in a third,
// writes other ones in a fourth, and gives a list of words one more, the way Prisma does.
// It does so late, and nothing says when it is ready. The table that loses records by itself is not blamed on it.
func TestCI_RecordsOfAnAppAndASeedThatMigrate(t *testing.T) {
	five := func(table string) string {
		return "CREATE TABLE IF NOT EXISTS " + table + "(id int PRIMARY KEY, note text);\n" +
			"INSERT INTO " + table + " SELECT n, 'x' FROM generate_series(1, 5) n WHERE NOT EXISTS (SELECT FROM " + table + ");\n"
	}
	const (
		column = "ALTER TABLE carts ADD COLUMN IF NOT EXISTS paid bool;\n"
		swaps  = "ALTER TABLE bills ADD COLUMN safe varchar(9);\nUPDATE bills SET safe = note;\n" +
			"ALTER TABLE bills DROP COLUMN note;\nALTER TABLE bills RENAME COLUMN safe TO note;\n"
		says   = "-- antifailure: removes records from orders because they are old\n"
		values = "UPDATE notes SET note = '' WHERE id < 3;\nUPDATE marks SET note = 'y';\n"
		words  = "CREATE TYPE \"State\" AS ENUM ('NEW');\nALTER TABLE jobs ADD state \"State\" NOT NULL DEFAULT 'NEW';\n"
		word   = "BEGIN;\nCREATE TYPE \"State_new\" AS ENUM ('NEW', 'PAID');\nALTER TABLE jobs ALTER state DROP DEFAULT;\n" +
			"ALTER TABLE jobs ALTER state TYPE \"State_new\" USING (state::text::\"State_new\");\nALTER TYPE \"State\" RENAME TO \"State_old\";\n" +
			"ALTER TYPE \"State_new\" RENAME TO \"State\";\nDROP TYPE \"State_old\";\nCOMMIT;\n"
		quiet = "DELETE FROM drafts WHERE id > 3;\n"
	)
	r := onChange(t, files{"antifailure.yaml": project("records-live", script("worker")) + "database:\n  seed: " +
		"'cat 1.sql 2.sql | docker run --rm -i --network host postgres:17-alpine psql -q -v ON_ERROR_STOP=1 \"$DATABASE_URL\"'\n",
		"worker.sh": "sleep 8\n" + runsSQL + stays, "1.sql": tables + five("drafts"), "2.sql": noSQL,
		"3.sql": five("carts") + five("bills") + five("notes") + five("marks") + five("jobs") +
			"DO $$ BEGIN " + strings.ReplaceAll(words, "\n", " ") + "EXCEPTION WHEN duplicate_object THEN NULL; END $$;\n",
		"4.sql": noSQL}, files{"2.sql": says + loses + quiet, "4.sql": column + swaps + values + word})
	require.Equal(t, []string{"migration_record_loss fail", "migration_record_loss fail", "migration_record_removal warn", "migration_record_rewrite warn"}, r.records(), r.out)
	require.Contains(t, r.detail("migration_record_loss", "public.notes"), "2 values in column note of public.notes were emptied.")
	require.Contains(t, r.detail("migration_record_rewrite", "public.marks"), "5 values in column note of public.marks were changed to another value.")
	require.Contains(t, r.out, "Did you mean to?")
	require.Contains(t, r.detail("migration_record_removal", "public.orders"), lost)
	require.Contains(t, r.detail("migration_record_loss", "public.drafts"), "public.drafts lost 2 records (5 before, 3 after)")
	require.Contains(t, r.out, ownLosses)
	for _, table := range []string{"orders", "carts", "bills", "drafts", "notes", "marks", "jobs"} {
		require.NotContains(t, r.out, "public."+table+", because")
	}
	require.Contains(t, r.out, "The worker service has no port")
	require.NotContains(t, r.out, clean)
	r.copies(t, true, 2)
}

type files map[string]string

// calls is a worker that tries a host again and again, which no rule mentions.
func calls(host string) string { return strings.Replace(callsHost, "HOST", host, 1) }

// script is a service that runs the script of its name.
func script(name string) string {
	return strings.NewReplacer("worker\n    kind", name+"\n    kind", "worker.sh", name+".sh", "dockerfile: Dockerfile", "dockerfile: Dockerfile.worker").
		Replace(cilive.Worker)
}

// started tells the projects of this run from those of another one on the same machine.
var started = time.Now().UnixNano() % 1_000_000_000

// project is the small project with these services in the place of its worker.
func project(name string, services ...string) string {
	return strings.NewReplacer(cilive.Name, fmt.Sprintf("%s-%d", name, started), cilive.Worker, strings.Join(services, "")).Replace(cilive.Manifest)
}

// result is what one af ci said.
type result struct {
	cilive.Report
	out string
}

// found is the level and the place of every finding of a rule.
func (r result) found(rule string) []string {
	var out []string
	for _, f := range r.Findings {
		if f.Rule == rule {
			out = append(out, f.Level+" "+f.Where)
		}
	}
	slices.Sort(out)
	return out
}

// records are all findings about records, whatever they say.
func (r result) records() []string {
	var out []string
	for _, f := range r.Findings {
		if strings.HasPrefix(f.Rule, "migration_record") {
			out = append(out, f.Rule+" "+f.Level)
		}
	}
	slices.Sort(out)
	return out
}

// detail is the text of the finding of a rule about a place, or about any.
func (r result) detail(rule, where string) string {
	for _, f := range r.Findings {
		if f.Rule == rule && (where == "" || f.Where == where) {
			return f.Title + " " + f.Detail
		}
	}
	return ""
}

// copies checks whether the records needed an app copy of their own, and that of
// the databases that were filled only the one of the change is still there.
func (r result) copies(t *testing.T, records bool, filled int) {
	t.Helper()
	require.Equal(t, records, strings.Contains(r.out, "\n  records: "), "a copy for the records: %s", r.out)
	images, err := exec.Command("docker", "images", "--format", "{{.Tag}}").Output()
	require.NoError(t, err)
	goldens, kept := map[string]bool{}, 0
	for _, v := range regexp.MustCompile(`from (gv_\w+)`).FindAllStringSubmatch(r.out, -1) {
		if !goldens[v[1]] && strings.Contains(string(images), v[1]) {
			kept++
		}
		goldens[v[1]] = true
	}
	require.Len(t, goldens, filled)
	require.Equal(t, 1, kept, "only the golden of the change stays: %v", goldens)
}

// onChange is what the whole of af ci says about a change that edits files.
func onChange(t *testing.T, base, edits files) result {
	t.Helper()
	cilive.NeedDaemon(t)
	runner, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "runner", "src", "main.ts"))
	require.NoError(t, err)
	if _, err := exec.LookPath("node"); err != nil && os.Getenv("AF_REQUIRE_RUNNER") == "" {
		t.Skip("skipped: node is not on PATH; set AF_REQUIRE_RUNNER to make this a failure")
	}
	// The run is on somebody's own computer, also when a CI job runs the test.
	markers := map[string]bool{}
	env.InCI(func(k string) string { markers[k] = true; return "" })
	dir := t.TempDir()
	put := func(all files) {
		for name, body := range all {
			require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
		}
	}
	git := func(args ...string) {
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	run := func(args ...string) (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
		defer cancel()
		var out cilive.Buffer
		code := cli.Execute(ctx, args, cli.Options{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""), Clock: clock.New(), WorkDir: dir,
			Getenv: func(name string) string {
				if markers[name] {
					return ""
				}
				return os.Getenv(name)
			}})
		return code, out.String()
	}
	t.Cleanup(func() {
		if code, out := run("golden", "gc", "--all", "--yes"); code != 0 {
			t.Errorf("the golden this test made could not be removed: %s", out)
		}
	})
	git("init", "-q", "-b", "main")
	put(files{"Dockerfile": strings.Replace(cilive.Dockerfile, "COPY worker.sh /app/worker.sh\n", "", 1),
		"Dockerfile.worker": "FROM postgres:17-alpine\nCOPY . /app/\nENTRYPOINT []\n",
		"orders":            cilive.HealthyOrders, "account": cilive.HealthyAccount})
	put(base)
	git("add", "-A")
	git("commit", "-qm", "base")
	git("checkout", "-qb", "feature")
	put(edits)
	git("commit", "-qam", "change")

	file := filepath.Join(t.TempDir(), "report.json")
	_, out := run("ci", "--runner", runner, "--report-json", file)
	raw, err := os.ReadFile(file)
	require.NoError(t, err, out)
	r := result{out: out}
	require.NoError(t, json.Unmarshal(raw, &r.Report))
	return r
}
