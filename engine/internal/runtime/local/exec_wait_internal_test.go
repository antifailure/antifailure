package local

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The exit code of an exec that has closed its output is only trusted once the
// daemon reports it has stopped running. These tests drive waitExit with fakes,
// so the polling rule is checked without a Docker daemon.

func TestWaitExit_ReturnsTheExitCodeOnceTheExecStopsRunning(t *testing.T) {
	calls := 0
	inspect := func(context.Context) (bool, int, error) {
		calls++
		if calls < 3 {
			return true, 0, nil
		}
		return false, 7, nil
	}

	exit, timedOut, err := waitExit(context.Background(), inspect, time.Millisecond)
	require.NoError(t, err)
	require.False(t, timedOut)
	require.Equal(t, 7, exit, "the exit code of the finished process, not the zero it reported while running")
	require.Equal(t, 3, calls, "it keeps polling while the exec is still running")
}

func TestWaitExit_ARunningExecPastTheDeadlineIsTimedOutWithNoExitCode(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	inspect := func(context.Context) (bool, int, error) {
		return true, 0, nil
	}

	exit, timedOut, err := waitExit(ctx, inspect, time.Millisecond)
	require.NoError(t, err)
	require.True(t, timedOut)
	require.Equal(t, 0, exit)
}

func TestWaitExit_AnInspectErrorIsReturnedAsAnError(t *testing.T) {
	boom := errors.New("daemon refused the inspect")
	inspect := func(context.Context) (bool, int, error) {
		return false, 0, boom
	}

	_, timedOut, err := waitExit(context.Background(), inspect, time.Millisecond)
	require.ErrorIs(t, err, boom)
	require.False(t, timedOut)
}

func TestWaitExit_AnInspectFailureCausedByTheDeadlineIsATimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	inspect := func(c context.Context) (bool, int, error) {
		<-c.Done()
		return false, 0, c.Err()
	}

	_, timedOut, err := waitExit(ctx, inspect, time.Millisecond)
	require.NoError(t, err, "a deadline that ends the inspect is a command that did not finish, not a broken daemon")
	require.True(t, timedOut)
}
