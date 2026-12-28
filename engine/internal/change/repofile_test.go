package change_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
)

// Both sides of a change, from a real repository: before is the commit the two
// branches share and not the tip of main, and a link is not followed.
func TestRepoReader_BothSidesOfAChange(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	write := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0o644))
	}
	git("init", "-q", "-b", "main")
	write("api/requirements.txt", "old\n")
	git("add", "-A")
	git("commit", "-qm", "a")
	git("checkout", "-qb", "topic")
	write("api/requirements.txt", "new\n")
	// A pattern character in a name is an ordinary character here. Windows
	// refuses the star in a file name, so brackets stand for all of them there.
	odd := "[x]*.txt"
	if runtime.GOOS == "windows" {
		odd = "[x].txt"
	}
	write(odd, "odd name\n")
	require.NoError(t, os.Symlink("/etc/passwd", filepath.Join(root, "link.txt")))
	git("add", "-A")
	git("commit", "-qm", "b")
	git("checkout", "-q", "main")
	write("api/requirements.txt", "main moved on\n")
	git("commit", "-qam", "c")
	// A tag with the name of a branch is not the branch.
	git("tag", "topic", "refs/heads/main")
	git("tag", "main", "refs/heads/topic")

	read, err := change.RepoReader(t.Context(), change.Source{Root: filepath.Join(root, "api"), Base: "main", Head: "topic"})
	require.NoError(t, err)
	for _, tc := range []struct {
		path  string
		base  bool
		body  string
		found bool
	}{
		{"api/requirements.txt", true, "old\n", true},
		{"api/requirements.txt", false, "new\n", true},
		{odd, false, "odd name\n", true},
		{odd, true, "", false},
		{"nope.txt", false, "", false},
	} {
		body, found, err := read(tc.path, tc.base)
		require.NoError(t, err, tc.path)
		require.Equal(t, tc.found, found, tc.path)
		require.Equal(t, tc.body, body, tc.path)
	}
	for _, p := range []string{"link.txt", "api"} {
		_, found, err := read(p, false)
		require.True(t, found, p)
		require.ErrorIs(t, err, change.ErrNotAFile, p)
	}
	_, err = change.RepoReader(t.Context(), change.Source{Root: root, DiffPath: "x.patch"})
	require.ErrorContains(t, err, "without the files")
}
