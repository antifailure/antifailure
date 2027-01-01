package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/replay"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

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
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0077)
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
	got := file("duplicate, job=2 (fail)")
	require.Equal(t, "worker observation at follow-up 1: expected single, got duplicate", file("single, job=1 (pass)").difference(got))
	require.NotContains(t, file("private@example.test").difference(got), "private")
	require.Empty(t, got.difference(got))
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

func TestAlternativeDestinationReplay(t *testing.T) {
	file := func(why string) decisionFile {
		return decisionFile{Follow: []report.Decision{{Action: "Task 1 alternative 1: HTTP 200", Why: why}}}
	}
	saved := file("view, destination " + pathID("/maps"))
	changed := file("view, destination " + pathID("/places"))
	require.Equal(t, "Task 1 alternative 1: alternative destination changed", saved.difference(changed))
	require.Contains(t, file("view").difference(changed), "no destination evidence")
}
func TestReplayMissingFollowUpEvidence(t *testing.T) {
	saved := decisionFile{Browser: []string{"task " + pathID("shop") + " attempt 1"}}
	current := saved
	current.Follow = []report.Decision{{Action: "private"}}
	require.Contains(t, saved.difference(current), "no saved follow-up evidence")
	saved.Follow = []report.Decision{}
	require.Equal(t, "follow-up 1 missing or extra", saved.difference(current))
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
