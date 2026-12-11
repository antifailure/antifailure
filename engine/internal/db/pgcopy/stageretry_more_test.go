package pgcopy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestRetryStageZeroPolicyRunsFourTimes checks that the zero StagePolicy uses
// the defaults: four attempts total, pauses of 15s, 30s, 60s between them, and
// the last error is returned wrapped. A plain error carrying the pg_restore
// restart text is not a *pgconn.PgError, so ServerRestart matches it through
// the restart phrase only.
func TestRetryStageZeroPolicyRunsFourTimes(t *testing.T) {
	stageErr := errors.New("pg_restore: error: could not execute query: FATAL: terminating connection due to administrator command")
	var calls int
	sleeper := &recordingSleeper{}

	err := RetryStage(context.Background(), "stage", StagePolicy{}, sleeper.Sleep, func(context.Context) error {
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
	wantText(t, err, "stage", "4 attempts", "57P01")
	if !errors.Is(err, stageErr) {
		t.Fatal("expected errors.Is(err, last stage error) to be true")
	}
}

// TestServerRestartDataCodeDecides checks that the SQLSTATE class alone
// decides a data error: a 22 or 23 code loses even when the message looks
// like a restart, while a restart code with an unrelated message wins.
func TestServerRestartDataCodeDecides(t *testing.T) {
	type want struct {
		state string
		ok    bool
	}
	tests := []struct {
		name string
		err  error
		want want
	}{
		{"unique violation code with restart text", &pgconn.PgError{Code: "23505", Message: "terminating connection due to administrator command"}, want{"", false}},
		{"invalid input syntax code with restart text", &pgconn.PgError{Code: "22P02", Message: "terminating connection due to administrator command"}, want{"", false}},
		{"restart code with unrelated text", &pgconn.PgError{Code: "57P01", Message: "boom"}, want{"57P01", true}},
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
