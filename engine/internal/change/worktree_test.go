package change_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// tree is a repository with one commit on main and a branch checked out.
type tree struct {
	t   *testing.T
	dir string
}

func newTree(t *testing.T) tree {
	t.Helper()
	r := tree{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.write("app/main.go", "package main\n")
	r.write("docs/guide.md", "one\n")
	r.commit("base")
	r.git("checkout", "-qb", "feature")
	return r
}

func (r tree) git(args ...string) {
	r.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", r.dir, "-c", "user.name=t",
		"-c", "user.email=t@example.test"}, args...)...).CombinedOutput()
	require.NoError(r.t, err, string(out))
}

func (r tree) write(name, body string) {
	r.t.Helper()
	full := filepath.Join(r.dir, name)
	require.NoError(r.t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(r.t, os.WriteFile(full, []byte(body), 0o644))
}

func (r tree) commit(msg string) {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-qm", msg)
}

func (r tree) profile() *change.Profile {
	r.t.Helper()
	p, err := change.ForRepo(context.Background(), &schema.Manifest{}, change.Source{
		Root: r.dir, WorkingTree: true, Getenv: func(string) string { return "" },
	})
	require.NoError(r.t, err)
	return p
}

// The commit is documentation and the migration beside it is not committed.
// Read from the commits alone, this change calls for no migration rehearsal.
func TestWorkingTree_AMigrationNobodyCommittedIsPartOfTheChange(t *testing.T) {
	for name, stage := range map[string]bool{"new to git": false, "staged": true} {
		t.Run(name, func(t *testing.T) {
			r := newTree(t)
			r.write("docs/guide.md", "two\n")
			r.commit("docs")
			r.write("migrations/0002_lock.sql", "ALTER TABLE a ADD b int;\nSELECT 1;\n")
			if stage {
				r.git("add", "-A")
			}
			p := r.profile()
			require.True(t, p.Selects(change.CheckMigration))
			require.Equal(t, change.WorkingTree, p.Head)
			require.Equal(t, "main", p.Base)

			files, _, err := change.FromWorkingTree(context.Background(), r.dir, "main")
			require.NoError(t, err)
			sql := byPath(files)["migrations/0002_lock.sql"]
			require.Equal(t, change.StatusAdded, sql.Status)
			require.Equal(t, 2, sql.Added)
			require.Equal(t, change.AddedLine{N: 2, Text: "SELECT 1;"}, sql.AddedLines[1])
		})
	}
}

// main moved on after this branch left it. What landed there is not this change.
func TestWorkingTree_IsMeasuredFromWhereTheBranchLeft(t *testing.T) {
	r := newTree(t)
	r.write("app/main.go", "package main // edited\n")
	r.git("stash", "-q")
	r.git("checkout", "-q", "main")
	r.write("migrations/0009_other.sql", "SELECT 1;\n")
	r.commit("somebody else")
	r.git("checkout", "-q", "feature")
	r.git("stash", "pop", "-q")

	files, _, err := change.FromWorkingTree(context.Background(), r.dir, "main")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "app/main.go", files[0].Path)
}

func TestWorkingTree_LeavesOutWhatTheEngineAndGitignoreOwn(t *testing.T) {
	r := newTree(t)
	r.write(".gitignore", "build/\n")
	r.commit("ignore")
	r.write("build/out.sql", "SELECT 1;\n")
	r.write(".antifailure/journal.db", "state")
	files, _, err := change.FromWorkingTree(context.Background(), r.dir, "main")
	require.NoError(t, err)
	require.Len(t, files, 1, "%v", files)
	require.Equal(t, ".gitignore", files[0].Path)
}

// The state directory is the one beside antifailure.yaml, and only its new files
// are the engine's. A directory with that name anywhere else is the project's, and
// so is a file somebody committed.
func TestWorkingTree_LeavesOutNothingTheProjectOwns(t *testing.T) {
	r := newTree(t)
	r.write(".antifailure/kept.sql", "SELECT 1;\n")
	r.commit("a file somebody committed there")
	r.write("sub/.antifailure/new.sql", "SELECT 1;\n")
	r.write(".antifailure/journal.db", "state")
	files, _, err := change.FromWorkingTree(context.Background(), r.dir, "main")
	require.NoError(t, err)
	got := byPath(files)
	require.Contains(t, got, ".antifailure/kept.sql")
	require.Contains(t, got, "sub/.antifailure/new.sql")
	require.Len(t, got, 2)

	files, _, err = change.FromWorkingTree(context.Background(), filepath.Join(r.dir, "sub"), "main")
	require.NoError(t, err)
	got = byPath(files)
	require.NotContains(t, got, "sub/.antifailure/new.sql", "antifailure.yaml is in sub")
	require.Contains(t, got, ".antifailure/journal.db")
}

