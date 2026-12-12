package invariant

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// These tests drive the polling loop with a scripted evaluator and a fake
// clock, so every ordering of holds, violations, errors, deadlines and
// cancellations is exercised in microseconds and none of them depends on the
// load of the machine running the suite. The Postgres backed proof that one
// real poll sees a real change is in wait_postgres_test.go.

// fakeClock advances only when the loop sleeps, so Waited is exactly the sum
// of the pauses the loop asked for and no more.
type fakeClock struct {
	now     time.Time
	slept   []time.Duration
	onSleep func() // optional hook, run before the pause is taken
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if c.onSleep != nil {
		c.onSleep()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.slept = append(c.slept, d)
	c.now = c.now.Add(d)
	return nil
}

// scripted returns the results in order, and the last one forever after, and
// counts how many evaluations were made. The script never sees the clock, so
// a test states exactly what each evaluation found.
type scripted struct {
	results []Result
	calls   int
}

func (s *scripted) eval(ctx context.Context) Result {
	i := s.calls
	if i >= len(s.results) {
		i = len(s.results) - 1
	}
	s.calls++
	return s.results[i]
}

// violated is a poll that found rows. The row value carries the poll number,
// so a test can tell which poll's evidence it is looking at.
func violated(poll int) Result {
	return Result{Name: "x", Rows: [][]string{{fmt.Sprintf("poll-%d", poll)}}, Columns: []string{"id"}}
}

func held() Result { return Result{Name: "x", Held: true} }

// pgErr builds a server error with the given SQLSTATE, as pgx returns it.
func pgErr(code string) error { return &pgconn.PgError{Code: code, Message: "test " + code} }

func TestPoll_HoldsOnTheFirstEvaluationAndNeverPauses(t *testing.T) {
	s := &scripted{results: []Result{held()}}
	clk := newFakeClock()

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 10 * time.Second}, s.eval, clk)

	require.Equal(t, 1, s.calls)
	require.Equal(t, 1, r.Attempts)
	require.Zero(t, r.Waited)
	require.Empty(t, clk.slept, "a check that holds at once must not pause")
	require.True(t, r.Held)
	require.NoError(t, r.Err)
	require.False(t, r.TimedOut)
	require.False(t, r.Violated())
}

func TestPoll_HoldsAfterSeveralPollsAndReportsTheLastPollsVerdict(t *testing.T) {
	s := &scripted{results: []Result{violated(1), violated(2), held()}}
	clk := newFakeClock()

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 10 * time.Second}, s.eval, clk)

	require.Equal(t, 3, s.calls)
	require.Equal(t, 3, r.Attempts)
	require.Equal(t, 2*time.Second, r.Waited, "two pauses of one second between three looks")
	require.Equal(t, []time.Duration{time.Second, time.Second}, clk.slept)
	require.True(t, r.Held)
	require.NoError(t, r.Err)
	require.False(t, r.TimedOut)
	require.Empty(t, r.Rows, "a held invariant carries no rows: the evidence of the polls it failed is gone")
}

// The deadline is the boundary. With a 30 second timeout and a 1 second wait
// the statement is read at 0s, 1s, ... 30s, which is 31 reads and no more.
func TestPoll_NeverHoldsAndTimesOutAfterAFinalBoundaryCheck(t *testing.T) {
	s := &scripted{results: []Result{violated(1), violated(2)}}
	for i := 3; i <= 31; i++ {
		s.results = append(s.results, violated(i))
	}
	clk := newFakeClock()

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 30 * time.Second}, s.eval, clk)

	require.Equal(t, 31, s.calls)
	require.Equal(t, 31, r.Attempts)
	require.Equal(t, 30*time.Second, r.Waited)
	require.Len(t, clk.slept, 30)
	require.True(t, r.TimedOut)
	require.True(t, r.Violated(), "a violation that outlived the timeout is still a violation")
	require.NoError(t, r.Err)
	require.False(t, r.Held)
	require.Equal(t, [][]string{{"poll-31"}}, r.Rows, "the evidence is the last poll's rows, not the first")
}

