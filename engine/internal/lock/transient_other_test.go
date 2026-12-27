//go:build !windows

package lock

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// refusal is what a look at such a name fails with.
const refusal = syscall.ENOENT

// pendingRemove makes a lock that is part way through being let go until hold has
// passed: its name is taken and what it held is gone. A link to nothing is exactly
// that. release ends it early if the test ends first.
func pendingRemove(t *testing.T, hold time.Duration) (string, func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lock")
	require.NoError(t, os.Symlink(path+".gone", path))
	_, err := readFile(path)
	require.ErrorIs(t, err, refusal, "the remove in progress was not arranged, so this checks nothing")
	timer := time.AfterFunc(hold, func() { _ = os.Remove(path) })
	return path, func() { timer.Stop(); _ = os.Remove(path) }
}
