package projectgit

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

// failingGit fails one question with words that nobody has seen, and is git for
// every other.
func failingGit(t *testing.T, question string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("this git is a shell script")
	}
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	bin := tempDir(t)
	path := filepath.Join(bin, "git")
	plantedrepo.Write(t, path, "#!/bin/sh\ncase \" $* \" in *\" "+question+" \"*) echo 'fatal: something new' >&2; exit 128;; esac\nexec '"+real+"' \"$@\"\n")
	require.NoError(t, os.Chmod(path, 0o700)) //nolint:gosec // it has to run
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Every answer that Output can fail with has a row, except that the folder af
// runs in is gone, which is refused like an unknown error. Each is asked on two
// branches. Default must not be the answer to both where git by itself, which is
// how af once asked, tells them apart.
func TestBranch(t *testing.T) {
	const own = "its own"
	set := func(key, value string) func(*testing.T, string) {
		return func(t *testing.T, dir string) { plantedrepo.Git(t, dir, "config", key, value) }
	}
	empty := func(t *testing.T, dir string) {
		require.NoError(t, os.RemoveAll(filepath.Join(dir, ".git", "refs")))
		require.NoError(t, os.RemoveAll(filepath.Join(dir, ".git", "packed-refs")))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git", "refs"), 0o750))
	}
	broken := func(t *testing.T, dir string) {
		require.NoError(t, os.RemoveAll(filepath.Join(dir, ".git", "objects")))
	}
	remove := func(t *testing.T, dir string) { require.NoError(t, os.RemoveAll(filepath.Join(dir, ".git"))) }
	detach := func(t *testing.T, dir string) { plantedrepo.Git(t, dir, "checkout", "-q", "--detach") }
	stranger := func(t *testing.T, _ string) { t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1") }
	fails := func(question string) func(*testing.T, string) {
		return func(t *testing.T, _ string) { failingGit(t, question) }
	}
	for _, c := range []struct {
		name   string
		spoil  func(t *testing.T, dir string)
		gitDir string // what GIT_DIR is: own, ".git", "another" or "another, relative"
		in     string // the folder asked in
		says   string // empty for the branch itself, default, or what the refusal names
		do     string
	}{
		{name: "an ordinary checkout"},
		{name: "a hook", gitDir: ".git"},
		{name: "a hook that names it in full", gitDir: own},
		{name: "a folder of it", in: "sub"},
		{name: "another GIT_DIR, and this one has a branch", gitDir: "another"},

		{name: "no .git", spoil: remove, says: "default"},
		{name: "no .git, GIT_DIR", spoil: remove, gitDir: "another", says: "there is no .git", do: "af then calls every branch of this project default, and they share one app copy"},
		{name: "no git", spoil: func(t *testing.T, _ string) { t.Setenv("PATH", tempDir(t)) }, says: "default"},
		{name: "no commit yet", spoil: empty, says: "default"},
		{name: "no commit yet, a hook", spoil: empty, gitDir: ".git", says: "default"},
		{name: "no commit yet, another GIT_DIR", spoil: empty, gitDir: "another", says: "is on no branch", do: "Check out a branch that has a commit"},
		{name: "no commit yet, a relative GIT_DIR", spoil: empty, gitDir: "another, relative", says: "is on no branch", do: "Check out a branch that has a commit"},
		{name: "a commit without a branch", spoil: detach, says: "default"},
		{name: "a commit without a branch, a hook", spoil: detach, gitDir: own, says: "default"},
		{name: "a commit without a branch, another GIT_DIR", spoil: detach, gitDir: "another", says: "is on no branch", do: "Check out a branch that has a commit"},
		{name: "another user's", spoil: stranger, says: "default"},
		{name: "another user's, its own GIT_DIR", spoil: stranger, gitDir: own, says: "belongs to another user", do: "safe.directory"},
		{name: "broken", spoil: broken, says: "default"},
		{name: "broken, another GIT_DIR", spoil: broken, gitDir: "another", says: "no answer that af knows", do: "git status"},
		{name: "core.bare", spoil: set("core.bare", "true"), says: "core.bare is true", do: "core.bare"},
		{name: "core.bare, a hook", spoil: set("core.bare", "true"), gitDir: ".git", says: "core.bare is true", do: "core.bare"},
		{name: "core.worktree", spoil: set("core.worktree", os.TempDir()), says: "core.worktree", do: "core.worktree"},
		{name: "an unknown error about the repository", spoil: fails("--show-toplevel"), says: "something new", do: "git status"},
		{name: "an unknown error about the folder", spoil: fails("--show-prefix"), in: "sub", says: "no answer that af knows", do: "git status"},
		{name: "an unknown error about the branch", spoil: fails("--abbrev-ref"), says: "no answer that af knows", do: "git status"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := repo(t)
			t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			git, err := exec.LookPath("git")
			require.NoError(t, err)
			require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o750))
			plantedrepo.Git(t, dir, "branch", "feature")
			head := filepath.Join(dir, ".git", "HEAD")
			gitDir := c.gitDir
			switch gitDir {
			case own:
				gitDir = filepath.Join(dir, ".git")
			case "another", "another, relative":
				other := repo(t)
				plantedrepo.Git(t, other, "branch", "feature")
				gitDir = filepath.Join(other, ".git")
				if c.gitDir != "another" {
					gitDir, err = filepath.Rel(dir, gitDir)
					require.NoError(t, err)
				}
				if c.says != "" {
					head = filepath.Join(other, ".git", "HEAD")
				}
			}
			if c.spoil != nil {
				c.spoil(t, dir)
			}
			if gitDir != "" {
				t.Setenv("GIT_DIR", gitDir)
			}
			in := filepath.Join(dir, c.in)
			told := map[string]bool{}
			for _, branch := range []string{"main", "feature"} {
				if now, err := os.ReadFile(head); err == nil && strings.HasPrefix(string(now), "ref: ") { //nolint:gosec // a test
					require.NoError(t, os.WriteFile(head, []byte("ref: refs/heads/"+branch+"\n"), 0o600))
				}
				out, plain := exec.Command(git, "-C", in, "rev-parse", "--abbrev-ref", "HEAD").Output() //nolint:gosec // a test
				if _, gone := exec.LookPath("git"); gone == nil && plain == nil && string(out) != "HEAD\n" {
					told[string(out)] = true
				}
				got, err := Branch(in)
				switch c.says {
				case "":
					require.NoError(t, err)
					require.Equal(t, branch, got)
				case "default":
					require.NoError(t, err)
					require.Equal(t, "default", got)
				default:
					unknown := (*BranchError)(nil)
					require.True(t, errors.As(err, &unknown), "%q, %v", got, err)
					require.Empty(t, got)
					require.ErrorContains(t, err, c.says)
					require.ErrorContains(t, err, in)
					require.Contains(t, unknown.Do, c.do)
					require.NotContains(t, unknown.Why+unknown.Do, dir)
				}
			}
			if c.says == "default" {
				require.Empty(t, told, "git tells these apart")
			} else if c.gitDir != "another" || c.says != "" {
				require.Len(t, told, 2, "git by itself tells the two apart, or the row shows nothing")
			}
		})
	}
}
