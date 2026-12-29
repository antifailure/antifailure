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
		{"disk", pg("53100", "could not extend file private-row"), diskFull},
		{"memory", pg("53200", "private-row"), memoryFull},
		{"connections", pg("53300", "private-row"), connectionsFull},
		{"resource", pg("53400", "private-row"), copyResources},
		{"network", pg("08006", "private-row"), disconnected},
		{"shutdown", pg("57P01", "private-row"), copyStopped},
		{"io", pg("58030", "private-row"), copyIO},
		{"typed priority", pg("P0001", "no space left (SQLSTATE 53100)"), ""},
		{"statement", pg("54000", "no space left"), ""},
		{"many columns", pg("54011", "timeout"), ""},
		{"unique", pg("23505", "connection lost"), ""},
		{"deadline", context.DeadlineExceeded, copyTimeout},
		{"cancelled", context.Canceled, copyStopped},
		{"eof", io.ErrUnexpectedEOF, disconnected},
		{"reset", syscall.ECONNRESET, disconnected},
		{"filesystem", syscall.ENOSPC, diskFull},
		{"printed", errors.New("tool header\nSQL State  : 53100"), diskFull},
		{"bracket state", errors.New("SQLSTATE[53100]"), diskFull},
		{"printed raise", errors.New("ERROR: no space left (SQLSTATE P0001)"), ""},
		{"printed limit", errors.New("Database error code: 54001\nout of memory"), ""},
		{"uncoded disk", errors.New("No space left on device"), diskFull},
		{"uncoded network", errors.New("server closed the connection unexpectedly"), disconnected},
		{"killed", errors.New("the migration command exited 137: "), copyStopped},
		{"command failed", errors.New("the migration command exited 1: bad column"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Rehearsal
			r.stop(tc.err)
			require.Equal(t, tc.want, r.Interrupted)
			if tc.want != "" {
				cause, _ := tc.want.Advice()
				require.Equal(t, tc.want, PrintedInterruption(cause))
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
			r.stop(limits.failure(run, &pgconn.PgError{Code: tc.code, Message: tc.message}))
			require.Equal(t, tc.owned, r.OwnTimeout)
			require.Equal(t, tc.owned != "", r.Broke())
			require.Equal(t, tc.owned == "", r.Interrupted == copyTimeout)
		})
	}
}

type interruptedTool struct{}

func (interruptedTool) Name() string { return "test" }
func (interruptedTool) Apply(context.Context, secrets.Value, []Migration) ([]StatementTiming, error) {
	return []StatementTiming{{Index: 1, MS: 20}}, errors.New("test tool\nNo space left on device")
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
	require.Equal(t, diskFull, r.Interrupted)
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
	require.Equal(t, diskFull, r.Interrupted)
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
