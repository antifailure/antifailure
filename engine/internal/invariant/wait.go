package invariant

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// defaultWait is the pause between evaluations of a polled invariant that
// names a timeout but no wait. One second is long enough that a busy database
// is not hammered by a check that is waiting on a worker, and short enough
// that a worker which finishes in a few seconds is seen within a few seconds.
const defaultWait = time.Second

// evaluator makes one evaluation of an invariant's statement. In production it
// is one, which opens its own read only transaction, so every poll sees data
// committed since the last. Injected so the loop is tested with a script.
type evaluator func(ctx context.Context) Result

// clock is the time the polling loop reads and the pause it takes between
// evaluations. Injected so every ordering of polls, pauses and deadlines is
// tested without real sleeping, which would make the tests slow and would
// make a timing test depend on the load of the machine running it.
type clock interface {
	Now() time.Time
	// Sleep pauses for d, or returns the context's error if ctx ends first.
	Sleep(ctx context.Context, d time.Duration) error
}

// realClock is the clock production uses.
type realClock struct{}

// Now returns the wall clock.
func (realClock) Now() time.Time { return time.Now() }

// Sleep waits on a timer and gives way at once if the context ends first. The
// timer is stopped on the way out so a run that is cancelled does not leave a
// timer behind to fire into nothing.
func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// window is the polling schedule of one invariant, already parsed.
type window struct {
	wait    time.Duration
	timeout time.Duration
}

// windowOf parses an invariant's wait and timeout.
//
// The manifest validator refuses a malformed pair before a run starts, so this
// is only reached by a schema built in code. It still fails loudly rather than
// guessing, because a guessed timeout would silently change how long a
// correctness check is allowed to take.
func windowOf(inv schema.Invariant) (window, error) {
	timeout, err := manifest.ParseDuration(inv.Timeout)
	if err != nil {
		return window{}, fmt.Errorf("invariant %s: timeout: %w", inv.Name, err)
	}
	wait := defaultWait
	if inv.Wait != "" {
		wait, err = manifest.ParseDuration(inv.Wait)
		if err != nil {
			return window{}, fmt.Errorf("invariant %s: wait: %w", inv.Name, err)
		}
	}
	if timeout <= 0 || wait <= 0 {
		return window{}, fmt.Errorf("invariant %s: wait and timeout must be longer than zero", inv.Name)
	}
	return window{wait: wait, timeout: timeout}, nil
}

// check evaluates one invariant for Run.
//
// An invariant without a timeout is evaluated exactly once, by the same single
// evaluation as before polling existed, so a manifest that does not use the
// new fields behaves byte for byte as it did. Only an eventual invariant is
// polled.
func check(ctx context.Context, conn Conn, inv schema.Invariant, o Options) Result {
	if inv.Timeout == "" {
		return one(ctx, conn, inv, o)
	}
	w, err := windowOf(inv)
	if err != nil {
		return Result{Name: inv.Name, Description: inv.Description, Err: err}
	}
	eval := func(c context.Context) Result { return one(c, conn, inv, o) }
	return poll(ctx, inv.Name, inv.Description, w, eval, realClock{})
}

