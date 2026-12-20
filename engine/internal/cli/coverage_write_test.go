package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// writeProject makes a project root with an empty .antifailure directory and
// returns the root and the path of the stored report inside it.
func writeProject(t *testing.T) (root, report string) {
	t.Helper()
	root = t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, coverageDir), 0o750))
	return root, filepath.Join(root, coverageDir, coverageFileName)
}

func TestCoverageWriteFileAtomicNormalDir(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, coverageDir, coverageFileName)
	require.NoError(t, writeFileAtomic(root, path, []byte("{}\n"), 0o600))

	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "{}\n", string(got))
	info, err := os.Stat(path)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		// Windows has no POSIX permission bits: Go reports 0666 for any file
		// that is not read only, so the mode says nothing there.
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

func TestCoverageWriteFileAtomicRefusesSymlinkedStore(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(root, coverageDir)))
	path := filepath.Join(root, coverageDir, coverageFileName)

	err := writeFileAtomic(root, path, []byte("{}\n"), 0o600)
	require.Error(t, err)
	require.Contains(t, err.Error(), "refusing")
	require.Contains(t, err.Error(), filepath.Join(root, coverageDir))

	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	require.Empty(t, entries, "nothing may be written into the symlink target")
}

func TestCoverageWriteFileAtomicRefusesSymlinkedFile(t *testing.T) {
	root, report := writeProject(t)
	outside := t.TempDir()
	target := filepath.Join(outside, "target.json")
	require.NoError(t, os.WriteFile(target, []byte("keep"), 0o600))
	require.NoError(t, os.Symlink(target, report))

	err := writeFileAtomic(root, report, []byte("{}\n"), 0o600)
	require.Error(t, err)
	require.Contains(t, err.Error(), "refusing")
	require.Contains(t, err.Error(), report)

	got, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "keep", string(got), "the symlink target must be unchanged")
}

func TestCoverageWriteFileAtomicRefusesRegularFileStore(t *testing.T) {
	root := t.TempDir()
	store := filepath.Join(root, coverageDir)
	require.NoError(t, os.WriteFile(store, []byte("not a directory"), 0o600))

	err := writeFileAtomic(root, filepath.Join(store, coverageFileName), []byte("{}\n"), 0o600)
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "refusing"), "got %v", err)

	got, err := os.ReadFile(store)
	require.NoError(t, err)
	require.Equal(t, "not a directory", string(got))
}

func TestCoverageWriteFileAtomicRefusesPathOutsideStore(t *testing.T) {
	root := t.TempDir()
	err := writeFileAtomic(root, filepath.Join(root, "elsewhere.json"), []byte("{}"), 0o600)
	require.Error(t, err)
	require.Contains(t, err.Error(), "refusing")
	_, statErr := os.Stat(filepath.Join(root, "elsewhere.json"))
	require.True(t, os.IsNotExist(statErr))
}
