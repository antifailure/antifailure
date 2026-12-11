package pgcopy

import (
	"context"
	"fmt"
	"time"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// SettlePolicy says how stable a database must look before work starts on it.
type SettlePolicy struct {
	Checks   int           // consecutive successful checks with an unchanged postmaster start time (default 3)
	Interval time.Duration // pause between checks (default 5s)
	Timeout  time.Duration // overall bound (default 5m)
}

// DefaultSettlePolicy returns the policy used when a provider supplies none.
func DefaultSettlePolicy() SettlePolicy {
	return SettlePolicy{
		Checks:   3,
		Interval: 5 * time.Second,
		Timeout:  5 * time.Minute,
	}
}

// WaitSettled returns nil once Checks consecutive probes succeed and report the
// SAME postmaster start time.
//
// WHY: a freshly created Supabase branch restarts its Postgres AFTER the API
// reports it healthy and after one query already answered, so the first restore
// into it is killed by the server ("terminating connection due to administrator
// command", SQLSTATE 57P01). A single successful ping is not proof the database
// is stable.
//
// Each probe opens one short connection with OpenDB(conn), runs
// SELECT pg_postmaster_start_time(), scans a time.Time, and closes the
// connection, each with its own 10 second context. A probe error resets the
// streak to zero and is remembered as the last error. A changed start time
// restarts the streak at one with the new time. Reaching Checks returns nil.
// When now() passes the deadline it returns an error of the form
// "pgcopy: the database did not settle within <timeout>: <what happened last>"
// with no connection string in the text; ctx cancellation returns ctx.Err().
// Zero fields of the policy take the defaults.
func WaitSettled(ctx context.Context, conn secrets.Value, p SettlePolicy, now func() time.Time, sleep Sleeper) error {
	return waitSettledWith(ctx, func(probeCtx context.Context) (time.Time, error) {
		return postmasterStartTime(probeCtx, conn)
	}, p, now, sleep)
}

// postmasterStartTime opens one short connection and reports when the server's
// postmaster started. Each call has its own 10 second context.
func postmasterStartTime(ctx context.Context, conn secrets.Value) (time.Time, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db, err := OpenDB(conn)
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = db.Close() }()
	var started time.Time
	if err := db.QueryRowContext(probeCtx, "SELECT pg_postmaster_start_time()").Scan(&started); err != nil {
		return time.Time{}, err
	}
	return started, nil
}

// waitSettledWith holds the settling logic. WaitSettled builds the probe it
// passes in.
func waitSettledWith(ctx context.Context, probe func(ctx context.Context) (time.Time, error), p SettlePolicy, now func() time.Time, sleep Sleeper) error {
	checks := p.Checks
	if checks <= 0 {
		checks = DefaultSettlePolicy().Checks
	}
	interval := p.Interval
	if interval <= 0 {
		interval = DefaultSettlePolicy().Interval
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = DefaultSettlePolicy().Timeout
	}

	deadline := now().Add(timeout)
	var streak int
	var last time.Time
	var lastError error
	restarts := 0

	for now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		started, err := probe(ctx)
		if err != nil {
			// A probe error breaks the streak: the server may be mid-restart,
			// so the next successful probe starts counting from zero again.
			streak = 0
			lastError = err
			if err := sleep(ctx, interval); err != nil {
				return err
			}
			continue
		}
		lastError = nil
		if streak > 0 && !started.Equal(last) {
			// The postmaster start time changed: the database restarted.
			// The new time becomes the new baseline and the streak restarts
			// at one with it.
			restarts++
			streak = 1
		} else if streak == 0 {
			streak = 1
		} else {
			streak++
		}
		last = started
		if streak >= checks {
			return nil
		}
		if err := sleep(ctx, interval); err != nil {
			return err
		}
	}

	if lastError != nil {
		return fmt.Errorf("pgcopy: the database did not settle within %s: %w", timeout, lastError)
	}
	return fmt.Errorf("pgcopy: the database did not settle within %s: kept restarting (%d start time changes)", timeout, restarts)
}
