package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// rehearseFailing submits rehearse_migration_safety against a rehearsal that
// fails with err, waits for it, and returns what get_rehearsal_run says about
// it and what the server wrote to standard error.
func rehearseFailing(t *testing.T, err error) (map[string]any, string) {
	t.Helper()
	h := newHarness(t)
	project := &Project{ID: "test-project", Root: t.TempDir(), Gate: report.Policy{}}
	h.server.Register(newRehearseMigrationTool(project, h.engine,
		func(context.Context, string) (insights.Full, error) { return insights.Full{}, err }))

	ack := h.call(t, "rehearse_migration_safety", map[string]any{})
	runID, ok := ack["run_id"].(string)
	require.True(t, ok, "the submission was refused: %v", ack)
	h.engine.Wait()
	return h.call(t, "get_rehearsal_run", map[string]any{"run_id": runID}), h.logs.String()
}

// The first two rehearsals of 0052 in this repository came back INCONCLUSIVE
// with SAFETY_UNAVAILABLE and a sentence about goldens and database providers.
// The cause, that no environment was up, was AF-DB-014 with a one line fix,
// and it went to the server's standard error, which nothing on the MCP surface
// can read. The same call answered in place carries it; a submitted one lost
// it on the way into the run store.
func TestRehearseMigration_AFailedRunSaysWhatFailedAndWhatToDo(t *testing.T) {
	t.Parallel()
	got, logs := rehearseFailing(t,
		aferrors.Coded(aferrors.AFDB014, "env", "antifailure-default-d29eb0"))

	require.Equal(t, string(StatusFailed), got["status"])
	require.Equal(t, string(VerdictInconclusive), got["verdict"])
	errDoc, ok := got["error"].(map[string]any)
	require.True(t, ok, "a failed run carries an error: %v", got)
	require.Equal(t, string(FaultSafetyUnavailable), errDoc["code"])

	detail, _ := errDoc["detail"].(string)
	t.Logf("error.detail: %s", detail)
	require.Contains(t, detail, "AF-DB-014", "the cause's code, which a caller can look up")
	require.Contains(t, detail, "The environment antifailure-default-d29eb0 has no database yet.",
		"the cause's own sentence")
	require.Contains(t, detail, "Run 'af up' to create one.", "and what to do about it")
	require.Equal(t, 1, strings.Count(detail, "AF-DB-014"))
	require.Contains(t, logs, "cause: AF-DB-014", "the server's own log keeps it as well")
}

// What the store keeps is what the call would have answered in place, so a
// raw error, which describes the host, stays out of the stored detail exactly
// as it stays out of a refusal.
func TestRehearseMigration_AFailedRunKeepsARawCauseOutOfTheResult(t *testing.T) {
	t.Parallel()
	got, logs := rehearseFailing(t, errors.New(
		"dial tcp 10.20.30.40:5432: connect: connection refused (/var/secret/host/path)"))

	errDoc, ok := got["error"].(map[string]any)
	require.True(t, ok, "a failed run carries an error: %v", got)
	require.Equal(t, string(FaultSafetyUnavailable), errDoc["code"])
	require.Contains(t, errDoc["detail"], "standard error",
		"the detail says where the cause went, since it cannot carry it")

	body, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(body), "10.20.30.40")
	require.NotContains(t, string(body), "/var/secret/host/path")
	require.Contains(t, logs, "10.20.30.40", "the operator still sees it")
}