// poll evaluates an invariant until it holds, fails, or the timeout passes.
//
// The schedule is fixed, and it is the part worth reading closely:
//
//   - The first evaluation starts the clock. Every later one is judged against
//     the deadline that start sets, so Waited is measured from the first look,
//     not from when the function was called.
//   - A pause is never longer than the time left before the deadline. So the
//     pause that would overshoot is shortened to land exactly on the deadline.
//   - The evaluation after that last pause is the boundary check. It is a real
//     read of the data, not an assumption made at the sleep. A row that
//     appears in time is found by it, and a row that does not is reported
//     with the rows that boundary read saw.
//
// That makes the number of checks predictable: with a timeout of 30s and a wait
// of 1s the statement is read at 0s, 1s, and so on up to 30s, which is 31 reads.
//
// Error policy. A SQL error on a poll is the invariant's failure, not something
// to retry: polling stops at once with Err set, because a statement that errors
// once is a statement that is wrong, and waiting longer would only hide it. The
// one exception is a connection class error, which is retried until the timeout,
// because a database that restarts mid-wait has not told us anything about the
// data. If the timeout passes while the last error was of that class, Err is
// that error. A statement timeout (AF-AGT-010) and a write attempt (AF-AGT-011)
// are never retried, whatever wraps them, since a statement that runs too long
// once will run too long again.
func poll(ctx context.Context, name, description string, w window, eval evaluator, clk clock) Result {
	start := clk.Now()
	deadline := start.Add(w.timeout)
	attempts := 0
	for {
		// A cancelled run takes no further look. Checked before the evaluation
		// rather than only after the pause, so a cancellation that arrives
		// between two polls still stops the next one from starting.
		if err := ctx.Err(); err != nil {
			return cancelledPoll(name, description, err, attempts, clk.Now().Sub(start))
		}

		res := eval(ctx)
		attempts++
		now := clk.Now()

		// A poll that was cut short by cancellation is never a verdict. A
		// statement that returned rows just before the cancel still counts as
		// held, because held is a fact that was observed; rows are only ever
		// evidence of a violation when the run was allowed to finish.
		if !res.Held && ctx.Err() != nil {
			return cancelledPoll(name, description, ctx.Err(), attempts, now.Sub(start))
		}

		if res.Held {
			return settle(res, attempts, now.Sub(start), false)
		}
		if res.Err != nil && !connectionClass(res.Err) {
			return settle(res, attempts, now.Sub(start), false)
		}

		// Still violated, or a connection class error. Look again, unless this
		// was the boundary check, in which case the verdict stands.
		if !now.Before(deadline) {
			return settle(res, attempts, now.Sub(start), res.Err == nil)
		}

		pause := w.wait
		if left := deadline.Sub(now); pause > left {
			pause = left
		}
		if err := clk.Sleep(ctx, pause); err != nil {
			return cancelledPoll(name, description, err, attempts, clk.Now().Sub(start))
		}
	}
}

// settle records the polling facts on the verdict of the last poll.
//
// TimedOut is set only for a violation that outlived the timeout. An error
// that outlived it keeps Err and leaves TimedOut false, because the check did
// not finish, and the report must not present an unfinished check as a finding.
func settle(res Result, attempts int, waited time.Duration, timedOut bool) Result {
	res.Attempts = attempts
	res.Waited = waited
	res.TimedOut = timedOut
	return res
}

// cancelledPoll is the result of a run cancelled while the invariant was being
// polled. It carries no rows and no verdict, so it is never reported as
// violated: the run stopped, and the data was not shown to be wrong.
func cancelledPoll(name, description string, ctxErr error, attempts int, waited time.Duration) Result {
	return Result{
		Name:        name,
		Description: description,
		Err:         fmt.Errorf("invariant %s was not run to completion: %w", name, ctxErr),
		Attempts:    attempts,
		Waited:      waited,
	}
}

// connectionClass reports whether a failed poll is the kind worth retrying
// until the timeout: the database could not be reached or dropped the
// connection, rather than the statement being wrong.
//
// A statement timeout and a write attempt are refused before anything else is
// looked at, so a wrapped net error inside one of them is never retried.
func connectionClass(err error) bool {
	if errors.Is(err, aferrors.Coded(aferrors.AFAGT010)) || errors.Is(err, aferrors.Coded(aferrors.AFAGT011)) {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// A server error is decided by its SQLSTATE alone. The 08 class is
		// connection exception; 57P01 and 57P03 are the server shutting down
		// and not yet accepting connections, which are both "try again later".
		return strings.HasPrefix(pgErr.Code, "08") || pgErr.Code == "57P01" || pgErr.Code == "57P03"
	}
	if pgconn.SafeToRetry(err) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}
