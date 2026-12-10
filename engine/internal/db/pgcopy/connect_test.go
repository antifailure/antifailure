// Package pgcopy holds the Postgres operations every database provider needs.
package pgcopy

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
)

// recordingSleeper records requested pauses and returns immediately.
type recordingSleeper struct {
	pauses []time.Duration
}

func (r *recordingSleeper) Sleep(ctx context.Context, d time.Duration) error {
	r.pauses = append(r.pauses, d)
	return nil
}

// timeoutError implements net.Error for testing.
type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// TestOpenDB_RetriesResetConnections: ResetFirst 2; a SELECT 1 query through
// OpenDBWith succeeds; ResetCount()==2 (exact, now that the fake decides reset
// in acceptLoop under the mutex) and Accepted()>=3 (pgx itself may dial more
// than once while a server resets; a single pgx.ConnectConfig against an always
// resetting server produced 2 accepts, so the exact accept count is not a
// property of our code).
// What breaks if removed: connection retries on reset would not work, failing
// on the first reset instead of succeeding on the third attempt.
func TestOpenDB_RetriesResetConnections(t *testing.T) {
	wire := fakes.NewPgWire(t, fakes.PgWireOptions{ResetFirst: 2})

	conn := secrets.New(wire.URL())

	db, err := OpenDBWith(conn, ConnectPolicy{
		Attempts:      4,
		PerAddress:    10 * time.Second,
		MaxPerAddress: 30 * time.Second,
		Backoff:       1 * time.Millisecond,
		MaxBackoff:    10 * time.Millisecond,
		Jitter:        func(max time.Duration) time.Duration { return 0 },
		Sleep:         func(_ context.Context, d time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatalf("OpenDBWith failed: %v", err)
	}
	defer db.Close()

	var one int
	if err := db.QueryRowContext(context.Background(), "SELECT 1").Scan(&one); err != nil {
		t.Fatalf("query failed: %v", err)
	}
	if one != 1 {
		t.Fatalf("expected 1, got %d", one)
	}

	if wire.ResetCount() != 2 {
		t.Fatalf("expected exactly 2 resets, got %d", wire.ResetCount())
	}
	if wire.Accepted() < 3 {
		t.Fatalf("expected at least 3 accepted connections, got %d", wire.Accepted())
	}
}

// TestOpenDB_GivesUpAndSaysHowManyAndWhere: AlwaysReset, Attempts 3; error is
// *ConnectError, Attempts==3, Addresses contains the listener's host:port,
// message contains "after 3 attempts" and the address, errors.Is(err,
// syscall.ECONNRESET) or a net.Error holds via Unwrap; Accepted()>=3.
// What breaks if removed: connection failures would not be wrapped in a
// ConnectError with attempt count and addresses, making debugging harder.
// sql.OpenDB connects lazily, so the query below triggers the connection and the error.
func TestOpenDB_GivesUpAndSaysHowManyAndWhere(t *testing.T) {
	wire := fakes.NewPgWire(t, fakes.PgWireOptions{AlwaysReset: true})

	conn := secrets.New(wire.URL())

	db, err := OpenDBWith(conn, ConnectPolicy{
		Attempts:      3,
		PerAddress:    10 * time.Second,
		MaxPerAddress: 30 * time.Second,
		Backoff:       1 * time.Millisecond,
		MaxBackoff:    10 * time.Millisecond,
		Jitter:        func(max time.Duration) time.Duration { return 0 },
		Sleep:         func(_ context.Context, d time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatalf("OpenDBWith failed: %v", err)
	}
	defer db.Close()

	// sql.OpenDB connects lazily; run a query to trigger connection
	ctx := context.Background()
	var one int
	err = db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
	t.Logf("QueryRow returned: err=%v, accepted=%d, resetCount=%d", err, wire.Accepted(), wire.ResetCount())
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	var connectErr *ConnectError
	if !errors.As(err, &connectErr) {
		t.Fatalf("expected *ConnectError, got %T: %v", err, err)
	}

	if connectErr.Attempts != 3 {
		t.Fatalf("expected Attempts=3, got %d", connectErr.Attempts)
	}

	if len(connectErr.Addresses) == 0 {
		t.Fatal("expected Addresses to contain host:port")
	}
	addr := connectErr.Addresses[0]
	if !strings.Contains(addr, ":") {
		t.Fatalf("expected address to contain host:port, got %q", addr)
	}

	msg := connectErr.Error()
	if !strings.Contains(msg, "after 3 attempts") {
		t.Fatalf("error message should contain 'after 3 attempts', got %q", msg)
	}
	if !strings.Contains(msg, addr) {
		t.Fatalf("error message should contain address %q, got %q", addr, msg)
	}

	// Check that unwrapping works
	unwrapped := errors.Unwrap(connectErr)
	if unwrapped == nil {
		t.Fatal("expected unwrapped error")
	}

	var netErr net.Error
	if !errors.As(unwrapped, &netErr) {
		var sysErr syscall.Errno
		if !errors.As(unwrapped, &sysErr) || sysErr != syscall.ECONNRESET {
			t.Fatalf("expected net.Error or syscall.ECONNRESET via Unwrap, got %T: %v", unwrapped, unwrapped)
		}
	}

	if wire.Accepted() < 3 {
		t.Fatalf("expected at least 3 accepted connections, got %d", wire.Accepted())
	}
}

// TestOpenDB_DoesNotRetryABadPassword: RejectWith 28P01; RejectCount()==1
// (exact) and Accepted()>=1 (pgx may dial more than once even for a single
// connection attempt; the exact accept count is not a property of our code).
// Error is not a *ConnectError and unwraps to *pgconn.PgError code 28P01.
// What breaks if removed: authentication failures would be retried, potentially
// locking accounts and wasting time on errors that cannot succeed.
// sql.OpenDB connects lazily, so the query below triggers the connection and the error.
func TestOpenDB_DoesNotRetryABadPassword(t *testing.T) {
	wire := fakes.NewPgWire(t, fakes.PgWireOptions{RejectWith: "28P01"})

	conn := secrets.New(wire.URL())

	db, err := OpenDBWith(conn, ConnectPolicy{
		Attempts:      4,
		PerAddress:    10 * time.Second,
		MaxPerAddress: 30 * time.Second,
		Backoff:       1 * time.Millisecond,
		MaxBackoff:    10 * time.Millisecond,
		Jitter:        func(max time.Duration) time.Duration { return 0 },
		Sleep:         func(_ context.Context, d time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatalf("OpenDBWith failed: %v", err)
	}
	defer db.Close()

	// sql.OpenDB connects lazily; run a query to trigger connection
	ctx := context.Background()
	var one int
	err = db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	var connectErr *ConnectError
	if errors.As(err, &connectErr) {
		t.Fatalf("expected non-ConnectError for bad password, got ConnectError")
	}

	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected *pgconn.PgError via Unwrap, got %T: %v", err, err)
	}
	if pgErr.Code != "28P01" {
		t.Fatalf("expected code 28P01, got %s", pgErr.Code)
	}

	if wire.RejectCount() != 1 {
		t.Fatalf("expected exactly 1 rejection, got %d", wire.RejectCount())
	}
	if wire.Accepted() < 1 {
		t.Fatalf("expected at least 1 accepted connection, got %d", wire.Accepted())
	}
}

// TestOpenDB_StopsWhenTheContextEnds: AlwaysReset, a real sleep policy with
// large Backoff, cancel the context 50ms in; returns within 1 second with a
// context error.
// What breaks if removed: cancelled contexts would not be respected during
// retry backoff, causing operations to continue past their deadline.
func TestOpenDB_StopsWhenTheContextEnds(t *testing.T) {
	wire := fakes.NewPgWire(t, fakes.PgWireOptions{AlwaysReset: true})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	conn := secrets.New(wire.URL())

	start := time.Now()
	db, err := OpenDBWith(conn, ConnectPolicy{
		Attempts:      10,
		PerAddress:    10 * time.Second,
		MaxPerAddress: 30 * time.Second,
		Backoff:       1 * time.Second,
		MaxBackoff:    2 * time.Second,
		Jitter:        func(max time.Duration) time.Duration { return 0 },
		Sleep:         nil, // real sleep
	})
	if err != nil {
		t.Fatalf("OpenDBWith failed: %v", err)
	}
	defer db.Close()

	// Use the db with the context to trigger connection
	var one int
	err = db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if db != nil {
		db.Close()
	}

	if elapsed > 1*time.Second {
		t.Fatalf("took too long (%v), should return within 1 second when context cancelled", elapsed)
	}

	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context error, got %v", err)
	}
}

// TestConnectPolicy_TimeoutScales: table: attempts 1..6 with defaults give
// 10s, 15s, 22.5s, 30s, 30s, 30s.
// What breaks if removed: timeout scaling would not match the documented
// formula, causing either too-short or too-long timeouts.
func TestConnectPolicy_TimeoutScales(t *testing.T) {
	tests := []struct {
		attempt     int
		expected    time.Duration
		description string
	}{
		{1, 10 * time.Second, "attempt 1"},
		{2, 15 * time.Second, "attempt 2"},
		{3, 22500 * time.Millisecond, "attempt 3"},
		{4, 30 * time.Second, "attempt 4"},
		{5, 30 * time.Second, "attempt 5"},
		{6, 30 * time.Second, "attempt 6"},
	}

	p := DefaultConnectPolicy()
	for _, tc := range tests {
		got := p.TimeoutFor(tc.attempt)
		if got != tc.expected {
			t.Errorf("%s: TimeoutFor(%d) = %v, want %v", tc.description, tc.attempt, got, tc.expected)
		}
	}
}

// TestBackoff_DoublesAndIsCapped: record the pauses requested through Sleep
// across 5 failing attempts with Backoff 250ms, MaxBackoff 1s, Jitter returning
// max: pauses are 250ms, 500ms, 1s, 1s (plus nothing else), proving cap and
// doubling and that jitter is added within bounds.
// What breaks if removed: backoff would not double or cap correctly, causing
// either too-aggressive or too-timid retries.
// sql.OpenDB connects lazily, so the query below triggers the connection and the error.
func TestBackoff_DoublesAndIsCapped(t *testing.T) {
	wire := fakes.NewPgWire(t, fakes.PgWireOptions{AlwaysReset: true})

	conn := secrets.New(wire.URL())

	sleeper := &recordingSleeper{}

	db, err := OpenDBWith(conn, ConnectPolicy{
		Attempts:      5,
		PerAddress:    10 * time.Second,
		MaxPerAddress: 30 * time.Second,
		Backoff:       250 * time.Millisecond,
		MaxBackoff:    1 * time.Second,
		Jitter:        func(max time.Duration) time.Duration { return max }, // return max for deterministic test
		Sleep:         sleeper.Sleep,
	})
	if err != nil {
		t.Fatalf("OpenDBWith failed: %v", err)
	}
	defer db.Close()

	// sql.OpenDB connects lazily; run a query to trigger connection
	ctx := context.Background()
	var one int
	err = db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
	if err == nil {
		t.Fatal("expected error, got nil")
	}

	// With Jitter returning max, the pauses should be:
	// attempt 1: backoff=250ms, jitter=250ms, total=500ms
	// attempt 2: backoff=500ms, jitter=500ms, total=1000ms
	// attempt 3: backoff=1000ms (capped), jitter=1000ms, total=2000ms
	// attempt 4: backoff=1000ms, jitter=1000ms, total=2000ms
	// Total 4 sleeps (after attempts 1, 2, 3, 4; no sleep after attempt 5 which fails)
	if len(sleeper.pauses) != 4 {
		t.Fatalf("expected 4 pauses, got %d: %v", len(sleeper.pauses), sleeper.pauses)
	}

	// Check doubling and capping
	// With Jitter=max, each pause = 2*backoff
	expected := []time.Duration{
		500 * time.Millisecond,  // 250*2
		1000 * time.Millisecond, // 500*2
		2000 * time.Millisecond, // 1000*2 (capped)
		2000 * time.Millisecond, // 1000*2 (capped)
	}

	for i, exp := range expected {
		if sleeper.pauses[i] != exp {
			t.Errorf("pause %d: got %v, want %v", i+1, sleeper.pauses[i], exp)
		}
	}

	// Verify sum
	var sum time.Duration
	for _, p := range sleeper.pauses {
		sum += p
	}
	expectedSum := expected[0] + expected[1] + expected[2] + expected[3]
	if sum != expectedSum {
		t.Errorf("total pause sum: got %v, want %v", sum, expectedSum)
	}
}

// TestConnectTransient_Table: table tests of connectTransient over the cases
// listed above (ECONNRESET, io.EOF, wrapped *pgconn.PgError 28P01 false,
// 57P03 true, context.Canceled false, x509.UnknownAuthorityError false).
// What breaks if removed: transient connection errors would not be classified
// correctly, causing either missed retries or infinite retries on fatal errors.
func TestConnectTransient_Table(t *testing.T) {
	tests := []struct {
		name          string
		err           error
		wantTransient bool
	}{
		{"ECONNRESET", fmt.Errorf("dial: %w", syscall.ECONNRESET), true},
		{"io.EOF", io.EOF, true},
		{"pgconn.PgError 28P01", &pgconn.PgError{Code: "28P01"}, false},
		{"pgconn.PgError 57P03", &pgconn.PgError{Code: "57P03"}, true},
		{"context.Canceled", context.Canceled, false},
		// context.DeadlineExceeded is transient because connectTransient is only called
		// after the caller's context has been checked and is not done. The only source
		// of DeadlineExceeded at that point is the inner attempt's per-address timeout.
		{"context.DeadlineExceeded", context.DeadlineExceeded, true},
		{"net.OpError timeout", &net.OpError{Op: "dial", Net: "tcp", Err: &timeoutError{}}, true},
		{"syscall.EPIPE", fmt.Errorf("write: %w", syscall.EPIPE), true},
		{"syscall.ECONNABORTED", fmt.Errorf("read: %w", syscall.ECONNABORTED), true},
		{"pgconn.ConnectError", &pgconn.ConnectError{}, true},
		{"pgconn.PgError 53300", &pgconn.PgError{Code: "53300"}, true},
		{"pgconn.PgError 42601", &pgconn.PgError{Code: "42601"}, false},
		{"x509 unknown authority", errors.Join(&pgconn.ConnectError{}, fmt.Errorf("tls error: %w", x509.UnknownAuthorityError{})), false},
		{"x509 hostname", errors.Join(&pgconn.ConnectError{}, fmt.Errorf("tls error: %w", x509.HostnameError{Host: "db.example.com"})), false},
		{"x509 certificate invalid", errors.Join(&pgconn.ConnectError{}, fmt.Errorf("tls error: %w", x509.CertificateInvalidError{Reason: x509.Expired})), false},
		{"pgconn.ConnectError with dial error", errors.Join(&pgconn.ConnectError{}, errors.New("dial error: connection refused")), true},
		{"syscall.ENOENT", fmt.Errorf("dial: %w", syscall.ENOENT), false},
		{"syscall.EACCES", fmt.Errorf("dial: %w", syscall.EACCES), false},
		// Windows Winsock errors
		{"WSAECONNRESET (10054)", fmt.Errorf("wsarecv: %w", syscall.Errno(10054)), true},
		{"WSAEACCES (10013)", fmt.Errorf("dial: %w", syscall.Errno(10013)), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := connectTransient(tc.err)
			if got != tc.wantTransient {
				t.Errorf("connectTransient(%v) = %v, want %v", tc.err, got, tc.wantTransient)
			}
		})
	}
}

// TestReadTransient_Table: table tests of readTransient over the cases listed
// above (ECONNRESET, io.EOF, driver.ErrBadConn, net.Error, syscall errors,
// pgconn.ConnectError, pgconn.SafeToRetry, pgconn.PgError 57P01/57P02/57P03
// or class 08, context errors false, other PgError false).
// What breaks if removed: transient read errors would not be classified
// correctly, causing either missed retries or retries on non-transient errors.
func TestReadTransient_Table(t *testing.T) {
	tests := []struct {
		name          string
		err           error
		wantTransient bool
	}{
		{"io.EOF", io.EOF, true},
		{"io.ErrUnexpectedEOF", io.ErrUnexpectedEOF, true},
		{"net.OpError", &net.OpError{Op: "read", Net: "tcp", Err: errors.New("timeout")}, true},
		{"syscall.ECONNRESET", fmt.Errorf("read: %w", syscall.ECONNRESET), true},
		{"syscall.EPIPE", fmt.Errorf("write: %w", syscall.EPIPE), true},
		{"syscall.ECONNABORTED", fmt.Errorf("read: %w", syscall.ECONNABORTED), true},
		{"syscall.ETIMEDOUT", fmt.Errorf("read: %w", syscall.ETIMEDOUT), true},
		{"syscall.EHOSTUNREACH", fmt.Errorf("read: %w", syscall.EHOSTUNREACH), true},
		{"syscall.ENETUNREACH", fmt.Errorf("read: %w", syscall.ENETUNREACH), true},
		{"syscall.ECONNREFUSED", fmt.Errorf("dial: %w", syscall.ECONNREFUSED), true},
		{"pgconn.ConnectError", &pgconn.ConnectError{}, true},
		{"pgconn.PgError 57P01", &pgconn.PgError{Code: "57P01"}, true},
		{"pgconn.PgError 57P02", &pgconn.PgError{Code: "57P02"}, true},
		{"pgconn.PgError 57P03", &pgconn.PgError{Code: "57P03"}, true},
		{"pgconn.PgError 08006", &pgconn.PgError{Code: "08006"}, true},
		{"pgconn.PgError 42601", &pgconn.PgError{Code: "42601"}, false},
		{"context.Canceled", context.Canceled, false},
		{"context.DeadlineExceeded", context.DeadlineExceeded, false},
		{"syscall.ENOENT", fmt.Errorf("read: %w", syscall.ENOENT), false},
		{"syscall.EACCES", fmt.Errorf("read: %w", syscall.EACCES), false},
		// Windows Winsock errors
		{"WSAECONNRESET (10054)", fmt.Errorf("wsarecv: %w", syscall.Errno(10054)), true},
		{"WSAEACCES (10013)", fmt.Errorf("read: %w", syscall.Errno(10013)), false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := readTransient(tc.err)
			if got != tc.wantTransient {
				t.Errorf("readTransient(%v) = %v, want %v", tc.err, got, tc.wantTransient)
			}
		})
	}
}

// TestRetryRead_RetriesTransientAndNothingElse: op fails twice with a wrapped
// syscall.ECONNRESET then succeeds: 3 calls, nil. op returns a *pgconn.PgError
// 42601: 1 call. op returns errors.New("boom"): 1 call. op always ECONNRESET
// with Attempts 3: 3 calls and the message contains "after 3 attempts".
// What breaks if removed: read retries would either not happen on transient
// errors, or would incorrectly retry non-transient errors.
func TestRetryRead_RetriesTransientAndNothingElse(t *testing.T) {
	t.Run("retries transient then succeeds", func(t *testing.T) {
		callCount := 0
		err := RetryRead(context.Background(), ConnectPolicy{
			Attempts:   4,
			Backoff:    1 * time.Millisecond,
			MaxBackoff: 10 * time.Millisecond,
			Jitter:     func(max time.Duration) time.Duration { return 0 },
			Sleep:      func(_ context.Context, d time.Duration) error { return nil },
		}, func(_ context.Context) error {
			callCount++
			if callCount <= 2 {
				return fmt.Errorf("read: %w", syscall.ECONNRESET)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("expected nil, got %v", err)
		}
		if callCount != 3 {
			t.Fatalf("expected 3 calls, got %d", callCount)
		}
	})

	t.Run("non-transient pg error returns immediately", func(t *testing.T) {
		callCount := 0
		err := RetryRead(context.Background(), ConnectPolicy{
			Attempts:   4,
			Backoff:    1 * time.Millisecond,
			MaxBackoff: 10 * time.Millisecond,
			Jitter:     func(max time.Duration) time.Duration { return 0 },
			Sleep:      func(_ context.Context, d time.Duration) error { return nil },
		}, func(_ context.Context) error {
			callCount++
			return &pgconn.PgError{Code: "42601"} // syntax error
		})
		if err == nil {
			t.Fatal("expected error")
		}
		if callCount != 1 {
			t.Fatalf("expected 1 call, got %d", callCount)
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42601" {
			t.Fatalf("expected pg error 42601, got %v", err)
		}
	})

	t.Run("unknown error returns immediately", func(t *testing.T) {
		callCount := 0
		err := RetryRead(context.Background(), ConnectPolicy{
			Attempts:   4,
			Backoff:    1 * time.Millisecond,
			MaxBackoff: 10 * time.Millisecond,
			Jitter:     func(max time.Duration) time.Duration { return 0 },
			Sleep:      func(_ context.Context, d time.Duration) error { return nil },
		}, func(_ context.Context) error {
			callCount++
			return errors.New("boom")
		})
		if err == nil {
			t.Fatal("expected error")
		}
		if callCount != 1 {
			t.Fatalf("expected 1 call, got %d", callCount)
		}
		if !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected 'boom' in error, got %v", err)
		}
	})

	t.Run("exhausts attempts on persistent transient error", func(t *testing.T) {
		callCount := 0
		err := RetryRead(context.Background(), ConnectPolicy{
			Attempts:   3,
			Backoff:    1 * time.Millisecond,
			MaxBackoff: 10 * time.Millisecond,
			Jitter:     func(max time.Duration) time.Duration { return 0 },
			Sleep:      func(_ context.Context, d time.Duration) error { return nil },
		}, func(_ context.Context) error {
			callCount++
			return fmt.Errorf("read: %w", syscall.ECONNRESET)
		})
		if err == nil {
			t.Fatal("expected error")
		}
		if callCount != 3 {
			t.Fatalf("expected 3 calls, got %d", callCount)
		}
		if !strings.Contains(err.Error(), "after 3 attempts") {
			t.Fatalf("error should contain 'after 3 attempts', got %v", err)
		}
	})
}

// TestExec_IsNeverRetriedAfterTheStatementWasSent: a fake with
// DropAfterQuery; pgcopy.Exec(ctx, URL, "INSERT 1") returns an error and
// Queries() contains the statement EXACTLY once (the connection is established,
// so Connect retry is irrelevant, and Exec must not repeat a statement).
// What breaks if removed: write operations would be retried after the statement
// was sent, potentially causing duplicate inserts.
func TestExec_IsNeverRetriedAfterTheStatementWasSent(t *testing.T) {
	wire := fakes.NewPgWire(t, fakes.PgWireOptions{DropAfterQuery: true})

	conn := secrets.New(wire.URL())

	err := Exec(context.Background(), conn, "INSERT 1")
	if err == nil {
		t.Fatal("expected error from DropAfterQuery")
	}

	queries := wire.Queries()
	if len(queries) != 1 {
		t.Fatalf("expected exactly 1 query, got %d: %v", len(queries), queries)
	}
	if queries[0] != "INSERT 1" {
		t.Fatalf("expected query 'INSERT 1', got %q", queries[0])
	}
}

// TestWaitReady_SucceedsAfterResets: ResetFirst 2 with the existing WaitReady
// signature (inject now with a fake clock and a sleep that returns nil); returns
// nil.
// What breaks if removed: WaitReady would not handle connection resets during
// readiness polling, failing to connect to a database that is temporarily
// unavailable.
func TestWaitReady_SucceedsAfterResets(t *testing.T) {
	wire := fakes.NewPgWire(t, fakes.PgWireOptions{ResetFirst: 2})

	conn := secrets.New(wire.URL())

	now := time.Now()
	var clockCalls int
	fakeNow := func() time.Time {
		clockCalls++
		return now.Add(time.Duration(clockCalls) * 100 * time.Millisecond)
	}
	fakeSleep := func(_ context.Context, d time.Duration) error {
		return nil
	}

	err := WaitReady(context.Background(), conn, 10*time.Second, fakeNow, fakeSleep)
	if err != nil {
		t.Fatalf("WaitReady failed: %v", err)
	}
}

// TestServerMajor_SurvivesAReset: ResetFirst 1 with AnswerSQL {"SHOW
// server_version_num": "170011"}; ServerMajor returns 17.
// What breaks if removed: ServerMajor would fail on a connection reset,
// preventing version detection on unreliable networks.
func TestServerMajor_SurvivesAReset(t *testing.T) {
	wire := fakes.NewPgWire(t, fakes.PgWireOptions{
		ResetFirst: 1,
		AnswerSQL: map[string]string{
			"SHOW server_version_num": "170011",
		},
	})

	conn := secrets.New(wire.URL())

	major := ServerMajor(context.Background(), conn)
	if major != 17 {
		t.Fatalf("expected 17, got %d", major)
	}
}

// TestOpenDB_RetriesAnAddressThatNeverAnswers: a raw TCP listener that
// accepts and never writes, policy Attempts 3, PerAddress 50ms and MaxPerAddress
// 50ms, a recording Sleep, query through the DB: error is *ConnectError with
// Attempts 3, and the listener accepted at least 3 connections.
// What breaks if removed: a slow network where the per-address timeout expires
// would not be retried, because connectTransient treats DeadlineExceeded as
// non-retryable.
func TestOpenDB_RetriesAnAddressThatNeverAnswers(t *testing.T) {
	// Create a TCP listener that accepts but never responds
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()

	accepted := make(chan net.Conn, 10)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			accepted <- conn
			// Never write, just hold the connection open
		}
	}()

	host, portStr, _ := net.SplitHostPort(l.Addr().String())
	url := fmt.Sprintf("postgres://u:p@%s:%s/db?sslmode=disable", host, portStr)
	conn := secrets.New(url)

	sleeper := &recordingSleeper{}

	db, err := OpenDBWith(conn, ConnectPolicy{
		Attempts:      3,
		PerAddress:    50 * time.Millisecond,
		MaxPerAddress: 50 * time.Millisecond,
		Backoff:       1 * time.Millisecond,
		MaxBackoff:    10 * time.Millisecond,
		Jitter:        func(max time.Duration) time.Duration { return 0 },
		Sleep:         sleeper.Sleep,
	})
	if err != nil {
		t.Fatalf("OpenDBWith failed: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	var one int
	err = db.QueryRowContext(ctx, "SELECT 1").Scan(&one)

	var connectErr *ConnectError
	if !errors.As(err, &connectErr) {
		t.Fatalf("expected *ConnectError, got %T: %v", err, err)
	}
	if connectErr.Attempts != 3 {
		t.Fatalf("expected Attempts=3, got %d", connectErr.Attempts)
	}

	// Wait a bit for all accepts to register
	time.Sleep(100 * time.Millisecond)
	acceptCount := 0
	select {
	case <-accepted:
		acceptCount++
	default:
	}
	// Drain the channel
	for {
		select {
		case <-accepted:
			acceptCount++
		default:
			goto done
		}
	}
done:
	if acceptCount < 3 {
		t.Fatalf("expected at least 3 accepted connections, got %d", acceptCount)
	}
}

// TestRetryRead_DoesNotRetryAfterTheConnectorGaveUp: op returns a *ConnectError
// wrapping a syscall.ECONNRESET: one call.
// What breaks if removed: RetryRead would retry the whole operation after the
// connector already exhausted its retries, multiplying attempts.
func TestRetryRead_DoesNotRetryAfterTheConnectorGaveUp(t *testing.T) {
	callCount := 0
	connErr := &ConnectError{
		Attempts:  3,
		Addresses: []string{"localhost:5432"},
		Err:       fmt.Errorf("dial: %w", syscall.ECONNRESET),
	}
	err := RetryRead(context.Background(), ConnectPolicy{
		Attempts:   4,
		Backoff:    1 * time.Millisecond,
		MaxBackoff: 10 * time.Millisecond,
		Jitter:     func(max time.Duration) time.Duration { return 0 },
		Sleep:      func(_ context.Context, d time.Duration) error { return nil },
	}, func(_ context.Context) error {
		callCount++
		return connErr
	})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if callCount != 1 {
		t.Fatalf("expected 1 call, got %d", callCount)
	}
	var ce *ConnectError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *ConnectError, got %T: %v", err, err)
	}
}

// TestPingWith_UsesThePerAddressTimeoutItWasGiven: a listener that accepts
// and never answers, policy Attempts 1, PerAddress 100ms, MaxPerAddress 100ms;
// pingWith returns an error in under 2 seconds (it would take 10 s with the bug).
// What breaks if removed: pingWith ignores the policy's PerAddress and uses the
// default 10s, making readiness checks slow on a bad network.
func TestPingWith_UsesThePerAddressTimeoutItWasGiven(t *testing.T) {
	// Create a TCP listener that accepts but never responds
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()

	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			// Never write, just hold the connection open
			_ = conn
		}
	}()

	host, portStr, _ := net.SplitHostPort(l.Addr().String())
	url := fmt.Sprintf("postgres://u:p@%s:%s/db?sslmode=disable", host, portStr)
	conn := secrets.New(url)

	start := time.Now()
	err = pingWith(context.Background(), conn, ConnectPolicy{
		Attempts:      1,
		PerAddress:    100 * time.Millisecond,
		MaxPerAddress: 100 * time.Millisecond,
		Backoff:       1 * time.Millisecond,
		MaxBackoff:    10 * time.Millisecond,
		Jitter:        func(max time.Duration) time.Duration { return 0 },
		Sleep:         func(_ context.Context, d time.Duration) error { return nil },
	})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("took too long (%v), should return in under 2 seconds with 100ms timeout", elapsed)
	}
}

