package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// The planted key is put together here, so this file does not hold one.
const plantedSecret = "a1B2c3D4a1B2c3D4a1B2c3D4a1B2c3D4a1B2c3D4"

// ciOn runs the real af ci on a repository with these files, and returns its
// exit code, its report, the report as data, and what it printed.
func ciOn(t *testing.T, files map[string]string) (int, string, report.Run, string) {
	t.Helper()
	return ciFor(t, files, nil)
}

func ciFor(t *testing.T, files, env map[string]string) (int, string, report.Run, string) {
	t.Helper()
	return ciOnBranch(t, "main", files, func(string) map[string]string { return env })
}

// ciOnBranch asks for the environment once the repository is there, because the
// event of a pull request names the commit that is checked out.
func ciOnBranch(
	t *testing.T, branch string, files map[string]string, event func(dir string) map[string]string,
) (int, string, report.Run, string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	}
	for _, args := range [][]string{{"init", "-q", "-b", branch}, {"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "one"}} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	env := event(dir)
	md, js := filepath.Join(t.TempDir(), "report.md"), filepath.Join(t.TempDir(), "report.json")
	var stdout, stderr bytes.Buffer
	// Long, because the image build of a machine that builds ten others took three
	// minutes, and the run then ended for a reason that is not the test's.
	code := Execute(context.Background(), []string{"ci", "--timeout", "6m", "--report", md, "--report-json", js}, Options{
		Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(""),
		Getenv: func(k string) string { return env[k] }, Clock: clock.New(), WorkDir: dir,
	})
	printed := stdout.String() + stderr.String()
	body, err := os.ReadFile(md)
	require.NoError(t, err, "no report was written: %s", printed)
	raw, err := os.ReadFile(js)
	require.NoError(t, err)
	var run report.Run
	require.NoError(t, json.Unmarshal(raw, &run))
	if strings.Contains(printed+string(body)+string(raw), plantedSecret[:16]) {
		t.Fatal("the key is in what af ci printed or wrote")
	}
	return code, string(body), run, printed
}

func leaked(run report.Run) []string {
	var out []string
	for _, f := range run.Findings {
		if f.Rule == "security.secret_exposure.in_repository" {
			out = append(out, f.Where)
		}
	}
	return out
}

// A service that cannot start: its image fails to build where there is a
// container runtime, and there is nothing to build it with where there is not.
var brokenService = map[string]string{
	"Dockerfile": "FROM scratch\nCOPY not-there /\n",
	"antifailure.yaml": `version: 1
name: shop
services:
  - name: web
    kind: web
    build:
      dockerfile: Dockerfile
    port: 3000
`,
}

func with(files map[string]string, name, body string) map[string]string {
	out := map[string]string{name: body}
	for k, v := range files {
		out[k] = v
	}
	return out
}

// The whole of what this check promises when nothing else can run: the key and
// the reason the environment stopped are both in the report, once each, and the
// exit code is the key's.
func TestCI_ALeakedKeyIsReportedWhenTheEnvironmentCannotStart(t *testing.T) {
	code, _, run, printed := ciOn(t, brokenService)
	require.NotEmpty(t, run.Stopped, "the control has to be a run whose environment did not start")
	require.Empty(t, leaked(run))
	require.NotZero(t, code)
	require.NotEqual(t, int(aferrors.ExitVerification), code, "without a key the exit is the environment's own")
	require.Contains(t, printed, run.Stopped, "what stopped it, whole")

	code, md, run, printed := ciOn(t, with(brokenService, "old.env", "A=1\nTOKEN=gh"+"p_"+plantedSecret+"\n"))
	require.NotEmpty(t, run.Stopped)
	require.Equal(t, []string{"old.env:2"}, leaked(run))
	require.Equal(t, int(aferrors.ExitVerification), code)
	require.Contains(t, md, "A live key is written in a file in the repository.")
	require.Contains(t, md, "old.env:2")
	require.Contains(t, md, "The app copy did not start.")
	require.Contains(t, printed, run.Stopped, "the reason the environment stopped is still printed")
}

// The code reviewer is not shown a file made to hold secrets, because this check reads
// it. So it has to, when the change brings such a file.
func TestCI_AKeyInAFileMadeToHoldSecretsIsFoundInAChange(t *testing.T) {
	dir := t.TempDir()
	for _, step := range []struct{ name, body string }{
		{"antifailure.yaml", "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n"},
		{".env.production", "A=1\nTOKEN=gh" + "p_" + plantedSecret + "\n"},
	} {
		if step.name == "antifailure.yaml" {
			out, err := exec.Command("git", "-C", dir, "init", "-q", "-b", "main").CombinedOutput()
			require.NoError(t, err, string(out))
		} else {
			out, err := exec.Command("git", "-C", dir, "checkout", "-qb", "change").CombinedOutput()
			require.NoError(t, err, string(out))
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, step.name), []byte(step.body), 0o600))
		for _, args := range [][]string{{"add", "-A"}, {"commit", "-qm", step.name}} {
			out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
			require.NoError(t, err, string(out))
		}
	}
	js := filepath.Join(t.TempDir(), "report.json")
	var out bytes.Buffer
	code := Execute(context.Background(), []string{"ci", "--report-json", js}, Options{
		Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
		Getenv: func(k string) string { return map[string]string{"GITHUB_BASE_REF": "main"}[k] },
		Clock:  clock.New(), WorkDir: dir,
	})
	raw, err := os.ReadFile(js)
	require.NoError(t, err, out.String())
	var run report.Run
	require.NoError(t, json.Unmarshal(raw, &run))
	require.Equal(t, []string{".env.production:2"}, leaked(run))
	require.Equal(t, int(aferrors.ExitVerification), code)
}

