package cli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type probe struct {
	report *explore.Report
	err    error
}

func (p probe) AccessProbe(context.Context, env.AccessProbeOptions) (*explore.Report, error) {
	return p.report, p.err
}

func probed(p probe, clean func(string) string) report.Run {
	run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "sign-in", Verdict: report.VerdictPass}}}
	accessProbeConfigured(context.Background(), p, env.AccessProbeOptions{}, clean, &run)
	return run
}

func accessResult(verdict string, steps ...string) *explore.Report {
	x := explore.Exploration{Name: "access-probe", Steps: steps}
	x.Outcome.Verdict, x.Outcome.Detail = verdict, "No actor could reach any declared object"
	return &explore.Report{Explorations: []explore.Exploration{x}}
}

// A probe that never started used to be a note, and the report above it could
// still say ready to merge. So could one that tried only some of the accounts.
func TestAnAccessProbeThatCouldNotRunKeepsTheReportFromSayingReady(t *testing.T) {
	same := func(s string) string { return s }
	whole := probed(probe{report: accessResult("pass", "Reached 2 object(s) as nobody.")}, same)
	require.Contains(t, whole.Markdown(), "Ready to merge")

	for name, tc := range map[string]struct {
		probe probe
		says  string
	}{
		"failed to start":     {probe{err: errors.New("no browser")}, "no browser"},
		"no table for a user": {probe{err: personas.ErrNoUsersTable}, "AF-DB-022"},
		"no report":           {probe{}, "it returned no result"},
		"an empty report":     {probe{report: &explore.Report{}}, "it returned no result"},
		"reached nothing":     {probe{report: accessResult("blocked")}, "No actor could reach any declared object"},
		"one account skipped": {probe{report: accessResult("pass", "Reached 2 object(s) as nobody.", "Skipped viewer: no mail came")}, "viewer: no mail came"},
	} {
		t.Run(name, func(t *testing.T) {
			run := probed(tc.probe, same)
			body := run.Markdown()
			require.Contains(t, body, "Could not tell if this is ready to merge")
			require.Contains(t, body, tc.says)
			require.Len(t, run.Unfinished, 1)
		})
	}
	// dogfood.yml looks for these words.
	stopped := probed(probe{err: errors.New("x")}, same)
	require.Contains(t, stopped.Markdown(), "access check could not run")
}

func TestAnAccessProbeReasonIsRedacted(t *testing.T) {
	hide := func(s string) string { return strings.ReplaceAll(s, "hunter2", "[hidden]") }
	for _, p := range []probe{
		{err: errors.New("password hunter2 refused")},
		{report: accessResult("pass", "Skipped viewer: password hunter2 refused")},
	} {
		run := probed(p, hide)
		require.Contains(t, run.Markdown(), "hidden")
		require.NotContains(t, run.Markdown(), "hunter2")
	}
}

// The runner writes this word, so a new wording there has to fail here.
func TestTheRunnerStillSaysWhichAccountsItSkipped(t *testing.T) {
	src, err := os.ReadFile("../../../runner/src/access.ts")
	require.NoError(t, err)
	require.Contains(t, string(src), "steps.push(`"+accessSkipped+"${who}: ")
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
		interfaceResult{report: &uiinspect.Report{Verdict: "pass", Missing: missing}}.apply(withRedactor(), &run, nil)
		return run.Markdown()
	}
	require.Contains(t, body(), "Ready to merge")
	cut := body("The time ran out before 3 of 40 checks, starting with zoom.")
	require.Contains(t, cut, "Could not tell if this is ready to merge")
	require.Contains(t, cut, "3 of 40 checks")
}
