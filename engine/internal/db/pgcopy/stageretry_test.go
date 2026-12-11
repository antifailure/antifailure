package pgcopy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// blockingSleeper records each pause and blocks until released or the context
// is done, so a test can cancel mid pause.
type blockingSleeper struct {
	pauses  []time.Duration
	started chan struct{}
	release chan struct{}
}

func (s *blockingSleeper) Sleep(ctx context.Context, d time.Duration) error {
	s.pauses = append(s.pauses, d)
	select {
	case s.started <- struct{}{}:
	default:
	}
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func restartPhraseError() error {
	return errors.New("pg_restore: ERROR:  terminating connection due to administrator command\nFATAL:  terminating connection due to administrator command\nSQLSTATE 57P01")
}

func restartPgError() error {
	return fmt.Errorf("pgcopy: restore: %w", &pgconn.PgError{
		Code:    "57P01",
		Message: "terminating connection due to administrator command",
	})
}

func wantText(t *testing.T, err error, texts ...string) {
	t.Helper()
	got := err.Error()
	for _, w := range texts {
		if !strings.Contains(got, w) {
			t.Fatalf("expected error %q to contain %q", got, w)
		}
	}
}

func TestRetryStageRestartsOnceThenSucceeds(t *testing.T) {
	stageErr := restartPhraseError()
	var calls int
	sleeper := &recordingSleeper{}

	err := RetryStage(context.Background(), "stage", DefaultStagePolicy(), sleeper.Sleep, func(context.Context) error {
		calls++
		if calls == 1 {
			return stageErr
		}
		return nil
	})

	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 calls, got %d", calls)
	}
	want := []time.Duration{15 * time.Second}
	if len(sleeper.pauses) != len(want) {
		t.Fatalf("expected %d pauses, got %v", len(want), sleeper.pauses)
	}
	if sleeper.pauses[0] != want[0] {
		t.Fatalf("expected pause %v, got %v", want[0], sleeper.pauses[0])
	}
}

func TestRetryStageRestartsEveryTime(t *testing.T) {
	stageErr := restartPgError()
	var calls int
	sleeper := &recordingSleeper{}

	err := RetryStage(context.Background(), "stage", DefaultStagePolicy(), sleeper.Sleep, func(context.Context) error {
		calls++
		return stageErr
	})

	if err == nil {
		t.Fatal("expected an error")
	}
	if calls != 4 {
		t.Fatalf("expected 4 calls, got %d", calls)
	}
	want := []time.Duration{15 * time.Second, 30 * time.Second, 60 * time.Second}
	if len(sleeper.pauses) != len(want) {
		t.Fatalf("expected %d pauses, got %v", len(want), sleeper.pauses)
	}
	for i := range want {
		if sleeper.pauses[i] != want[i] {
			t.Fatalf("pause %d = %v, want %v", i+1, sleeper.pauses[i], want[i])
		}
	}
	wantSubstrings := []string{"stage", "4 attempts", "57P01"}
	wantText(t, err, wantSubstrings...)
	if !errors.Is(err, stageErr) {
		t.Fatal("expected errors.Is(err, last stage error) to be true")
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57P01" {
		t.Fatalf("expected errors.As to reach pgconn.PgError{Code: 57P01}")
	}
}

