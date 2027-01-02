package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// The detail of a workflow that passed is not in the report, so a page that failed on
// its way was in no word of it, and the report said ready to merge.
func TestCI_AServerErrorOnTheWayOfAPassIsAWarning(t *testing.T) {
	broken := env.ServerError{Page: "/reports", Status: 500}
	one, two := passed("reports"), passed("home")
	one.ServerErrors, two.ServerErrors = []env.ServerError{broken}, []env.ServerError{broken}
	results := []env.WorkflowResult{one, two}
	run := report.Run{Declared: 2, Workflows: reportWorkflows(results), Findings: env.ServerErrorFindings(results)}

	require.Len(t, run.Findings, 1, "one page is one warning, whoever met it")
	require.Equal(t, report.VerdictWarn, run.Verdict())
	require.NoError(t, ciExit(run), "a warning must not fail the build")
	md := run.Markdown()
	require.Contains(t, md, "A page answered with HTTP 500")
	require.Contains(t, md, "`/reports`")
	require.Contains(t, md, "Nothing failed, with 1 question to answer.")
	require.NotContains(t, md, "Different from the base branch", "nobody compared it")
	answer, _, _ := strings.Cut(md, "<details>")
	require.Contains(t, answer, "Look at this before you merge", "it has to be above the fold")
	require.Contains(t, answer, "`/reports`")
}

func TestCI_AWorkflowWithoutAServerErrorOrWithAFailureOfItsOwnAddsNoWarning(t *testing.T) {
	failed := passed("orders")
	failed.Outcome.Verdict, failed.ServerErrors = "fail", []env.ServerError{{Page: "/orders", Status: 500}}
	require.Empty(t, env.ServerErrorFindings([]env.WorkflowResult{passed("sign-in"), failed}))
}

// Ten records of a kind are one page, and a long list goes under the fold.
func TestCI_ManyServerErrorsAreGroupedByPageAndTheRestIsFolded(t *testing.T) {
	var results []env.WorkflowResult
	for i := range 8 {
		r := passed(fmt.Sprintf("task-%d", i))
		for p := range 10 {
			r.ServerErrors = append(r.ServerErrors, env.ServerError{Page: fmt.Sprintf("/area%c", 'a'+p), Status: 500},
				env.ServerError{Page: fmt.Sprintf("/orders/%d", 100*i+p), Status: 502})
		}
		results = append(results, r)
	}
	findings := env.ServerErrorFindings(results)
	require.Len(t, findings, 11)
	md := report.Run{Declared: 8, Workflows: reportWorkflows(results), Findings: findings}.Markdown()
	answer, folded, _ := strings.Cut(md, "<details>")
	require.Equal(t, 5, strings.Count(answer, env.RuleServerError))
	require.Contains(t, answer, "And 6 more, listed below.")
	require.Equal(t, 6, strings.Count(folded, env.RuleServerError))
	require.Contains(t, answer, "`/orders/:id`")
	require.Contains(t, answer, "Tasks task-0, task-1, task-2 and 5 more met it on the way and passed.")
	require.Less(t, strings.Count(answer, "\n"), 50)
}

func TestCI_AServerErrorOfAFlakyTaskIsNotCalledHarmless(t *testing.T) {
	flaky := passed("reports")
	flaky.Outcome.Verdict, flaky.ServerErrors = "flaky", []env.ServerError{{Page: "/customers/Jane-Doe-1984-02-11", Status: 500}}
	found := env.ServerErrorFindings([]env.WorkflowResult{flaky})
	require.Len(t, found, 1)
	require.Equal(t, "/customers/:id", found[0].Where)
	require.Contains(t, found[0].Detail, "Task reports met it and passed only sometimes, so it can be why a try failed.")
	require.NotContains(t, found[0].Detail, "and passed.")
}

// A page can be met by one task and opened by Antifailure after another, and each has its
// own sentence.
func TestCI_APageThatATaskMetAndAntifailureOpenedSaysBoth(t *testing.T) {
	met, after := passed("reports"), passed("home")
	met.ServerErrors = []env.ServerError{{Page: "/orders", Status: 500}}
	after.ServerErrors = []env.ServerError{{Page: "/orders", Status: 500, Opened: true}}
	found := env.ServerErrorFindings([]env.WorkflowResult{met, after})
	require.Len(t, found, 1)
	require.Contains(t, found[0].Detail, "Task reports met it on the way and passed. Antifailure opened it from a link of the app after task home passed.")
	require.NotContains(t, found[0].Detail, "No task opened it")
	require.Contains(t, found[0].Fix, "meant to meet")
}
