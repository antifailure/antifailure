package userstate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func atHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func TestDir_IsOnePrivatePlaceForEachCheckout(t *testing.T) {
	home, one, two := t.TempDir(), t.TempDir(), t.TempDir()
	atHome(t, home)
	a, err := Dir(one)
	require.NoError(t, err)
	b, err := Dir(two)
	require.NoError(t, err)
	require.NotEqual(t, a, b)
	again, err := Dir(one)
	require.NoError(t, err)
	require.Equal(t, a, again)
	left, err := os.ReadDir(a)
	require.NoError(t, err)
	require.Empty(t, left, "asking leaves nothing behind")
	left, err = os.ReadDir(one)
	require.NoError(t, err)
	require.Empty(t, left)
}

func TestDir_IsNeverInTheCheckout(t *testing.T) {
	root := t.TempDir()
	project, home := filepath.Join(root, "services", "shop"), filepath.Join(root, "home")
	for _, d := range []string{project, home, filepath.Join(root, ".git")} {
		require.NoError(t, os.MkdirAll(d, 0o750))
	}
	atHome(t, home)
	_, err := Dir(project)
	require.ErrorContains(t, err, "is in the checkout")
	left, err := os.ReadDir(home)
	require.NoError(t, err)
	require.Empty(t, left)
}

// Two projects in one repository are two projects.
func TestDir_IsNamedFromTheFolderOfTheProject(t *testing.T) {
	atHome(t, t.TempDir())
	root := t.TempDir()
	seen := map[string]bool{}
	for _, d := range []string{".", "shop", "admin"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o750))
		dir, err := Dir(filepath.Join(root, d))
		require.NoError(t, err)
		require.False(t, seen[dir], d)
		seen[dir] = true
	}
}

func TestPath_IsWhereDirWillBeAndMakesNothing(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	atHome(t, home)
	path, err := Path(root)
	require.NoError(t, err)
	left, err := os.ReadDir(home)
	require.NoError(t, err)
	require.Empty(t, left)
	dir, err := Dir(root)
	require.NoError(t, err)
	require.Equal(t, dir, path)
	require.DirExists(t, dir)
}
