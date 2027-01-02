package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/privatefs"
	"github.com/antifailure/antifailure/engine/internal/replay"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestDecisionServiceHealthWithIdenticalCheckout(t *testing.T) {
	run := func(seen servicehealth.Reading) decisionFile {
		t.Helper()
		target := orderCopy()
		target.services = seen
		target.m.Checks = nil
		target.m.Services = append(target.m.Services, schema.Service{Name: "private-worker", Kind: schema.ServiceWorker})
		opts := CheckOptions{Scope: "app", Attempts: 1}
		plan, err := decisionPlan(target.m, opts)
		require.NoError(t, err)
		out := driveDecisions(t.Context(), checkEnv(t, &bytes.Buffer{}), target, target.m, plan, opts, &env.DecisionPath{})
		require.False(t, target.watching)
		require.NotEmpty(t, target.looks)
		require.Empty(t, target.baseAsked)
		out.Test.PathEvents = []string{"task " + pathID("order-submit") + " attempt 1", "done expectation-met"}
		out.Test.ObservedBrowser = out.Test.PathEvents
		got, err := decisionRecord(out, 1)
		require.NoError(t, err)
		body, err := json.Marshal(got)
		require.NoError(t, err)
		require.NotContains(t, string(body), "private")
		return got
	}
	seen := servicehealth.Reading{Services: map[string]bool{"web": true, "private-worker": true}}
	ok := run(seen)
	require.Equal(t, report.VerdictPass, ok.Verdict)
	require.Empty(t, ok.difference(run(seen)))
	legacy := ok
	legacy.Health = nil
	require.Contains(t, legacy.difference(ok), "no saved service health")
	seen.Events = []servicehealth.Event{{Service: "private-worker", Rule: servicehealth.RuleCrashed, Count: 1, ExitCode: 23, Lines: []string{"private log"}}}
	crash := run(seen)
	require.Equal(t, report.VerdictFail, crash.Verdict)
	require.Equal(t, ok.Browser, crash.Browser)
	require.Contains(t, ok.difference(crash), "got crashed with exit code 23")
	require.Contains(t, crash.difference(ok), "expected crashed with exit code 23")
	require.Empty(t, crash.difference(run(seen)))
	seen.Events = nil
	seen.Unread = []servicehealth.Unread{{Service: "private-worker", Why: "private error"}}
	unread := run(seen)
	require.Equal(t, report.VerdictBlocked, unread.Verdict)
	require.Contains(t, ok.difference(unread), "incomplete")
	seen.Unread = nil
	delete(seen.Services, "private-worker")
	require.Equal(t, report.VerdictBlocked, run(seen).Verdict)
}

func TestDecisionFileCheckBeforeRemainingChecks(t *testing.T) {
	start := report.Decision{Action: "Prepare the app copy"}
	fresh := report.Decision{Action: remainingChecksAction, Why: remainingChecksReason}
	id := pathID("private@example.test")
	last := pathID("contents") + " pass 0"
	good := decisionFile{Follow: []report.Decision{start}, Checks: []string{id + " pass 0", last}}
	missing := decisionFile{Follow: []report.Decision{start, fresh}, Checks: []string{id + " fail 1", last}}
	offline := decisionFile{Follow: missing.Follow, Checks: []string{id + " blocked 2", last}}
	require.Equal(t, "service check 1: expected pass, got fail", good.difference(missing))
	require.Equal(t, "service check 1: expected pass, got blocked", good.difference(offline))
	require.Equal(t, "service check 1: expected blocked, got pass", offline.difference(good))
	require.Equal(t, "service check 1: expected fail, got blocked", missing.difference(offline))
	require.Empty(t, offline.difference(offline))

	changed := missing
	changed.Follow = []report.Decision{fresh, start}
	require.Equal(t, "follow-up 1 action or reason changed", good.difference(changed))
	changed.Follow = []report.Decision{start, {Action: "Other"}}
	require.Equal(t, "follow-up 2 missing or extra", good.difference(changed))
	changed = missing
	changed.Checks = good.Checks
	require.Equal(t, "follow-up 2 missing or extra", good.difference(changed))
	changed.Checks = []string{last, id + " fail 1"}
	require.Equal(t, "follow-up 2 missing or extra", good.difference(changed))
	changed.Checks = []string{id + " private@example.test 1", last}
	require.Equal(t, "follow-up 2 missing or extra", changed.difference(good))
}