// A timeout that is not a multiple of the wait must still end on the timeout
// exactly. The last pause is shortened to land on the deadline, and the look
// after it is the boundary check: 0s, 1s, 2s, and 2.5s.
func TestPoll_APauseThatWouldOvershootIsShortenedToLandOnTheDeadline(t *testing.T) {
	s := &scripted{results: []Result{violated(1)}}
	clk := newFakeClock()

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 2500 * time.Millisecond}, s.eval, clk)

	require.Equal(t, 4, r.Attempts)
	require.Equal(t, []time.Duration{time.Second, time.Second, 500 * time.Millisecond}, clk.slept)
	require.Equal(t, 2500*time.Millisecond, r.Waited)
	require.True(t, r.TimedOut)
}

// A statement error is the invariant's failure and is never retried, even
// after an earlier poll found rows. The second poll would have held, and the
// test proves it was not asked again: a retry that papered over a broken
// statement is exactly the mistake the policy exists to prevent.
func TestPoll_ASQLErrorOnALaterPollFailsTheInvariantAtOnceAndIsNotRetried(t *testing.T) {
	sqlErr := fmt.Errorf("invariant x: %w", pgErr("42703"))
	s := &scripted{results: []Result{violated(1), {Name: "x", Err: sqlErr}, held()}}
	clk := newFakeClock()

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 10 * time.Second}, s.eval, clk)

	require.Equal(t, 2, s.calls, "a SQL error must stop the polling, not be retried")
	require.Equal(t, 2, r.Attempts)
	require.Equal(t, []time.Duration{time.Second}, clk.slept)
	require.ErrorIs(t, r.Err, sqlErr)
	require.False(t, r.Held)
	require.False(t, r.TimedOut)
	require.False(t, r.Violated(), "an error is not a verdict of violation")
}

// A connection class error is retried, and a database that comes back in time
// gives the true verdict. The ordering that matters is error then held, which
// a naive loop that stops at any error would get wrong.
func TestPoll_AConnectionErrorIsRetriedAndAHoldThatFollowsIsSeen(t *testing.T) {
	connErr := fmt.Errorf("invariant x: %w", pgErr("08006"))
	s := &scripted{results: []Result{{Name: "x", Err: connErr}, {Name: "x", Err: connErr}, held()}}
	clk := newFakeClock()

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 10 * time.Second}, s.eval, clk)

	require.Equal(t, 3, s.calls)
	require.Equal(t, 3, r.Attempts)
	require.True(t, r.Held)
	require.NoError(t, r.Err)
	require.False(t, r.TimedOut)
}

// A connection error that never clears is reported as that error, not as a
// violation and not as a timeout of the data. The check did not finish.
func TestPoll_AConnectionErrorThatOutlivesTheTimeoutIsTheVerdict(t *testing.T) {
	connErr := fmt.Errorf("invariant x: %w", pgErr("57P01"))
	s := &scripted{results: []Result{{Name: "x", Err: connErr}}}
	clk := newFakeClock()

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 3 * time.Second}, s.eval, clk)

	require.Equal(t, 4, r.Attempts, "0s, 1s, 2s and the boundary at 3s")
	require.Equal(t, 3*time.Second, r.Waited)
	require.ErrorIs(t, r.Err, connErr)
	require.False(t, r.TimedOut, "an unfinished check must not be presented as a finding")
	require.False(t, r.Violated())
	require.False(t, r.Held)
}

// A statement timeout is never retried, even though a wrapped network error
// could sit underneath it. Retrying a statement that ran too long would spend
// the whole timeout re-running it.
func TestPoll_AStatementTimeoutIsNeverRetried(t *testing.T) {
	timeoutErr := aferrors.Wrap(&net.OpError{Op: "read", Err: io.EOF}, aferrors.AFAGT010,
		"invariant", "x", "timeout", "30s")
	s := &scripted{results: []Result{{Name: "x", Err: timeoutErr}, held()}}
	clk := newFakeClock()

	r := poll(context.Background(), "x", "", window{wait: time.Second, timeout: 10 * time.Second}, s.eval, clk)

	require.Equal(t, 1, s.calls)
	require.Equal(t, 1, r.Attempts)
	require.Empty(t, clk.slept)
	require.ErrorIs(t, r.Err, timeoutErr)
}

