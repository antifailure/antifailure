package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The recipes below are gates written in shell inside the justfile, and until
// this file nothing had ever watched one of them refuse. Everything else here
// reads the justfile to compare it with the workflows; this runs a recipe.
//
// A recipe is taken out of the real justfile and executed as the script `just`
// would have written for it, against commands this test puts first on PATH. A
// copy of the recipe in a fixture would go on passing while the real one
// changed underneath it.

// recipeScript returns a shebang recipe of the repository's justfile as a
// script on disk.
//
// It refuses a recipe it could not run faithfully: one with no shebang runs
// line by line under `set shell`, and one with a `{{` in it needs just to
// expand it. Both would be a test of something other than the recipe.
func recipeScript(t *testing.T, name string) string {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "justfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range justRecipes(string(source)) {
		if r.name != name {
			continue
		}
		if !r.oneShell {
			t.Fatalf("recipe %s has no shebang, so it is not one script and this cannot run it as one", name)
		}
		body := strings.Join(r.lines, "\n") + "\n"
		if strings.Contains(body, "{{") {
			t.Fatalf("recipe %s has an interpolation in it, which only just can expand", name)
		}
		path := filepath.Join(t.TempDir(), name+".sh")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Fatalf("the justfile has no recipe named %s, so this test would be asserting nothing", name)
	return ""
}

// stub writes a command of this name into dir, which runRecipe then puts first
// on PATH. It prints `stdout`, and `stderr` on the other stream, and exits with
// `code`. Neither text may hold a single quote, which is what it is quoted in.
func stub(t *testing.T, dir, name, stdout, stderr string, code int) {
	t.Helper()
	script := "#!/bin/sh\n"
	if stdout != "" {
		script += "printf '%s\\n' '" + stdout + "'\n"
	}
	if stderr != "" {
		script += "printf '%s\\n' '" + stderr + "' >&2\n"
	}
	script += "exit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil { //nolint:gosec // a command has to be executable
		t.Fatal(err)
	}
}

// fixtureEnv is this process's environment without the variables that tell
// git which repository it is in.
//
// git hands its location to what it starts: GIT_DIR and GIT_WORK_TREE to a
// hook or a `rebase --exec` command run from a linked worktree, GIT_INDEX_FILE
// to a pre-commit hook. Each one overrides `-C` and the directory a command
// runs in, so a fixture built with them still set would be built in the
// repository the suite was started from, and the recipe under test would read
// that repository too. The names are the ones `git rev-parse --local-env-vars`
// prints, with the command line configuration git passes down beside them.
func fixtureEnv() []string {
	drop := map[string]bool{
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_CONFIG": true, "GIT_CONFIG_PARAMETERS": true,
		"GIT_CONFIG_COUNT": true, "GIT_OBJECT_DIRECTORY": true, "GIT_DIR": true, "GIT_WORK_TREE": true,
		"GIT_IMPLICIT_WORK_TREE": true, "GIT_GRAFT_FILE": true, "GIT_INDEX_FILE": true,
		"GIT_NO_REPLACE_OBJECTS": true, "GIT_REPLACE_REF_BASE": true, "GIT_PREFIX": true,
		"GIT_SHALLOW_FILE": true, "GIT_COMMON_DIR": true,
	}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if drop[name] || strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// runRecipe runs a recipe with `bin` first on PATH and returns what it printed
// and whether it exited zero.
func runRecipe(t *testing.T, script, bin, dir string) (string, bool) {
	t.Helper()
	cmd := exec.Command("bash", script)
	cmd.Dir = dir
	cmd.Env = append(fixtureEnv(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	var exited *exec.ExitError
	if err != nil && !errors.As(err, &exited) {
		t.Fatalf("the recipe could not be run at all: %v\n%s", err, out)
	}
	return string(out), err == nil
}

// gofmt exits non-zero on a file it cannot parse and lists nothing for it, so
// an empty list from a gofmt that had stopped read as a formatted tree. CI's
// Format step runs under `bash -e` and stops on the same failure, which made
// this the one place the two disagreed: a syntax error in a file the local
// machine never compiles was green here and red there.
func TestAFormatterThatFailedIsNotAFormattedTree(t *testing.T) {
	script := recipeScript(t, "fmt-check")
	bin := t.TempDir()
	stub(t, bin, "gofmt", "", "engine/internal/secrets/keyring_windows.go:12:1: expected declaration", 2)

	out, ok := runRecipe(t, script, bin, t.TempDir())
	if ok {
		t.Fatalf("a gofmt that exited 2 was reported as a formatted tree:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "formatted" {
			t.Errorf("it printed the passing word after gofmt failed:\n%s", out)
		}
	}
}

// The other two answers, so the refusal above is not a recipe that refuses
// everything.
func TestTheFormatCheckStillTellsFormattedFromNot(t *testing.T) {
	script := recipeScript(t, "fmt-check")

	clean := t.TempDir()
	stub(t, clean, "gofmt", "", "", 0)
	if out, ok := runRecipe(t, script, clean, t.TempDir()); !ok || !strings.Contains(out, "formatted") {
		t.Errorf("a gofmt that listed nothing and exited 0 was refused:\n%s", out)
	}

	dirty := t.TempDir()
	stub(t, dirty, "gofmt", "engine/internal/cli/root.go", "", 0)
	out, ok := runRecipe(t, script, dirty, t.TempDir())
	if ok {
		t.Fatalf("a tree with an unformatted file passed:\n%s", out)
	}
	if !strings.Contains(out, "engine/internal/cli/root.go") {
		t.Errorf("the refusal does not name the file that is not formatted:\n%s", out)
	}
}

// history builds a repository with one commit per message, oldest first, and
// returns its directory and the commits' shas in the same order.
//
// Nothing outside the fixture decides what it holds: no configuration but its
// own, a fixed author and a fixed date, so a signing key or an identity on the
// machine running the suite cannot change a commit this test then reads.
func history(t *testing.T, messages ...string) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(fixtureEnv(),
			"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=A Contributor", "GIT_AUTHOR_EMAIL=contributor@example.invalid",
			"GIT_COMMITTER_NAME=A Contributor", "GIT_COMMITTER_EMAIL=contributor@example.invalid",
			"GIT_AUTHOR_DATE=2026-09-02T13:16:00Z", "GIT_COMMITTER_DATE=2026-09-02T13:16:00Z")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	var shas []string
	for _, message := range messages {
		git("commit", "-q", "--allow-empty", "-m", message)
		shas = append(shas, git("rev-parse", "HEAD"))
	}
	return dir, shas
}

// recorder writes a command of this name into dir that records the arguments
// it was run with, one to a line, and exits zero. It returns where they land.
func recorder(t *testing.T, dir, name string) string {
	t.Helper()
	record := filepath.Join(t.TempDir(), name+".args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + record + "'\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil { //nolint:gosec // a command has to be executable
		t.Fatal(err)
	}
	return record
}

// commitsIn is what a range names in a repository, which is what the check the
// recipe hands the range to will read.
func commitsIn(t *testing.T, dir, rang string) []string {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "rev-list", "--no-merges", rang)
	cmd.Env = fixtureEnv()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the range %q the recipe chose is one git cannot list: %v", rang, err)
	}
	return strings.Fields(string(out))
}

