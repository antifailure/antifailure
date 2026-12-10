// Package pgcopy holds the Postgres operations every database provider needs.
//
// This file contains the connection machinery: retry logic, policy, and error
// classification for establishing and reusing database connections.
package pgcopy

import (
	"context"
	"crypto/x509"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// ConnectPolicy controls how a connection is established and retried.
type ConnectPolicy struct {
	// Attempts is the total tries to establish one connection. Default 4.
	Attempts int
	// PerAddress is the connect timeout of the FIRST attempt, applied per resolved address. Default 10s.
	PerAddress time.Duration
	// MaxPerAddress caps the per address timeout. Default 30s.
	MaxPerAddress time.Duration
	// Backoff is the first pause between attempts. Default 250ms. Doubles each attempt.
	Backoff time.Duration
	// MaxBackoff caps the backoff. Default 4s.
	MaxBackoff time.Duration
	// Jitter returns a duration in [0, max]. Nil means full jitter using math/rand/v2.
	Jitter func(max time.Duration) time.Duration
	// Sleep is the sleeper to use. Nil means a real sleep that returns ctx.Err() when the context ends.
	Sleep Sleeper
}

// DefaultConnectPolicy returns the default connection policy.
func DefaultConnectPolicy() ConnectPolicy {
	return ConnectPolicy{
		Attempts:      4,
		PerAddress:    10 * time.Second,
		MaxPerAddress: 30 * time.Second,
		Backoff:       250 * time.Millisecond,
		MaxBackoff:    4 * time.Second,
		Jitter:        nil, // nil means full jitter
		Sleep:         nil, // nil means real sleep
	}
}

// TimeoutFor returns the per address timeout for the given attempt (1-based).
// Formula: PerAddress * 1.5^(attempt-1), capped at MaxPerAddress.
func (p ConnectPolicy) TimeoutFor(attempt int) time.Duration {
	if attempt <= 1 {
		return p.PerAddress
	}
	// PerAddress * 1.5^(attempt-1)
	timeout := float64(p.PerAddress)
	for i := 1; i < attempt; i++ {
		timeout *= 1.5
	}
	d := time.Duration(timeout)
	if d > p.MaxPerAddress {
		return p.MaxPerAddress
	}
	return d
}

// withDefaults returns a copy of the policy with all zero values filled in.
func (p ConnectPolicy) withDefaults() ConnectPolicy {
	def := DefaultConnectPolicy()
	if p.Attempts <= 0 {
		p.Attempts = def.Attempts
	}
	if p.PerAddress <= 0 {
		p.PerAddress = def.PerAddress
	}
	if p.MaxPerAddress <= 0 {
		p.MaxPerAddress = def.MaxPerAddress
	}
	if p.Backoff <= 0 {
		p.Backoff = def.Backoff
	}
	if p.MaxBackoff <= 0 {
		p.MaxBackoff = def.MaxBackoff
	}
	if p.Jitter == nil {
		p.Jitter = func(max time.Duration) time.Duration {
			if max <= 0 {
				return 0
			}
			return time.Duration(rand.Int64N(int64(max) + 1))
		}
	}
	if p.Sleep == nil {
		p.Sleep = func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		}
	}
	return p
}

// pause returns the backoff duration plus jitter for the given attempt (1-based).
func (p ConnectPolicy) pause(attempt int) time.Duration {
	backoff := p.Backoff
	for i := 1; i < attempt; i++ {
		backoff *= 2
		if backoff > p.MaxBackoff {
			backoff = p.MaxBackoff
			break
		}
	}
	jitter := p.Jitter(backoff)
	return backoff + jitter
}

// ConnectError is returned when all connection attempts fail.
type ConnectError struct {
	Attempts  int
	Addresses []string
	Err       error
}

func (e *ConnectError) Error() string {
	attemptWord := "attempts"
	if e.Attempts == 1 {
		attemptWord = "attempt"
	}
	addrStr := strings.Join(e.Addresses, ", ")
	return fmt.Sprintf("pgcopy: could not connect after %d %s to %s. The last attempt said: %v",
		e.Attempts, attemptWord, addrStr, e.Err)
}

func (e *ConnectError) Unwrap() error { return e.Err }

// OpenDB opens a database connection using the default policy.
func OpenDB(conn secrets.Value) (*sql.DB, error) {
	return OpenDBWith(conn, DefaultConnectPolicy())
}