func TestRetryStageUniqueViolationNotRetried(t *testing.T) {
	stageErr := errors.New("ERROR: duplicate key value violates unique constraint, Key (id)=(1)")
	var calls int
	sleeper := &recordingSleeper{}

	err := RetryStage(context.Background(), "stage", DefaultStagePolicy(), sleeper.Sleep, func(context.Context) error {
		calls++
		return stageErr
	})

	if !errors.Is(err, stageErr) {
		t.Fatalf("expected the same error back, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
	if len(sleeper.pauses) != 0 {
		t.Fatalf("expected no pauses, got %v", sleeper.pauses)
	}
}

func TestRetryStagePgError23505NotRetried(t *testing.T) {
	stageErr := fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505"})
	var calls int
	sleeper := &recordingSleeper{}

	err := RetryStage(context.Background(), "stage", DefaultStagePolicy(), sleeper.Sleep, func(context.Context) error {
		calls++
		return stageErr
	})

	if !errors.Is(err, stageErr) {
		t.Fatalf("expected the same error back, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
}

func TestRetryStageRestartAlongsideDataErrorNotRetried(t *testing.T) {
	stageErr := errors.New("FATAL: terminating connection due to administrator command\nERROR:  violates check constraint on \"orders\"")
	var calls int
	sleeper := &recordingSleeper{}

	err := RetryStage(context.Background(), "stage", DefaultStagePolicy(), sleeper.Sleep, func(context.Context) error {
		calls++
		return stageErr
	})

	if !errors.Is(err, stageErr) {
		t.Fatalf("expected the same error back, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
}

func TestRetryStageUnknownErrorNotRetried(t *testing.T) {
	stageErr := errors.New("could not write segment: no space left on device")
	var calls int
	sleeper := &recordingSleeper{}

	err := RetryStage(context.Background(), "stage", DefaultStagePolicy(), sleeper.Sleep, func(context.Context) error {
		calls++
		return stageErr
	})

	if !errors.Is(err, stageErr) {
		t.Fatalf("expected the same error back, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
}

func TestRetryStageContextCancelDuringPause(t *testing.T) {
	var calls int
	sleeper := &blockingSleeper{started: make(chan struct{}, 1), release: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- RetryStage(ctx, "stage", DefaultStagePolicy(), sleeper.Sleep, func(context.Context) error {
			calls++
			return restartPhraseError()
		})
	}()

	// Wait until the first pause has begun, then cancel.
	<-sleeper.started
	cancel()
	err := <-errCh

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected ctx.Err(), got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
	want := []time.Duration{15 * time.Second}
	if len(sleeper.pauses) != len(want) || sleeper.pauses[0] != want[0] {
		t.Fatalf("expected one %v pause, got %v", want[0], sleeper.pauses)
	}
}

func TestServerRestart(t *testing.T) {
	type want struct {
		state string
		ok    bool
	}
	pgErr := &pgconn.PgError{Code: "57P01", Message: "terminating connection due to administrator command"}
	tests := []struct {
		name string
		err  error
		want want
	}{
		{"nil", nil, want{"", false}},
		{"pgcode 57P01", &pgconn.PgError{Code: "57P01"}, want{"57P01", true}},
		{"pgcode 57P02", &pgconn.PgError{Code: "57P02"}, want{"57P02", true}},
		{"pgcode 57P03", &pgconn.PgError{Code: "57P03"}, want{"57P03", true}},
		{"pgcode 08006", &pgconn.PgError{Code: "08006"}, want{"08006", true}},
		{"pgcode 08003", &pgconn.PgError{Code: "08003"}, want{"08003", true}},
		{"pgcode 08000", &pgconn.PgError{Code: "08000"}, want{"08000", true}},
		{"pgcode 08001", &pgconn.PgError{Code: "08001"}, want{"08001", true}},
		{"pgcode 08004", &pgconn.PgError{Code: "08004"}, want{"08004", true}},
		{"wrapped pgcode 57P01", fmt.Errorf("down: %w", pgErr), want{"57P01", true}},
		{"administrator command", errors.New("FATAL: terminating connection due to administrator command"), want{"57P01", true}},
		{"crash of another server process", errors.New("FATAL: terminating connection due to crash of another server process"), want{"57P02", true}},
		{"starting up", errors.New("the database system is starting up"), want{"57P03", true}},
		{"shutting down", errors.New("the database system is shutting down"), want{"57P03", true}},
		{"recovery mode", errors.New("the database system is in recovery mode"), want{"57P03", true}},
		{"cannot connect now", errors.New("cannot connect now"), want{"57P03", true}},
		{"ssl closed unexpectedly", errors.New("ssl connection has been closed unexpectedly"), want{"08006", true}},
		{"server closed unexpectedly", errors.New("server closed the connection unexpectedly"), want{"08006", true}},
		{"reset by peer", errors.New("connection reset by peer"), want{"08006", true}},
		{"unexpected EOF uppercase", errors.New("unexpected EOF"), want{"08006", true}},
		{"connection refused", errors.New("connection refused"), want{"08001", true}},
		{"duplicate key", errors.New("ERROR: duplicate key value violates unique constraint"), want{"", false}},
		{"check constraint", errors.New("ERROR:  violates check constraint"), want{"", false}},
		{"foreign key", errors.New("ERROR:  violates foreign key"), want{"", false}},
		{"not null", errors.New("ERROR:  violates not-null"), want{"", false}},
		{"invalid input syntax", errors.New("invalid input syntax"), want{"", false}},
		{"out of range", errors.New("out of range"), want{"", false}},
		{"pgcode 22P02", &pgconn.PgError{Code: "22P02"}, want{"", false}},
		{"pgcode 23505", &pgconn.PgError{Code: "23505"}, want{"", false}},
		{"wrapped pgcode 23505", fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505"}), want{"", false}},
		{"restart text alongside check constraint", errors.New("FATAL: terminating connection due to administrator command\nERROR:  violates check constraint"), want{"", false}},
		{"pgcode 42P01", &pgconn.PgError{Code: "42P01"}, want{"", false}},
		{"pgcode 53300", &pgconn.PgError{Code: "53300"}, want{"", false}},
		{"unknown text", errors.New("could not write segment"), want{"", false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state, ok := ServerRestart(tt.err)
			if ok != tt.want.ok || state != tt.want.state {
				t.Fatalf("ServerRestart(%v) = %q, %v; want %q, %v", tt.err, state, ok, tt.want.state, tt.want.ok)
			}
		})
	}
}

func TestRetryStageAttemptsOne(t *testing.T) {
	stageErr := restartPgError()
	var calls int
	sleeper := &recordingSleeper{}

	err := RetryStage(context.Background(), "stage", StagePolicy{Attempts: 1}, sleeper.Sleep, func(context.Context) error {
		calls++
		return stageErr
	})

	if calls != 1 {
		t.Fatalf("expected 1 call, got %d", calls)
	}
	if err == nil {
		t.Fatal("expected an error")
	}
	wantText(t, err, "stage", "1 attempts", "57P01")
	if len(sleeper.pauses) != 0 {
		t.Fatalf("expected no pauses, got %v", sleeper.pauses)
	}
	if !errors.Is(err, stageErr) {
		t.Fatal("expected errors.Is(err, last stage error) to be true")
	}
}
