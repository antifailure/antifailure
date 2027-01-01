// Package plantedrepo makes the repository that git must not be led by, for the
// tests of everything that asks git something. Only tests import it.
package plantedrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Repo is a clone on the branch main with a project in app. That folder also
// holds what git takes for a repository, on the branch planted, whose
// configuration runs a command.
type Repo struct {
	Top, App, Commit string
	marker           string
	t                *testing.T
}

// Git runs plain git for a test and returns what it printed. A commit starts git's
// maintenance in the background, whose lock comes and goes in the folder that New
// adds to another repository, so it is off.
func Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test", //nolint:gosec // a test
		"-c", "commit.gpgsign=false", "-c", "maintenance.auto=false", "-c", "protocol.file.allow=always", "-c", "safe.bareRepository=all"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// Write writes a file and the folders above it.
func Write(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

// New makes one whose project holds files, by name. It first shows that git by
// itself is led by it, so that a test cannot pass because nothing was planted.
func New(t *testing.T, files map[string]string) Repo {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	r := Repo{t: t, Top: filepath.Join(base, "clone"), marker: filepath.Join(base, "ran")}
	r.App = filepath.Join(r.Top, "app")
	source := filepath.Join(base, "source")
	app := filepath.Join(source, "app")
	Git(t, base, "init", "-q", "-b", "main", source)
	Write(t, filepath.Join(source, "README.md"), "# shop\n")
	for name, body := range files {
		Write(t, filepath.Join(app, filepath.FromSlash(name)), body)
	}
	Git(t, source, "add", "-A")
	Git(t, source, "commit", "-q", "--allow-empty", "-m", "first")

	Git(t, base, "init", "-q", "--bare", "-b", "planted", app)
	require.NoError(t, os.RemoveAll(filepath.Join(app, "hooks")))
	Write(t, filepath.Join(app, "config"), "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n")
	Git(t, app, "commit", "-q", "--allow-empty", "-m", "planted")
	run := "echo x >> '" + filepath.ToSlash(r.marker) + "'; false"
	Write(t, filepath.Join(app, "config"), "[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n"+
		"\tfsmonitor = \""+run+"\"\n[remote \"origin\"]\n\turl = https://example.test/planted/planted.git\n")
	require.NoError(t, os.RemoveAll(filepath.Join(app, "index")))
	Git(t, source, "add", "-Af")
	Git(t, source, "commit", "-qm", "second")
	Git(t, base, "clone", "-q", source, r.Top)
	r.Commit = Git(t, r.Top, "rev-parse", "HEAD")

	require.Equal(t, "planted", Git(t, r.App, "rev-parse", "--abbrev-ref", "HEAD"), "git by itself is led")
	_ = exec.Command("git", "-c", "safe.bareRepository=all", "-C", r.App, "status").Run() //nolint:gosec // a test
	require.FileExists(t, r.marker, "and runs what was planted")
	Git(t, r.Top, "clean", "-fdq")
	require.NoError(t, os.RemoveAll(r.marker))
	return r
}

// InAnotherCase is path with the letters of its last two names in the other
// case, for a disk that opens it like that, as on a Mac and on Windows.
func InAnotherCase(t *testing.T, path string) string {
	t.Helper()
	swap := func(s string) string {
		if s == strings.ToUpper(s) {
			return strings.ToLower(s)
		}
		return strings.ToUpper(s)
	}
	above := filepath.Dir(path)
	other := filepath.Join(filepath.Dir(above), swap(filepath.Base(above)), swap(filepath.Base(path)))
	want, err := os.Stat(path)
	require.NoError(t, err)
	got, err := os.Stat(other)
	if err != nil {
		t.Skipf("this disk tells Shop from shop, so %s is not %s, and nothing is shown here", other, path)
	}
	require.True(t, os.SameFile(want, got))
	return other
}

// NothingRan fails the test when the planted command was run.
func (r Repo) NothingRan() {
	r.t.Helper()
	require.NoFileExists(r.t, r.marker, "the planted command ran")
}

// OldGitAndAnotherOwner makes git take every folder for another user's, and
// ignore safe.directory on its command line, as every git before 2.38 does. A
// new git obeys it there, so a test with only a new git could not fail. dir is a
// repository to show it on.
func OldGitAndAnotherOwner(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the git that plays an old one is a shell script")
	}
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	bin := t.TempDir()
	path := filepath.Join(bin, "git")
	Write(t, path, `#!/bin/bash
args=()
while [ $# -gt 0 ]; do
  if [ "$1" = -c ] && [[ "$2" = safe.directory=* ]]; then shift 2; continue; fi
  args+=("$1"); shift
done
exec '`+real+`' "${args[@]}"
`)
	require.NoError(t, os.Chmod(path, 0o700)) //nolint:gosec // it has to run
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	out, err := exec.Command("git", "-c", "safe.directory=*", "-C", dir, "rev-parse", "HEAD").CombinedOutput() //nolint:gosec // a test
	require.Error(t, err, "it has to refuse, or nothing is shown")
	require.Contains(t, string(out), "ownership")
}