func TestDecisionFileSameScreenMissingWrite(t *testing.T) {
	const private = "private@example.test"
	w := env.WorkflowResult{Workflow: private}
	w.Outcome.Verdict = "pass"
	out := &checked{
		pathStart: 1, pathServices: []local.Decision{{Host: private, Path: private, Status: 200}},
		Run: report.Run{Scope: private, Cleanup: &report.Cleanup{}, Decisions: []report.Decision{{Action: "Watch data", Why: "Check writes"}}},
		Test: &env.TestReport{Results: []env.WorkflowResult{w}, PathEvents: []string{"task " + pathID(private) + " attempt 1", "reply POST 200 " + pathID("/profile"), "done expectation-met"},
			MustHappen: []env.MustHappenResult{{Name: private, Happened: true, Rows: [][]string{{private}}}}},
		Checks: []check.Result{{Name: private, Verdict: "pass"}},
	}
	_, legacyErr := decisionRecord(out, 1)
	require.ErrorContains(t, legacyErr, "missing observed browser order")
	out.Test.ObservedBrowser = out.Test.PathEvents
	record := func() decisionFile {
		f, err := decisionRecord(out, 1)
		require.NoError(t, err)
		return f
	}
	out.Plan.Only = []string{private, "missing"}
	require.Equal(t, report.VerdictBlocked, record().Verdict)
	out.Plan.Only = []string{private}
	path := filepath.Join(t.TempDir(), "run.json")
	f := record()
	require.NoError(t, f.write(path))
	require.Error(t, f.write(path))
	require.NoError(t, privatefs.Check(path))
	body, err := readReplayFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(body), private)
	var saved decisionFile
	require.NoError(t, replay.Decode(body, &saved))
	require.Empty(t, saved.difference(record()))
	write := &out.Test.MustHappen[0]
	write.Evidence.Before = pathID("previous")
	require.Contains(t, saved.difference(record()), "starting row evidence changed")
	write.Evidence.Definition = pathID("changed")
	require.Contains(t, saved.difference(record()), "rule definition changed")
	write.Evidence = saved.Writes[0]
	write.Evidence.Observed = pathID("other result")
	require.Contains(t, saved.difference(record()), "observed row evidence changed")
	older := saved
	older.Writes = nil
	require.Contains(t, older.difference(record()), "Save new decisions")
	write.Evidence = saved.Writes[0]
	out.Checks[0].Verdict = "fail"
	require.Contains(t, saved.difference(record()), "service check 1")
	out.Test.MustHappen[0].Happened = false
	out.Run.Decisions = append(out.Run.Decisions, report.Decision{Action: "Run checks"})
	require.Contains(t, saved.difference(record()), "expected write did not happen")
	out.pathServices[0].Status = 503
	require.Contains(t, saved.difference(record()), "service reply 1")
	out.Test.PathEvents[1] = "reply POST 503 " + pathID("/profile")
	require.Contains(t, saved.difference(record()), "expected reply POST 200 [target], got reply POST 503")
	out.Test.PathEvents = append(out.Test.PathEvents, private)
	_, err = decisionRecord(out, 1)
	require.Error(t, err)
}

func TestDecisionFileBounds(t *testing.T) {
	require.True(t, validBrowser([]string{"task " + pathID("a") + " attempt 1", "click advised " + pathID("b")}))
	require.False(t, validBrowser([]string{"task " + pathID("a") + " attempt 1", "click advised Private label"}))
	require.False(t, validBrowser(nil))
	require.False(t, validBrowser(make([]string, 2049)))
	require.False(t, validBrowser([]string{"task " + pathID("a") + " attempt 1", "click private " + pathID("b")}))
	require.Error(t, decisionFile{Scope: strings.Repeat("a", replay.MaxBytes)}.write(filepath.Join(t.TempDir(), "big")))
	require.Contains(t, firstEvent("browser", []string{"done expectation-met"}, nil), "missing")
	require.Contains(t, (decisionFile{Start: []report.Decision{{Why: "a"}}}).difference(decisionFile{Start: []report.Decision{{Why: "b"}}}), "reason")
}

func TestDecisionPlanOnlyUsesLocalCopies(t *testing.T) {
	opts := CheckOptions{Scope: "feature:profile"}
	m := &schema.Manifest{Runtime: &schema.Runtime{Provider: schema.RuntimeLocal}, Egress: &schema.Egress{Default: schema.ModeBlock}, Workflows: []schema.Workflow{{Name: "profile-save", Surface: schema.SurfaceWeb}, {Name: "theme-save", Surface: schema.SurfaceWeb}}}
	p, err := decisionPlan(m, opts)
	require.NoError(t, err)
	require.Equal(t, []string{"profile-save"}, p.Only)
	m.Egress.Rules = []schema.EgressRule{{Mode: "allow"}}
	_, err = decisionPlan(m, opts)
	require.Error(t, err)
	m.Egress.Rules = nil
	m.Database = &schema.Database{Provider: schema.DBDocker, SourceURLEnv: "REMOTE"}
	_, err = decisionPlan(m, opts)
	require.Error(t, err)
}

