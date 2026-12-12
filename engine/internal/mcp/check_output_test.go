package mcp

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// outputSentinel stands for what a check printed. It is what a command would print on
// its own, so if it reaches an MCP result the output has leaked.
const outputSentinel = "PRINTED-SENTINEL-12345"

// describeCheckRuns hands a caller the engine's reason only. The output is in the
// result the orchestrator built, and nothing on this path reads it.
func TestDescribeCheckRuns_PrintedOutputNeverReachesTheCaller(t *testing.T) {
	t.Parallel()
	checks := []env.CheckResult{
		{Name: "unit", Verdict: report.VerdictFail, Detail: "exited 3, expected 0", ExitCode: 3,
			Output: "line one\n" + outputSentinel + "\n"},
		{Name: "slow", Verdict: report.VerdictFail,
			Detail: "timed out after 1s; the command and everything it started were stopped",
			Output: outputSentinel},
		{Name: "missing", Verdict: report.VerdictBlocked, Detail: "command not found on PATH: tsc",
			Output: outputSentinel},
		{Name: "lint", Verdict: report.VerdictPass, Output: outputSentinel},
	}

	rows := describeCheckRuns(checks)
	require.Len(t, rows, 4)

	encoded, err := json.Marshal(rows)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), outputSentinel, "printed output must never reach an MCP client")

	require.Equal(t, "exited 3, expected 0 Run af test for the output.", rows[0].Detail,
		"a failure carries its reason and the fixed pointer to af test")
	require.True(t, strings.HasSuffix(rows[1].Detail, " Run af test for the output."),
		"a timed out check is a failure, so it carries the pointer too")
	require.Equal(t, "command not found on PATH: tsc", rows[2].Detail,
		"a blocked check carries its reason and not the pointer")
	require.Empty(t, rows[3].Detail, "a pass carries no detail")
}

// A failing reason that is longer than the bound is clipped so the reason plus the
// pointer stays within the 400 byte bound the other checks use.
func TestDescribeCheckRuns_FailingDetailStaysWithinTheBound(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("reason words ", 200)
	rows := describeCheckRuns([]env.CheckResult{
		{Name: "unit", Verdict: report.VerdictFail, Detail: long, Output: outputSentinel},
	})
	require.Len(t, rows, 1)
	require.LessOrEqual(t, len(rows[0].Detail), 420,
		"the same bound the other checks use, with room for the clip marker")
	require.True(t, strings.HasSuffix(rows[0].Detail, checkOutputPointer))
	require.NotContains(t, rows[0].Detail, outputSentinel)
}

// The whole explore result, built from a run with a failing check whose output
// holds the sentinel, is searched for the sentinel and does not contain it.
func TestRunWorkflows_PrintedOutputIsAbsentFromTheWholeResult(t *testing.T) {
	t.Parallel()
	rep := &env.TestReport{Checks: []env.CheckResult{
		{Name: "unit", Verdict: report.VerdictFail, Detail: "exited 3, expected 0", ExitCode: 3,
			Output: "PRINTED BEFORE THE FAILURE\n" + outputSentinel + "\n"},
	}}

	h := newToolHarness(t)
	_, body, fault := runWorkflows(
		context.Background(), h.project, h.engine,
		fakeDrive(rep), h.newRun(t, "run_browser_workflows"), nil, 2, "", false)
	require.Nil(t, fault)

	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), outputSentinel, "the sentinel must be absent from the whole JSON result")

	var doc workflowsDoc
	require.NoError(t, remarshal(body.Detail, &doc))
	require.Len(t, doc.Checks, 1)
	require.Equal(t, "exited 3, expected 0 Run af test for the output.", doc.Checks[0].Detail)
}

// The chain from a real run to the caller: the runner runs a command that prints
// the sentinel and exits 3, the orchestrator's JSON conversion carries the result,
// and the MCP describer hands it on. The sentinel must not survive to the caller.
func TestRealCheckRun_PrintedOutputNeverReachesTheCaller(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	t.Parallel()
	runner := &check.Runner{Root: t.TempDir()}
	results := runner.Run(context.Background(), []check.Spec{{
		Name: "unit", Command: "sh", Args: []string{"-c", "echo " + outputSentinel + "; exit 3"},
		Timeout: time.Minute, ExpectExit: 0,
	}})
	require.Len(t, results, 1)
	require.Equal(t, check.VerdictFail, results[0].Verdict)
	require.Contains(t, results[0].Output, outputSentinel, "the output is kept for the terminal")

	rows := describeCheckRuns(env.CheckResultsOf(results))
	require.Len(t, rows, 1)
	encoded, err := json.Marshal(rows)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), outputSentinel)
	require.Equal(t, "exited 3, expected 0 Run af test for the output.", rows[0].Detail)
}