// rangeHandedOn runs the attribution recipe in a repository and returns the
// range it gave the check, with what the recipe printed.
func rangeHandedOn(t *testing.T, dir string) (string, string) {
	t.Helper()
	bin := t.TempDir()
	record := recorder(t, bin, "go")
	out, ok := runRecipe(t, recipeScript(t, "attribution"), bin, dir)
	if !ok {
		t.Fatalf("the recipe failed before it reached the check:\n%s", out)
	}
	args, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("the recipe never ran the check: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(args)), "\n")
	if len(lines) < 2 || lines[len(lines)-2] != "-check-attribution" {
		t.Fatalf("the recipe no longer ends in -check-attribution <range>, so this test "+
			"cannot tell which commits it reads: %q", lines)
	}
	return lines[len(lines)-1], out
}

// A clone that has no origin/main, one branch fetched alone for instance, was
// told "this checks HEAD alone" and was then handed a range from HEAD to
// itself, which holds no commit. The check read nothing and printed ok.
func TestWithoutOriginMainTheAttributionCheckStillReadsHead(t *testing.T) {
	dir, shas := history(t, "the first commit", "the newest commit")

	rang, out := rangeHandedOn(t, dir)
	if !strings.Contains(out, "checks HEAD alone") {
		t.Fatalf("the recipe did not take the path this test is about:\n%s", out)
	}
	got := commitsIn(t, dir, rang)
	if len(got) != 1 || got[0] != shas[1] {
		t.Errorf("the recipe said it checks HEAD alone and handed on %q, which names %d commit(s) %v, want HEAD %s",
			rang, len(got), got, shas[1])
	}
}

// The path that was already right, so the test above is not satisfied by a
// recipe that reads HEAD whatever it is asked.
func TestWithOriginMainTheAttributionCheckReadsWhatTheBranchAdds(t *testing.T) {
	dir, shas := history(t, "what main has", "the first the branch adds", "the second the branch adds")
	update := exec.Command("git", "-C", dir, "update-ref", "refs/remotes/origin/main", shas[0])
	update.Env = fixtureEnv()
	if out, err := update.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	rang, _ := rangeHandedOn(t, dir)
	got := commitsIn(t, dir, rang)
	if len(got) != 2 || got[0] != shas[2] || got[1] != shas[1] {
		t.Errorf("the range %q names %v, want the two commits the branch adds: %v", rang, got, shas[1:])
	}
}

// A suite started from a hook, or from `rebase --exec` in a linked worktree,
// has GIT_DIR pointing at the repository it was started from. The fixtures
// and the recipe stay in their own temporary repository all the same, and the
// one the suite was started from is left as it was.
func TestTheAttributionFixturesStayInTheirOwnRepository(t *testing.T) {
	outer, _ := history(t, "the repository the suite was started from")
	head := func() string {
		cmd := exec.Command("git", "-C", outer, "rev-list", "--all")
		cmd.Env = fixtureEnv()
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	before := head()
	t.Setenv("GIT_DIR", filepath.Join(outer, ".git"))
	t.Setenv("GIT_WORK_TREE", outer)

	dir, shas := history(t, "what main has", "the first the branch adds")
	update := exec.Command("git", "-C", dir, "update-ref", "refs/remotes/origin/main", shas[0])
	update.Env = fixtureEnv()
	if out, err := update.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rang, _ := rangeHandedOn(t, dir)
	if got := commitsIn(t, dir, rang); len(got) != 1 || got[0] != shas[1] {
		t.Errorf("the range %q names %v, want the one commit the fixture branch adds %s", rang, got, shas[1])
	}
	if after := head(); after != before {
		t.Errorf("the repository named by GIT_DIR gained commits from the fixtures:\nbefore %s\nafter  %s", before, after)
	}
}

// tool writes a command of this name into dir with a shell body of its own, for
// the stand-ins that have to behave rather than only answer.
func tool(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil { //nolint:gosec // a command has to be executable
		t.Fatal(err)
	}
}

// typecheckTree lays out the tree the typecheck recipe walks: www as the one
// project it compiles itself, and every project it names as checked by another
// gate, each of which it refuses to run without.
//
// The stand-ins are the two facts the recipe has to get in the right order.
// tsc does not compile www without lib/cms-snapshot.generated.json, which git
// ignores, and the script that writes it puts it beside its own directory
// whatever directory it is started from. Both were watched on the real tree:
// four TS2307 errors without the file and a clean tsc with it.
func typecheckTree(t *testing.T) (dir, bin string) {
	t.Helper()
	dir, bin = t.TempDir(), t.TempDir()
	for _, path := range []string{
		"www/tsconfig.json", "www/package-lock.json", "www/scripts/cms-snapshot.mjs",
		"console/tsconfig.json", "docs/tsconfig.json", "examples/next-app/tsconfig.json",
		"ee/web/audit/tsconfig.json", "ee/web/features/tsconfig.json", "ee/web/rbac/tsconfig.json",
		"ee/web/record/tsconfig.json", "ee/web/scim/tsconfig.json", "ee/web/sso/tsconfig.json",
	} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stub(t, bin, "go", "", "", 0)
	stub(t, bin, "npm", "", "", 0)
	tool(t, bin, "npx", `case "$*" in
  *www/tsconfig.json*)
    if [ ! -f www/lib/cms-snapshot.generated.json ]; then
      echo "www/lib/seo.ts(5,22): error TS2307: Cannot find module ./cms-snapshot.generated.json"
      exit 2
    fi ;;
esac
exit 0
`)
	tool(t, bin, "node", `[ -f "$1" ] || { echo "Cannot find module $1" >&2; exit 1; }
out="$(dirname "$1")/../lib"
mkdir -p "$out" && echo "{}" > "$out/cms-snapshot.generated.json"
`)
	return dir, bin
}

// A fresh clone has no snapshot, and the recipe ran tsc on www without writing
// one: red on a module that was never going to be there, in the recipe somebody
// runs to check an edit to TypeScript.
func TestTypecheckWritesTheSnapshotWwwImportsBeforeCompilingWww(t *testing.T) {
	dir, bin := typecheckTree(t)

	out, ok := runRecipe(t, recipeScript(t, "typecheck"), bin, dir)
	if !ok {
		t.Fatalf("a tree with no snapshot yet failed its typecheck:\n%s", out)
	}
	if !strings.Contains(out, "typecheck: 1 projects typechecked, 9 checked by another gate") {
		t.Errorf("the recipe passed without compiling www and excusing the other nine:\n%s", out)
	}
}

// The snapshot is written every time, so a script that failed must stop the
// recipe. Carrying on would compile www against whatever an earlier build left
// behind and call that a check of this tree.
func TestTypecheckDoesNotCompileWwwAgainstASnapshotItFailedToWrite(t *testing.T) {
	dir, bin := typecheckTree(t)
	stale := filepath.Join(dir, "www", "lib", "cms-snapshot.generated.json")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "www", "scripts", "cms-snapshot.mjs")); err != nil {
		t.Fatal(err)
	}

	out, ok := runRecipe(t, recipeScript(t, "typecheck"), bin, dir)
	if ok {
		t.Fatalf("the snapshot could not be written and the typecheck passed against the old one:\n%s", out)
	}
}
