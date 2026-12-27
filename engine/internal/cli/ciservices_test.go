package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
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
	require.Contains(t, found[0].Quoted, "could not use ")
	require.NotContains(t, found[0].Says(), secret)
	require.Len(t, run.Notes, 2, "the worker that finished, and that nothing watches after the last look")
	require.Equal(t, servicehealth.RuleNotChecked, found[1].Rule)
	require.True(t, found[1].NotChecked, "a log nobody read keeps the report from saying ready")
	require.NotContains(t, found[1].Says(), secret)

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

// A line of a log can hold a row of the database, and so can what a runtime
// answers. They are for the person whose machine it is, and for no report.
func TestWhatAServiceWroteStaysOnTheMachineOfTheRun(t *testing.T) {
	seen := servicehealth.Reading{
		Events: []servicehealth.Event{
			{Service: "api", Kind: "web", Rule: servicehealth.RuleCrashed, ExitCode: 3, Count: 1, Signature: "a", Lines: []string{"privateline"}},
			{Service: "jobs", Kind: "worker", Rule: servicehealth.RuleLogged, Count: 1, Signature: "b", Lines: []string{"privatefirst"}},
			{Service: "jobs", Kind: "worker", Rule: servicehealth.RuleLogged, Count: 1, Signature: "c", Lines: []string{"privatesecond"}},
		},
		Unread: []servicehealth.Unread{
			{Service: "web", What: "The log of the web service could not be read", Why: "privateanswer", Foreign: true},
			{Service: "big", What: "Not all of it was searched", Why: "it wrote more than 256 MB between two looks", InPart: true},
		},
		Watched: time.Minute,
	}
	e := &Env{Redactor: redact.New()}
	var run report.Run
	run.Findings = (&heldBaseline{}).serviceFindings(e, &run, seen, report.Configure(nil))
	private := []string{"privateline", "privatefirst", "privatesecond", "privateanswer"}

	outputs := runOutputs(t, run)
	outputs["comment of the run"] = run.Comment()
	for name, marker := range map[string]string{"af test, local": "", "af test, CI": "CI"} {
		for _, format := range []Format{FormatText, FormatJSON} {
			var b bytes.Buffer
			at := checkEnv(t, &b)
			at.Out.Format = format
			at.Getenv = func(k string) string { return map[string]string{marker: "1"}[k] }
			require.Error(t, finishTest(at, nil, &checked{Test: &env.TestReport{}, Run: run}))
			outputs[name+", "+string(format)] = b.String()
		}
	}
	var log bytes.Buffer
	ci := checkEnv(t, &log)
	ci.Getenv = func(k string) string { return map[string]string{"CI": "1"}[k] }
	writeReport(ci, run, "", "")
	outputs["job log"] = log.String()
	require.Len(t, outputs, 11)
	for name, text := range outputs {
		for _, p := range private {
			if strings.HasPrefix(name, "terminal, ") || strings.HasPrefix(name, "af test, local") {
				require.Contains(t, text, p, name)
			} else {
				require.NotContains(t, text, p, name)
			}
		}
		require.Contains(t, text, "exit code 3", name)
		require.Contains(t, text, "more than 256 MB", name)
	}
	require.Contains(t, outputs["comment"], "Run af ci locally on this commit to see what it wrote or answered.")
	for _, f := range run.Findings {
		if err := gateError(f); err != nil {
			require.NotContains(t, err.Error(), "private", "an error goes to the log of the job")
		}
	}

	accepts := report.Configure(nil)
	accepts.Unevaluated = report.LevelIgnore
	run = report.Run{}
	(&heldBaseline{}).serviceFindings(e, &run, seen, accepts)
	notes := strings.Join(run.Notes, "\n")
	require.Contains(t, notes, "The log of the web service could not be read")
	require.Contains(t, notes, "more than 256 MB")
	require.NotContains(t, notes, "private", "a note goes into every report")
}