// Which files a change touches is read from git, on a real branch: a mark in one
// of them is a warning that somebody has to look at, and one anywhere else is a
// note.
func TestCI_OnlyAMarkInATouchedFileIsAWarning(t *testing.T) {
	const manifest = "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n"
	const mark = " # antifailure: test key\n"
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	commit := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
		git("add", "-A")
		git("commit", "-qm", name)
	}
	git("init", "-q", "-b", "main")
	commit("antifailure.yaml", manifest)
	// Git quotes a name like this one wherever it can.
	odd := "\u00fc \"a\"\t.env"
	shown := strconv.Quote(odd)
	if runtime.GOOS == "windows" {
		// Windows has no file with a quote or a tab in its name.
		odd, shown = "\u00fc a.env", "\u00fc a.env"
	}
	commit("old.env", "gh"+"p_"+plantedSecret+mark)
	commit(odd, "gh"+"p_"+plantedSecret+mark)
	git("checkout", "-qb", "change")
	commit("other.txt", "x\n")

	ci := func() (int, report.Run) {
		t.Helper()
		js := filepath.Join(t.TempDir(), "report.json")
		var out bytes.Buffer
		code := Execute(context.Background(), []string{"ci", "--report-json", js}, Options{
			Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
			Getenv: func(k string) string { return map[string]string{"GITHUB_BASE_REF": "main"}[k] },
			Clock:  clock.New(), WorkDir: dir,
		})
		raw, err := os.ReadFile(js)
		require.NoError(t, err, out.String())
		var run report.Run
		require.NoError(t, json.Unmarshal(raw, &run))
		return code, run
	}
	marked := func(run report.Run) []string {
		var out []string
		for _, f := range run.Findings {
			if f.Rule == "security.secret_exposure.marked_as_test" {
				out = append(out, f.Where)
			}
		}
		return out
	}

	code, run := ci()
	require.Zero(t, code)
	require.Empty(t, leaked(run))
	require.Empty(t, marked(run), "the change touches neither file")
	require.Contains(t, run.Notes, "Keys marked as made up for a test: 2, at old.env:1, a file with an unusual name:1.")

	commit("new.env", "A=1\ngh"+"p_"+plantedSecret+mark)
	code, run = ci()
	require.Zero(t, code, "a mark is a warning, not a failure")
	require.Empty(t, leaked(run))
	require.Equal(t, []string{"new.env:2"}, marked(run))

	git("reset", "-q", "--hard", "main")
	git("config", "diff.renames", "true")
	git("mv", "old.env", "moved.env")
	git("commit", "-qm", "rename")
	_, run = ci()
	require.Equal(t, []string{"moved.env:1"}, marked(run), "a renamed file is touched under its new name")
	git("reset", "-q", "--hard", "main")

	commit(odd, "gh"+"p_"+plantedSecret+mark+"\n")
	_, run = ci()
	require.Equal(t, []string{shown + ":1"}, marked(run))

	// A submodule that moved is one line in the list, and any file can be in it.
	git("reset", "-q", "--hard", "main")
	git("config", "diff.ignoreSubmodules", "all")
	git("update-index", "--add", "--cacheinfo", "160000,0123456789012345678901234567890123456789,lib")
	git("commit", "-qm", "submodule")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "lib"), 0o750))
	_, run = ci()
	for _, f := range run.Findings {
		if f.Rule == "security.secret_exposure.marked_as_test" {
			require.Equal(t, 2, f.Count, "every marked key")
		}
	}
	require.Len(t, marked(run), 1)

	_, err := touchedFiles(context.Background(), &Env{WorkDir: dir, Getenv: func(string) string { return "" }}, "no-such-branch")
	require.ErrorContains(t, err, "git could not compare no-such-branch with main")
}