// A run cancelled while waiting stops before the next evaluation. The result is
// unfinished, never a violation, and says why in the terms Run uses.
func TestPoll_ACancelledRunStopsDuringTheWaitAndIsNeverViolated(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &scripted{results: []Result{violated(1), violated(2)}}
	clk := newFakeClock()
	clk.onSleep = cancel

	r := poll(ctx, "no-orphan-orders", "", window{wait: time.Second, timeout: 10 * time.Second}, s.eval, clk)

	require.Equal(t, 1, s.calls, "no further evaluation after the cancellation")
	require.Equal(t, 1, r.Attempts)
	require.ErrorIs(t, r.Err, context.Canceled)
	require.Contains(t, r.Err.Error(), "invariant no-orphan-orders was not run to completion")
	require.False(t, r.Violated(), "a run that was stopped has not shown the data to be wrong")
	require.False(t, r.Held)
	require.False(t, r.TimedOut)
}

// A cancellation that lands during an evaluation which returned rows does not
// turn those rows into a verdict either: the run did not complete the check.
func TestPoll_ACancelDuringAnEvaluationDoesNotMakeItsRowsAVerdict(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	eval := func(c context.Context) Result {
		cancel()
		return violated(1)
	}

	r := poll(ctx, "x", "", window{wait: time.Second, timeout: 10 * time.Second}, eval, newFakeClock())

	require.Equal(t, 1, r.Attempts)
	require.ErrorIs(t, r.Err, context.Canceled)
	require.False(t, r.Violated())
}

// A cancellation that lands during an evaluation which held is still a hold:
// the fact was observed before the run stopped.
func TestPoll_AHoldObservedBeforeACancelStandsAsAHold(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	eval := func(c context.Context) Result {
		cancel()
		return held()
	}

	r := poll(ctx, "x", "", window{wait: time.Second, timeout: 10 * time.Second}, eval, newFakeClock())

	require.True(t, r.Held)
	require.NoError(t, r.Err)
	require.Equal(t, 1, r.Attempts)
}

// A run cancelled before the first look takes no look at all.
func TestPoll_ARunCancelledBeforeTheFirstLookEvaluatesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &scripted{results: []Result{held()}}

	r := poll(ctx, "x", "", window{wait: time.Second, timeout: 10 * time.Second}, s.eval, newFakeClock())

	require.Zero(t, s.calls)
	require.ErrorIs(t, r.Err, context.Canceled)
	require.False(t, r.Held)
}

// The classification table is the policy, stated once. Each case is a failure
// the loop could meet and the answer it must give.
func TestConnectionClass_TheRetryPolicyForEachKindOfFailure(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"connection exception 08000", pgErr("08000"), true},
		{"connection failure 08006", pgErr("08006"), true},
		{"server shutting down 57P01", pgErr("57P01"), true},
		{"cannot connect now 57P03", pgErr("57P03"), true},
		{"undefined column is a wrong statement", pgErr("42703"), false},
		{"query canceled is a statement timeout", pgErr("57014"), false},
		{"net error is a dropped connection", &net.OpError{Op: "read", Err: io.EOF}, true},
		{"EOF is a dropped connection", io.EOF, true},
		{"unexpected EOF is a dropped connection", io.ErrUnexpectedEOF, true},
		{"an ordinary error is not retried", errors.New("something else"), false},
		{"AF-AGT-010 is never retried even around a net error",
			aferrors.Wrap(&net.OpError{Op: "read", Err: io.EOF}, aferrors.AFAGT010), false},
		{"AF-AGT-011 is never retried",
			aferrors.Wrap(pgErr("25006"), aferrors.AFAGT011), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, connectionClass(c.err))
		})
	}
}

// Through the real evaluation path: a connection that the database refuses is
// retried until the timeout, and the same refusal shape but a wrong statement
// is not. A fake connection counts the transactions it was asked to open, which
// is one per evaluation, so the count is the number of polls.
type fakeConn struct {
	calls int
	err   error
}

func (f *fakeConn) BeginTx(ctx context.Context, _ pgx.TxOptions) (pgx.Tx, error) {
	f.calls++
	return nil, f.err
}

