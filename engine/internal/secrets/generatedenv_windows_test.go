package secrets

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Windows refuses to remove a file that another program has open, such as a virus
// scanner. The lock then stayed for good, and every later write failed after ten
// seconds.
func TestLockGenerated_LetsGoAlsoWhenTheRemoveIsRefusedAtFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), generatedEnvFile)
	unlock, err := lockGenerated(path, time.Second)
	require.NoError(t, err)
	reader, err := os.Open(path + ".lock")
	require.NoError(t, err)
	defer func() { _ = reader.Close() }()
	require.Error(t, os.Remove(path+".lock"), "the refused remove was not arranged, so this checks nothing")
	time.AfterFunc(300*time.Millisecond, func() { _ = reader.Close() })
	unlock()
	require.NoFileExists(t, path+".lock")
	again, err := lockGenerated(path, time.Second)
	require.NoError(t, err)
	again()
}
