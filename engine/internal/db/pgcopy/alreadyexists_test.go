package pgcopy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestAlreadyExistsClassifiesWhatARestoreCanSay(t *testing.T) {
	cases := []struct {
		text string
		code string
		ok   bool
	}{
		{`ERROR: function "claim_free" already exists with same argument types`, "42723", true},
		{`ERROR: relation "posts" already exists`, "42P07", true},
		{`ERROR: schema "_antifailure" already exists`, "42P06", true},
		{`ERROR: type "mood" already exists`, "42710", true},
		{`ERROR: duplicate key value violates unique constraint "t_pkey"`, "", false},
		{`ERROR: permission denied for schema public`, "", false},
		{`ERROR: relation "t" already exists, and new row violates check constraint "c"`, "", false},
	}
	for _, c := range cases {
		code, ok := AlreadyExists(errors.New(c.text))
		if code != c.code || ok != c.ok {
			t.Fatalf("%q: got (%q, %v), want (%q, %v)", c.text, code, ok, c.code, c.ok)
		}
	}
	if _, ok := AlreadyExists(nil); ok {
		t.Fatal("nil is not an already exists failure")
	}
	if _, ok := AlreadyExists(&pgconn.PgError{Code: "23505", Message: "already exists"}); ok {
		t.Fatal("a data class SQLSTATE is never retried even beside the words")
	}
}

func TestRetryStageRepeatsAnAlreadyExistsOnlyWhenTheCallerAsks(t *testing.T) {
	failure := errors.New(`ERROR: function "claim_free" already exists with same argument types`)
	run := func(p StagePolicy) (int, error) {
		calls := 0
		sleeper := &recordingSleeper{}
		err := RetryStage(context.Background(), "a restore", p, sleeper.Sleep, func(context.Context) error {
			calls++
			if calls < 3 {
				return failure
			}
			return nil
		})
		return calls, err
	}

	calls, err := run(StagePolicy{Attempts: 4, Backoff: []time.Duration{time.Second}})
	if calls != 1 || !errors.Is(err, failure) {
		t.Fatalf("without Also the first failure is returned as it is: calls %d err %v", calls, err)
	}
	calls, err = run(StagePolicy{Attempts: 4, Backoff: []time.Duration{time.Second}, Also: AlreadyExists})
	if calls != 3 || err != nil {
		t.Fatalf("with Also it is repeated until it passes: calls %d err %v", calls, err)
	}
}