func TestCheck_WithoutATimeoutTheInvariantIsAskedOnceAndNothingIsPolled(t *testing.T) {
	conn := &fakeConn{err: errors.New("refused")}
	inv := schema.Invariant{Name: "no-orphan-orders", SQL: "SELECT 1 FROM orders"}

	r := check(context.Background(), sessionOf(conn), inv, Options{})

	require.Equal(t, 1, conn.calls, "one evaluation, exactly as before polling existed")
	require.Zero(t, r.Attempts, "a result that was not polled carries no attempts")
	require.Zero(t, r.Waited)
	require.False(t, r.TimedOut)
	require.Error(t, r.Err)
	require.Contains(t, r.Err.Error(), "invariant no-orphan-orders: opening a read only transaction")
}

func TestCheck_ANonConnectionFailureWithATimeoutStopsAfterOneLook(t *testing.T) {
	// A failure to open the transaction that is not a connection class error
	// must end the poll at once. The real clock is used here on purpose: a
	// stop-at-once path that slept would show up as a delay in this test.
	conn := &fakeConn{err: errors.New("permission denied for relation orders")}
	inv := schema.Invariant{Name: "no-orphan-orders", SQL: "SELECT 1 FROM orders", Timeout: "1h", Wait: "1s"}

	started := time.Now()
	r := check(context.Background(), sessionOf(conn), inv, Options{})

	require.Equal(t, 1, conn.calls)
	require.Equal(t, 1, r.Attempts)
	require.True(t, time.Since(started) < 5*time.Second, "a stop at once must not sleep")
	require.Error(t, r.Err)
}

func TestCheck_AMalformedTimeoutIsAnErrorAndNeverASilentSingleCheck(t *testing.T) {
	conn := &fakeConn{err: errors.New("never reached")}
	inv := schema.Invariant{Name: "x", SQL: "SELECT 1 FROM orders", Timeout: "soon"}

	r := check(context.Background(), sessionOf(conn), inv, Options{})

	require.Zero(t, conn.calls, "a timeout that does not parse must not run the statement at all")
	require.ErrorContains(t, r.Err, "invariant x: timeout")
	require.False(t, r.Violated())
}

func TestWindowOf_DefaultsTheWaitToOneSecond(t *testing.T) {
	w, err := windowOf(schema.Invariant{Name: "x", Timeout: "30s"})
	require.NoError(t, err)
	require.Equal(t, time.Second, w.wait)
	require.Equal(t, 30*time.Second, w.timeout)

	w, err = windowOf(schema.Invariant{Name: "x", Timeout: "5m", Wait: "250ms"})
	require.NoError(t, err)
	require.Equal(t, 250*time.Millisecond, w.wait)
	require.Equal(t, 5*time.Minute, w.timeout)
}

// A cancellation that lands during the boundary evaluation, the check made once
// the clock has reached the deadline, must not turn that evaluation's rows into
// a timed out violation. The run stopped before the verdict was known, so the
// result is unfinished: an error, not TimedOut, and not Violated.
func TestPoll_ACancelDuringTheBoundaryEvaluationIsNotATimeoutVerdict(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	eval := func(c context.Context) Result {
		calls++
		if calls == 3 { // the boundary: 0s, 1s, then the deadline at 2s
			cancel()
		}
		return violated(calls)
	}

	r := poll(ctx, "x", "", window{wait: time.Second, timeout: 2 * time.Second}, eval, newFakeClock())

	require.Equal(t, 3, calls, "the boundary evaluation was made, and nothing after it")
	require.Equal(t, 3, r.Attempts)
	require.ErrorIs(t, r.Err, context.Canceled)
	require.Contains(t, r.Err.Error(), "invariant x was not run to completion")
	require.False(t, r.TimedOut, "a cancelled boundary check is not a timed out verdict")
	require.False(t, r.Violated(), "rows from a run that was stopped are not evidence of a violation")
	require.False(t, r.Held)
}

// sessionOf wraps one fixed connection as a run's session, the way Run does.
func sessionOf(conn Conn) *session {
	return &session{connect: func(context.Context) (Conn, func(), error) { return conn, func() {}, nil }}
}
