package main

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type repo struct {
	t   *testing.T
	dir string
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(r.t, err, string(out))
	return strings.TrimSpace(string(out))
}

func (r repo) write(path, body string) {
	r.t.Helper()
	full := filepath.Join(r.dir, path)
	require.NoError(r.t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(r.t, os.WriteFile(full, []byte(body), 0o644))
}

func (r repo) commit() string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", "c")
	return r.git("rev-parse", "HEAD")
}

// start is a repository with a file in each place, on a branch that is about to
// become a pull request.
func start(t *testing.T) (r repo, base string) {
	t.Helper()
	r = repo{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	for _, p := range []string{"www/page.tsx", "www/lib/old.ts", "engine/main.go", "docs/page.md", ".changes/a.md", "tools/x/main.go"} {
		r.write(p, "the first text of "+p+"\n")
	}
	base = r.commit()
	r.git("switch", "-q", "-c", "topic")
	return r, base
}

func TestWhatCountsAsTheWebsite(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		change func(repo)
		want   string
		why    string
		// indexed is a change that is in git's index and not on the disk.
		indexed bool
	}{
		{"a page", func(r repo) { r.write("www/page.tsx", "new") }, websiteOnly, "all 1 changed files", false},
		{"a page and its release note", func(r repo) { r.write("www/page.tsx", "new"); r.write(".changes/b.md", "note") }, websiteOnly, "all 2 changed files", false},
		{"a page deleted", func(r repo) { r.git("rm", "-q", "www/page.tsx") }, websiteOnly, "all 1 changed files", false},
		{"a page moved inside the website", func(r repo) { r.git("mv", "www/lib/old.ts", "www/lib/new.ts") }, websiteOnly, "all 2 changed files", false},
		{"a page made executable", func(r repo) { r.git("update-index", "--chmod=+x", "www/page.tsx") }, websiteOnly, "all 1 changed files", true},
		{"a name with a line break", func(r repo) { r.write("www/a\nb.ts", "x") }, websiteOnly, "all 1 changed files", false},

		{"nothing at all", func(repo) {}, unknown, "the diff is empty", false},
		{"only a release note", func(r repo) { r.write(".changes/b.md", "note") }, everything, "no file of the website changed", false},
		{"a page and an engine file", func(r repo) { r.write("www/page.tsx", "new"); r.write("engine/main.go", "new") }, everything, "engine/main.go is outside", false},
		{"an engine file deleted", func(r repo) { r.write("www/page.tsx", "new"); r.git("rm", "-q", "engine/main.go") }, everything, "engine/main.go is outside", false},
		{"a file moved out of the website", func(r repo) {
			require.NoError(r.t, os.MkdirAll(r.dir+"/engine", 0o755))
			r.git("mv", "www/lib/old.ts", "engine/old.ts")
		}, everything, "engine/old.ts is outside", false},
		{"a file moved into the website", func(r repo) { r.git("mv", "engine/main.go", "www/main.go") }, everything, "engine/main.go is outside", false},
		{"the documentation", func(r repo) { r.write("www/page.tsx", "new"); r.write("docs/page.md", "new") }, everything, "docs/page.md is outside", false},
		{"the package the console shares", func(r repo) { r.write("web/packages/website/a.ts", "x") }, everything, "is outside", false},
		{"a workflow", func(r repo) { r.write("www/page.tsx", "new"); r.write(".github/workflows/ci.yml", "x") }, everything, ".github/workflows/ci.yml is outside", false},
		{"this tool", func(r repo) { r.write("www/page.tsx", "new"); r.write("tools/websiteonly/main.go", "x") }, everything, "tools/websiteonly/main.go is outside", false},
		{"a name that only begins alike", func(r repo) { r.write("www-old/a.ts", "x") }, everything, "www-old/a.ts is outside", false},
		{"a file at the top", func(r repo) { r.write("www/page.tsx", "new"); r.write("go.work", "x") }, everything, "go.work is outside", false},
		{"a symbolic link", func(r repo) { require.NoError(r.t, os.Symlink("../engine/main.go", r.dir+"/www/link")) }, everything, "is a symbolic link", false},
		{"a page that becomes a link", func(r repo) {
			require.NoError(r.t, os.Remove(r.dir+"/www/page.tsx"))
			require.NoError(r.t, os.Symlink("../engine/main.go", r.dir+"/www/page.tsx"))
		}, everything, "is a symbolic link", false},
		{"a submodule, in a repository that hides them", func(r repo) {
			r.git("config", "diff.ignoreSubmodules", "all")
			r.git("update-index", "--add", "--cacheinfo", "160000,"+r.git("rev-parse", "HEAD")+",www/sub")
		}, everything, "is a submodule", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, base := start(t)
			c.change(r)
			head := ""
			if c.indexed {
				r.git("commit", "-q", "-m", "c")
				head = r.git("rev-parse", "HEAD")
			} else {
				head = r.commit()
			}
			answer, why := decide(r.dir, base, head)
			require.Equal(t, c.want, answer, why)
			require.Contains(t, why, c.why)
		})
	}
}

