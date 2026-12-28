package invariant_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// jobsSchema is a queue a background worker drains. An invariant over it is the
// shape the polling exists for: the rows are wrong while the worker is busy and
// right once it has finished, and a single check at the end of the workflow
// would report a correct system as broken.
const jobsSchema = `
CREATE TABLE jobs (id bigint PRIMARY KEY, state text NOT NULL);
INSERT INTO jobs (id, state) SELECT g, 'queued' FROM generate_series(1, 3) g;
`

// unfinishedJobs selects the jobs that have not reached their result. It is a
// pure read, which is what the manifest requires of a polled statement.
const unfinishedJobs = `
SELECT id, state FROM jobs WHERE state <> 'done' ORDER BY id
`

// The worker is a second connection, because the invariant's own connection is
// busy with the read under test. The configuration is copied from the test's
// connection so it reaches the same per-test database.
func workerConn(t *testing.T, conn *pgx.Conn) *pgx.Conn {
	t.Helper()
	w, err := pgx.ConnectConfig(t.Context(), conn.Config().Copy())
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close(context.Background()) })
	return w
}

// pollEpoch is where the polling tests' clock starts. Only distances from it
// are asserted.
var pollEpoch = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

// pace ends the polling loop's pauses for a test, so the test decides how many
// polls there are and the machine does not.
//
// The loop's pause is the only thing waiting on clk. Each time the loop goes to
// sleep, pace calls between with the number of that pause, counting from one,
// and then advances clk by step, which ends the pause. The clock does not move
// while a real poll of the database runs, however long the machine takes over
// it, so load changes how long the test takes and never what it sees. These
// tests used the wall clock before, and on a loaded machine a single poll took
// longer than the whole timeout, so the loop made one poll where the test
// counted on five.
//
// between runs on pace's own goroutine, so it reports a failure by returning it
// rather than by calling t.Fatal there. The function pace returns stops it once
// Run has returned and says how many pauses it ended.
func pace(t *testing.T, clk *clock.Fake, step time.Duration, between func(pause int) error) func() int {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	pauses := 0
	var failed error
	go func() {
		defer close(done)
		for clk.BlockUntil(ctx, 1) == nil {
			pauses++
			if between != nil && failed == nil {
				failed = between(pauses)
			}
			clk.Advance(step)
		}
	}()
	return func() int {
		t.Helper()
		cancel()
		<-done
		require.NoError(t, failed)
		return pauses
	}
}

// A worker that finishes the jobs 600ms in is seen by a poll that checks every
// 100ms: the six looks at 0ms to 500ms see the queue busy, the worker finishes
// while the loop waits after the sixth, and the seventh look, at 600ms, sees the
// queue drained. The invariant is held, and the verdict arrived at 600ms rather
// than at the 5s timeout. This is the real thing the polling is for, against a
// real database, with a real transaction per poll. The worker runs at a moment
// on the clock the loop reads, so a slow poll cannot land it before the first
// look.
func TestAPolledInvariantHoldsOnceAWorkerHasFinishedTheJobs(t *testing.T) {
	ctx := t.Context()
	conn := connect(t)
	_, err := conn.Exec(ctx, jobsSchema)
	require.NoError(t, err)

	worker := workerConn(t, conn)
	clk := clock.NewFake(pollEpoch)
	stop := pace(t, clk, 100*time.Millisecond, func(pause int) error {
		if pause != 6 {
			return nil
		}
		_, err := worker.Exec(ctx, "UPDATE jobs SET state = 'done'")
		return err
	})

	s := invariant.Run(ctx, conn, []schema.Invariant{{
		Name: "jobs-finish", SQL: unfinishedJobs, Wait: "100ms", Timeout: "5s",
	}}, invariant.Options{Clock: clk, Redact: redact.New()})
	pauses := stop()

	require.Len(t, s.Results, 1)
	r := s.Results[0]
	require.NoError(t, r.Err)
	require.True(t, r.Held, "the worker finished inside the timeout, so the invariant must hold")
	require.False(t, r.TimedOut)
	require.Equal(t, 7, r.Attempts, "six looks at a busy queue, then the one after the worker that saw it drained")
	require.Equal(t, 6, pauses)
	require.Equal(t, 600*time.Millisecond, r.Waited, "a verdict that arrives in time must not wait out the timeout")
}

// A queue that is never drained is the other ordering. The worker gets through
// one of the three jobs during the last pause and no further, so the timeout
// passes with rows still there, and the evidence is what the boundary poll at
// 1s read: the two jobs left, not the three every earlier poll saw. The polls
// are at 0s, 250ms, 500ms, 750ms and 1s, five of them, because the clock moves
// only when the loop pauses.
func TestAPolledInvariantThatNeverHoldsTimesOutWithTheLastPollsRows(t *testing.T) {
	ctx := t.Context()
	conn := connect(t)
	_, err := conn.Exec(ctx, jobsSchema)
	require.NoError(t, err)

	worker := workerConn(t, conn)
	clk := clock.NewFake(pollEpoch)
	stop := pace(t, clk, 250*time.Millisecond, func(pause int) error {
		if pause != 4 {
			return nil
		}
		_, err := worker.Exec(ctx, "UPDATE jobs SET state = 'done' WHERE id = 1")
		return err
	})

	s := invariant.Run(ctx, conn, []schema.Invariant{{
		Name: "jobs-finish", SQL: unfinishedJobs, Wait: "250ms", Timeout: "1s",
	}}, invariant.Options{Clock: clk, Redact: redact.New()})
	pauses := stop()

	r := s.Results[0]
	require.NoError(t, r.Err)
	require.False(t, r.Held)
	require.True(t, r.TimedOut)
	require.True(t, r.Violated())
	require.Equal(t, 5, r.Attempts, "0s, 250ms, 500ms, 750ms and the boundary at 1s")
	require.Equal(t, 4, pauses, "one pause between each pair of polls, and none after the boundary")
	require.Equal(t, time.Second, r.Waited)
	require.Equal(t, []string{"id", "state"}, r.Columns)
	require.Equal(t, [][]string{{"2", "queued"}, {"3", "queued"}}, r.Rows,
		"the evidence is the boundary poll's read, made after the worker finished job 1")
}