func TestEmptyDecisionFlagCannotRunOnStandingCopy(t *testing.T) {
	for _, flag := range []string{"--save-decisions=", "--replay-decisions="} {
		cmd := newTestCommand(&Env{})
		cmd.SetArgs([]string{flag})
		cmd.SilenceUsage = true
		require.ErrorContains(t, cmd.Execute(), "provide a decision file path")
	}
}

func TestDecisionFileAlternativeReply(t *testing.T) {
	const private = "/private-view"
	w := env.WorkflowResult{Workflow: "guide"}
	w.Outcome.Verdict = "pass"
	out := &checked{pathStart: 1, Run: report.Run{Cleanup: &report.Cleanup{}, Decisions: []report.Decision{
		{Action: "Run tasks without data rules"},
		{Action: "Task 1 alternative 1: HTTP 200", Why: "the task offered another named view"},
	}}, Test: &env.TestReport{Results: []env.WorkflowResult{w}, PathEvents: []string{"task " + pathID("guide") + " attempt 1", "done expectation-met"}}}
	out.Test.ObservedBrowser = out.Test.PathEvents
	record := func() decisionFile {
		f, err := decisionRecord(out, 1)
		require.NoError(t, err)
		return f
	}
	path := filepath.Join(t.TempDir(), "run.json")
	require.NoError(t, record().write(path))
	body, err := readReplayFile(path)
	require.NoError(t, err)
	var saved decisionFile
	require.NoError(t, replay.Decode(body, &saved))
	require.Empty(t, saved.difference(record()))
	out.Test.Results[0].ServerErrors = []env.ServerError{{Page: private, Status: 503}}
	require.Contains(t, saved.difference(record()), "new page error: task 1 HTTP 503")
	require.NotContains(t, record().PageErrors[0], private)
	out.Run.Decisions[1].Action = "Task 1 alternative 1: HTTP 503"
	require.Equal(t, "Task 1 alternative 1: expected HTTP 200, got HTTP 503", saved.difference(record()))
	saved.Follow[0].Action = private
	require.NotContains(t, saved.difference(record()), private)
	out.Run.Decisions = out.Run.Decisions[:1]
	require.Contains(t, saved.difference(record()), "missing or extra")
}

func TestWorkerObservationReplay(t *testing.T) {
	file := func(why string) decisionFile {
		return decisionFile{Follow: []report.Decision{{Action: "order: inspect-worker", Why: why}}}
	}
	for _, prefix := range []string{"simulation, ", "local HTTP, ", ""} {
		before := file(prefix + "single, job=1 (pass)")
		after := file(prefix + "adapter-reported effects, single, job=1 (pass)")
		require.Empty(t, before.difference(after))
		require.NotEmpty(t, before.difference(file(prefix+"adapter-reported effects, single, job=2 (pass)")))
	}
	got := file("duplicate, job=2 (fail)")
	require.Equal(t, "worker observation at follow-up 1: expected single, got duplicate. adapter-reported worker count (job) expected 1, got 2", file("single, job=1 (pass)").difference(got))
	require.Contains(t, file("adapter-reported effects, single, job=1 (pass)").difference(file("adapter-reported effects, duplicate, job=2 (fail)")), "expected single, got duplicate")
	require.NotContains(t, file("private@example.test").difference(got), "private")
	require.Empty(t, got.difference(got))
}

func TestRetriedWorkerCountReplay(t *testing.T) {
	trace := func(fact string) decisionFile {
		return decisionFile{Follow: []report.Decision{
			{Action: "order: retry"},
			{Action: "order: retry / inspect-worker", Why: "adapter-reported effects, " + fact + ", posts=2, retries=1, rows=1 (fail)"},
		}}
	}
	before := trace("duplicate, job=2")
	missing := before.difference(trace("missing, job=0"))
	require.Contains(t, missing, "follow-up 2: expected duplicate, got missing")
	require.Contains(t, missing, "expected 2, got 0")
	require.Contains(t, before.difference(trace("duplicate, job=4")), "expected 2, got 4")
	require.NotContains(t, trace("duplicate, job=private").difference(before), "private")
}

func TestDecisionVerdictBlockedInspection(t *testing.T) {
	run := report.Run{
		Findings:  []report.Finding{{Rule: ruleUnevaluated, Level: report.LevelFail}},
		Checks:    []report.Check{{Verdict: report.VerdictBlocked}},
		Workflows: []report.Workflow{{Verdict: report.VerdictPass}},
	}
	require.Equal(t, report.VerdictBlocked, decisionVerdict(run))
	require.Error(t, ciExit(run))
	run.Workflows[0].Verdict = report.VerdictFail
	require.Equal(t, report.VerdictFail, decisionVerdict(run))
}

