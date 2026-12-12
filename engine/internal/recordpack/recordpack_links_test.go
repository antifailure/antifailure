package recordpack_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/recordpack"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

func linkRecordings() []local.Recording {
	return []local.Recording{recording("GET", "/v1/things", 200, `{"items":[]}`)}
}

func TestWrite_RefusesAnOutputFileThatIsASymlink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "stolen.json")
	require.NoError(t, os.WriteFile(target, []byte("original"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "fixtures"), 0o755))
	require.NoError(t, os.Symlink(target, filepath.Join(root, "fixtures", "api.example.test.json")))

	_, err := recordpack.Write(root, host, linkRecordings(),
		recordpack.Options{Out: "fixtures/api.example.test.json", Force: true})
	require.Error(t, err)
	got, readErr := os.ReadFile(target)
	require.NoError(t, readErr)
	require.Equal(t, "original", string(got))
}

func TestWrite_RefusesAFixturesDirThatIsASymlinkOutsideTheRepository(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "fixtures")))

	_, err := recordpack.Write(root, host, linkRecordings(),
		recordpack.Options{Out: "fixtures/api.example.test.json"})
	require.Error(t, err)
	entries, readErr := os.ReadDir(outside)
	require.NoError(t, readErr)
	require.Empty(t, entries)
}

func TestWrite_RefusesAnAntifailureDirThatIsASymlink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(root, ".antifailure")))

	_, err := recordpack.Write(root, host, linkRecordings(),
		recordpack.Options{Out: "fixtures/api.example.test.json"})
	require.Error(t, err)
	entries, readErr := os.ReadDir(outside)
	require.NoError(t, readErr)
	require.Empty(t, entries)
}