// A key that was in a test before a pull request is a warning. Everywhere else "not
// touched" can be said of a key that has just come in, and it fails.
func TestCI_AnOldKeyInATestIsAWarningOnlyInAPullRequestIntoTheDefaultBranch(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	write := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	}
	commit := func(name, body string) string {
		t.Helper()
		write(name, body)
		git("add", "-A")
		git("commit", "-qm", name)
		return git("rev-parse", "HEAD")
	}
	events := t.TempDir()
	into := func(ref, sha string) map[string]string {
		t.Helper()
		event := filepath.Join(events, "event.json")
		require.NoError(t, os.WriteFile(event, []byte(`{"action":"opened","number":7,
		  "repository":{"full_name":"acme/shop","default_branch":"main"},"pull_request":{"number":7,"labels":[],
		  "head":{"sha":"`+git("rev-parse", "HEAD")+`","ref":"change","repo":{"full_name":"acme/shop"}},
		  "base":{"ref":"`+ref+`","sha":"`+sha+`","repo":{"full_name":"acme/shop"}}}}`), 0o600))
		env := prEnv(event)
		env["GITHUB_BASE_REF"] = ref
		return env
	}
	rules := func(env map[string]string) map[string]report.Level {
		t.Helper()
		js := filepath.Join(t.TempDir(), "report.json")
		var out bytes.Buffer
		Execute(context.Background(), []string{"ci", "--report-json", js}, Options{
			Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
			Getenv: func(k string) string { return env[k] }, Clock: clock.New(), WorkDir: dir,
		})
		raw, err := os.ReadFile(js)
		require.NoError(t, err, out.String())
		var run report.Run
		require.NoError(t, json.Unmarshal(raw, &run))
		got := map[string]report.Level{}
		for _, f := range run.Findings {
			if strings.HasPrefix(f.Rule, "security.secret_exposure.") {
				got[f.Where] = f.Level
			}
		}
		return got
	}
	const key = "gh" + "p_" + plantedSecret
	fails := map[string]report.Level{"old_test.go:1": report.LevelFail}
	warns := map[string]report.Level{"old_test.go:1": report.LevelWarn}

	git("init", "-q", "-b", "main")
	before := commit("antifailure.yaml", "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n")
	main := commit("old_test.go", key)
	require.Equal(t, fails, rules(nil), "no pull request")
	require.Equal(t, fails, rules(map[string]string{"GITHUB_BASE_REF": "main"}), "somebody set the variable on the main branch")
	require.Equal(t, fails, rules(into("main", main)), "no commit of its own")
	require.Equal(t, fails, rules(into("main", before)), "the pull request brings the key")

	git("checkout", "-qb", "change")
	commit("other.go", "package x\n")
	require.Equal(t, warns, rules(into("main", main)))
	require.Equal(t, fails, rules(into("own", main)), "it can be pointed at main afterwards, and the result stays")
	require.Equal(t, fails, rules(into("main", strings.Repeat("0", 40))), "the commit is not here")

	// The key came with the change, and a tag called origin/main stands after it.
	git("tag", "origin/main", main)
	require.Equal(t, fails, rules(into("main", before)), "a tag is not the branch")

	write("old_test.go", key+"\n")
	require.Equal(t, fails, rules(into("main", main)), "changed on disk, which is what was searched")
	git("checkout", "-q", "old_test.go")
	commit("new_test.go", key)
	require.Equal(t, map[string]report.Level{"old_test.go:1": report.LevelWarn, "new_test.go:1": report.LevelFail}, rules(into("main", main)))

	// The default branch has deleted the key since. A branch that was merged into it,
	// and merges it back without that, brings the key back in.
	git("reset", "-q", "--hard", main)
	git("checkout", "-q", "main")
	git("rm", "-q", "old_test.go")
	git("commit", "-qm", "gone")
	gone := git("rev-parse", "HEAD")
	git("checkout", "-q", "change")
	// Newer than the deletion, so that git names it first.
	t.Setenv("GIT_COMMITTER_DATE", "2030-01-01T00:00:00Z")
	own := commit("other.go", "package x\n")
	git("merge", "-q", "-s", "ours", "-m", "back", gone)
	git("checkout", "-q", "main")
	git("merge", "-q", "--no-ff", "-m", "in", own)
	tip := git("rev-parse", "HEAD")
	git("checkout", "-q", "change")
	require.Len(t, strings.Fields(git("merge-base", "--all", tip, "HEAD")), 2, "otherwise it shows nothing")
	require.Equal(t, fails, rules(into("main", tip)), "it depends on which commit is counted from")
}