// What landed on main in the meantime is not part of the pull request, and what
// the pull request changed is, however far main has moved.
func TestTheDiffStartsWhereTheChangeLeftTheBase(t *testing.T) {
	t.Parallel()
	r, base := start(t)
	r.write("www/page.tsx", "new")
	head := r.commit()
	r.git("switch", "-q", "main")
	r.write("engine/main.go", "somebody else")
	moved := r.commit()
	answer, why := decide(r.dir, moved, head)
	require.Equal(t, websiteOnly, answer, why)

	// Undone on the pull request's own branch, main's engine change is the pull
	// request's change too.
	r.git("switch", "-q", "topic")
	r.git("merge", "-q", "-m", "m", "main")
	r.write("engine/main.go", "the first text of engine/main.go\n")
	answer, why = decide(r.dir, moved, r.commit())
	require.Equal(t, everything, answer, why)
	require.NotEqual(t, base, moved)
}

func TestADiffThatCannotBeReadIsUnknown(t *testing.T) {
	t.Parallel()
	r, base := start(t)
	r.write("www/page.tsx", "new")
	head := r.commit()
	absent := strings.Repeat("0", 40)

	r.git("switch", "-q", "--orphan", "unrelated")
	r.write("www/page.tsx", "x")
	unrelated := r.commit()

	shallow := repo{t, t.TempDir()}
	shallow.git("init", "-q")
	r.git("switch", "-q", "topic")
	r.write("www/page.tsx", "newer")
	tip := r.commit()
	shallow.git("fetch", "-q", "--depth", "1", "file://"+filepath.ToSlash(r.dir), "topic", "main")

	for name, c := range map[string]struct{ root, base, head, why string }{
		"no base":              {r.dir, "", head, "the base is"},
		"no head":              {r.dir, base, "", "the head is"},
		"a branch name":        {r.dir, "main", head, "not a full commit id"},
		"an option":            {r.dir, base, "--output=x", "not a full commit id"},
		"a commit not here":    {r.dir, absent, head, "unknown"},
		"no common commit":     {r.dir, unrelated, head, "unknown"},
		"a shallow clone":      {shallow.dir, base, tip, "unknown"},
		"not a git repository": {t.TempDir(), base, head, "unknown"},
	} {
		answer, why := decide(c.root, c.base, c.head)
		require.Equal(t, unknown, answer, name)
		require.Contains(t, why, c.why, name)
	}

	// Two branches that merged each other have two common commits.
	r.git("switch", "-q", "-C", "left", base)
	r.write("www/left.ts", "l")
	left := r.commit()
	r.git("switch", "-q", "-C", "right", base)
	r.write("www/right.ts", "r")
	right := r.commit()
	r.git("merge", "-q", "-m", "m", left)
	a := r.git("rev-parse", "HEAD")
	r.git("switch", "-q", "left")
	r.git("merge", "-q", "-m", "m", right)
	answer, why := decide(r.dir, a, r.git("rev-parse", "HEAD"))
	require.Equal(t, unknown, answer)
	require.Contains(t, why, "in 2 places")
}

