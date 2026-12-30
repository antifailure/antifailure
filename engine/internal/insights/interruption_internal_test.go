package insights

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func TestMigrationInterruption(t *testing.T) {
	pg := func(code, msg string) error {
		return fmt.Errorf("002.sql statement 1: %w", &pgconn.PgError{Code: code, Message: msg})
	}
	for _, tc := range []struct {
		name string
		err  error
		want Interruption
	}{
		{"disk", pg("53100", "could not extend file private-row"), UnconfirmedResource},
		{"memory", pg("53200", "private-row"), UnconfirmedResource},
		{"connections", pg("53300", "private-row"), UnconfirmedResource},
		{"resource", pg("53400", "private-row"), UnconfirmedResource},
		{"network", pg("08006", "private-row"), ""},
		{"shutdown", pg("57P01", "private-row"), ""},
		{"io", pg("58030", "private-row"), ""},
		{"typed priority", pg("P0001", "no space left (SQLSTATE 53100)"), ""},
		{"statement", pg("54000", "no space left"), ""},
		{"many columns", pg("54011", "timeout"), ""},
		{"unique", pg("23505", "connection lost"), ""},
		{"deadline", context.DeadlineExceeded, copyTimeout},
		{"cancelled", context.Canceled, copyStopped},
		{"eof", io.ErrUnexpectedEOF, disconnected},
		{"reset", syscall.ECONNRESET, disconnected},
		{"filesystem", syscall.ENOSPC, diskFull},
		{"printed", errors.New("tool header\nSQL State  : 53100"), UnconfirmedResource},
		{"bracket state", errors.New("SQLSTATE[53100]"), UnconfirmedResource},
		{"printed raise", errors.New("ERROR: no space left (SQLSTATE P0001)"), ""},
		{"printed limit", errors.New("Database error code: 54001\nout of memory"), ""},
		{"uncoded disk", errors.New("No space left on device"), ""},
		{"uncoded network", errors.New("server closed the connection unexpectedly"), ""},
		{"killed", errors.New("the migration command exited 137: "), ""},
		{"closed client", &applyFailure{errors.New("conn closed"), true, true}, disconnected},
		{"printed close", errors.New("conn closed"), ""},
		{"command failed", errors.New("the migration command exited 1: bad column"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Rehearsal
			r.stop(tc.err)
			require.Equal(t, tc.want, r.Interrupted)
			if tc.want != "" {
				cause, _ := tc.want.Advice()
				require.Equal(t, tc.want, InterruptionFor(cause))
			}
			require.Equal(t, tc.want == "", r.Broke())
			if tc.want != "" {
				require.NotContains(t, r.Error, "private-row")
				require.Contains(t, r.Error, "again")
			}
		})
	}
}

func TestMigrationTimeoutOwner(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name, code, message, sql, owned string
		expired                         bool
	}{
		{"inherited", "57014", "statement timeout", "", "", false},
		{"session", "57014", "canceling statement due to statement timeout", "SET statement_timeout = '1s'; COMMIT", "statement_timeout", false},
		{"local", "55P03", "canceling statement due to lock timeout", "SET LOCAL lock_timeout TO '1s'", "lock_timeout", false},
		{"session lock", "55P03", "lock timeout", "SET SESSION lock_timeout=5; COMMIT", "lock_timeout", false},
		{"local ended", "55P03", "lock timeout", "SET LOCAL lock_timeout = 50; COMMIT", "", false},
		{"reset", "57014", "statement timeout", "SET statement_timeout=5; RESET statement_timeout", "", false},
		{"quoted reset", "57014", "statement timeout", `SET statement_timeout=10; RESET "statement_timeout"`, "", false},
		{"off", "57014", "statement timeout", "SET statement_timeout=5; SET statement_timeout=0", "", false},
		{"savepoint", "57014", "statement timeout", "SET statement_timeout=5; ROLLBACK TO x", "", false},
		{"wrong timeout", "57014", "statement timeout", "SET lock_timeout=10", "", false},
		{"set config", "57014", "statement timeout", "SELECT set_config('statement_timeout','10ms',true)", "statement_timeout", false},
		{"string", "57014", "statement timeout", "SELECT 'SET statement_timeout=10'", "", false},
		{"cancelled by us", "57014", "statement timeout", "SET statement_timeout=5", "", true},
		{"user cancel", "57014", "canceling statement due to user request", "SET statement_timeout=5", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := newMigrationLimits()
			for _, st := range Split("002.sql", tc.sql) {
				if st.SQL == "COMMIT" {
					limits.committed()
				} else {
					limits.applied(st.SQL)
				}
			}
			run := t.Context()
			if tc.expired {
				run = ctx
			}
			var r Rehearsal
			r.stop(limits.failure(run, &pgconn.PgError{Code: tc.code, Message: tc.message, Routine: "ProcessInterrupts"}))
			require.Equal(t, tc.owned, r.OwnTimeout)
			switch {
			case tc.expired:
				require.Equal(t, copyStopped, r.Interrupted)
			case tc.name == "user cancel":
				require.True(t, r.Broke())
			default:
				require.Equal(t, tc.owned != "", r.Broke())
				require.Equal(t, tc.owned == "", r.Interrupted == copyTimeout)
			}
		})
	}
}

