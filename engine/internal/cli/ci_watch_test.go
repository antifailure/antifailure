package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// The link is under the problem it shows, once, and only for a failure.
func TestOnlyAFailedWorkflowOffersItsRecording(t *testing.T) {
	const link = "https://app.example.test/runs?at=12.3&file=f&run=r"
	comment := func(verdict, watch string) string {
		r := env.WorkflowResult{Workflow: "pay", Watch: watch}
		r.Outcome.Verdict, r.Outcome.Detail = verdict, "The order was not placed."
		r.Outcome.Reproduction = []string{"1. Open /pay", "2. Press Pay"}
		run := report.Run{Declared: 1, Workflows: reportWorkflows([]env.WorkflowResult{r})}
		run.Conclusion = run.Conclude(report.Policy{})
		return run.Comment()
	}
	failed := comment("fail", link)
	require.Equal(t, 1, strings.Count(failed, "[Watch it happen]("+link+")"), failed)
	require.Less(t, strings.Index(failed, "Workflow `pay` failed"), strings.Index(failed, "Watch it happen"))
	require.Contains(t, failed, "\n\n[Watch it happen]", "a link right under a list would be read as part of its last line")
	for _, verdict := range []string{"pass", "blocked", "unverified", "flaky"} {
		require.NotContains(t, comment(verdict, link), "Watch it happen", verdict)
	}
	require.NotContains(t, comment("fail", ""), "Watch it happen")
}
