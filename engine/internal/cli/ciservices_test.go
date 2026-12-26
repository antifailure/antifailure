package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
)

func TestServiceFindings_WhatReachesTheReport(t *testing.T) {
	const secret = "sk-not-a-real-key-41c7"
	red := redact.New()
	red.Register(secret)
	e := &Env{Redactor: red}
	seen := servicehealth.Reading{
		Events: []servicehealth.Event{
			{Service: "api", Kind: "web", Rule: servicehealth.RuleCrashed, ExitCode: 1, Count: 1, Signature: "crash",
				Lines: []string{"could not use " + secret}},
			{Service: "seed", Kind: "worker", Rule: servicehealth.RuleStopped, Count: 1, Signature: "stopped"},
		},
		Unread:  []servicehealth.Unread{{What: "The log of the web service could not be read", Why: "no " + secret}},
		Watched: time.Minute,
	}

	var run report.Run
	found := (&heldBaseline{}).serviceFindings(e, &run, seen, report.Configure(nil))
	require.Len(t, found, 2)
	require.Equal(t, report.LevelFail, found[0].Level)
	require.Contains(t, found[0].Detail, "could not use ")
	require.NotContains(t, found[0].Detail, secret)
	require.Len(t, run.Notes, 2, "the worker that finished, and that nothing watches after the last look")
	require.Equal(t, servicehealth.RuleNotChecked, found[1].Rule)
	require.True(t, found[1].NotChecked, "a log nobody read keeps the report from saying ready")
	require.NotContains(t, found[1].Detail, secret)

	run = report.Run{}
	base := &heldBaseline{twin: &env.BaselineTwin{Services: seen}}
	found = base.serviceFindings(e, &run, seen, report.Configure(nil))
	require.Equal(t, report.LevelWarn, found[0].Level, "the base does it too")

	run = report.Run{}
	off := report.Configure(nil)
	off.ServiceCrash = report.LevelIgnore
	require.Empty(t, base.serviceFindings(e, &run, seen, off))
	require.Empty(t, run.Notes)
}

// The base twin is the one the security checks asked for. One that failed was
// not measured, so it must not stand for a base on which nothing crashed.
func TestHeldBaseline_KeepsOnlyAMeasuredBase(t *testing.T) {
	twin := &env.BaselineTwin{}
	good := &heldBaseline{changeReader: &fakeReader{baselineTwin: twin}}
	_, err := good.BaselineTwin(context.Background(), env.BaselineTwinOptions{})
	require.NoError(t, err)
	require.Same(t, twin, good.twin)

	bad := &heldBaseline{changeReader: &fakeReader{baselineTwin: twin, baselineErr: errors.New("no")}}
	_, err = bad.BaselineTwin(context.Background(), env.BaselineTwinOptions{})
	require.Error(t, err)
	require.Nil(t, bad.twin)
}

func TestGateError_ACrashIsNotCalledAMigration(t *testing.T) {
	for _, rule := range []string{servicehealth.RuleCrashed, servicehealth.RuleLogged} {
		err := gateError(report.Finding{Rule: rule, Title: "The worker service crashed with exit code 1"})
		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFAGT026))
		require.ErrorContains(t, err, "The worker service crashed")
	}
	require.ErrorIs(t, gateError(report.Finding{Rule: servicehealth.RuleNotChecked}), aferrors.Coded(aferrors.AFAGT007))
}

// The base runs the workflows without the load, and a crash there still fails.
func TestPartOfAgents(t *testing.T) {
	require.Equal(t, servicehealth.Repeated, partOfAgents(false))
	require.Equal(t, servicehealth.Loaded, partOfAgents(true))
}

// The first line of the report and the exit code, for a service that ends in a
// part the base was driven through and in one it was not.
func TestServiceFindings_TheAnswerForAnEndNobodyAskedTheBaseAbout(t *testing.T) {
	quiet := &heldBaseline{twin: &env.BaselineTwin{
		Services: servicehealth.Reading{Watched: time.Minute}, Workflows: []env.WorkflowResult{ranOnBase("w", report.VerdictPass)},
	}}
	for name, c := range map[string]struct {
		part   servicehealth.Part
		answer string
		fails  bool
	}{
		"the base went through it": {servicehealth.Repeated, "### Antifailure: Not ready to merge\n", true},
		"it did not":               {servicehealth.Alone, "### Antifailure: Could not tell if this is ready to merge\n", false},
		"not with that load":       {servicehealth.Loaded, "### Antifailure: Could not tell if this is ready to merge\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "w", Verdict: report.VerdictPass}}}
			require.Contains(t, run.Markdown(), "### Antifailure: Ready to merge\n")
			run.Findings = quiet.serviceFindings(&Env{Redactor: redact.New()}, &run, servicehealth.Reading{
				Events: []servicehealth.Event{{Service: "s", Kind: "worker", Rule: servicehealth.RuleCrashed, ExitCode: 1, Count: 1, Part: c.part}},
			}, report.Configure(nil))
			require.Contains(t, run.Markdown(), c.answer)
			require.Equal(t, c.fails, ciExit(run) != nil)
		})
	}
}

func ranOnBase(name, verdict string) env.WorkflowResult {
	w := env.WorkflowResult{Workflow: name}
	w.Outcome.Verdict = verdict
	return w
}

// A base that stopped halfway never reached what the change did, so its silence
// does not make an old panic a new one.
func TestServiceFindings_ABaseThatGotLessFarProvesNothing(t *testing.T) {
	panicked := servicehealth.Reading{Events: []servicehealth.Event{{
		Service: "api", Kind: "web", Rule: servicehealth.RuleLogged, Count: 1, Lines: []string{"panic: old"}, Signature: "panic: old",
	}}}
	for name, c := range map[string]struct {
		base  []env.WorkflowResult
		level report.Level
	}{
		"blocked":           {[]env.WorkflowResult{ranOnBase("w", report.VerdictBlocked)}, report.LevelWarn},
		"failed there":      {[]env.WorkflowResult{ranOnBase("w", report.VerdictFail)}, report.LevelWarn},
		"no answer from it": {nil, report.LevelWarn},
		"another one ran":   {[]env.WorkflowResult{ranOnBase("other", report.VerdictPass)}, report.LevelWarn},
		"passed":            {[]env.WorkflowResult{ranOnBase("w", report.VerdictPass)}, report.LevelFail},
		"passed again":      {[]env.WorkflowResult{ranOnBase("w", report.VerdictFlaky)}, report.LevelFail},
		"proved nothing":    {[]env.WorkflowResult{ranOnBase("w", report.VerdictUnverified)}, report.LevelFail},
	} {
		t.Run(name, func(t *testing.T) {
			held := &heldBaseline{twin: &env.BaselineTwin{Services: servicehealth.Reading{Watched: time.Minute}, Workflows: c.base}}
			run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "w", Verdict: report.VerdictPass}}}
			run.Findings = held.serviceFindings(&Env{Redactor: redact.New()}, &run, panicked, report.Configure(nil))
			require.Len(t, run.Findings, 1)
			require.Equal(t, c.level, run.Findings[0].Level)
			if c.level == report.LevelFail {
				require.Contains(t, run.Findings[0].Detail, "The base branch did not do this.")
				return
			}
			require.Contains(t, run.Findings[0].Detail, "because workflow w did not finish on the base branch, so this may be older")
			require.Contains(t, run.Markdown(), "### Antifailure: Could not tell if this is ready to merge\n")
			require.NoError(t, ciExit(run))
		})
	}
}