func TestDecisionBaselineOrder(t *testing.T) {
	f := decisionFile{Version: 1, Browser: []string{"reply GET 200 " + pathID("/done"), "reply POST 303 " + pathID("/order")}}
	require.True(t, f.needsBaseline())
	f.Version = 2
	require.False(t, f.needsBaseline())
	f.Version = 1
	f.Browser = f.Browser[:1]
	require.False(t, f.needsBaseline())
}

func TestDecisionBlockedBeforeAction(t *testing.T) {
	run := report.Run{Findings: []report.Finding{{Rule: ruleWorkflowsUnverified, Level: report.LevelFail}}, Workflows: []report.Workflow{{Verdict: report.VerdictBlocked}}}
	require.Equal(t, report.VerdictBlocked, decisionVerdict(run))
	require.Error(t, ciExit(run))
}

func TestHostJourneyDecisionReplay(t *testing.T) {
	m := &schema.Manifest{Checks: []schema.Check{{Name: "delivery", Args: []string{"--af-journey-v1"}}}}
	_, err := decisionPlan(m, CheckOptions{Scope: "app"})
	require.NoError(t, err)
	m.Checks[0].Args = nil
	_, err = decisionPlan(m, CheckOptions{Scope: "app"})
	require.Error(t, err)
	out := &checked{Run: report.Run{Scope: "app", Checks: []report.Check{{Verdict: "pass"}}}, Checks: []check.Result{{Name: "private", Output: "private", Command: "private", Verdict: "pass", Timeline: []check.Step{{Action: "deliver", Why: "single, rows=1 (pass)"}}}}}
	f, err := commandRecord(out, 2)
	require.NoError(t, err)
	require.True(t, f.validPath(true))
	require.False(t, f.validPath(false))
	path := filepath.Join(t.TempDir(), "decisions.json")
	require.NoError(t, f.write(path))
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(body), "private")
	var saved decisionFile
	require.NoError(t, replay.Decode(body, &saved))
	require.Empty(t, saved.difference(f))
	out.Checks[0].Timeline[0].Why = "duplicate, rows=2 (fail)"
	now, err := commandRecord(out, 2)
	require.NoError(t, err)
	require.Contains(t, saved.difference(now), "follow-up 1")
}

func TestDecisionGoalWithBlockedService(t *testing.T) {
	var goal explore.Exploration
	goal.Outcome.Verdict = report.VerdictPass
	events := []string{"goal " + pathID("shop")}
	out := &checked{pathStart: 1, Test: &env.TestReport{PathEvents: events, ObservedBrowser: events},
		Run: report.Run{Cleanup: &report.Cleanup{}, Decisions: []report.Decision{{Action: "Explore"}},
			Exploration: &report.Exploration{Declared: []string{"shop"}, Results: []explore.Exploration{goal}},
			Checks:      []report.Check{{Verdict: report.VerdictBlocked}}}}
	f, err := decisionRecord(out, 1)
	require.NoError(t, err)
	require.Equal(t, report.VerdictBlocked, f.Verdict)
}

// Every goal was seen and nothing differed. That is no answer about the app, so the
// command never ends with zero.
func TestAnExplorationWhoseGoalsWereSeenIsNotAPass(t *testing.T) {
	var goal explore.Exploration
	goal.Outcome.Verdict = report.VerdictPass
	events := []string{"goal " + pathID("shop")}
	out := &checked{pathStart: 1, Test: &env.TestReport{PathEvents: events, ObservedBrowser: events},
		Run: report.Run{Cleanup: &report.Cleanup{}, Decisions: []report.Decision{{Action: "Explore"}},
			Exploration: &report.Exploration{Declared: []string{"shop"}, Results: []explore.Exploration{goal}}}}
	f, err := decisionRecord(out, 1)
	require.NoError(t, err)
	require.Equal(t, report.VerdictUnverified, f.Verdict)
	err = decisionExit(&schema.Manifest{}, checkPlan{}, out, f.Verdict, time.Now())
	require.Equal(t, aferrors.ExitCodeOf(aferrors.Coded(aferrors.AFAGT007)), exitOf(err))
	// A look at the page itself answers for the page, and not for the goal.
	out.Test.UI = &uiinspect.Report{Verdict: "pass"}
	require.NotZero(t, exitOf(decisionExit(&schema.Manifest{}, checkPlan{}, out, f.Verdict, time.Now())))
}

