package invariant

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// fakeConnector hands out conns in order, the last one repeating, and counts
// every connect. connectErr, when set, makes the nth connect (from zero) fail.
type fakeConnector struct {
	conns      []*fakeConn
	connects   int
	connectErr func(n int) error
}

func (f *fakeConnector) connect(context.Context) (Conn, func(), error) {
	n := f.connects
	f.connects++
	if f.connectErr != nil {
		if err := f.connectErr(n); err != nil {
			return nil, nil, err
		}
	}
	i := n
	if i >= len(f.conns) {
		i = len(f.conns) - 1
	}
	return f.conns[i], func() {}, nil
}

// A connection that dies mid run is replaced before the next invariant. The
// dead connection is not used again, and the invariants after the replacement
// run on the fresh one, which is what made every later invariant fail before.
func TestRunWith_ADroppedConnectionIsReplacedBeforeTheNextInvariant(t *testing.T) {
	dead := &fakeConn{err: pgErr("08006")}
	alive := &fakeConn{err: errors.New("permission denied for relation orders")}
	fc := &fakeConnector{conns: []*fakeConn{dead, alive}}
	invs := []schema.Invariant{{Name: "one", SQL: "SELECT 1"}, {Name: "two", SQL: "SELECT 1"}, {Name: "three", SQL: "SELECT 1"}}

	s := RunWith(context.Background(), fc.connect, invs, Options{})

	require.Equal(t, 2, fc.connects, "one reconnect after the dead connection, none after the live one")
	require.Equal(t, 1, dead.calls, "the dead connection is never used again")
	require.Equal(t, 2, alive.calls, "invariants two and three are evaluated on the fresh connection")
	require.Len(t, s.Results, 3)
	for _, r := range s.Results {
		require.Error(t, r.Err)
		require.False(t, r.Held)
	}
}

// A reconnect that fails is a connection class error. A polled invariant
// retries it until the timeout, and the verdict is the error, never held and
// never a violation.
func TestRunWith_AFailedReconnectIsRetriedUntilTheTimeoutAndNeverHolds(t *testing.T) {
	dead := &fakeConn{err: pgErr("08006")}
	fc := &fakeConnector{
		conns:      []*fakeConn{dead},
		connectErr: func(n int) error { return nilIf(n != 0, errors.New("connection refused")) },
	}
	invs := []schema.Invariant{{Name: "polled", SQL: "SELECT 1", Timeout: "2s", Wait: "1s"}}

	s := RunWith(context.Background(), fc.connect, invs, Options{})

	r := s.Results[0]
	require.ErrorContains(t, r.Err, "reconnecting to the database")
	require.False(t, r.Held)
	require.False(t, r.Violated())
	require.False(t, r.TimedOut)
	require.Equal(t, 3, r.Attempts, "0s, 1s and the boundary at 2s")
	require.Equal(t, 3, fc.connects, "one connect per evaluation after the first connection died")
}

// An invariant with no timeout whose only connection cannot be opened is not
// run, and is reported as an error rather than held.
func TestRunWith_AnUnreachableDatabaseErrorsTheInvariantBeingRun(t *testing.T) {
	fc := &fakeConnector{connectErr: func(int) error { return errors.New("connection refused") }}
	invs := []schema.Invariant{{Name: "once", SQL: "SELECT 1"}}

	s := RunWith(context.Background(), fc.connect, invs, Options{})

	require.ErrorContains(t, s.Results[0].Err, "reconnecting to the database")
	require.False(t, s.Results[0].Held)
	require.Zero(t, s.Results[0].Attempts)
}

// Run cannot reconnect, and this documents it. The same dead connection is
// handed to every invariant, so each one fails with the first failure's kind.
func TestRun_CannotReconnectAndKeepsUsingTheSameConnection(t *testing.T) {
	conn := &fakeConn{err: pgErr("08006")}
	invs := []schema.Invariant{{Name: "one", SQL: "SELECT 1"}, {Name: "two", SQL: "SELECT 1"}}

	s := Run(context.Background(), conn, invs, Options{})

	require.Equal(t, 2, conn.calls, "the second invariant is asked of the same dead connection")
	require.Len(t, s.Results, 2)
}