type interruptedTool struct{}

func (interruptedTool) Name() string { return "test" }
func (interruptedTool) Apply(context.Context, secrets.Value, []Migration) ([]StatementTiming, error) {
	return []StatementTiming{{Index: 1, MS: 20}}, fmt.Errorf("test tool: %w", syscall.ENOSPC)
}

func TestApplyInterruption(t *testing.T) {
	var r Rehearsal
	r.apply(t.Context(), secrets.Value{}, interruptedTool{}, nil)
	require.Len(t, r.Statements, 1)
	require.Equal(t, diskFull, r.Interrupted)
	require.False(t, r.Broke())
	require.Contains(t, r.Error, "Free space")
}

func TestShippedInterruption(t *testing.T) {
	target := Target{Applier: interruptedTool{}}
	r := target.shippedFailure(fmt.Errorf("on the base branch: %w", &pgconn.PgError{Code: "53100", Message: strings.Repeat("x", 400)}))
	require.Equal(t, UnconfirmedResource, r.Interrupted)
	require.True(t, Full{Rehearsal: r}.IsBlocked())
	require.False(t, r.Broke())
}

func TestSavedInterruption(t *testing.T) {
	var r Rehearsal
	require.NoError(t, json.Unmarshal([]byte(`{"failed":true,"error":"002.sql statement 1: ERROR: private-row (SQLSTATE 53100)"}`), &r))
	require.Equal(t, diskFull, r.Interrupted)
	body, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(body), "private-row")
	var old struct {
		Failed, Declined bool
		Error            string
	}
	require.NoError(t, json.Unmarshal(body, &old))
	require.True(t, old.Failed && old.Declined)
	require.Contains(t, old.Error, "disk space")
	require.NoError(t, json.Unmarshal([]byte(`{"failed":true,"error":"bad DDL (SQLSTATE 54000)"}`), &r))
	require.True(t, r.Broke())
	require.NoError(t, json.Unmarshal([]byte(`{"failed":true,"external":true,"error":"No space left on device"}`), &r))
	require.True(t, r.Broke())
	require.NoError(t, json.Unmarshal([]byte(`{"interrupted":"future-code","error":"private-row"}`), &r))
	full := Full{Rehearsal: &r}
	require.True(t, full.IsBlocked())
	require.False(t, r.Broke())
	require.False(t, full.Clean())
	require.Contains(t, full.Explain(), "Could not tell")
	require.NotContains(t, full.Explain(), "private-row")
}