func TestPlatformDecisionPlan(t *testing.T) {
	m := &schema.Manifest{Runtime: &schema.Runtime{Provider: schema.RuntimeLocal}, Egress: &schema.Egress{Default: schema.ModeBlock}, TerminalWorkflows: []schema.TerminalWorkflow{{Name: "menu"}}}
	p, err := decisionPlan(m, CheckOptions{Scope: "app"})
	require.NoError(t, err)
	require.Equal(t, []string{"menu"}, p.Only)
	require.True(t, terminalObserved(m, &env.TestReport{Results: []env.WorkflowResult{{Workflow: "menu"}}}))
	require.True(t, validBrowser([]string{"platform " + pathID("menu")}))
	require.False(t, validBrowser([]string{"platform private data"}))
}

func TestLimitedPlatformReplay(t *testing.T) {
	m := &schema.Manifest{Workflows: []schema.Workflow{{Name: "shop", Surface: schema.SurfaceIOS}}}
	result := env.WorkflowResult{Workflow: "shop"}
	result.Outcome.Verdict = report.VerdictPass
	events := []string{"platform " + pathID("item")}
	r := &env.TestReport{Results: []env.WorkflowResult{result}, PathEvents: events, ObservedBrowser: events}
	require.True(t, platformObservation(m, r))
	require.Empty(t, desktopBuildNote(m, r))
	require.False(t, terminalObserved(m, r))
	m.Workflows[0].Surface = schema.SurfaceTerminal
	require.True(t, terminalObserved(m, r))
	require.False(t, platformObservation(m, r))
	require.False(t, terminalObserved(m, &env.TestReport{}))
	m.Workflows[0].Surface = schema.SurfaceDesktop
	require.Contains(t, desktopBuildNote(m, r), "host app")
	m.Workflows[0].Surface = schema.SurfaceIOS
	out := &checked{Test: r, pathStart: 1, platformCallsUnobserved: true, Run: report.Run{
		Cleanup: &report.Cleanup{}, Decisions: []report.Decision{{Action: "Open"}}, Workflows: reportWorkflows(r.Results),
	}}
	f, err := decisionRecord(out, 1)
	require.NoError(t, err)
	require.True(t, f.PlatformCallsUnobserved)
	require.Equal(t, report.VerdictPass, f.Verdict)
	require.Empty(t, f.difference(f))
	out.Run.Checks = []report.Check{{Verdict: report.VerdictBlocked}}
	blocked, err := decisionRecord(out, 1)
	require.NoError(t, err)
	require.Equal(t, report.VerdictBlocked, blocked.Verdict)
	r.PathEvents = append(r.PathEvents, "task "+pathID("shop")+" attempt 1")
	require.False(t, platformObservation(m, r))
}

func TestPlatformResultOrdinal(t *testing.T) {
	events := []string{}
	for _, stage := range []string{"goal", "choice", "result", "goal", "choice", "result"} {
		events = append(events, "platform "+stage+" "+pathID(stage))
	}
	require.True(t, validBrowser(events))
	changed := append([]string(nil), events...)
	changed[5] = "platform result " + pathID("private")
	require.Equal(t, "platform event 6: configured goal 2, result observation changed", firstEvent("browser", events, changed))
}

func TestOutboxCountsReplay(t *testing.T) {
	trace := func(counts string) decisionFile {
		return decisionFile{Follow: []report.Decision{{Action: "private: inspect-worker", Why: "direct PostgreSQL outbox event=" + pathID("private") + " " + counts + " (pass)"}}}
	}
	scoped := trace("pending=0 delivered=1 view=" + pathID("private query"))
	global := trace("pending=0 delivered=1 view=" + pathID("global query"))
	require.Equal(t, "PostgreSQL delivery view definition changed at follow-up 1", scoped.difference(global))
	before := trace("pending=0 delivered=1")
	missing := trace("")
	missing.Follow[0].Why = "the delivery command did not start (blocked)"
	require.Equal(t, "delivery worker at follow-up 1: expected pending=0 delivered=1, got did not start", before.difference(missing))
	started := trace("pending=1 delivered=0, the delivery command exited with status 127")
	require.Equal(t, "delivery worker at follow-up 1: expected did not start, got exit status 127", missing.difference(started))
	require.Equal(t, "delivery worker at follow-up 1: expected exit status 127, got did not start", started.difference(missing))
	for _, counts := range []string{"pending=0 delivered=0", "pending=2 delivered=1"} {
		require.Equal(t, "PostgreSQL view at follow-up 1: expected pending=0 delivered=1, got "+counts, before.difference(trace(counts)))
	}
	require.NotContains(t, before.difference(trace("pending=private delivered=2")), "private")
}