// A server that is there for tests often has a private key in its settings. Nothing in
// that key says whether it is used, and it used to stop every change, a harmless one as well.
func TestAfTest_APrivateKeyThatWasThereBeforeIsAWarning(t *testing.T) {
	const manifest = "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n"
	key := "-----BEGIN " + "PRIVATE KEY-----\n" + strings.Repeat(plantedSecret, 4) + "\n-----END " + "PRIVATE KEY-----\n"
	base := map[string]string{"antifailure.yaml": manifest, "lib.js": "x\n", "oidc/settings.pem": key, "README.md": "# r\n"}
	ci := map[string]string{"CI": "true"}
	for name, c := range map[string]struct {
		change map[string]*string
		env    map[string]string
		ready  bool
		onMain bool
	}{
		"another file changed":      {map[string]*string{"lib.js": to("y\n")}, nil, true, false},
		"the key's file changed":    {map[string]*string{"oidc/settings.pem": to(key + "\n")}, nil, false, false},
		"the change brings a key":   {map[string]*string{"new.pem": to(key)}, nil, false, false},
		"in CI, of no pull request": {map[string]*string{"lib.js": to("y\n")}, ci, false, false},
		"committed to main itself":  {map[string]*string{"new.pem": to(key)}, nil, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := changedRepo(t, base, c.change)
			if c.onMain {
				out, err := exec.Command("git", "-C", dir, "checkout", "-q", "-B", "main").CombinedOutput()
				require.NoError(t, err, string(out))
			}
			var out bytes.Buffer
			Execute(context.Background(), []string{"test"}, Options{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
				Getenv: func(k string) string {
					if k == "PATH" {
						return os.Getenv(k)
					}
					return c.env[k]
				}, Clock: clock.New(), WorkDir: dir})
			printed := unwrapped(out.String())
			require.NotContains(t, printed, plantedSecret)
			if c.ready {
				require.Contains(t, printed, "Ready to merge")
				require.Contains(t, printed, "warn A private key is written in a file that this change does not touch.")
				return
			}
			require.Contains(t, printed, "Not ready to merge")
			require.Contains(t, printed, "fail A live key is written in a file in the repository.")
		})
	}
}

// Whoever opens a pull request can push a tag with the name of its branch. At the
// base, it made the change look empty, and the mark on a real key was believed.
func TestCI_ATagLikeTheBranchHidesNoMarkedKey(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	commit := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
		git("add", "-A")
		git("commit", "-qm", name)
	}
	git("init", "-q", "-b", "main")
	commit("antifailure.yaml", "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n")
	git("tag", "change")
	// A job for a pull request has a commit checked out, and no branch.
	git("checkout", "-q", "--detach")
	commit("new.env", "gh"+"p_"+plantedSecret+" # antifailure: test key\n")

	js := filepath.Join(t.TempDir(), "report.json")
	var out bytes.Buffer
	Execute(context.Background(), []string{"ci", "--branch", "change", "--report-json", js}, Options{
		Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
		Getenv: func(k string) string { return map[string]string{"GITHUB_BASE_REF": "main"}[k] },
		Clock:  clock.New(), WorkDir: dir,
	})
	raw, err := os.ReadFile(js)
	require.NoError(t, err, out.String())
	var run report.Run
	require.NoError(t, json.Unmarshal(raw, &run))
	var marked []string
	for _, f := range run.Findings {
		if f.Rule == "security.secret_exposure.marked_as_test" {
			marked = append(marked, f.Where)
		}
	}
	require.Equal(t, []string{"new.env:1"}, marked)
}