// Paths are from the top of the repository, as git prints them, wherever the
// manifest is.
func TestWorkingTree_ReadsTheWholeRepositoryFromASubdirectory(t *testing.T) {
	r := newTree(t)
	r.write("migrations/0002.sql", "SELECT 1;\n")
	r.write("app/new.go", "package main\n")
	files, _, err := change.FromWorkingTree(context.Background(), filepath.Join(r.dir, "app"), "main")
	require.NoError(t, err)
	got := byPath(files)
	require.Contains(t, got, "migrations/0002.sql")
	require.Contains(t, got, "app/new.go")
	body, ok, err := change.FileOnDisk(context.Background(), filepath.Join(r.dir, "app"), "app/new.go")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "package main\n", body)
}

func TestWorkingTree_ALinkIsNamedAndNeverFollowed(t *testing.T) {
	r := newTree(t)
	secret := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(secret, []byte("not yours"), 0o600))
	require.NoError(t, os.Symlink(secret, filepath.Join(r.dir, "app", "link.go")))
	files, _, err := change.FromWorkingTree(context.Background(), r.dir, "main")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Empty(t, files[0].AddedLines)
	_, ok, err := change.FileOnDisk(context.Background(), r.dir, "app/link.go")
	require.NoError(t, err)
	require.False(t, ok)

	// A directory on the way leads out just as well, and so does one that leads to
	// another place in the repository, such as .git.
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "main.go"), []byte("not yours"), 0o600))
	require.NoError(t, os.RemoveAll(filepath.Join(r.dir, "app")))
	require.NoError(t, os.Symlink(outside, filepath.Join(r.dir, "app")))
	require.NoError(t, os.Symlink(".git", filepath.Join(r.dir, "inner")))
	for _, path := range []string{"app/main.go", "inner/config", "../" + filepath.Base(outside) + "/main.go"} {
		body, ok, err := change.FileOnDisk(context.Background(), r.dir, path)
		require.NoError(t, err)
		require.False(t, ok, path)
		require.Empty(t, body)
	}
}

func TestWorkingTree_ALongNewFileIsReadWholeOrSaysItWasCut(t *testing.T) {
	r := newTree(t)
	r.write("app/long.go", strings.Repeat("x\n", change.MaxAddedLines+5))
	files, truncated, err := change.FromWorkingTree(context.Background(), r.dir, "main")
	require.NoError(t, err)
	require.False(t, truncated || files[0].LinesTruncated)
	require.Len(t, files[0].AddedLines, change.MaxAddedLines+5)
	require.Equal(t, change.MaxAddedLines+5, files[0].Added)

	r.write("app/long.go", strings.Repeat("x\n", change.MaxFileBytes/2+1))
	files, truncated, err = change.FromWorkingTree(context.Background(), r.dir, "main")
	require.NoError(t, err)
	require.True(t, truncated && files[0].LinesTruncated && files[0].TooLarge)
	require.Equal(t, "app/long.go", files[0].Path)
}

// A head somebody named is what they asked about, whatever is on disk.
func TestWorkingTree_ANamedHeadWins(t *testing.T) {
	r := newTree(t)
	r.write("docs/guide.md", "two\n")
	r.commit("docs")
	r.write("migrations/0002.sql", "SELECT 1;\n")
	p, err := change.ForRepo(context.Background(), &schema.Manifest{}, change.Source{
		Root: r.dir, WorkingTree: true, Head: "feature", Getenv: func(string) string { return "" },
	})
	require.NoError(t, err)
	require.False(t, p.Selects(change.CheckMigration))
	require.Equal(t, "feature", p.Head)
}

func TestFingerprint_ChangesWithTheCodeAndWithNothingElse(t *testing.T) {
	r := newTree(t)
	now := func() string {
		t.Helper()
		f, err := change.Fingerprint(context.Background(), filepath.Join(r.dir, "app"))
		require.NoError(t, err)
		return f
	}
	seen := map[string]string{now(): "the start"}
	is := func(what string) {
		t.Helper()
		f := now()
		require.NotContains(t, seen, f, "%s reads as %s", what, seen[f])
		require.Equal(t, f, now(), "two readings of %s", what)
		seen[f] = what
	}
	r.write("app/main.go", "package main // edited\n")
	is("an edit")
	r.write("docs/new.md", "one\n")
	is("a new file outside the directory asked about")
	r.write("docs/new.md", "two\n")
	is("the same new file with the same size and other words")
	before := now()
	r.write("app/.antifailure/last.json", "{}")
	require.Equal(t, before, now(), "the engine's own files are not the code")
	r.commit("done")
	is("a commit")
	_, err := change.Fingerprint(context.Background(), t.TempDir())
	require.Error(t, err, "no repository, no fingerprint")
}
