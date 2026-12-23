package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func unusable(name string) env.WorkflowResult {
	r := env.WorkflowResult{Workflow: name}
	r.Outcome.Verdict = "blocked"
	r.Outcome.Cause = report.CauseControlNotUsable
	r.Outcome.Detail = `The runner cannot use the browser dialog "Delete order 7?", which it answered with no.`
	return r
}

// af ci. Any page can ask a question the runner answers with no, so a workflow that stopped
// there must not leave the build green, also when another workflow passed.
func TestCI_AControlTheRunnerCannotUseIsJudgedByUnevaluated(t *testing.T) {
	for _, c := range []struct {
		level report.Level
		fails bool
	}{{report.LevelFail, true}, {report.LevelWarn, false}, {report.LevelIgnore, false}} {
		run := report.Run{Workflows: reportWorkflows([]env.WorkflowResult{passed("sign-in"), unusable("cancel")})}
		gate := defaultGate()
		require.Equal(t, report.LevelFail, gate.Unevaluated, "the default")
		gate.Unevaluated = c.level
		f := report.BlockedWorkflowFinding(run, gate)
		if c.level == report.LevelIgnore {
			require.Nil(t, f)
			require.NoError(t, ciExit(run))
			continue
		}
		require.NotNil(t, f)
		require.Equal(t, "cancel", f.Where)
		require.NotContains(t, f.Detail, "Delete order", "the page's words stay in the row")
		run.Findings = append(run.Findings, *f)
		if !c.fails {
			require.NoError(t, ciExit(run))
			continue
		}
		require.Error(t, ciExit(run))
		code, _ := codeOfError(t, gateError(*f))
		require.Equal(t, aferrors.AFAGT007, code)

		// The report says blocked and names the control, and does not blame the application.
		md := run.Markdown()
		require.Contains(t, md, "| `cancel` | blocked |")
		require.Contains(t, md, "Delete order 7?")
		require.Contains(t, md, "the runner could not use a control on the page")
		require.NotContains(t, md, "FAILED")
	}
}

// A workflow that was blocked for another reason keeps its own rule.
func TestCI_AnotherBlockedWorkflowIsNotAnUnusableControl(t *testing.T) {
	run := report.Run{Workflows: reportWorkflows([]env.WorkflowResult{passed("sign-in"), budgetStopped("checkout")})}
	require.Nil(t, report.BlockedWorkflowFinding(run, defaultGate()))
}

// af test reads the same rule, and does not take back what a check already decided.
func TestTest_AControlTheRunnerCannotUseFailsTheCommand(t *testing.T) {
	results := []env.WorkflowResult{passed("sign-in"), unusable("cancel")}
	warning, err := blockedVerdict(&schema.Manifest{}, results, "", nil)
	require.Error(t, err)
	require.Empty(t, warning)

	m := &schema.Manifest{Policy: &schema.Policy{Unevaluated: "warn"}}
	warning, err = blockedVerdict(m, results, "", nil)
	require.NoError(t, err)
	require.Contains(t, warning, "could not use a control")

	earlier := aferrors.Coded(aferrors.AFAGT026, "check", "lint", "detail", "it failed")
	_, err = blockedVerdict(&schema.Manifest{}, results, "", earlier)
	require.Equal(t, earlier, err)

	warning, err = blockedVerdict(&schema.Manifest{}, []env.WorkflowResult{passed("sign-in")}, "", nil)
	require.NoError(t, err)
	require.Empty(t, warning)
}