// A violation was shown, then the database stopped answering until the
// deadline. The rows are still the evidence and the verdict is the violation,
// with a note saying the last checks could not reach the database.
func TestPoll_ADropAfterAViolationIsTheViolationWithANote(t *testing.T) {
	connErr := fmt.Errorf("invariant x: %w", pgErr("08006"))
	s := &scripted{results: []Result{violated(1), {Name: "x", Err: connErr}}}

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 3 * time.Second}, s.eval, newFakeClock())

	require.Equal(t, 4, r.Attempts, "0s violated, then drops at 1s, 2s and the boundary at 3s")
	require.NoError(t, r.Err)
	require.False(t, r.Held)
	require.True(t, r.Violated())
	require.True(t, r.TimedOut)
	require.Equal(t, [][]string{{"poll-1"}}, r.Rows, "the evidence is the last violating evaluation's rows")
	require.Equal(t, "The last 3 checks could not reach the database, so the rows are from the last one that did.", r.Note,
		"a note leaves the machine of the run, so it is ours alone")
	require.ErrorIs(t, r.WatchErr, connErr, "what the database said stays beside it")
	require.ErrorIs(t, Combine(r, start(), Seen{}, false).WatchErr, connErr)
}

// The database never answered, so nothing was shown either way. The verdict is
// the error: not held, not a violation, and no note, because there is no
// evidence to attach one to.
func TestPoll_ADropBeforeAnySuccessIsAnErrorAndNeverHeld(t *testing.T) {
	connErr := fmt.Errorf("invariant x: %w", pgErr("08006"))
	s := &scripted{results: []Result{{Name: "x", Err: connErr}}}

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 3 * time.Second}, s.eval, newFakeClock())

	require.ErrorIs(t, r.Err, connErr)
	require.False(t, r.Held)
	require.False(t, r.Violated())
	require.False(t, r.TimedOut)
	require.Empty(t, r.Note)
}

// Ordering table. The cases the polling loop must answer, each as a test above
// or below in this file. A cell that names no test is an unproven ordering.
//
//	ordering                                              verdict                       test
//	hold at once                                          held                          TestPoll_HoldsOnTheFirstEvaluationAndNeverPauses
//	violated, held                                        held                          TestPoll_HoldsAfterSeveralPollsAndReportsTheLastPollsVerdict
//	violated to the deadline                              violated, timed out          TestPoll_NeverHoldsAndTimesOutAfterAFinalBoundaryCheck
//	error, held                                           held (error retried)          TestPoll_AConnectionErrorIsRetriedAndAHoldThatFollowsIsSeen
//	violated, then drop to the deadline                   violated, note               TestPoll_ADropAfterAViolationIsTheViolationWithANote
//	drop to the deadline, no success ever                 error, never held            TestPoll_ADropBeforeAnySuccessIsAnErrorAndNeverHeld
//	SQL error after a violation                           error, never violated        TestPoll_ASQLErrorOnALaterPollFailsTheInvariantAtOnceAndIsNotRetried
//	drop during invariant 1 of 3                          1 error, 2 and 3 on fresh    TestRunWith_ADroppedConnectionIsReplacedBeforeTheNextInvariant
//	reconnect fails during a poll                         error after timeout          TestRunWith_AFailedReconnectIsRetriedUntilTheTimeoutAndNeverHolds
//	reconnect fails, one shot invariant                   error, never held            TestRunWith_AnUnreachableDatabaseErrorsTheInvariantBeingRun
//	Run (no reconnect), second invariant after drop       same dead conn (documented)  TestRun_CannotReconnectAndKeepsUsingTheSameConnection
//	single evaluation, dropped connection                 error, never held            TestCheck_WithoutATimeoutTheInvariantIsAskedOnceAndNothingIsPolled
//	cancel during a wait after a violation                cancelled, never violated    TestPoll_ACancelledRunStopsDuringTheWaitAndIsNeverViolated
//
// nilIf returns err when cond holds and nil otherwise, so a connect fails only
// on the chosen attempt.
func nilIf(cond bool, err error) error {
	if cond {
		return err
	}
	return nil
}
