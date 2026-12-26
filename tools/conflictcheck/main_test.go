package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Each of these is one assertion in its own function rather than a table with
// stacked requires, because a helper that stops at the first failure hides
// every assertion after it, and an assertion that can never be seen going red
// is not an assertion.

func TestTheThreeMarkersGitWrites(t *testing.T) {
	for _, line := range []string{
		"<<<<<<< HEAD",
		"<<<<<<< ours",
		"||||||| merged common ancestors",
		">>>>>>> 406000d0 (enterprise: a way to ask, a way to read it, and a first operator)",
		"=======",
	} {
		if !isMarker(line) {
			t.Errorf("did not recognise a marker git writes: %q", line)
		}
	}
}

// The reason `=======` is matched exactly and the others by prefix. Every line
// here appears in this repository's own documentation, and calling any of them
// a conflict would make the gate one somebody turns off.
func TestPunctuationThatIsNotAConflict(t *testing.T) {
	for _, line := range []string{
		"=========",                      // a rule under a heading
		"======",                         // six, one short
		"| --- | --- |",                  // a table separator
		"<<<<<<<",                        // seven angle brackets and no space
		">>>>>>>",                        // the same, closing
		"    <<<<<<< HEAD",               // indented, so inside a code fence
		"Setext heading",                 //
		"=== a shell script section ===", //
	} {
		if isMarker(line) {
			t.Errorf("called ordinary text a conflict marker: %q", line)
		}
	}
}

// An exemption with no reason is refused. A row that says only a path cannot be
// told apart from somebody silencing a finding they did not understand.
func TestAnExemptionWithNoReasonIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/exemptions.tsv"
	if err := writeFile(path, "docs/merging.md\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := readExemptions(path); err == nil {
		t.Fatal("a row with no reason was accepted")
	}
}

func TestAnExemptionWhoseReasonIsOnlyWhitespaceIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/exemptions.tsv"
	if err := writeFile(path, "docs/merging.md\t   \n"); err != nil {
		t.Fatal(err)
	}
	if _, err := readExemptions(path); err == nil {
		t.Fatal("a row whose reason is whitespace was accepted")
	}
}

