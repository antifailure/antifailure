package lock

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

// Two commands that start together on a branch whose last run was killed must
// not both come away holding it.
//
// Each read the dead owner, and each then removed "the stale lock" and
// published its own. Whichever removed second removed the first one's lock,
// which was live, and both held the branch.
//
// The overlap is arranged rather than raced for. The first reclaim is held at
// the moment the defect needs, after its last look at the lock and before its
// remove. The second is then started, and the test waits for one of two
// things: word that the second is waiting its turn, or the second coming back
// with the lock, which is the defect. Only then is the first let go, so a
// second that was not made to wait has already taken the lock the first is
// about to remove.
//
// Not parallel: it replaces a package variable, and the parallel tests of this
// package do not run until it has put the variable back.
func TestAcquire_OneDeadOwnersLockIsReclaimedByOnlyOneOfTwoRacingForIt(t *testing.T) {
	raceTwoReclaims(t)
}

// The same two commands, where the operating system's lock belongs to the
// process rather than to the open file, as it does on NFS under Linux. Two
// goroutines of one process, such as two operations of one MCP server, are
// still kept apart.
func TestAcquire_TwoReclaimsInOneProcessAreKeptApartWhereTheFileLockIsPerProcess(t *testing.T) {
	osGuard = func(*os.File) (bool, error) { return true, nil }
	defer func() { osGuard = tryGuard }()
	raceTwoReclaims(t)
}

func raceTwoReclaims(t *testing.T) {
	t.Helper()
	// A real process that has exited, so the identifier is genuinely dead.
	cmd := exec.Command("sh", "-c", "exit 0")
	require.NoError(t, cmd.Run())
	host, _ := os.Hostname()
	dead, err := json.Marshal(Owner{
		PID: cmd.Process.Pid, Host: host, Command: "af up",
		AcquiredAt: time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC),
	})
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "lock")
	require.NoError(t, os.WriteFile(path, dead, 0o600))

	firstInside := make(chan struct{})
	letFirstGo := make(chan struct{})
	secondWaiting := make(chan struct{})
	var removing, waiting atomic.Bool
	atReclaim = func(stage reclaimStage) {
		switch stage {
		case reclaimRemoving:
			// Only the first reclaim to get here is held. A second that gets
			// here while it is held is the defect, and goes straight through
			// so that the defect runs to its end. A flag and not a sync.Once,
			// which would make the second wait for the first.
			if removing.CompareAndSwap(false, true) {
				close(firstInside)
				<-letFirstGo
			}
		case reclaimWaiting:
			if waiting.CompareAndSwap(false, true) {
				close(secondWaiting)
			}
		}
	}
	defer func() { atReclaim = func(reclaimStage) {} }()

	now := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	first, second := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := Acquire(path, now, "af up")
		first <- err
	}()
	<-firstInside
	go func() {
		_, err := Acquire(path, now, "af env reap")
		second <- err
	}()

	var secondErr error
	secondDone := false
	select {
	case <-secondWaiting:
	case secondErr = <-second:
		secondDone = true
	}
	close(letFirstGo)
	firstErr := <-first
	if !secondDone {
		secondErr = <-second
	}

	holders := 0
	for _, err := range []error{firstErr, secondErr} {
		if err == nil {
			holders++
			continue
		}
		require.True(t, IsHeld(err), "the one that lost has to be told the lock is held: %v", err)
	}
	require.Equal(t, 1, holders, "a dead owner's lock was handed to %d holders", holders)
}

// A reclaim that had to wait its turn judges the lock again, and leaves one
// that has an owner by then. This is what the second of two racing commands
// finds once the first has finished: the dead owner's lock is gone and a live
// one is in its place, under the same name.
func TestReclaim_LeavesALockThatHasALiveOwner(t *testing.T) {
	host, _ := os.Hostname()
	path := filepath.Join(t.TempDir(), "lock")
	live, err := json.Marshal(Owner{PID: os.Getpid(), Host: host, Command: "af env reap",
		AcquiredAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, live, 0o600))

	require.NoError(t, reclaim(path))

	holder, held, err := Holder(path)
	require.NoError(t, err)
	require.True(t, held, "a lock its owner is alive to hold was removed as stale")
	require.Equal(t, "af env reap", holder.Command)
}

// The other side: a lock nobody is alive to hold is still removed, and so is
// one too damaged to say who held it.
func TestReclaim_RemovesALockNobodyHolds(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 0")
	require.NoError(t, cmd.Run())
	host, _ := os.Hostname()
	dead, err := json.Marshal(Owner{PID: cmd.Process.Pid, Host: host, Command: "af up",
		AcquiredAt: time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC)})
	require.NoError(t, err)

	for name, body := range map[string][]byte{"a dead owner": dead, "a truncated file": []byte(`{"pid":`)} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lock")
			require.NoError(t, os.WriteFile(path, body, 0o600))
			require.NoError(t, reclaim(path))
			_, statErr := os.Stat(path)
			require.True(t, os.IsNotExist(statErr), "the stale lock is still there: %v", statErr)
		})
	}
	// Nothing there at all is not a failure either: another reclaim got to it.
	require.NoError(t, reclaim(filepath.Join(t.TempDir(), "lock")))
}