// OpenDBWith opens a database connection using the given policy.
func OpenDBWith(conn secrets.Value, p ConnectPolicy) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(conn.Reveal())
	if err != nil {
		// pgx parse errors already redact the password
		return nil, err
	}

	addresses := extractAddresses(cfg)

	connector := &retryConnector{
		cfg:       cfg,
		policy:    p,
		addresses: addresses,
	}

	return sql.OpenDB(connector), nil
}

type retryConnector struct {
	cfg       *pgx.ConnConfig
	policy    ConnectPolicy
	addresses []string
}

func (rc *retryConnector) Connect(ctx context.Context) (driver.Conn, error) {
	p := rc.policy.withDefaults()

	var lastErr error
	for attempt := 1; attempt <= p.Attempts; attempt++ {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("pgcopy: context done before connect attempt %d: %w", attempt, ctx.Err())
		}

		// Copy config and set ConnectTimeout for this attempt
		cfgCopy := *rc.cfg
		cfgCopy.ConnectTimeout = p.TimeoutFor(attempt)

		conn, err := stdlib.GetConnector(cfgCopy).Connect(ctx)
		if err == nil {
			return conn, nil
		}

		lastErr = err

		// If the caller's context ended, stop immediately with that error
		if ctx.Err() != nil {
			return nil, fmt.Errorf("pgcopy: connect attempt %d: %w", attempt, ctx.Err())
		}

		// The inner attempt's deadline expired (context.DeadlineExceeded from the
		// per-address timeout). That is a transient failure on a slow network.
		// connectTransient will return true for it because the caller's ctx is still ok.
		if !connectTransient(err) {
			// Non-transient error: return immediately without wrapping
			return nil, err
		}

		// Don't sleep after the last attempt
		if attempt < p.Attempts {
			sleepDur := p.pause(attempt)
			if err := p.Sleep(ctx, sleepDur); err != nil {
				return nil, fmt.Errorf("pgcopy: sleep interrupted: %w", err)
			}
		}
	}

	return nil, &ConnectError{
		Attempts:  p.Attempts,
		Addresses: rc.addresses,
		Err:       lastErr,
	}
}

func (rc *retryConnector) Driver() driver.Driver {
	return stdlib.GetConnector(*rc.cfg).Driver()
}

// extractAddresses extracts host:port addresses from the config for error reporting.
func extractAddresses(cfg *pgx.ConnConfig) []string {
	var addrs []string
	if cfg.Host != "" {
		port := cfg.Port
		if port == 0 {
			port = 5432
		}
		addrs = append(addrs, fmt.Sprintf("%s:%d", cfg.Host, port))
	}
	for _, fallback := range cfg.Fallbacks {
		if fallback.Host != "" {
			port := fallback.Port
			if port == 0 {
				port = 5432
			}
			addrs = append(addrs, fmt.Sprintf("%s:%d", fallback.Host, port))
		}
	}
	if len(addrs) == 0 {
		addrs = append(addrs, "unknown")
	}
	return addrs
}

// Windows Winsock error numbers (WSA*). These do not collide with Unix errno
// values (all below 200). Defined as plain syscall.Errno constants because
// Go's syscall package does not export these on Windows.
const (
	wsaENETDOWN     syscall.Errno = 10050 // WSAENETDOWN
	wsaENETUNREACH  syscall.Errno = 10051 // WSAENETUNREACH
	wsaENETRESET    syscall.Errno = 10052 // WSAENETRESET
	wsaECONNABORTED syscall.Errno = 10053 // WSAECONNABORTED
	wsaECONNRESET   syscall.Errno = 10054 // WSAECONNRESET
	wsaETIMEDOUT    syscall.Errno = 10060 // WSAETIMEDOUT
	wsaECONNREFUSED syscall.Errno = 10061 // WSAECONNREFUSED
	wsaEHOSTDOWN    syscall.Errno = 10064 // WSAEHOSTDOWN
	wsaEHOSTUNREACH syscall.Errno = 10065 // WSAEHOSTUNREACH
)