func TestADiffOfAnotherShapeIsRefused(t *testing.T) {
	t.Parallel()
	id := strings.Repeat("a", 40)
	good := ":100644 100644 " + id + " " + id + " M\x00www/a.ts\x00"
	changes, err := parse(good + good)
	require.NoError(t, err)
	require.Len(t, changes, 2)
	for name, raw := range map[string]string{
		"empty": "", "cut off": strings.TrimSuffix(good, "\x00"), "no path": good + ":100644 100644 " + id + " " + id + " M\x00",
		"an empty path": ":100644 100644 " + id + " " + id + " M\x00\x00", "a rename": strings.Replace(good, " M\x00", " R100\x00", 1),
		"unmerged": strings.Replace(good, " M\x00", " U\x00", 1), "not a diff": "fatal\x00www/a.ts\x00", "a short line": ":100644 100644 M\x00www/a.ts\x00",
	} {
		_, err := parse(raw)
		require.Error(t, err, name)
	}
	answer, why := judge([]change{{path: "www/a.ts", old: "000000", new: "040000"}})
	require.Equal(t, everything, answer)
	require.Contains(t, why, "does not know")
}

func TestTheAnswerIsTheOnlyWordOnStdout(t *testing.T) {
	t.Parallel()
	var out, log bytes.Buffer
	report(&out, &log, everything, "because")
	require.Equal(t, "everything\n", out.String())
	require.Equal(t, "everything: because\n", log.String())
}

// The engine's and the runner's tests may be left out only while neither reads a
// file of the website. A line that names www/ has to be explained here.
func TestNeitherTheEngineNorTheRunnerReadsTheWebsite(t *testing.T) {
	t.Parallel()
	explained := map[string]string{
		"engine/internal/build/buildpack.go":           "a folder inside a container",
		"engine/internal/build/context_test.go":        "names of files that the test makes itself",
		"engine/internal/cli/check_live_test.go":       "a folder inside a container",
		"engine/internal/cli/mcp_live_test.go":         "a folder inside a container",
		"engine/internal/cli/cilive/cilive.go":         "a folder inside a container",
		"engine/internal/cli/cilive/pages_test.go":     "a folder inside a container",
		"engine/internal/cli/invariant_live_test.go":   "a folder inside a container",
		"engine/internal/coverage/service_test.go":     "a service in a project that the test makes itself",
		"engine/internal/env/browsergate_live_test.go": "a folder inside a container",
		"engine/internal/uiinspect/apps_test.go":       "a service in a project that the test makes itself",
		"engine/internal/uiinspect/second_app_test.go": "a service in a project that the test makes itself",
	}
	root := filepath.Join("..", "..")
	names := regexp.MustCompile("[\"'`/]www[/\"'`]")
	require.True(t, names.MatchString(`filepath.Join("..", "www", "lib")`))
	require.True(t, names.MatchString("new URL('../../www/lib/site.ts')"))
	found := map[string]bool{}
	files := 0
	for _, tree := range []string{"engine", "runner"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, tree), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			ext := filepath.Ext(path)
			if (ext != ".go" && ext != ".ts" && ext != ".mjs" && ext != ".json") || strings.HasSuffix(path, ".gen.go") {
				return nil
			}
			files++
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, line := range strings.Split(string(body), "\n") {
				code := strings.TrimSpace(line)
				if strings.HasPrefix(code, "//") || strings.HasPrefix(code, "*") || strings.Contains(code, "://") && !strings.Contains(code, "file://") {
					continue
				}
				if names.MatchString(code) {
					rel, _ := filepath.Rel(root, path)
					found[filepath.ToSlash(rel)] = true
				}
			}
			return nil
		}))
	}
	require.Greater(t, files, 1000, "the source was not read")
	var got, want []string
	for f := range found {
		got = append(got, f)
	}
	for f := range explained {
		want = append(want, f)
	}
	sort.Strings(got)
	sort.Strings(want)
	require.Equal(t, want, got, "A pull request that changes only the website skips these tests, so none may read "+
		"a file under www/. If a new one only makes a folder of that name itself, say so in explained above.")
}