func TestNoComparisonsAfterInterruption(t *testing.T) {
	r := &Rehearsal{Interrupted: diskFull, Records: []RecordChange{{Kind: RecordLoss}}, RecordsCompared: 1, RecordNotes: []string{"private-row"}, Locks: []LockHold{{HeldMS: 30000}}}
	got := Full{Rehearsal: r, PlanFindings: []PlanFinding{{}}, Plans: []Plan{{}}, Rolling: &Rolling{Verdict: RollingFail}}.Measured()
	require.Empty(t, got.Rehearsal.Records)
	require.Zero(t, got.Rehearsal.RecordsCompared)
	require.Empty(t, got.PlanFindings)
	require.Empty(t, got.Plans)
	require.Nil(t, got.Rolling)
	require.Len(t, got.Rehearsal.Locks, 1)
	require.Len(t, got.Blocked, 1)
	require.NotContains(t, got.Explain(), "private-row")
}

func TestInterruptionEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pg     pgconn.PgError
		closed bool
		want   Interruption
	}{
		{"raised disk", pgconn.PgError{Code: "53100", Routine: "exec_stmt_raise"}, false, ""},
		{"raised context", pgconn.PgError{Code: "53300", Where: "PL/pgSQL function inline_code_block line 2 at RAISE"}, false, ""},
		{"nested sql", pgconn.PgError{Code: "53100", Where: "PL/pgSQL function f() line 2 at SQL statement"}, false, UnconfirmedResource},
		{"raised timeout", pgconn.PgError{Code: "57014", Routine: "exec_stmt_raise", Message: "statement timeout"}, false, ""},
		{"shutdown", pgconn.PgError{Code: "57P01"}, true, copyStopped},
		{"shutdown code alone", pgconn.PgError{Code: "57P01"}, false, ""},
		{"fatal", pgconn.PgError{Code: "57P01", SeverityUnlocalized: "FATAL"}, false, copyStopped},
		{"fatal text", pgconn.PgError{Code: "57P01", Message: "FATAL: shutdown"}, false, ""},
		{"closed after error", pgconn.PgError{Code: "23505"}, true, ""},
		{"limit", pgconn.PgError{Code: "53300", SeverityUnlocalized: "FATAL"}, false, connectionsFull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := &applyFailure{&tc.pg, tc.closed, true}
			var r Rehearsal
			r.stop(fmt.Errorf("002.sql statement 1: %w", err))
			require.Equal(t, tc.want, r.Interrupted)
			require.Equal(t, tc.want == "", r.Broke())
			body, e := json.Marshal(r)
			require.NoError(t, e)
			var saved Rehearsal
			require.NoError(t, json.Unmarshal(body, &saved))
			require.Equal(t, r.Broke(), saved.Broke())
			require.Equal(t, r.Interrupted, saved.Interrupted)
			target := Target{Applier: interruptedTool{}}
			require.Equal(t, r.Broke(), target.shippedFailure(err).Broke())
		})
	}
}

func TestToolInterruptionEvidence(t *testing.T) {
	for _, message := range []string{"timeout", "fatal:", "connection closed", "ERROR: timeout (SQLSTATE 08006)", "SQLSTATE 53100"} {
		for _, failure := range []string{"SQLSTATE 23505", "Database error code: 22003", "SQLSTATE[42P01]", "SQLSTATE P0001", `column "x" of relation "y" contains null values`} {
			for _, log := range []string{message + "\n" + failure, failure + "\n" + message} {
				var r Rehearsal
				r.stop(errors.New("the migration command exited 1: " + log))
				require.True(t, r.Broke(), log)
			}
		}
	}
}

func TestResourceProbe(t *testing.T) {
	for _, tc := range []struct {
		code, routine     string
		confirmed, called bool
		want              Interruption
	}{
		{"53100", "", true, true, diskFull},
		{"53100", "", false, true, UnconfirmedResource},
		{"53200", "", true, true, memoryFull},
		{"53300", "", true, true, connectionsFull},
		{"53100", "exec_stmt_raise", true, false, ""},
		{"54011", "", true, false, ""},
	} {
		called := false
		err := verifyResource(t.Context(), secrets.Value{}, &pgconn.PgError{Code: tc.code, Routine: tc.routine}, func(_ context.Context, _ secrets.Value, code string) bool {
			called = true
			require.Equal(t, tc.code, code)
			return tc.confirmed
		})
		require.Equal(t, tc.called, called)
		require.Equal(t, tc.want, interruption(err))
	}
}