// Three ways af ci ends before it starts anything. Each one still searches the
// files, says that nothing else ran, and fails only for a key. The levels are the
// defaults: every manifest here asks for the search to be switched off, and that
// manifest is one of the files being checked.
func TestCI_ARunThatIsRefusedStillLooksForLeakedKeys(t *testing.T) {
	const off = "policy:\n  security:\n    security.secret_exposure.in_repository: ignore\n"
	manifest := "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n" + off
	fork := func(dir string) map[string]string { return prEnv(forkEvent(t, dir, "stranger/shop")) }
	plain := func(string) map[string]string { return nil }
	for name, c := range map[string]struct {
		files map[string]string
		env   func(dir string) map[string]string
		says  string
		code  int
	}{
		"a fork nobody has allowed": {
			map[string]string{"antifailure.yaml": manifest}, fork, "antifailure:allow", 0},
		"an event that cannot be read": {
			map[string]string{"antifailure.yaml": manifest},
			func(string) map[string]string { return map[string]string{"GITHUB_EVENT_NAME": "pull_request"} }, "could not be read", 0},
		"nothing to draft a manifest from": {
			map[string]string{"README.md": "# nothing here\n"}, plain, "could not be drafted", 0},
		"a manifest that is not valid": {
			map[string]string{"antifailure.yaml": manifest + "nonsense: 1\n"}, plain, "nonsense", int(aferrors.ExitConfiguration)},
	} {
		t.Run(name, func(t *testing.T) {
			code, md, run, printed := ciOnBranch(t, "main", c.files, c.env)
			require.Empty(t, leaked(run))
			require.NotEmpty(t, run.Skipped)
			require.Contains(t, md, "**This check did not run.**")
			require.Contains(t, md, c.says)
			require.NotContains(t, md, "Ready to merge")
			if c.code != 0 {
				require.Equal(t, c.code, code)
				require.Equal(t, 1, strings.Count(printed, "AF-MAN-002"))
			} else {
				// What a skipped run exits with is decided in fork.go.
				require.NotEqual(t, int(aferrors.ExitVerification), code)
			}

			_, _, run, _ = ciOnBranch(t, "main", with(c.files, "a.txt", "\xff\xfeabc"), c.env)
			require.Empty(t, run.Findings, "a file that could not be read gives the run no result")
			require.Equal(t, report.VerdictBlocked, run.Verdict())
			require.Contains(t, strings.Join(run.Notes, " "), "a.txt (its text encoding is mixed or damaged)")

			code, md, run, printed = ciOnBranch(t, "main", with(c.files, "old.env", "A=1\ngh"+"p_"+plantedSecret+"\n"), c.env)
			require.Equal(t, int(aferrors.ExitVerification), code)
			require.Equal(t, []string{"old.env:2"}, leaked(run))
			require.Contains(t, md, "**This check did not run.**")
			require.Contains(t, md, "old.env:2")
			require.NotContains(t, printed, "Starting ")
			if c.code != 0 {
				require.Equal(t, 1, strings.Count(printed, "AF-MAN-002"))
			}
		})
	}
}