func TestAppiumReadinessMismatch(t *testing.T) {
	blocked := []string{"platform appium-unavailable " + pathID("hidden")}
	require.True(t, validBrowser(blocked))
	for _, prefix := range []string{"platform ", "platform goal "} {
		require.Equal(t, "platform event 1: Appium unavailable or not ready before launch", firstEvent("browser", []string{prefix + pathID("ready")}, blocked))
	}
}

func TestMissingOpeningControlDifference(t *testing.T) {
	goal := "platform goal " + pathID("goal")
	healthy := []string{goal, "platform choice " + pathID("choice")}
	missing := []string{goal, "platform missing-control " + pathID("missing")}
	require.Equal(t, "platform event 2: configured goal 1, opening control missing or ambiguous before click", firstEvent("browser", healthy, missing))
	require.Contains(t, firstEvent("browser", missing, healthy), "opening control now available")
	both := []string{goal, healthy[1], healthy[1]}
	partial := []string{goal, healthy[1], missing[1]}
	require.Contains(t, firstEvent("browser", both, partial), "next control missing")
	require.Contains(t, firstEvent("browser", partial, both), "next control now available")
}

func TestSubmissionEvidenceDifference(t *testing.T) {
	base := "reply POST 200 " + pathID("route") + " presence "
	a := []string{"task " + pathID("task") + " attempt 1", base + pathID("filled")}
	b := []string{a[0], base + pathID("empty")}
	require.True(t, validBrowser(a))
	require.Contains(t, firstEvent("browser", a, b), "submitted field presence changed")
	b[1] = base + "unavailable"
	require.True(t, validBrowser(b))
	require.Contains(t, firstEvent("browser", a, b), "availability of submitted field evidence")
	b[1] = "ownership-unrecorded"
	require.True(t, validBrowser(b))
	require.Contains(t, firstEvent("browser", a, b), "Save new decisions")
}

func TestAlternativeDestinationReplay(t *testing.T) {
	file := func(why string) decisionFile {
		return decisionFile{Follow: []report.Decision{{Action: "Task 1 alternative 1: HTTP 200", Why: why}}}
	}
	saved := file("view, destination " + pathID("/maps"))
	changed := file("view, destination " + pathID("/places"))
	require.Equal(t, "Task 1 alternative 1: alternative destination changed", saved.difference(changed))
	require.Contains(t, file("view").difference(changed), "no destination evidence")
}

func TestReplayCoverageCounts(t *testing.T) {
	goal := explore.Exploration{Missing: []string{"private", "Visible choices left untried across visited pages: 1."}}
	out := &checked{Run: report.Run{Exploration: &report.Exploration{Results: []explore.Exploration{goal}}},
		Test: &env.TestReport{Results: []env.WorkflowResult{{Steps: []string{"Other menu entries outside this goal: 2.", "Other visible controls outside this goal: 3. private"}}}}}
	require.Equal(t, " Browser goal 1, untried choices: 1. Task 1, menu entries outside this goal: 2.", replayCoverage(out))
	saved := decisionFile{Browser: []string{"goal " + pathID("shop")}}
	current := saved
	current.Follow = []report.Decision{{Action: "private"}}
	require.Contains(t, saved.difference(current), "no saved follow-up evidence")
	saved.Follow = []report.Decision{}
	require.Equal(t, "follow-up 1 missing or extra", saved.difference(current))
}

func TestDecisionFileRejectsPartialWriteMatch(t *testing.T) {
	var f decisionFile
	f.Writes = append(f.Writes, invariant.WriteEvidence{Before: "count-only:20001", Observed: "count-only:20002"})
	require.Empty(t, f.difference(f))
	require.Contains(t, f.incompleteWrites(f), "comparison incomplete")
	extra := f
	extra.Writes = append([]invariant.WriteEvidence(nil), f.Writes...)
	extra.Writes[0].Observed = "count-only:20003"
	require.Contains(t, f.difference(extra), "observed row evidence changed")
	f.Writes[0].Before = "full"
	require.Empty(t, f.difference(f))
	require.Contains(t, f.incompleteWrites(f), "comparison incomplete")
	f.Writes[0].Observed = "unavailable"
	require.Empty(t, f.difference(f))
	require.Contains(t, f.incompleteWrites(f), "evidence unavailable")
}

func TestDecisionWriteFormat(t *testing.T) {
	var legacy decisionFile
	require.NoError(t, replay.Decode([]byte(`{"writes":[{"definition":"rule","before":"before","observed":"sample"}]}`), &legacy))
	require.True(t, legacy.hasSampledWrites())
	var current decisionFile
	require.False(t, current.hasSampledWrites())
	current.Writes = append(current.Writes, invariant.Expected{}.Evidence())
	require.False(t, current.hasSampledWrites())
}

