package invariant_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/invariant"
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

// A worker that finishes the jobs about 600ms in is seen by a poll that checks
// every 100ms: the invariant is held, it took more than one check, and the
// verdict arrived before the timeout. This is the real thing the polling is
// for, against a real database, with a real transaction per poll.
func TestAPolledInvariantHoldsOnceAWorkerHasFinishedTheJobs(t *testing.T) {
	conn := connect(t)
	_, err := conn.Exec(t.Context(), jobsSchema)
	require.NoError(t, err)

	worker := workerConn(t, conn)
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(600 * time.Millisecond)
		_, _ = worker.Exec(context.Background(), "UPDATE jobs SET state = 'done'")
	}()

	s := invariant.Run(t.Context(), conn, []schema.Invariant{{
		Name: "jobs-finish", SQL: unfinishedJobs, Wait: "100ms", Timeout: "5s",
	}}, invariant.Options{})
	<-done

	require.Len(t, s.Results, 1)
	r := s.Results[0]
	require.NoError(t, r.Err)
	require.True(t, r.Held, "the worker finished inside the timeout, so the invariant must hold")
	require.False(t, r.TimedOut)
	require.Greater(t, r.Attempts, 1, "the first look must have seen the queue still busy")
	require.Less(t, r.Waited, 5*time.Second, "a verdict that arrives in time must not wait out the timeout")
}

// A queue nobody drains is the other ordering: every poll sees the same rows,
// the timeout passes, and the final evidence is the rows the last poll read.
func TestAPolledInvariantThatNeverHoldsTimesOutWithTheLastPollsRows(t *testing.T) {
	conn := connect(t)
	_, err := conn.Exec(t.Context(), jobsSchema)
	require.NoError(t, err)

	s := invariant.Run(t.Context(), conn, []schema.Invariant{{
		Name: "jobs-finish", SQL: unfinishedJobs, Wait: "250ms", Timeout: "1s",
	}}, invariant.Options{})

	r := s.Results[0]
	require.NoError(t, r.Err)
	require.False(t, r.Held)
	require.True(t, r.TimedOut)
	require.True(t, r.Violated())
	require.GreaterOrEqual(t, r.Attempts, 4, "0s, 250ms, 500ms, 750ms and the boundary at 1s")
	require.Equal(t, []string{"id", "state"}, r.Columns)
	require.Equal(t, [][]string{{"1", "queued"}, {"2", "queued"}, {"3", "queued"}}, r.Rows)
}