func TestAnExemptionWithAReasonIsRead(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/exemptions.tsv"
	body := "# a comment\n\ndocs/merging.md\tthis page teaches somebody to resolve one, so it quotes the markers\n"
	if err := writeFile(path, body); err != nil {
		t.Fatal(err)
	}
	got, err := readExemptions(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["docs/merging.md"] == "" {
		t.Fatalf("expected one row with a reason, got %v", got)
	}
}

// A missing file is not an error, and that is the honest state today: nothing
// in this repository needs exempting, so the file does not exist.
func TestAMissingExemptionFileIsNotAnError(t *testing.T) {
	got, err := readExemptions(t.TempDir() + "/absent.tsv")
	if err != nil {
		t.Fatalf("a missing exemption file was an error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no rows, got %v", got)
	}
}

func writeFile(path, body string) error {
	return osWriteFile(path, []byte(body), 0o644)
}

// runOn names the tree the test binary checks when it is started as the
// command rather than as the suite. main decides with os.Exit, and the exit
// code is all the justfile and CI read, so the tests below run the command the
// way they do, in a process of its own.
const runOn = "CONFLICTCHECK_TEST_ROOT"

func TestMain(m *testing.M) {
	if root, ok := os.LookupEnv(runOn); ok {
		os.Args = []string{"conflictcheck", root}
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// isolated is the environment every git in these tests runs with, the
// fixture's and the command's alike. No GIT_ variable is inherited: a
// GIT_INDEX_FILE or GIT_DIR left over from whatever started the suite sends
// `git add` in a fixture to that repository's index instead, and would stage
// a conflict block there. The machine's git configuration is left out too, so
// nothing but the fixture decides how its git behaves.
func isolated() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = isolated()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// tree writes a fixture. The markers in these tests are always inside a
// string on a line that starts with something else, because a marker at the
// start of a line of this file is a marker this tool finds in its own test.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const unfinished = "| a | b |\n<<<<<<< HEAD\n| ours |\n=======\n| theirs |\n>>>>>>> 406000d0\n"

// checked is what one run of the command did.
type checked struct {
	code int
	out  string
	// markers counts the markers reported, by the path they were reported in.
	markers map[string]int
}

func check(t *testing.T, root string) checked {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(isolated(), runOn+"="+root)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("the command did not run: %v\n%s", err, out)
	}
	res := checked{code: cmd.ProcessState.ExitCode(), out: string(out), markers: map[string]int{}}
	for _, line := range strings.Split(res.out, "\n") {
		where, ok := strings.CutSuffix(line, " carries a merge conflict marker")
		if !ok {
			continue
		}
		if colon := strings.LastIndexByte(where, ':'); colon > 0 {
			res.markers[where[:colon]]++
		}
	}
	return res
}

// The hole, on the paths it was found on. tools/coverage holds the thresholds
// a gate enforces, web/packages/db/bin holds the staging seeder, and
// engine/internal/coverage holds most of its files in directories below the
// name. All are tracked, and `coverage` and `bin` in skipDirs matched them at
// any depth. The build output of the same names at the root and an installed
// dependency are not this repository's source, and a file in an ordinary
// directory git has not been told about yet still is: every one of them
// carries a marker here so that what was and was not read shows.
func TestADirectoryGitTracksIsReadWhateverItIsCalled(t *testing.T) {
	root := tree(t, map[string]string{
		"readme.md":                                    "nothing here\n",
		"tools/coverage/thresholds.yaml":               unfinished,
		"web/packages/db/bin/seed-staging.ts":          unfinished,
		"engine/internal/coverage/testdata/report.txt": unfinished,
		"coverage/lcov.info":                           unfinished,
		"bin/notes.txt":                                unfinished,
		"web/node_modules/pkg/readme.md":               unfinished,
		"drafts/notes.md":                              unfinished,
	})
	git(t, root, "init", "-q")
	git(t, root, "add", "-f", "--", "readme.md", "tools/coverage/thresholds.yaml",
		"web/packages/db/bin/seed-staging.ts", "engine/internal/coverage/testdata/report.txt")

	res := check(t, root)
	want := map[string]int{
		"tools/coverage/thresholds.yaml":               3,
		"web/packages/db/bin/seed-staging.ts":          3,
		"engine/internal/coverage/testdata/report.txt": 3,
		"drafts/notes.md":                              3,
	}
	if res.code != 1 || len(res.markers) != len(want) {
		t.Fatalf("exit %d with markers in %v, want exit 1 with the 3 markers in each of %v\n%s",
			res.code, res.markers, want, res.out)
	}
	for path, n := range want {
		if res.markers[path] != n {
			t.Errorf("%s: %d markers reported, want %d\n%s", path, res.markers[path], n, res.out)
		}
	}
}

// The other direction. Build output named coverage and bin, and an installed
// dependency, are still not read in a checkout, so a tree whose tracked source
// is clean passes whatever they hold.
func TestACheckoutWhoseSourceIsCleanPassesOverItsBuildOutput(t *testing.T) {
	root := tree(t, map[string]string{
		"readme.md":                      "nothing here\n",
		"tools/coverage/thresholds.yaml": "packages: {}\n",
		"coverage/lcov.info":             unfinished,
		"bin/notes.txt":                  unfinished,
		"web/node_modules/pkg/readme.md": unfinished,
	})
	git(t, root, "init", "-q")
	git(t, root, "add", "-f", "--", "readme.md", "tools/coverage/thresholds.yaml")

	res := check(t, root)
	if res.code != 0 || !strings.Contains(res.out, "conflictcheck: 2 files, no unresolved merge") {
		t.Fatalf("exit %d, want 0 having read the 2 tracked files and nothing else\n%s", res.code, res.out)
	}
}

// Inside a checkout the index is what tells source from build output. A
// checkout whose index cannot be read is one where that question went unasked,
// and falling back to the names would report a clean tree from the one
// machine where git is broken. This tree is otherwise one the names pass.
func TestAnIndexGitCannotReadIsNotACleanTree(t *testing.T) {
	root := tree(t, map[string]string{
		"readme.md":         "nothing here\n",
		"coverage/notes.md": unfinished,
	})
	git(t, root, "init", "-q")
	git(t, root, "add", "--", "readme.md")
	if err := os.WriteFile(filepath.Join(root, ".git", "index"), []byte("not an index\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := check(t, root)
	if res.code != 1 || !strings.Contains(res.out, "git could not list the files it tracks") ||
		strings.Contains(res.out, "no unresolved merge") {
		t.Fatalf("exit %d, want 1 naming the index it could not read\n%s", res.code, res.out)
	}
}

// The same refusal for a linked worktree whose repository has gone, where
// .git is a file pointing at a directory that no longer exists.
func TestAWorktreeWhoseRepositoryIsGoneIsNotACleanTree(t *testing.T) {
	root := tree(t, map[string]string{
		"readme.md":         "nothing here\n",
		"coverage/notes.md": unfinished,
		".git":              "gitdir: " + filepath.Join(t.TempDir(), "does-not-exist") + "\n",
	})

	res := check(t, root)
	if res.code != 1 || !strings.Contains(res.out, "git could not list the files it tracks") ||
		strings.Contains(res.out, "no unresolved merge") {
		t.Fatalf("exit %d, want 1 naming the index it could not read\n%s", res.code, res.out)
	}
}

// Outside any checkout there is no index to ask and the names decide alone,
// as they did before git was asked at all.
func TestATreeOutsideACheckoutIsReadByTheNames(t *testing.T) {
	root := tree(t, map[string]string{
		"readme.md":         "nothing here\n",
		"docs/page.md":      "Heading\n=========\n",
		"coverage/notes.md": unfinished,
	})

	res := check(t, root)
	if res.code != 0 || !strings.Contains(res.out, "conflictcheck: 2 files, no unresolved merge") {
		t.Fatalf("exit %d, want 0 having read the 2 files outside coverage\n%s", res.code, res.out)
	}
}

// The folder the command is given is read whatever it is called: the names
// skip directories below it, never the root itself. A checkout that sits in a
// folder named coverage, and a tracked folder named bin passed on its own,
// are both read.
func TestTheFolderItIsGivenIsReadWhateverItIsCalled(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "coverage")
	if err := os.MkdirAll(filepath.Join(repo, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"thresholds.yaml", "bin/run.sh"} {
		if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(name)), []byte(unfinished), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(t, repo, "init", "-q")
	git(t, repo, "add", "-f", "--", "thresholds.yaml", "bin/run.sh")

	for root, want := range map[string]string{
		repo:                       "thresholds.yaml",
		filepath.Join(repo, "bin"): "run.sh",
	} {
		res := check(t, root)
		if res.code != 1 || res.markers[want] != 3 {
			t.Errorf("%s: exit %d with markers in %v, want exit 1 with 3 markers in %s\n%s",
				root, res.code, res.markers, want, res.out)
		}
	}
}
