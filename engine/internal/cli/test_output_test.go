package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
)

func printedResult(r env.WorkflowResult) string {
	var buf bytes.Buffer
	printWorkflowResult(&Env{Out: NewOutput(&buf, &buf)}, r)
	return buf.String()
}

// A runner closes its reproduction with a Got: line that repeats the detail,
// and af test prints the detail just above the reproduction. Shown both times,
// every failing workflow read its longest paragraph twice in a row.
func TestPrintWorkflowResult_ShowsTheDetailOnce(t *testing.T) {
	t.Parallel()
	detail := "The page never showed the heading Created, so the matrix never loaded."
	var r env.WorkflowResult
	r.Workflow = "view-the-environment-matrix"
	r.Outcome.Verdict = "fail"
	r.Outcome.Detail = detail
	r.Outcome.Reproduction = []string{
		"Bring the environment up with af up, then follow these:",
		"1. Open /environments",
		`Expected: "Repository", "Branch", "State", "Created"`,
		"Got: " + detail,
	}

	out := printedResult(r)
	require.Equal(t, 1, strings.Count(out, "the matrix never loaded"),
		"the detail is printed once, not again as the reproduction's last line:\n%s", out)
	require.Contains(t, out, "1. Open /environments", "the steps are still shown")
	require.Contains(t, out, `Expected: "Repository", "Branch", "State", "Created"`,
		"the expectations are still shown")
	require.NotContains(t, out, "Got:", "the repeated line is the one left out")
}

// A Got: line that says something the detail does not is information, not a
// repetition, so it stays.
func TestPrintWorkflowResult_KeepsAGotThatDiffersFromTheDetail(t *testing.T) {
	t.Parallel()
	var r env.WorkflowResult
	r.Workflow = "open-a-run"
	r.Outcome.Verdict = "fail"
	r.Outcome.Detail = "The run page did not load."
	r.Outcome.Reproduction = []string{
		"Bring the environment up with af up, then follow these:",
		"Got: a blank page with a 502 from the proxy",
	}

	out := printedResult(r)
	require.Contains(t, out, "The run page did not load.")
	require.Contains(t, out, "Got: a blank page with a 502 from the proxy")
}