// The script that decides a required check, over every result a job can have.
func TestARequiredCheckForgivesOnlyAWebsiteChange(t *testing.T) {
	t.Parallel()
	script, err := filepath.Abs(filepath.Join("..", "ci", "required.sh"))
	require.NoError(t, err)
	judge := func(changes, answer, tests, static string, allowed ...string) (bool, string) {
		cmd := exec.Command("bash", append([]string{script}, allowed...)...)
		cmd.Env = append(os.Environ(), `NEEDS={"changes":{"result":"`+changes+`","outputs":{"answer":"`+answer+`"}},`+
			`"tests":{"result":"`+tests+`","outputs":{}},"static":{"result":"`+static+`","outputs":{}}}`)
		out, err := cmd.CombinedOutput()
		return err == nil, string(out)
	}
	for _, c := range []struct {
		name, changes, answer, tests, static string
		allowed                              []string
		green                                bool
	}{
		{"everything ran and passed", "success", everything, "success", "success", []string{"tests"}, true},
		{"a website change skipped the tests", "success", websiteOnly, "skipped", "success", []string{"tests"}, true},
		{"skipped, and the change is not the website", "success", everything, "skipped", "success", []string{"tests"}, false},
		{"skipped, and there is no answer", "success", "", "skipped", "success", []string{"tests"}, false},
		{"skipped, because the answer failed", "failure", websiteOnly, "skipped", "success", []string{"tests"}, false},
		{"skipped, because the answer was cancelled", "cancelled", "", "skipped", "success", []string{"tests"}, false},
		{"a website change with cancelled tests", "success", websiteOnly, "cancelled", "success", []string{"tests"}, false},
		{"a website change with failed tests", "success", websiteOnly, "failure", "success", []string{"tests"}, false},
		{"a website change skipped a job it may not", "success", websiteOnly, "skipped", "skipped", []string{"tests"}, false},
		{"a website change, and nothing may be skipped", "success", websiteOnly, "skipped", "success", nil, false},
		{"a website change and another job failed", "success", websiteOnly, "skipped", "failure", []string{"tests"}, false},
		{"a job that is not there", "success", websiteOnly, "skipped", "success", []string{"tests", "gone"}, false},
	} {
		green, out := judge(c.changes, c.answer, c.tests, c.static, c.allowed...)
		require.Equal(t, c.green, green, "%s:\n%s", c.name, out)
	}
	// Already tested before the merge is a reason only where the workflow asks.
	for merged, want := range map[string]bool{"true": true, "false": false, "": false} {
		cmd := exec.Command("bash", script, "tests")
		cmd.Env = append(os.Environ(), "AFTER_MERGE="+merged,
			`NEEDS={"changes":{"result":"success","outputs":{"answer":"already-tested"}},"tests":{"result":"skipped","outputs":{}}}`)
		require.Equal(t, want, cmd.Run() == nil, "AFTER_MERGE=%q", merged)
	}
	for name, needs := range map[string]string{"nothing": "", "no jobs": "{}", "not JSON": "x", "a list": "[]"} {
		cmd := exec.Command("bash", script)
		cmd.Env = append(os.Environ(), "NEEDS="+needs)
		require.Error(t, cmd.Run(), name)
	}
}
