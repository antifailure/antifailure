package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/lock"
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
			unlock, err := lockGenerated(path, clock.New(), lockWait{each: time.Second, atMost: time.Minute})
			require.NoError(t, err)
			require.NoError(t, unlock())
			require.NoFileExists(t, path+".lock")
		})
	}
}

func TestLockGenerated_NamesTheFileAndTheProcessThatHasIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), generatedEnvFile)
	host, err := os.Hostname()
	require.NoError(t, err)
	owner, err := json.Marshal(lock.Owner{PID: os.Getpid(), Host: host, AcquiredAt: time.Now().Add(-time.Hour)})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path+".lock", owner, 0o600))
	_, err = lockGenerated(path, clock.New(), lockWait{each: 300 * time.Millisecond, atMost: time.Minute})
	require.ErrorContains(t, err, fmt.Sprintf("generated.env is locked by another af process (process %d, which has had it for 1h0m", os.Getpid()))
	require.ErrorContains(t, err, fmt.Sprintf("; if none is running, remove %s.lock", path))
}

// The value is there, so nobody makes a second one, and the lock is not left behind in
// silence.
func TestWriteGenerated_SaysThatTheLockWasLeftAfterTheValueWasWritten(t *testing.T) {
	refused := errors.New("refused")
	release = func(*lock.Lock) error { return refused }
	t.Cleanup(func() { release = (*lock.Lock).Release })
	root := t.TempDir()
	err := WriteGenerated(root, "SESSION_SECRET", "never-shown-7c1e")
	var left *LockLeftError
	require.ErrorAs(t, err, &left)
	require.ErrorIs(t, err, refused)
	require.ErrorContains(t, err, "SESSION_SECRET was written to generated.env")
	require.ErrorContains(t, err, GeneratedEnvPath(root)+".lock")
	require.NotContains(t, err.Error(), "never-shown-7c1e")
	names, err := GeneratedNames(root)
	require.NoError(t, err)
	require.Equal(t, []string{"SESSION_SECRET"}, names)
}

// Each look finds another holder. The clock moves only when the waiting writer pauses.
type queueClock struct {
	*clock.Fake
	next func()
}

func (c queueClock) Sleep(_ context.Context, d time.Duration) error {
	c.Advance(d)
	c.next()
	return nil
}

// Twenty writers at once on a slow disk were refused after ten seconds, while the others
// were getting done one by one.
func TestLockGenerated_WaitsForOneHolderAndNotForTheWholeQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), generatedEnvFile)
	host, err := os.Hostname()
	require.NoError(t, err)
	begin := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, until := range map[string]time.Duration{"a queue that ends": time.Minute, "a queue without an end": time.Hour} {
		t.Run(name, func(t *testing.T) {
			c := queueClock{Fake: clock.NewFake(begin)}
			c.next = func() {
				if c.Since(begin) >= until {
					require.NoError(t, os.Remove(path+".lock"))
					return
				}
				owner, err := json.Marshal(lock.Owner{PID: os.Getpid(), Host: host, AcquiredAt: c.Now()})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(path+".lock", owner, 0o600))
			}
			c.next()
			unlock, err := lockGenerated(path, c, generatedWait)
			if until < generatedWait.atMost {
				require.NoError(t, err)
				require.NoError(t, unlock())
				return
			}
			require.EqualError(t, err, "generated.env was in use for 2m0s, by one af process after another, so nothing was written; run this again when they are done")
			require.Equal(t, generatedWait.atMost, c.Since(begin))
		})
	}
}
