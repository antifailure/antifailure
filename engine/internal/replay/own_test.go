package replay

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/state"
)

func TestAStoreThatIsPartOfTheRepositoryIsNotRead(t *testing.T) {
	root := t.TempDir()
	store := Store{Root: filepath.Join(root, state.DirName, "replay"), Project: "shop"}
	id, err := store.PutBlob([]byte("{}"))
	require.NoError(t, err)
	for _, args := range [][]string{{"init", "-q"}, {"add", "-Af"}} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	_, err = store.Blob(id)
	require.ErrorContains(t, err, "AF-RUN-056")
	_, err = store.List("blobs")
	require.ErrorContains(t, err, "AF-RUN-056")
}