// TestTablesThatExist_StartsOverAfterAReset: extend the PgWire fake with
// ErrorFirstConnectionAfter: the FIRST accepted connection answers that many
// queries normally, then the next query gets an ErrorResponse (FATAL, code
// 57P01) followed by ReadyForQuery, and the connection stays open. Later
// connections answer everything normally. With AnswerSQL for the inlined query
// text (pgx in simple protocol mode inlines the argument),
// tablesThatExist(ctx, url, []string{"a","b"}) returns exactly [a b] without
// duplicates after the error on the second query.
// What breaks if removed: accumulators in tablesThatExist are not reset on
// retry, so an error halfway through the rows leaves the first rows in the
// result twice (e.g., [a a b] instead of [a b]).
func TestTablesThatExist_StartsOverAfterAReset(t *testing.T) {
	wire := fakes.NewPgWire(t, fakes.PgWireOptions{
		ErrorFirstConnectionAfter: 1, // first connection answers 1 query then errors with 57P01
		ErrorCode:                 "57P01",
		AnswerSQLWithType: map[string]fakes.AnswerSpec{
			"SELECT to_regclass( 'a' ) IS NOT NULL": {Value: "t", Type: 16}, // bool
			"SELECT to_regclass( 'b' ) IS NOT NULL": {Value: "t", Type: 16}, // bool
		},
	})

	conn := secrets.New(wire.URL())

	tables, err := tablesThatExist(context.Background(), conn, []string{"a", "b"})
	if err != nil {
		t.Fatalf("tablesThatExist failed: %v", err)
	}
	if len(tables) != 2 {
		t.Fatalf("expected 2 tables, got %d: %v", len(tables), tables)
	}
	if tables[0] != "a" || tables[1] != "b" {
		t.Fatalf("expected [a b], got %v", tables)
	}

	// The first connection answers 1 query (for 'a') then errors with 57P01
	// on the 'b' query. RetryRead sees the 57P01 PgError (readTransient
	// accepts it) and repeats the whole operation on a new connection.
	// The second attempt answers both 'a' and 'b'. pgx also sends its liveness
	// probe between queries. Total recorded queries = 6:
	// a (success), pgx liveness probe, b (fails with 57P01), a (retry), pgx
	// liveness probe, b (retry). The fix ensures the result is [a b] without
	// duplicates.
	queries := wire.Queries()
	if len(queries) != 6 {
		t.Fatalf("expected 6 queries (a, ping, b fail, a retry, ping, b retry), got %d: %v", len(queries), queries)
	}
	// Verify the query order: a, pgx liveness probe, b, a, pgx liveness probe, b
	if queries[0] != "SELECT to_regclass( 'a' ) IS NOT NULL" {
		t.Fatalf("query 0: expected a, got %q", queries[0])
	}
	if !fakes.IsPgxPing(queries[1]) {
		t.Fatalf("query 1: expected pgx liveness probe, got %q", queries[1])
	}
	if queries[2] != "SELECT to_regclass( 'b' ) IS NOT NULL" {
		t.Fatalf("query 2: expected b (fail), got %q", queries[2])
	}
	if queries[3] != "SELECT to_regclass( 'a' ) IS NOT NULL" {
		t.Fatalf("query 3: expected a (retry), got %q", queries[3])
	}
	if !fakes.IsPgxPing(queries[4]) {
		t.Fatalf("query 4: expected pgx liveness probe (retry), got %q", queries[4])
	}
	if queries[5] != "SELECT to_regclass( 'b' ) IS NOT NULL" {
		t.Fatalf("query 5: expected b (retry), got %q", queries[5])
	}
}
