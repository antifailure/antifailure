//go:build !windows

package check

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A timed out check stops the command and everything it started. The helper
// starts a grandchild and writes both pids down; after the timeout neither may
// still be running. Polled, because the kernel reaps a killed process a moment
// after the kill, not in the same instant.
func TestRun_TimeoutStopsTheCommandAndItsChildren(t *testing.T) {
	r := runner(t)
	pidFile := filepath.Join(t.TempDir(), "pids")
	spec := helperSpec("tree", 0, "tree", pidFile)
	spec.Timeout = 1500 * time.Millisecond

	res := one(t, r, spec)
	require.Equal(t, VerdictFail, res.Verdict)
	require.Contains(t, res.Detail, "timed out after 1.5s")

	data, err := os.ReadFile(pidFile)
	require.NoError(t, err, "the helper should have recorded both pids before it was stopped")
	fields := strings.Fields(string(data))
	require.Len(t, fields, 2)
	for _, f := range fields {
		pid, err := strconv.Atoi(f)
		require.NoError(t, err)
		requireGone(t, pid)
	}
}

// requireGone waits up to five seconds for a pid to stop existing. Signal zero
// tests for existence without sending anything.
func requireGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if err == syscall.ESRCH {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running after its check timed out (kill 0 said %v)", pid, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