func TestNotificationReplayWithIdenticalCounts(t *testing.T) {
	trace := func(detail string) decisionFile {
		return decisionFile{Follow: []report.Decision{{Action: "receipt: inspect-worker", Why: "direct PostgreSQL outbox event=" + pathID("order") + " pending=0 delivered=1 view=" + pathID("view") + detail + " (pass)"}}}
	}
	good := trace(", notification=matched")
	missing := trace(", notification=unverified")
	require.Contains(t, missing.incompleteWrites(missing), "evidence unavailable")
	for _, label := range []string{"wrong order", "wrong recipient", "unverified"} {
		bad := trace(", notification=" + label)
		require.Equal(t, "notification at follow-up 1: expected matched, got "+label, good.difference(bad))
	}
	require.Equal(t, "notification at follow-up 1: expected counts only, got matched", trace("").difference(good))
	require.NotContains(t, good.difference(trace(", notification=private-value")), "private-value")
}

func TestOverlapReplayWithIdenticalReplies(t *testing.T) {
	trace := func(label string) decisionFile {
		return decisionFile{Follow: []report.Decision{{Action: "inspect-views", Why: "simulation, adapter-reported effects, committed. Required PostgreSQL overlap " + label + " (pass)"}}}
	}
	original := trace("observed with a lock wait")
	require.Empty(t, original.difference(original))
	require.Empty(t, original.incompleteWrites(original))
	for _, label := range []string{"not observed", "unavailable", "observed"} {
		changed := trace(label)
		require.Equal(t, "PostgreSQL overlap at follow-up 1: expected observed with a lock wait, got "+label, original.difference(changed))
		if label != "observed" {
			require.NotEmpty(t, changed.incompleteWrites(changed))
		}
	}
	require.NotContains(t, trace("private").difference(original), "private")
	require.Contains(t, original.difference(decisionFile{Follow: []report.Decision{{Action: "inspect-views"}}}), "removed")
}

func TestDecisionPlanDirectWorkerOnly(t *testing.T) {
	m := &schema.Manifest{Runtime: &schema.Runtime{Provider: schema.RuntimeLocal}, Egress: &schema.Egress{Default: schema.ModeBlock}, Database: &schema.Database{Provider: schema.DBDocker}}
	opts := CheckOptions{Scope: "app"}
	_, err := decisionPlan(m, opts)
	require.Error(t, err)
	m.Checks = []schema.Check{{Name: "order-delivery", Service: "web", Args: []string{"--af-journey-v1"}}}
	_, err = decisionPlan(m, opts)
	require.Error(t, err)
	m.Checks[0].Args = []string{"--af-follow-notification", "--af-journey-v1"}
	p, err := decisionPlan(m, opts)
	require.NoError(t, err)
	require.True(t, p.workerOnly)
	require.True(t, p.Migration)
	require.Equal(t, []string{"order-delivery"}, p.Checks)
	out := &checked{Plan: p, Run: report.Run{Cleanup: &report.Cleanup{}, Decisions: []report.Decision{{Action: "Check PostgreSQL delivery"}, {Action: "Prepare the app copy"}}}, pathStart: 1}
	_, err = decisionRecord(out, 1)
	require.Error(t, err)
	f := decisionFile{Version: 4, Start: out.Run.Decisions[:1], Follow: out.Run.Decisions[1:], Checks: []string{"pass"}}
	require.False(t, f.validFor(p, false))
	m.Checks[0].Service = ""
	_, err = decisionPlan(m, opts)
	require.Error(t, err)
	m.Checks[0].Service = "web"
	m.Database.Provider = schema.DBNone
	_, err = decisionPlan(m, opts)
	require.Error(t, err)
}

func TestDecisionPathInterrupted(t *testing.T) {
	counts := &check.JourneyCounts{Stopped: true, Started: 19, Completed: 8, Pending: 73, SavedPrefixes: 18}
	out := &checked{Checks: []check.Result{{Name: "earlier", Journey: &check.JourneyCounts{Pending: 1, Started: 3}}, {Name: "order", Journey: counts}}}
	out.Run.Cleanup = &report.Cleanup{}
	doc := ErrorDocument(interruptedDecision(out, false))
	require.Equal(t, "AF-AGT-007", doc.Code)
	require.NotZero(t, doc.ExitCode)
	require.Contains(t, doc.Message, "order was interrupted")
	require.Contains(t, doc.Message, "8 paths completed, 73 branches pending")
	require.Contains(t, doc.NextStep, "18 calls")
	require.Contains(t, doc.NextStep, "same command")
	require.Contains(t, doc.NextStep, "only if")
	out.Run.Cleanup.Error = "failed"
	dirty := ErrorDocument(interruptedDecision(out, false))
	require.Equal(t, "AF-RUN-030", dirty.Code)
	require.NotContains(t, dirty.NextStep, "resume")
	counts.SavedPrefixes = 0
	restart := ErrorDocument(interruptedDecision(out, true))
	require.Contains(t, restart.NextStep, "start again")
	require.NotContains(t, restart.NextStep, "resume")
}

