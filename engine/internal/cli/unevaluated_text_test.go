package cli

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// The reason that something could not be checked can quote the project. In the
// finished comment it is text: nobody is mentioned, and nothing is loaded.
func TestUnevaluatedFinding_TheReasonIsTextInTheComment(t *testing.T) {
	t.Parallel()
	const reason = "the project asks for uv @team [x](http://e) <img src=x>"
	for name, run := range map[string]report.Run{
		"a check":      {Checks: []report.Check{{Name: "pytest", Verdict: report.VerdictBlocked, Detail: reason, Command: "pytest"}}},
		"an invariant": {Invariants: []report.Invariant{{Name: "no-orphans", Error: reason}}},
	} {
		policy := report.Configure(nil)
		run.Findings = append(run.Findings, *unevaluatedFinding(run, policy))
		require.Contains(t, run.Findings[0].Detail, reason, "the terminal shows it as it is")
		// What stands between fences is shown as it is and does nothing.
		comment := regexp.MustCompile("(?s)\n(`{3,})\n.*?\n`{3,}\n").ReplaceAllString(run.Comment(), "\n")
		if name == "an invariant" {
			// A database message can hold a customer's data, so none of it is public.
			require.NotContains(t, run.Comment(), "asks for uv")
			require.Contains(t, comment, "Run af ci locally on this commit to see the database message.")
		} else {
			require.Contains(t, comment, "asks for uv")
		}
		for _, live := range []string{"@team", "[x](", "<img"} {
			require.NotContains(t, comment, live, name)
		}
	}
}