type stoppedSQL struct {
	interruptedTool
	completed         int
	isolated, unknown bool
}

func (a stoppedSQL) applyWatched(context.Context, secrets.Value, []Migration, *sampler) ([]StatementTiming, int, error) {
	if a.unknown {
		return nil, a.completed, io.EOF
	}
	return nil, a.completed, &applyFailure{io.EOF, true, a.isolated}
}

func TestCommittedRecords(t *testing.T) {
	rows := func(n int64) *recordSnapshot {
		return &recordSnapshot{tables: []*recordTable{{oid: 1, schema: "public", name: "orders", label: "public.orders", counted: true, count: n}}}
	}
	for _, tc := range []struct {
		name                string
		applier             Applier
		after               *recordSnapshot
		read, loss, skipped bool
	}{
		{"committed", stoppedSQL{completed: 1, isolated: true}, rows(2), true, true, false},
		{"dropped", stoppedSQL{completed: 1, isolated: true}, &recordSnapshot{}, true, true, false},
		{"unchanged", stoppedSQL{completed: 1, isolated: true}, rows(3), true, false, false},
		{"first", stoppedSQL{isolated: true}, rows(1), false, false, false},
		{"unknown boundary", stoppedSQL{completed: 1, unknown: true}, rows(1), false, false, true},
		{"partial", stoppedSQL{completed: 1}, rows(1), false, false, true},
		{"unknown", interruptedTool{}, rows(1), false, false, true},
		{"unavailable", stoppedSQL{completed: 1, isolated: true}, nil, true, false, true},
		{"busy", stoppedSQL{completed: 1, isolated: true}, &recordSnapshot{busy: true}, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Rehearsal
			r.apply(t.Context(), secrets.Value{}, tc.applier, nil)
			read := false
			r.compareCommitted(t.Context(), rows(3), func() *recordSnapshot { read = true; return tc.after })
			require.Equal(t, tc.read, read)
			require.Equal(t, tc.skipped, r.RecordsSkipped)
			require.Equal(t, tc.skipped, strings.Contains(r.Error, "Records were not compared"))
			data, err := json.Marshal(Full{Rehearsal: &r}.Measured())
			require.NoError(t, err)
			var saved Full
			require.NoError(t, json.Unmarshal(data, &saved))
			got := saved.Measured().Rehearsal
			require.Equal(t, tc.loss, len(got.Records) > 0)
			if tc.loss {
				require.Equal(t, 1, got.CommittedFiles)
				require.Equal(t, RecordLoss, got.Records[0].Kind)
				require.Contains(t, got.Records[0].Detail, "public.orders")
			}
		})
	}
}

func TestPrintedResourceProbe(t *testing.T) {
	for _, tc := range []struct {
		log       string
		confirmed bool
		want      Interruption
	}{
		{"SQLSTATE 53300", true, connectionsFull},
		{"SQLSTATE 53300", false, UnconfirmedResource},
		{"SQLSTATE 53300\nSQLSTATE 23505", true, ""},
		{"SQLSTATE 53300\nCONTEXT: PL/pgSQL function f() at RAISE", true, ""},
		{"connection closed", true, ""},
	} {
		called := false
		err := resourceResult(t.Context(), secrets.Value{}, errors.New("only SQLSTATE 53300 remains"), printedResource(tc.log), func(_ context.Context, _ secrets.Value, code string) bool {
			called = true
			require.Equal(t, "53300", code)
			return tc.confirmed
		})
		require.Equal(t, tc.want != "", called)
		require.Equal(t, tc.want, interruption(err))
	}
}

// A network that another run may be using is no failure of the migration.
func TestANetworkInUseIsNoFailedMigration(t *testing.T) {
	var r Rehearsal
	r.stop(fmt.Errorf("applying: %w", networkInUse{name: "af-rehearse-shop"}))
	require.False(t, r.Broke())
	cause, fix := r.InterruptionAdvice()
	require.Contains(t, cause, "did not start, because another run may be using its Docker network")
	require.Contains(t, fix, "docker network rm")
}
