package report_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// Every cause that can reach a report, read from where they are made: the runner's own table
// and the engine's assignments. A new one without an answer here is red.
func everyCause(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("../../../runner/src/verdict.ts")
	require.NoError(t, err)
	table := regexp.MustCompile(`(?s)VERDICT_FOR_CAUSE: Record<Cause, Verdict> = \{(.*?)\n\};`).FindSubmatch(src)
	require.NotNil(t, table, "the runner's table of causes has moved")
	var causes []string
	for _, m := range regexp.MustCompile(`(?m)^\s+'([a-z-]+)':`).FindAllSubmatch(table[1], -1) {
		causes = append(causes, string(m[1]))
	}
	runner := len(causes)
	require.Greater(t, runner, 8)

	files, err := filepath.Glob("../env/*.go")
	require.NoError(t, err)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		body, err := os.ReadFile(f)
		require.NoError(t, err)
		for _, m := range regexp.MustCompile(`Outcome\.Cause = "([a-z-]+)"`).FindAllSubmatch(body, -1) {
			causes = append(causes, string(m[1]))
		}
	}
	require.Greater(t, len(causes), runner, "the engine's own causes were not found")
	return causes
}

func TestJudgedByUnevaluated_KnowsEveryCause(t *testing.T) {
	for _, cause := range everyCause(t) {
		judged, known := report.JudgedByUnevaluated(cause)
		require.True(t, known, "%s: decide in blocked.go whether policy.unevaluated judges it", cause)
		require.Equal(t, cause == report.CauseControlNotUsable, judged, cause)
	}
	_, known := report.JudgedByUnevaluated("a-cause-nobody-decided")
	require.False(t, known)
}

func TestBlockedWorkflowFinding_CountsWhatItJudgesAndQuotesNoPage(t *testing.T) {
	run := report.Run{Workflows: []report.Workflow{
		{Name: "a", Verdict: report.VerdictPass, Cause: "succeeded"},
		{Name: "b", Verdict: report.VerdictBlocked, Cause: "runner-failure", Detail: "text of the page"},
	}}
	p := report.Policy{Unevaluated: report.LevelFail}
	require.Nil(t, report.BlockedWorkflowFinding(run, p))

	// Flaky keeps its own verdict, though an attempt met the control.
	run.Workflows = append(run.Workflows, report.Workflow{Name: "c", Verdict: report.VerdictFlaky, Cause: report.CauseControlNotUsable})
	require.Nil(t, report.BlockedWorkflowFinding(run, p))

	for _, name := range []string{"d", "e"} {
		run.Workflows = append(run.Workflows, report.Workflow{
			Name: name, Verdict: report.VerdictBlocked, Cause: report.CauseControlNotUsable, Detail: "text of the page"})
	}
	f := report.BlockedWorkflowFinding(run, p)
	require.NotNil(t, f)
	require.Equal(t, 2, f.Count)
	require.Equal(t, "d", f.Where)
	require.Contains(t, f.Detail, "2 workflows in all")
	require.NotContains(t, f.Title+f.Detail+f.Fix, "text of the page")
}