func TestDecisionMigrationPlan(t *testing.T) {
	m := &schema.Manifest{Runtime: &schema.Runtime{Provider: schema.RuntimeLocal}, Egress: &schema.Egress{Default: schema.ModeBlock},
		Database: &schema.Database{Provider: schema.DBDocker}, Workflows: []schema.Workflow{{Name: "profile-save"}}}
	for _, scope := range []string{"app", "feature:profile"} {
		p, err := decisionPlan(m, CheckOptions{Scope: scope})
		require.NoError(t, err)
		require.Equal(t, scope == "app", p.Migration)
		require.False(t, p.Faults || p.Load || p.Masking)
	}
}

func TestDecisionMigrationEvidence(t *testing.T) {
	run := report.Run{Migration: &report.Migration{Tool: "sql", Pending: 1}}
	record := func() decisionFile { return decisionFile{Migration: migrationOutcome(run), Verdict: "fail"} }
	saved := record()
	run.Migration.TotalMS = 100
	require.Empty(t, saved.difference(record()))
	require.Contains(t, (decisionFile{}).difference(saved), "no saved migration")
	run.Findings = []report.Finding{{Rule: ruleMigrationLock, Detail: "private"}}
	require.NotContains(t, record().Migration, "private")
	require.Contains(t, saved.difference(record()), "migration rehearsal")
	run.Findings = []report.Finding{{Rule: ruleMigrationFailed, Detail: "private"}}
	require.Equal(t, "failed", record().Migration)
	require.Contains(t, saved.difference(record()), "migration rehearsal")
	run.Findings = nil
	run.Migration.Interrupted = true
	require.Equal(t, "incomplete", record().Migration)
	run.Migration = nil
	require.Equal(t, "incomplete", record().Migration)
}

func TestRecoveryNotificationDifference(t *testing.T) {
	for _, choice := range []string{"retry", "wait"} {
		trace := func(label string) decisionFile {
			return decisionFile{Follow: []report.Decision{
				{Action: "bank: submit / " + choice + " / recover", Why: "simulation, adapter-reported effects, recovered. Direct PostgreSQL notification=" + label},
				{Action: "bank: inspect-payment", Why: "adapter-reported effects, single. Direct PostgreSQL notification=matched"},
			}}
		}
		good, wrong, missing := trace("matched"), trace("wrong recipient"), trace("unverified")
		require.Equal(t, choice+" recovery notification at follow-up 1: expected matched, got wrong recipient", good.difference(wrong))
		require.Contains(t, wrong.difference(good), "expected wrong recipient, got matched")
		require.Contains(t, good.difference(missing), "expected matched, got unverified")
		require.NotEmpty(t, missing.incompleteWrites(missing))
		require.NotContains(t, trace("private-value").difference(good), "private-value")
	}
}

func TestApprovedChoiceReasonsKeepLabelsPrivate(t *testing.T) {
	r := &env.TestReport{Results: []env.WorkflowResult{{Workflow: "private", ControlVerdicts: []string{"pass", "fail", "PrivateMarker"}}}}
	tree := runTree{manifest: &schema.Manifest{}, run: &report.Run{}}
	tree.afterTasks(r, false)
	require.Len(t, tree.run.Decisions, 2)
	require.Equal(t, "Task 1 opening choice 2: fail", tree.run.Decisions[1].Action)
	require.Equal(t, " Task 1, opening choice 1: pass. Task 1, opening choice 2: fail.", replayCoverage(&checked{Test: r}))
}

func TestNestedReplayKeepsUnrunPathsPrivate(t *testing.T) {
	r := &env.TestReport{Results: []env.WorkflowResult{{Workflow: "private", ControlVerdicts: []string{"pass"}, ControlLeaves: []env.ControlLeaf{{Status: "pass"}, {Status: "changed"}, {Status: "not-run"}, {Status: "PrivateMarker"}}}}}
	require.Equal(t, " Task 1, approved path 1: pass. Task 1, approved path 2: changed. Task 1, approved path 3: not-run.", replayCoverage(&checked{Test: r}))
}
