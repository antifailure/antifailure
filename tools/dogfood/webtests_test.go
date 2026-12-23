package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// ci.yml and these two scripts run the same suites for as long as both exist, so
// neither may be given less than the other.
func TestTheWebSuitesRunWhatCIRuns(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(name)
		require.NoError(t, err)
		return string(raw)
	}
	ci := read("../../.github/workflows/ci.yml")
	plane, website := read("suites/plane.sh"), read("suites/website.sh")

	require.Contains(t, ci, "npm test --workspaces --if-present")
	require.Contains(t, plane, "npm --prefix web test --workspaces --if-present")
	require.Contains(t, ci, "AF_TEST_SHARD: ${{ matrix.shard }}/2", "ci.yml runs the web tests in two halves")
	require.Contains(t, plane, `AF_TEST_SHARD="$half/2"`)
	require.Contains(t, plane, "AF_REQUIRE_DATABASE=1", "without it a missing database is a skip")

	www := regexp.MustCompile(`(?ms)^  www:$.*?^  control-plane-tests:$`).FindString(ci)
	require.NotEmpty(t, www)
	for _, command := range []string{"run: npm run build\n        working-directory: www", "run: npm run check:seo", "run: npm test\n        working-directory: www", "npm test\n        working-directory: api"} {
		require.Contains(t, www, command)
	}
	for _, command := range []string{"www run build", "www run check:seo", "www test", "api test"} {
		require.Contains(t, website, "npm --prefix "+command)
	}
}

// stubbed runs a suite script in a small checkout, with these programs in front
// of the machine's own.
func stubbed(t *testing.T, script string, files, programs map[string]string) (string, bool) {
	t.Helper()
	root, bin := t.TempDir(), t.TempDir()
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), mode))
	}
	for _, name := range []string{script, "postgres.sh"} {
		body, err := os.ReadFile("suites/" + name)
		require.NoError(t, err)
		write(filepath.Join(root, "tools/dogfood/suites", name), string(body), 0o755)
	}
	write(filepath.Join(root, ".github/workflows/dogfood.yml"),
		"        image: postgres:17-alpine@sha256:"+strings.Repeat("a", 64)+"\n", 0o644)
	for name, body := range files {
		write(filepath.Join(root, name), body, 0o644)
	}
	for name, body := range programs {
		write(filepath.Join(bin, name), "#!/usr/bin/env bash\n"+body+"\n", 0o755)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "one"}} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	cmd := exec.Command("bash", filepath.Join(root, "tools/dogfood/suites", script))
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TMPDIR="+t.TempDir(), "LOG="+filepath.Join(root, "log"))
	out, err := cmd.CombinedOutput()
	log, _ := os.ReadFile(filepath.Join(root, "log"))
	return string(out) + "\nLOG\n" + string(log), err == nil
}

// The halves run at once, so a failure in one must not be lost behind the other,
// and a file neither of them ran must not pass.
func TestThePlaneSuiteFailsWhenAHalfDoesOrAFileWasNotRun(t *testing.T) {
	const docker = `case "$1" in
run) echo "started $*" >> "$LOG"; echo "server-$RANDOM" ;;
port) echo "127.0.0.1:4${RANDOM:0:3}" ;;
rm) echo "removed $*" >> "$LOG" ;;
esac`
	// One test file for each half.
	const npm = `[ "$*" = "--prefix web test --workspaces --if-present" ] || { echo "npm $*" >> "$LOG"; exit 0; }
echo "$AF_TEST_DATABASE_URL required=$AF_REQUIRE_DATABASE" >> "$LOG"
half="${AF_TEST_SHARD%/2}"
mkdir -p "$AF_SHARD_REPORT"
[ "${LOST:-}" = "$half" ] || printf 'shard %s/2\napps/api/test/%s.test.ts\n' "$half" "$half" > "$AF_SHARD_REPORT/web-shard-$half.txt"
echo "ℹ tests 5"
case " $BREAK " in *" $half "*) printf '✖ failing tests:\n\n✖ broken in %s (1.2ms)\n  why %s\n' "$half" "$half"; exit 1 ;; esac
case " $CRASH " in *" $half "*) echo "no such module in $half"; exit 1 ;; esac`
	files := map[string]string{"web/apps/api/test/1.test.ts": "", "web/apps/api/test/2.test.ts": "", "web/packages/db/package.json": ""}

	for name, c := range map[string]struct {
		set   string
		green bool
		says  []string
	}{
		"both pass":         {green: true},
		"the first fails":   {set: "BREAK=1", says: []string{"✖ broken in 1 (1.2ms)\n  why 1"}},
		"the second fails":  {set: "BREAK=2", says: []string{"✖ broken in 2 (1.2ms)\n  why 2"}},
		"both fail":         {set: "BREAK='1 2'", says: []string{"✖ broken in 1 (1.2ms)", "✖ broken in 2 (1.2ms)"}},
		"one never starts":  {set: "CRASH=1", says: []string{"no such module in 1"}},
		"a file is not run": {set: "LOST=2", says: []string{"not every test file under web/ ran exactly once", "apps/api/test/2.test.ts"}},
	} {
		t.Run(name, func(t *testing.T) {
			out, green := stubbed(t, "plane.sh", files, map[string]string{"docker": docker, "npm": c.set + "\n" + npm})
			require.Equal(t, c.green, green, out)
			require.Contains(t, out, "ℹ tests 5", "the counts are in the output")
			for _, s := range c.says {
				require.Contains(t, out, s)
			}
			require.Equal(t, 2, strings.Count(out, "started run"), "a server for each half")
			require.Equal(t, 2, strings.Count(out, "required=1"))
			require.Regexp(t, `removed rm -fv server-\d+ server-\d+`, out, "both servers are removed")
		})
	}

	out, green := stubbed(t, "plane.sh", files, map[string]string{"docker": `[ "$1" != run ] || exit 1`, "npm": npm})
	require.False(t, green, "without a server the suite cannot run: %s", out)

	// Only the second one. Its half must not run on the first half's database.
	second := `case "$*" in run*plane-2*) exit 1 ;; esac` + "\n" + docker
	out, green = stubbed(t, "plane.sh", files, map[string]string{"docker": second, "npm": npm})
	require.False(t, green, out)
	require.LessOrEqual(t, strings.Count(out, "required=1"), 1, "the second half ran without a server of its own: %s", out)
}

