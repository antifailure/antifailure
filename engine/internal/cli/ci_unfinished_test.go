package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type probeThatFails struct{ err error }

func (p probeThatFails) AccessProbe(context.Context, env.AccessProbeOptions) (*explore.Report, error) {
	return nil, p.err
}

// A probe that never started used to be a note, and the report above it could
// still say ready to merge.
func TestAnAccessProbeThatCouldNotRunKeepsTheReportFromSayingReady(t *testing.T) {
	passed := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "sign-in", Verdict: report.VerdictPass}}}
	require.Contains(t, passed.Markdown(), "Ready to merge")

	run := passed
	accessProbeConfigured(context.Background(), probeThatFails{errors.New("no browser")}, env.AccessProbeOptions{}, &run)
	body := run.Markdown()
	require.Contains(t, body, "Could not tell if this is ready to merge")
	// dogfood.yml looks for these words.
	require.Contains(t, body, "access probe could not run")
	require.Contains(t, body, "no browser")
}

// One terminal result beside a missing browser workflow is one short of two.
func TestAMissingWorkflowIsNotHiddenByATerminalResult(t *testing.T) {
	m := &schema.Manifest{
		Workflows:         []schema.Workflow{{Name: "sign-in"}},
		TerminalWorkflows: []schema.TerminalWorkflow{{Name: "help"}},
	}
	run := report.Run{Declared: declaredWorkflows(m), Workflows: []report.Workflow{{Name: "help", Verdict: report.VerdictPass}}}
	require.Contains(t, run.Markdown(), "Could not tell if this is ready to merge")
}

func TestAnInspectionCutShortKeepsTheReportFromSayingReady(t *testing.T) {
	body := func(missing ...string) string {
		run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "sign-in", Verdict: report.VerdictPass}}}
		interfaceResult{report: &uiinspect.Report{Verdict: "pass", Missing: missing}}.apply(testEnv(), &run, nil)
		return run.Markdown()
	}
	require.Contains(t, body(), "Ready to merge")
	cut := body("The time ran out before 3 of 40 checks, starting with zoom.")
	require.Contains(t, cut, "Could not tell if this is ready to merge")
	require.Contains(t, cut, "3 of 40 checks")
}
