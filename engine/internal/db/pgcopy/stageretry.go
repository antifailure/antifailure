// Package pgcopy holds the Postgres operations every database provider needs.
//
// This file retries a whole stage when the database goes away under it. A
// restore stage whose target restarts mid session dies with "FATAL:
// terminating connection due to administrator command" (SQLSTATE 57P01),
// and pgcopy's connect retry covers only establishing a connection: nothing
// retried a stage that was killed after it connected, so af golden refresh
// failed on a fresh Supabase branch.
//
// A stage may be repeated only when repeating it is safe. The caller states
// that by passing a stage that begins by emptying what it writes, so a
// second run starts from nothing instead of layering on top of a partial
// first run. This file never decides idempotency itself.
package pgcopy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// StagePolicy bounds how often a restarted stage is repeated.
type StagePolicy struct {
	// Attempts is the total attempts including the first. Default 4.
	Attempts int
	// Backoff is the pause before attempt 2, 3, and so on. Default
	// 15s, 30s, 60s; the last value repeats for every later attempt.
	Backoff []time.Duration
	// Also names failures other than a server restart that the caller knows
	// are safe to repeat because its stage starts by undoing what it did. It
	// returns the SQLSTATE the failure stands for. Nil means restarts only.
	Also func(err error) (sqlstate string, ok bool)
}

// AlreadyExists reports whether err is the target already holding an object
// the stage was creating, and the SQLSTATE that stands for. It is retryable only
// for a stage that empties its target first: something else created the object
// after the emptying (Supabase's migration replay did, with
// function "claim_free" already exists), and emptying again removes it. A data
// error is never one of these.
func AlreadyExists(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	text := strings.ToLower(err.Error())
	if restartData(text) || !strings.Contains(text, "already exists") {
		return "", false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && restartDataCode(pgErr.Code) {
		return "", false
	}
	switch {
	case strings.Contains(text, "function "), strings.Contains(text, "routine "), strings.Contains(text, "procedure "):
		return "42723", true
	case strings.Contains(text, "schema "):
		return "42P06", true
	case strings.Contains(text, "relation "), strings.Contains(text, "table "), strings.Contains(text, "sequence "), strings.Contains(text, "index "), strings.Contains(text, "view "):
		return "42P07", true
	}
	return "42710", true
}

// DefaultStagePolicy returns the default stage retry policy.
func DefaultStagePolicy() StagePolicy {
	return StagePolicy{
		Attempts: 4,
		Backoff: []time.Duration{
			15 * time.Second,
			30 * time.Second,
			60 * time.Second,
		},
	}
}

func (p StagePolicy) withDefaults() StagePolicy {
	def := DefaultStagePolicy()
	if p.Attempts <= 0 {
		p.Attempts = def.Attempts
	}
	if len(p.Backoff) == 0 {
		p.Backoff = def.Backoff
	}
	return p
}

// ServerRestart reports whether err is the database going away under a
// connected session, and the SQLSTATE it stands for.
//
// It reads err.Error() lowercased and any wrapped *pgconn.PgError through
// errors.As. A restart code or restart phrase wins unless the text also
// names a data error: a unique violation, a check, foreign key or not-null
// violation, invalid input syntax, an out of range value, or a PgError code
// starting with 22 or 23. A data error is never retried even when a restart
// message appears alongside it, because repeating the stage would repeat the
// rejection. A nil error is not a restart.
func ServerRestart(err error) (sqlstate string, ok bool) {
	if err == nil {
		return "", false
	}

	text := strings.ToLower(err.Error())

	// Data errors first: nothing about a lost connection makes repeating a
	// rejected write safe.
	if restartData(text) {
		return "", false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && restartDataCode(pgErr.Code) {
		return "", false
	}

	if pgErr != nil {
		switch pgErr.Code {
		case "57P01", "57P02", "57P03", "08006", "08003", "08000", "08001", "08004":
			return pgErr.Code, true
		}
	}

	for _, signal := range restartSignals {
		if strings.Contains(text, signal.text) {
			return signal.state, true
		}
	}
	return "", false
}

func restartData(text string) bool {
	return strings.Contains(text, "violates unique constraint") ||
		strings.Contains(text, "duplicate key value") ||
		strings.Contains(text, "violates check constraint") ||
		strings.Contains(text, "violates foreign key") ||
		strings.Contains(text, "violates not-null") ||
		strings.Contains(text, "invalid input syntax") ||
		strings.Contains(text, "out of range")
}

func restartDataCode(code string) bool {
	return len(code) >= 2 && (code[:2] == "22" || code[:2] == "23")
}

// restartSignals matches the invariant part of each restart message to the
// SQLSTATE the database stands for.
var restartSignals = []struct {
	text  string
	state string
}{
	{"terminating connection due to administrator command", "57P01"},
	{"terminating connection due to crash of another server process", "57P02"},
	{"the database system is starting up", "57P03"},
	{"the database system is shutting down", "57P03"},
	{"the database system is in recovery mode", "57P03"},
	{"cannot connect now", "57P03"},
	{"ssl connection has been closed unexpectedly", "08006"},
	{"server closed the connection unexpectedly", "08006"},
	{"connection reset by peer", "08006"},
	{"unexpected eof", "08006"},
	{"connection refused", "08001"},
}

// RetryStage runs stage; when it fails because the server restarted it runs
// it again from the start, bounded by p. Attempt 1 runs at once. Any other
// error is returned unchanged immediately. On a restart with attempts left it
// pauses p.Backoff for the next attempt and tries again; when every attempt
// fails it returns one error wrapping the last one. The stage itself must
// make repetition safe: it begins by emptying what it writes.
func RetryStage(ctx context.Context, name string, p StagePolicy, sleep Sleeper, stage func(ctx context.Context) error) error {
	p = p.withDefaults()

	var lastErr error
	var code string
	alsoUsed := false
	for attempt := 1; attempt <= p.Attempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		err := stage(ctx)
		if err == nil {
			return nil
		}

		lastErr = err
		state, restart := ServerRestart(err)
		if !restart && p.Also != nil {
			state, restart = p.Also(err)
			if restart {
				alsoUsed = true
			}
		}
		if !restart {
			return err
		}
		code = state

		if attempt == p.Attempts {
			break
		}

		idx := attempt - 1
		if idx >= len(p.Backoff) {
			idx = len(p.Backoff) - 1
		}
		if err := sleep(ctx, p.Backoff[idx]); err != nil {
			return fmt.Errorf("pgcopy: %s: sleep interrupted: %w", name, err)
		}
	}

	what := "the server kept restarting"
	if alsoUsed {
		what = "the target kept gaining objects"
	}
	return fmt.Errorf("pgcopy: %s failed after %d attempts, %s (SQLSTATE %s): %w", name, p.Attempts, what, code, lastErr)
}