// The answer the report opens with, from the real command: ready when the search
// was done, and never when part of it was not.
func TestCI_ASearchThatWasNotFinishedIsNeverReady(t *testing.T) {
	const manifest = "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n"
	const pointer = "version https://git-lfs.github.com/spec/v1\n" +
		"oid sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\nsize 12\n"
	files := map[string]string{"antifailure.yaml": manifest, "big.bin": pointer}
	marked := with(files, "old.env", "gh"+"p_"+plantedSecret+" # antifailure: test key\n")
	base := map[string]string{"GITHUB_BASE_REF": "HEAD"}

	_, md, _, _ := ciFor(t, marked, base)
	require.Contains(t, md, "### Antifailure: Ready to merge")
	require.Contains(t, md, "Keys marked as made up for a test: 1, at old.env:1.")
	require.Contains(t, md, "Git LFS pointers read: 1.")

	_, md, _, _ = ciFor(t, with(marked, "a.txt", "\xff\xfeabc"), base)
	require.Contains(t, md, "### Antifailure: Could not tell")
	require.Contains(t, md, "security.secret_exposure.not_checked")

	// A branch git can compare with nothing, as in a shallow clone.
	_, md, _, _ = ciOnBranch(t, "alone", marked, func(string) map[string]string { return nil })
	require.Contains(t, md, "### Antifailure: Could not tell")
	require.Contains(t, md, "every key marked as made up for a test has to be looked at")
}

// A change to documentation starts nothing, and is still searched, in the files
// it did not touch as well. Every row takes the exit for a change no check reads,
// which the report says, so none of them passes by running the full check.
func TestCI_ALeakedKeyFailsAChangeToDocumentationOnly(t *testing.T) {
	key := "gh" + "p_" + plantedSecret + "\n"
	public := "pk_" + "live_" + plantedSecret + "\n"
	policy := func(rule, level string) string {
		return forkManifest("label") + "policy:\n  security:\n    security.secret_exposure." + rule + ": " + level + "\n"
	}
	for name, c := range map[string]struct {
		manifest, file, readme string
		where                  []string
		answer                 string
	}{
		"no key":                        {forkManifest("label"), "x\n", "# s\n", nil, "Ready to merge"},
		"a key in another file":         {forkManifest("label"), key, "# s\n", []string{"old.env:1"}, "Not ready to merge"},
		"a key in the page itself":      {forkManifest("label"), "x\n", "# s\n" + key, []string{"README.md:2"}, "Not ready to merge"},
		"no manifest":                   {"", key, "# s\n", []string{"old.env:1"}, "Could not tell if this is ready to merge A live key"},
		"a rule the project raised":     {policy("public_identifier", "fail"), public, "# s\n", []string{"old.env:1"}, "Not ready to merge"},
		"the same rule left alone":      {forkManifest("label"), public, "# s\n", nil, "Ready to merge"},
		"a rule the project turned off": {policy("in_repository", "ignore"), key, "# s\n", nil, "Ready to merge"},
		"a file nobody could read":      {forkManifest("label"), "\xff\xfeabc", "# s\n", []string{"old.env"}, "Could not tell"},
	} {
		t.Run(name, func(t *testing.T) {
			before := map[string]string{"README.md": "# r\n", "old.env": c.file}
			if c.manifest != "" {
				before["antifailure.yaml"], before["Dockerfile"] = c.manifest, "FROM alpine\n"
			}
			dir := changedRepo(t, before, map[string]*string{"README.md": to(c.readme)})
			code, said, run := runCIReport(t, dir, prosePR(t, dir, gitOut(t, dir, "rev-parse", "main")))

			// Without a manifest nobody can say what reads the page, so that run ends
			// as one that could not be set up. The key is found there too.
			require.Equal(t, c.manifest != "", run.NothingToCheck != "", said)
			require.Equal(t, c.manifest == "", run.Skipped != "", said)
			require.Contains(t, said, "### Antifailure: "+c.answer)
			var where []string
			for _, f := range run.Findings {
				where = append(where, f.Where)
			}
			require.Equal(t, c.where, where)
			want := 0
			if c.answer == "Not ready to merge" || c.manifest == "" {
				want = int(aferrors.ExitVerification)
			}
			require.Equal(t, want, code, said)
			require.NotContains(t, said, plantedSecret[:16])
			require.NoFileExists(t, filepath.Join(dir, ".antifailure"), "nothing was started")
		})
	}
}

