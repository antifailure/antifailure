package lock

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

// turnClock moves only when the caller that waits pauses. Then it lets the test change
// the lock, so what every look sees is arranged and no machine is too slow for it.
type turnClock struct {
	*clock.Fake
	path  string
	began time.Time
	next  func(waited time.Duration)
}

func (c *turnClock) Sleep(ctx context.Context, d time.Duration) error {
	c.Advance(d)
	c.next(c.waited())
	return ctx.Err()
}

func (c *turnClock) waited() time.Duration { return c.Since(c.began) }

func (c *turnClock) held(t *testing.T, by Owner) {
	t.Helper()
	body, err := json.Marshal(by)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(c.path, body, 0o600))
}

func newTurnClock(t *testing.T) (*turnClock, Owner) {
	t.Helper()
	host, err := os.Hostname()
	require.NoError(t, err)
	began := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := &turnClock{Fake: clock.NewFake(began), path: filepath.Join(t.TempDir(), "queue.lock"), began: began}
	return c, Owner{PID: os.Getpid(), Host: host, AcquiredAt: began.Add(-time.Hour)}
}

const (
	eachTurn = 10 * time.Second
	allTurns = 2 * time.Minute
)

// Everybody ahead gets done, and each has the lock for almost as long as one may.
func TestAcquireInTurn_OutlastsAQueueThatMovesOn(t *testing.T) {
	for name, change := range map[string]func(*Owner, time.Time){
		"the same process takes it again": func(o *Owner, now time.Time) { o.AcquiredAt = now },
		"another process on another host": func(o *Owner, _ time.Time) { o.Host += "x" },
	} {
		t.Run(name, func(t *testing.T) {
			c, holder := newTurnClock(t)
			c.held(t, holder)
			turns := 1
			c.next = func(waited time.Duration) {
				if waited < time.Duration(turns)*(eachTurn-time.Second) {
					return
				}
				if turns++; turns > 5 {
					require.NoError(t, os.Remove(c.path))
					return
				}
				change(&holder, c.Now())
				c.held(t, holder)
			}
			l, err := AcquireInTurn(t.Context(), c.path, c, "af", eachTurn, allTurns)
			require.NoError(t, err)
			require.Greater(t, c.waited(), 4*eachTurn, "the queue was not longer than one turn, so this checks nothing")
			require.NoError(t, l.Release())
		})
	}
}

// One that stands still is refused at the limit, also behind others that moved on.
func TestAcquireInTurn_RefusesOneThatStandsStill(t *testing.T) {
	for name, moved := range map[string]time.Duration{"from the start": 0, "after another": 7 * time.Second} {
		t.Run(name, func(t *testing.T) {
			c, holder := newTurnClock(t)
			c.held(t, holder)
			var changed time.Duration
			c.next = func(waited time.Duration) {
				if changed == 0 && moved > 0 && waited >= moved {
					changed = waited
					holder.AcquiredAt = c.Now()
					c.held(t, holder)
				}
			}
			_, err := AcquireInTurn(t.Context(), c.path, c, "af", eachTurn, allTurns)
			require.True(t, IsHeld(err), "%v", err)
			require.NotErrorIs(t, err, ErrStillPassedOn)
			require.Equal(t, changed+eachTurn, c.waited())
		})
	}
}

// Nobody waits for ever behind a queue without an end.
func TestAcquireInTurn_EndsBehindAnEndlessQueue(t *testing.T) {
	c, holder := newTurnClock(t)
	c.held(t, holder)
	c.next = func(waited time.Duration) {
		require.LessOrEqual(t, waited, allTurns, "it went on after the end")
		holder.AcquiredAt = c.Now()
		c.held(t, holder)
	}
	_, err := AcquireInTurn(t.Context(), c.path, c, "af", eachTurn, allTurns)
	require.ErrorIs(t, err, ErrStillPassedOn)
	require.True(t, IsHeld(err), "it does not say who has the lock: %v", err)
	require.Equal(t, allTurns, c.waited())
}

// A lock that goes away in the last pause is there to be taken, and no reason to refuse.
func TestAcquireInTurn_TakesALockThatGoesAwayAtTheLimit(t *testing.T) {
	c, holder := newTurnClock(t)
	c.held(t, holder)
	c.next = func(waited time.Duration) {
		if waited >= eachTurn {
			require.NoError(t, os.Remove(c.path))
		}
	}
	l, err := AcquireInTurn(t.Context(), c.path, c, "af", eachTurn, allTurns)
	require.NoError(t, err)
	require.Equal(t, eachTurn, c.waited())
	require.NoError(t, l.Release())
}

// A person who stops the command does not wait for the queue.
func TestAcquireInTurn_EndsWithItsCaller(t *testing.T) {
	c, holder := newTurnClock(t)
	c.held(t, holder)
	ctx, stop := context.WithCancel(t.Context())
	c.next = func(time.Duration) { stop() }
	_, err := AcquireInTurn(ctx, c.path, c, "af", eachTurn, allTurns)
	require.True(t, IsHeld(err), "%v", err)
	require.Less(t, c.waited(), eachTurn)
}