// What the history knows about a crash is asked before the run is shared, and it is
// still said in every copy that leaves the machine. It says that main has the same
// crash only when this run compared the two.
func TestWhatIsSaidAboutACrashOnTheBaseBranchIsTrueWhereverItIsRead(t *testing.T) {
	const (
		already    = "Already on `main`."
		uncompared = "This service already crashed on `main`. Whether for the same reason was not compared."
		stopped    = "This service already stopped on `main`. Whether for the same reason was not compared."
	)
	crash := func(rule, signature string, part servicehealth.Part) servicehealth.Event {
		return servicehealth.Event{Service: "api", Kind: "web", Rule: rule, ExitCode: 3, Count: 1,
			Signature: signature, Part: part, After: time.Second, Lines: []string{"privateline"}}
	}
	twin := func(r servicehealth.Reading) *env.BaselineTwin { return &env.BaselineTwin{Services: r} }
	for name, c := range map[string]struct {
		twin *env.BaselineTwin
		rule string
		part servicehealth.Part
		says string
	}{
		"compared, and it is the same":                         {twin(servicehealth.Reading{Watched: time.Hour, Events: []servicehealth.Event{crash(servicehealth.RuleCrashed, "a", 0)}}), servicehealth.RuleCrashed, 0, already},
		"compared, and it is another":                          {twin(servicehealth.Reading{Watched: time.Hour, Events: []servicehealth.Event{crash(servicehealth.RuleCrashed, "b", 0)}}), servicehealth.RuleCrashed, 0, ""},
		"no base":                                              {nil, servicehealth.RuleCrashed, 0, uncompared},
		"no base, and it only stopped":                         {nil, servicehealth.RuleStopped, 0, stopped},
		"base watched too short":                               {twin(servicehealth.Reading{}), servicehealth.RuleCrashed, 0, uncompared},
		"base not driven through it, which nobody could check": {twin(servicehealth.Reading{Watched: time.Hour}), servicehealth.RuleCrashed, servicehealth.Alone, ""},
		"base not driven through it, and it kept running":      {twin(servicehealth.Reading{Watched: time.Hour}), servicehealth.RuleLogged, servicehealth.Alone, uncompared},
		"log of the base not read":                             {twin(servicehealth.Reading{Watched: time.Hour, Unread: []servicehealth.Unread{{Service: "api"}}}), servicehealth.RuleLogged, 0, uncompared},
	} {
		t.Run(name, func(t *testing.T) {
			e := &Env{Redactor: redact.New()}
			var run report.Run
			run.Findings = (&heldBaseline{twin: c.twin}).serviceFindings(e, &run, servicehealth.Reading{
				Watched: time.Minute, Events: []servicehealth.Event{crash(c.rule, "a", c.part)},
			}, report.Configure(nil))
			run = run.Redacted(redact.New().String)
			h := run.History(report.HistoryOptions{Policy: report.Configure(nil)})
			relations := map[string]string{}
			for _, check := range h.Checks {
				relations[check.Key] = "known"
			}
			run.Compare(h, &report.Comparison{Base: &report.ComparisonBase{Branch: "main"}, Relations: relations})

			outputs := runOutputs(t, run)
			outputs["comment of the run"] = run.Comment()
			var log bytes.Buffer
			ci := checkEnv(t, &log)
			ci.Getenv = func(k string) string { return map[string]string{"CI": "1"}[k] }
			writeReport(ci, run, "", "")
			outputs["job log"] = log.String()
			for _, name := range []string{"comment", "comment of the run", "job summary", "job log", "terminal, text"} {
				for _, sentence := range []string{already, uncompared, stopped} {
					require.Equal(t, sentence == c.says, strings.Contains(outputs[name], sentence), "%s: %s", name, sentence)
				}
				require.Equal(t, name == "terminal, text", strings.Contains(outputs[name], "privateline"), name)
			}
			require.NotContains(t, outputs["report JSON"], "privateline", "the key of the sentence is written there too")
		})
	}
}

// The history knows a crash by its rule and its service only. When this run has
// measured the base branch, a new crash must not get the answer about an old one.
func TestANewCrashIsNotSaidToBeOnTheBaseBranchBecauseAnotherOneIs(t *testing.T) {
	crash := func(rule, signature string) servicehealth.Event {
		return servicehealth.Event{Service: "worker", Kind: "worker", Rule: rule, ExitCode: 1, Count: 1, Signature: signature}
	}
	const already = "Already on `main`."
	for _, rule := range []string{servicehealth.RuleCrashed, servicehealth.RuleLogged} {
		t.Run(rule, func(t *testing.T) {
			compared := func(events ...servicehealth.Event) (report.Run, report.History) {
				base := &heldBaseline{twin: &env.BaselineTwin{Services: servicehealth.Reading{
					Watched: time.Hour, Events: []servicehealth.Event{crash(rule, "old")},
				}}}
				var run report.Run
				run.Findings = base.serviceFindings(&Env{Redactor: redact.New()}, &run,
					servicehealth.Reading{Watched: time.Minute, Events: events}, report.Configure(nil))
				run = run.Redacted(redact.New().String)
				run.Branch = "feature"
				h := run.History(report.HistoryOptions{Policy: report.Configure(nil)})
				relations := map[string]string{}
				for _, c := range h.Checks {
					// The last pull request merged can have had a new crash as well.
					relations[c.Key] = "known"
				}
				run.Compare(h, &report.Comparison{Base: &report.ComparisonBase{Branch: "main"}, Relations: relations})
				return run, h
			}

			run, h := compared(crash(rule, "new"))
			require.Len(t, run.Findings, 1)
			require.Equal(t, report.LevelFail, run.Findings[0].Level)
			require.Contains(t, run.Comment(), "The base branch did not do this.")
			require.NotContains(t, run.Comment(), already)
			require.Len(t, h.Checks, 1, "without a row the console says that this run found no problem")
			require.Equal(t, "fail", h.Checks[0].Result)
			require.Equal(t, report.HistoryKey("finding", rule, "worker", "new here", "feature"), h.Checks[0].Key)

			run, h = compared(crash(rule, "old"))
			require.Len(t, run.Findings, 1)
			require.Contains(t, run.Comment(), already)
			require.Len(t, h.Checks, 1)
			require.Equal(t, report.HistoryKey("finding", rule, "worker"), h.Checks[0].Key)

			run, h = compared(crash(rule, "new"), crash(rule, "old"))
			require.Len(t, run.Findings, 2)
			require.Equal(t, 1, strings.Count(run.Comment(), already), "only the old one is there")
			require.Len(t, h.Checks, 2)
			results := map[string]string{}
			for _, c := range h.Checks {
				results[c.Key] = c.Result
			}
			require.Equal(t, "warn", results[report.HistoryKey("finding", rule, "worker")], "the new crash must not make the old one worse")
		})
	}
}