// retryableErrno reports whether a syscall.Errno represents a transient
// connection failure that should be retried. Includes both Unix errnos and
// Windows Winsock equivalents.
func retryableErrno(e syscall.Errno) bool {
	switch e {
	case syscall.ECONNRESET, syscall.EPIPE, syscall.ECONNABORTED,
		syscall.ETIMEDOUT, syscall.EHOSTUNREACH, syscall.ENETUNREACH,
		syscall.ECONNREFUSED:
		return true
	// Windows Winsock errors
	case wsaENETDOWN, wsaENETUNREACH, wsaENETRESET, wsaECONNABORTED,
		wsaECONNRESET, wsaETIMEDOUT, wsaECONNREFUSED,
		wsaEHOSTDOWN, wsaEHOSTUNREACH:
		return true
	}
	return false
}

// connectTransient reports whether a connection establishment error is transient and should be retried.
// Precondition: the caller's context has already been checked and is not done.
// Therefore, a DeadlineExceeded here must be from the inner attempt's per-address timeout,
// which is transient on a slow network.
func connectTransient(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	// DeadlineExceeded is transient here because the caller's ctx was already checked.
	// The only source is the per-address ConnectTimeout we set on the config.

	// io.EOF and io.ErrUnexpectedEOF during connection are transient
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		// Non-retryable authentication/authorization errors
		switch pgErr.Code {
		case "28000", // invalid_authorization_specification
			"28P01", // invalid_password
			"3D000", // invalid_catalog_name (database does not exist)
			"42501": // insufficient_privilege
			return false
		}
		// Retry only specific codes
		switch pgErr.Code {
		case "57P01", // admin_shutdown
			"57P02", // crash_shutdown
			"57P03", // cannot_connect_now
			"53300": // too_many_connections
			return true
		}
		return false
	}

	// x509 certificate errors are not retryable
	var uae x509.UnknownAuthorityError
	if errors.As(err, &uae) {
		return false
	}
	var he x509.HostnameError
	if errors.As(err, &he) {
		return false
	}
	var cie x509.CertificateInvalidError
	if errors.As(err, &cie) {
		return false
	}

	// Check for syscall.Errno - must be before net.Error check
	// because syscall.Errno satisfies net.Error (Timeout/Temporary methods)
	var sysErr syscall.Errno
	if errors.As(err, &sysErr) {
		return retryableErrno(sysErr)
	}

	// For other errors, check if it's a net.Error that might be transient
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}

	// pgconn.ConnectError is transient
	var connectErr *pgconn.ConnectError
	return errors.As(err, &connectErr)
}

// readTransient reports whether a read error is a transient connection-level failure.
func readTransient(err error) bool {
	if err == nil {
		return false
	}
	// A *ConnectError means the connector already exhausted its retries.
	// Retrying the whole operation again would multiply attempts.
	var connectErr *ConnectError
	if errors.As(err, &connectErr) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}

	// io.EOF, io.ErrUnexpectedEOF
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	// driver.ErrBadConn
	if errors.Is(err, driver.ErrBadConn) {
		return true
	}

	// syscall errors - must be before net.Error check because syscall.Errno satisfies net.Error
	var sysErr syscall.Errno
	if errors.As(err, &sysErr) {
		return retryableErrno(sysErr)
	}

	// net.Error
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}

	// pgconn.ConnectError
	var pgConnErr *pgconn.ConnectError
	if errors.As(err, &pgConnErr) {
		return true
	}

	// pgconn.SafeToRetry
	if pgconn.SafeToRetry(err) {
		return true
	}

	// pgconn.PgError with specific codes
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "57P01", "57P02", "57P03": // class 57 operator intervention
			return true
		}
		// Class 08 connection exception
		if len(pgErr.Code) >= 2 && pgErr.Code[:2] == "08" {
			return true
		}
		return false
	}

	return false
}

// RetryRead runs op and retries it only on transient connection-level read failures.
// op MUST be a read-only operation that changes nothing. A write that failed at the
// moment the link dropped may or may not have been applied, and repeating it is how
// a row is inserted twice.
func RetryRead(ctx context.Context, p ConnectPolicy, op func(ctx context.Context) error) error {
	p = p.withDefaults()

	var lastErr error
	for attempt := 1; attempt <= p.Attempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		err := op(ctx)
		if err == nil {
			return nil
		}

		lastErr = err
		if !readTransient(err) {
			return err
		}

		// Don't sleep after the last attempt
		if attempt < p.Attempts {
			sleepDur := p.pause(attempt)
			if err := p.Sleep(ctx, sleepDur); err != nil {
				return fmt.Errorf("pgcopy: sleep interrupted: %w", err)
			}
		}
	}

	return fmt.Errorf("pgcopy: read failed after %d attempts: %w", p.Attempts, lastErr)
}
