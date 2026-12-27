package secrets

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Nobody has to remove a file by hand after a crash, or after an update from a
// version that wrote no owner into its lock.
func TestLockGenerated_TakesOverALockNobodyHolds(t *testing.T) {
	gone := exec.Command(os.Args[0], "-test.run=^$")
	require.NoError(t, gone.Run())
	host, err := os.Hostname()
	require.NoError(t, err)
	for name, left := range map[string]string{
		"of a process that has ended": fmt.Sprintf(`{"pid":%d,"host":%q}`, gone.Process.Pid, host),
		"without an owner":            "",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), generatedEnvFile)
			require.NoError(t, os.WriteFile(path+".lock", []byte(left), 0o600))
			unlock, err := lockGenerated(path, time.Second)
			require.NoError(t, err)
			unlock()
			require.NoFileExists(t, path+".lock")
		})
	}
}

func TestLockGenerated_NamesTheFileAndTheProcessThatHasIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), generatedEnvFile)
	unlock, err := lockGenerated(path, time.Second)
	require.NoError(t, err)
	defer unlock()
	_, err = lockGenerated(path, 300*time.Millisecond)
	require.EqualError(t, err, fmt.Sprintf("generated.env is locked by another af process (process %d); if none is running, remove %s.lock", os.Getpid(), path))
}