// Tests that outlive a stopped check start another server that nobody removes.
func TestStoppingThePlaneSuiteStopsItsTests(t *testing.T) {
	outlived := filepath.Join(t.TempDir(), "outlived")
	npm := `[ "$2" = web ] && [ "$3" = test ] || exit 0
bash -c 'sleep 2; touch "` + outlived + `"; true' &
[ "$AF_TEST_SHARD" != 2/2 ] || { sleep 0.5; kill -TERM "$PPID"; }
wait`
	out, green := stubbed(t, "plane.sh", map[string]string{"web/a": ""}, map[string]string{"docker": `echo "$1" >> "$LOG"; echo 127.0.0.1:4000`, "npm": npm})
	require.False(t, green, out)
	require.NotContains(t, out, "ended with", "the suite was stopped before a half ended")
	require.Contains(t, out, "\nrm\n", "the servers are removed")
	time.Sleep(3 * time.Second)
	require.NoFileExists(t, outlived)
}

// check:seo has no test names, so its failing lines have to be the last ones, and
// a build that failed must not be followed by a check of nothing.
func TestTheWebsiteSuiteEndsWithWhatFailed(t *testing.T) {
	const npm = `echo "$* in $PWD" >> "$LOG"
case "$*" in
"--prefix www test") echo "ℹ tests 3"; [ "${BREAK:-}" != test ] || { echo "✖ remembers (1.2ms)"; exit 1; } ;;
"--prefix www run build") [ "${BREAK:-}" != build ] || { echo "cannot build"; exit 1; } ;;
"--prefix www run check:seo") seq 300; [ "${BREAK:-}" != seo ] || { printf '  FAIL every link\n         / links to /gone\n'; seq 300; exit 1; } ;;
esac`
	for name, c := range map[string]struct {
		set, last string
		green     bool
	}{
		"all pass":       {green: true, last: "ok check-seo"},
		"a test fails":   {set: "BREAK=test", last: "✖ remembers (1.2ms)"},
		"a link is gone": {set: "BREAK=seo", last: "  FAIL every link\n         / links to /gone"},
		"no build":       {set: "BREAK=build", last: "cannot build"},
	} {
		t.Run(name, func(t *testing.T) {
			out, green := stubbed(t, "website.sh", map[string]string{"www/a": "", "api/a": ""}, map[string]string{"npm": c.set + "\n" + npm})
			require.Equal(t, c.green, green, out)
			said, log, _ := strings.Cut(out, "\nLOG\n")
			require.True(t, strings.HasSuffix(strings.TrimSpace(said), strings.TrimSpace(c.last)), said)
			require.Equal(t, name != "no build", strings.Contains(log, "run check:seo"), log)
			require.Equal(t, 6-strings.Count(name, "no build"), strings.Count(log, "/site\n"), "every command runs in the copy: %s", log)
		})
	}
}