func TestStoppedExit_OnlyAKeyThatFailsDecidesTheExit(t *testing.T) {
	t.Parallel()
	upErr := aferrors.Coded(aferrors.AFAGT007, "detail", "no runtime")
	finding := func(l report.Level) []report.Finding {
		return []report.Finding{{Rule: "security.secret_exposure.in_repository", Level: l}}
	}
	for _, format := range []Format{FormatText, FormatJSON} {
		var out bytes.Buffer
		e := &Env{Out: NewOutput(&out, &out)}
		e.Out.Format = format
		require.Equal(t, upErr, stoppedExit(e, upErr, nil))
		require.Equal(t, upErr, stoppedExit(e, upErr, finding(report.LevelWarn)))
		require.Empty(t, out.String(), "the command line prints an error it is given")
		require.Equal(t, silent(gateError(finding(report.LevelFail)[0])), stoppedExit(e, upErr, finding(report.LevelFail)))
		require.Equal(t, 1, strings.Count(out.String(), "AF-AGT-007"))
	}
}

// A project with no environment at all takes a third way out of the command.
func TestCI_ALeakedKeyFailsAProjectWithOnlyChecks(t *testing.T) {
	files := map[string]string{"antifailure.yaml": "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n"}
	code, _, run, printed := ciOn(t, files)
	require.Zero(t, code, printed)
	require.Empty(t, leaked(run))

	code, _, run, _ = ciOn(t, with(files, "old.env", "gh"+"p_"+plantedSecret))
	require.Equal(t, []string{"old.env:1"}, leaked(run))
	require.Equal(t, int(aferrors.ExitVerification), code)
}

// A run whose environment starts takes minutes, so what keeps it from reporting
// a key twice is read out of the source: one call, and no second registration.
func TestCI_LooksForLeakedKeysOnce(t *testing.T) {
	t.Parallel()
	file, err := parser.ParseFile(token.NewFileSet(), "checkchange.go", nil, 0)
	require.NoError(t, err)
	calls := map[string]int{}
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			calls[types.ExprString(call.Fun)]++
		}
		return true
	})
	require.Equal(t, 1, calls["leakedKeyFindings"])
	require.Positive(t, calls["supply.New"], "the registry was not found in checkchange.go")
	require.Zero(t, calls["credentials.New"])
}

// af test looks for keys at the same places: where a run ends before anything
// starts, over a change of nothing but prose, and before a copy is asked for.
func TestAfTest_LooksForLeakedKeysWhereverItEnds(t *testing.T) {
	const manifest = "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n    inputs: [\"*.js\"]\n"
	base := map[string]string{"antifailure.yaml": manifest, "lib.js": "x\n", "README.md": "# r\n"}
	for name, c := range map[string]struct {
		change map[string]*string
		fork   bool
		clean  aferrors.ExitCode
	}{
		"a run to its end":           {map[string]*string{"lib.js": to("y\n")}, false, 0},
		"nothing but prose":          {map[string]*string{"README.md": to("# s\n")}, false, 0},
		"a fork nobody has allowed":  {map[string]*string{"lib.js": to("y\n")}, true, aferrors.ExitPolicyDenied},
		"a manifest that is no good": {map[string]*string{"antifailure.yaml": to(manifest + "nonsense: 1\n")}, false, aferrors.ExitConfiguration},
		"no manifest":                {map[string]*string{"antifailure.yaml": nil}, false, aferrors.ExitConfiguration},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(name+", "+format, func(t *testing.T) {
				run := func(before map[string]string) (int, string) {
					dir := changedRepo(t, before, c.change)
					env := map[string]string{}
					if c.fork {
						env = prEnv(forkEvent(t, dir, "stranger/shop"))
					}
					env["PATH"] = os.Getenv("PATH")
					var stdout, stderr bytes.Buffer
					code := Execute(context.Background(), []string{"test", "-o", format}, Options{Stdout: &stdout, Stderr: &stderr,
						Stdin: strings.NewReader(""), Getenv: func(k string) string { return env[k] }, Clock: clock.New(), WorkDir: dir})
					if format == "json" {
						require.True(t, json.Valid(stdout.Bytes()), "one document: %s", stdout.String())
					}
					return code, unwrapped(stdout.String() + stderr.String())
				}
				code, printed := run(base)
				require.Equal(t, int(c.clean), code, printed)
				code, printed = run(with(base, "old.env", "A=1\ngh"+"p_"+plantedSecret+"\n"))
				require.Equal(t, int(aferrors.ExitVerification), code, printed)
				require.Contains(t, printed, "old.env:2")
				require.NotContains(t, printed, plantedSecret[:16])
				require.NotContains(t, printed, "Ready to merge")
			})
		}
	}
}
