package lock

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

var settlingClock = clock.NewFake(time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC))

// A caller that is ready to wait for the lock also waits for one that is being let
// go. It was given two seconds of its ten, and then failed although nothing was
// wrong.
func TestAcquireWithin_WaitsForALockThatIsBeingLetGo(t *testing.T) {
	path, release := pendingRemove(t, settleWithin+time.Second)
	defer release()
	l, err := AcquireWithin(t.Context(), path, settlingClock, "af up", 30*time.Second)
	require.NoError(t, err)
	require.NoError(t, l.Release())
}

// A name that stays blocked is still an answer, after the time the caller gave and
// with the reason.
func TestAcquireWithin_SaysWhyWhenTheLockStaysBlocked(t *testing.T) {
	path, release := pendingRemove(t, time.Hour)
	defer release()
	started := time.Now()
	_, err := AcquireWithin(t.Context(), path, settlingClock, "af up", 2500*time.Millisecond)
	require.GreaterOrEqual(t, time.Since(started), 2500*time.Millisecond, "it gave up before the caller's time was over")
	require.ErrorIs(t, err, refusal, "the refusal does not carry what the last look saw")
	require.ErrorContains(t, err, "still being let go after 2.5s")
	require.ErrorContains(t, err, "Run the command again")
}

// Without a wait, or with a short one, it has the two seconds that a remove can take.
func TestAcquire_GivesARemoveItsTwoSeconds(t *testing.T) {
	path, release := pendingRemove(t, time.Hour)
	defer release()
	for name, take := range map[string]func() (*Lock, error){
		"Acquire":                    func() (*Lock, error) { return Acquire(path, settlingClock, "af up") },
		"AcquireWithin and no wait":  func() (*Lock, error) { return AcquireWithin(t.Context(), path, settlingClock, "af up", 0) },
		"AcquireWithin a short wait": func() (*Lock, error) { return AcquireWithin(t.Context(), path, settlingClock, "af up", time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := take()
			require.ErrorContains(t, err, "still being let go after 2s")
		})
	}
}

// A person who stops the command does not wait for the rest of the time.
func TestAcquireWithin_EndsWithItsCallerWhileTheLockIsBeingLetGo(t *testing.T) {
	path, release := pendingRemove(t, 20*time.Second)
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := AcquireWithin(ctx, path, settlingClock, "af up", time.Minute)
	require.ErrorIs(t, err, refusal)
}

// Somebody who can wait for five minutes hears of a blocked file before that.
func TestAcquireWithin_LooksAtABlockedLockForHalfAMinuteAtMost(t *testing.T) {
	require.Equal(t, 2*time.Second, letGoWithin(0))
	require.Equal(t, 10*time.Second, letGoWithin(10*time.Second))
	require.Equal(t, 30*time.Second, letGoWithin(5*time.Minute))
}

// Not being able to write a file of its own says nothing about the lock, so nobody
// waits for it. On Windows a folder that cannot be written to is refused with the
// words of a remove in progress.
func TestPublish_AFolderItCannotWriteToIsNotAnAnswerAboutTheLock(t *testing.T) {
	err := publish(filepath.Join(t.TempDir(), "missing", "lock"), Owner{PID: 1})
	require.ErrorContains(t, err, "lock: stage")
	require.NotErrorIs(t, err, fs.ErrNotExist)
}

// Work that takes milliseconds passes the lock on as quickly, and somebody who
// waits for minutes does not keep the disk busy.
func TestAcquireWithin_AsksOftenAtFirstAndRarelyLater(t *testing.T) {
	require.Equal(t, 5*time.Millisecond, pollAfter(0))
	require.Equal(t, 100*time.Millisecond, pollAfter(time.Second))
	require.Equal(t, 250*time.Millisecond, pollAfter(5*time.Minute))
}
