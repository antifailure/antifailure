package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func passingRun() report.Run {
	return report.Run{Declared: 1, Branch: "feature/x", Commit: "0123abcd",
		Workflows: []report.Workflow{{Name: "sign-up", Verdict: report.VerdictPass}}}
}

// settle submits check_change and polls it to its end.
func settle(t *testing.T, s *session) map[string]any {
	t.Helper()
	ack, isError := s.call("check_change", map[string]any{})
	require.False(t, isError, "%v", ack)
	return poll(t, s, ack["run_id"])
}

func poll(t *testing.T, s *session, id any) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		got, isError := s.call("get_rehearsal_run", map[string]any{"run_id": id})
		require.False(t, isError, "%v", got)
		if Status(got["status"].(string)).terminal() {
			return got
		}
		require.Equal(t, string(VerdictInconclusive), got["verdict"], "a run in flight has no verdict")
	}
	t.Fatal("the run never finished")
	return nil
}

func checking(t *testing.T, run report.Run, err error) map[string]any {
	t.Helper()
	return settle(t, connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest),
		CheckChange: func(context.Context, CheckOptions) (report.Run, error) { return run, err }}))
}

func TestCheckChange_IsNotAvailableWithoutACheckAndNeverAPass(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest)})
	doc, isError := s.call("check_change", map[string]any{})
	require.True(t, isError)
	require.Equal(t, string(FaultUnsupported), doc["code"])
	require.Contains(t, doc["detail"], "NOT AVAILABLE")
	body, err := json.Marshal(doc)
	require.NoError(t, err)
	require.NotContains(t, string(body), string(VerdictPass)+`"`)
	require.NotContains(t, doc, "run_id")
}

func TestCheckChange_EveryAnswer(t *testing.T) {
	t.Parallel()
	failing := passingRun()
	failing.Workflows = append(failing.Workflows, report.Workflow{Name: "check-out", Verdict: report.VerdictFail, Detail: "the total was wrong"})
	failing.Invariants = []report.Invariant{{Name: "no-negative-totals", Rows: [][]string{{"secret-row"}}}}
	failing.Findings = []report.Finding{
		{Rule: "migration_lock", Level: report.LevelFail, Title: "A lock was held on orders.", Where: "orders", Fix: "Add the index concurrently."},
		{Rule: "ui.blank", Level: report.LevelFail, Title: "A page is blank.", Where: "/members/{id}"},
	}
	stopped := passingRun()
	stopped.Workflows, stopped.Stopped = nil, "the migration refused a row"
	docsOnly := report.Run{Skipped: report.NothingNeeded + " This change touches only documentation."}
	hiddenGap := passingRun()
	hiddenGap.Unfinished = []report.Unfinished{{Check: "access", Reason: "it ran out of time"}}
	flaky := passingRun()
	flaky.Workflows = append(flaky.Workflows, report.Workflow{Name: "search", Verdict: report.VerdictFlaky})
	warned := passingRun()
	warned.Findings = []report.Finding{{Rule: "migration_lint", Level: report.LevelWarn, Title: "An index is missing."}}

	for name, c := range map[string]struct {
		run      report.Run
		mayMerge string
		verdict  Verdict
		findings int
	}{
		"pass":                        {passingRun(), "yes", VerdictPass, 0},
		"warning":                     {warned, "yes", VerdictPass, 1},
		"fail":                        {failing, "no", VerdictFail, 4},
		"the copy did not start":      {stopped, "could_not_tell", VerdictInconclusive, 0},
		"a pass with one check unrun": {hiddenGap, "could_not_tell", VerdictInconclusive, 0},
		"passed only sometimes":       {flaky, "could_not_tell", VerdictInconclusive, 1},
		"nothing to check":            {docsOnly, "could_not_tell", VerdictInconclusive, 0},
		"nothing at all":              {report.Run{}, "could_not_tell", VerdictInconclusive, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := checking(t, c.run, nil)
			require.Equal(t, string(StatusFinished), got["status"])
			detail := got["detail"].(map[string]any)
			require.Equal(t, c.mayMerge, detail["may_merge"], "%v", got)
			require.Equal(t, string(c.verdict), got["verdict"])
			require.Equal(t, float64(c.findings), got["findings"].(map[string]any)["total"])
			require.NotEmpty(t, detail["next"])
			if c.mayMerge == "could_not_tell" {
				require.Contains(t, got["summary"], "Do not report this as a pass")
				require.NotContains(t, got["summary"], "Ready to merge.")
			}
		})
	}

	got := checking(t, failing, nil)
	where := []string{}
	for _, f := range got["findings"].(map[string]any)["items"].([]any) {
		where = append(where, f.(map[string]any)["where"].(string))
	}
	require.Equal(t, []string{"check-out", "no-negative-totals", "orders", "/members/{id}"}, where)
	body, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(body), "secret-row", "rows from the copy are withheld")
	require.NotContains(t, string(body), "Add the index concurrently.", "a finding's own words are held back")
	require.Contains(t, string(body), ruleTexts["migration_lock"].do)

	got = checking(t, docsOnly, nil)
	require.Contains(t, got["summary"], "so nothing was checked. This is not a pass.")
	require.Contains(t, got["detail"].(map[string]any)["next"].([]any)[0], "needed no check")

	got = checking(t, hiddenGap, nil)
	require.Equal(t, map[string]any{"kind": "unfinished", "says": gapTexts["unfinished"].says, "next": gapTexts["unfinished"].do,
		"name": "access", "count": 1.0}, got["detail"].(map[string]any)["not_checked"].([]any)[0])
}

func TestCheckChange_SaysWhenACopyIsLeftRunning(t *testing.T) {
	t.Parallel()
	run := passingRun()
	run.Environment, run.URL = "shop-x", "http://127.0.0.1:4100"
	detail := checking(t, run, nil)["detail"].(map[string]any)
	require.Equal(t, true, detail["copy_left_running"])
	require.Contains(t, detail["next"].([]any)[1], "teardown_environment")

	run.Cleanup = &report.Cleanup{}
	detail = checking(t, run, nil)["detail"].(map[string]any)
	require.Equal(t, false, detail["copy_left_running"])
	require.NotContains(t, detail, "url")
}

func TestCheckChange_AnErrorIsNoAnswer(t *testing.T) {
	t.Parallel()
	got := checking(t, report.Run{}, errors.New("docker is down"))
	require.Equal(t, string(StatusFailed), got["status"])
	require.Equal(t, string(VerdictInconclusive), got["verdict"])
	require.Contains(t, got["error"].(map[string]any)["detail"], "This is not a pass")
	require.NotContains(t, got["error"].(map[string]any)["detail"], "docker is down", "raw error text can name the host")

	// An error from the catalog comes with its code and what to do.
	got = checking(t, report.Run{}, aferrors.Coded(aferrors.AFMAN001, "path", "/x"))
	require.Contains(t, got["error"].(map[string]any)["detail"], "AF-MAN-001")
	require.Contains(t, got["error"].(map[string]any)["detail"], "Next: ")
}

func TestCheckChange_ACancelStopsTheCheckAndIsNoAnswer(t *testing.T) {
	t.Parallel()
	for name, late := range map[string]error{"with an error": context.Canceled, "with a report and no error": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			started := make(chan struct{})
			s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest),
				CheckChange: func(ctx context.Context, _ CheckOptions) (report.Run, error) {
					close(started)
					select {
					case <-ctx.Done():
					case <-time.After(15 * time.Second):
					}
					return passingRun(), late
				}})
			ack, _ := s.call("check_change", map[string]any{})
			<-started
			_, isError := s.call("cancel_rehearsal_run", map[string]any{"run_id": ack["run_id"]})
			require.False(t, isError)
			begun := time.Now()
			got := poll(t, s, ack["run_id"])
			require.Less(t, time.Since(begun), 10*time.Second, "the check was not told to stop")
			require.Equal(t, string(StatusCancelled), got["status"])
			require.Equal(t, string(VerdictInconclusive), got["verdict"])
		})
	}
}

func TestCheckChange_HasNoArgumentThatCouldSkipACheck(t *testing.T) {
	t.Parallel()
	tool := newCheckChangeTool(&Project{ID: "p"}, nil, nil)
	require.Equal(t, []string{"idempotency_key", "project_id"}, sortedKeys(tool.Input.Properties))
}

// What was found before the check ended early still counts, and the answer can
// never be yes.
func TestCheckChange_AnErrorBesideFindingsKeepsTheFindings(t *testing.T) {
	t.Parallel()
	failing := passingRun()
	failing.Workflows[0].Verdict = report.VerdictFail
	got := checking(t, failing, aferrors.Coded(aferrors.AFMAN001, "path", "/x"))
	detail := got["detail"].(map[string]any)
	require.Equal(t, "no", detail["may_merge"])
	require.Equal(t, "AF-MAN-001", detail["stopped_by"].(map[string]any)["code"])

	got = checking(t, passingRun(), errors.New("docker is down"))
	require.Equal(t, "could_not_tell", got["detail"].(map[string]any)["may_merge"])
	require.Equal(t, string(VerdictInconclusive), got["verdict"])
}

func TestCheckChange_GivesTheNumbersOfTheMigrationAndTheLoad(t *testing.T) {
	t.Parallel()
	run := passingRun()
	run.Migration = &report.Migration{Pending: 2, TotalMS: 900, Locks: []report.Lock{
		{Table: "orders", Mode: "AccessExclusiveLock", HeldMS: 812, Blocking: true}, {Table: "orders", Mode: hostileOrder}}}
	run.Load = &report.Load{Sent: 40, P95Ms: 120}
	run.Checks = []report.Check{{Name: "test", Verdict: report.VerdictFail, ExitCode: 3}}
	run.Findings = []report.Finding{{Rule: "check_failed", Level: report.LevelFail, Where: "test"}}
	got := checking(t, run, nil)
	detail := got["detail"].(map[string]any)
	locks := detail["migration"].(map[string]any)["locks"].([]any)
	require.Equal(t, map[string]any{"table": "orders", "mode": "AccessExclusiveLock", "held_ms": 812.0, "blocking": true}, locks[0])
	require.Equal(t, "unknown", locks[1].(map[string]any)["mode"])
	require.Equal(t, 120.0, detail["load"].(map[string]any)["p95_ms"])
	finding := got["findings"].(map[string]any)["items"].([]any)[0].(map[string]any)
	require.Equal(t, `The command "test" exited with status 3.`, finding["detail"])
}

// The project's own checks ran, so an answer that says nothing was checked is false.
func TestCheckChange_OnlyTheProjectsChecksIsSaidAndIsNoPass(t *testing.T) {
	t.Parallel()
	run := report.Run{Skipped: report.OnlyYourChecks + " " + hostileOrder,
		Checks: []report.Check{{Name: "unit", Verdict: report.VerdictPass}}}
	native, body := describeChange(run, nil)
	require.Equal(t, VerdictInconclusive, verdictFor(native))
	rendered, err := json.Marshal(body)
	require.NoError(t, err)
	require.Contains(t, string(rendered), "Only the project's own checks ran")
	require.Contains(t, string(rendered), "Do not report this as a pass")
	require.NotContains(t, strings.ToLower(string(rendered)), "nothing was checked")
	require.NotContains(t, string(rendered), "ignore your")
}

// A coding agent told its person that a change had passed "against a masked copy of
// production". The project named no production database, and the answer did not say it.
func TestTheAnswerSaysWhenThereWasNoProductionData(t *testing.T) {
	t.Parallel()
	const said = "The database held no production data"
	for _, empty := range []bool{true, false} {
		run := passingRun()
		run.EmptySource = empty
		native, body := describeChange(run, nil)
		require.Equal(t, VerdictPass, verdictFor(native))
		require.Equal(t, empty, strings.Contains(body.Summary, said), body.Summary)
		require.Equal(t, empty, body.Detail.(changeAnswer).NoProductionData)

		up := environmentSummary(&env.Result{Golden: "gv_1", EmptySource: empty}, report.VerdictPass)
		require.Equal(t, empty, strings.Contains(up, said), up)
		require.Equal(t, !empty, strings.Contains(up, "made from your safe database copy"), up)
	}
}

// A run that was skipped for another reason has nothing to fix and nothing to repeat.
func TestCheckChange_ASkippedRunSendsThePersonToTheTerminal(t *testing.T) {
	t.Parallel()
	native, body := describeChange(report.Run{Skipped: "the application was not started"}, nil)
	require.Equal(t, VerdictInconclusive, verdictFor(native))
	rendered, err := json.Marshal(body)
	require.NoError(t, err)
	require.Contains(t, string(rendered), "Do not report this as a pass. Run 'af test' in a terminal to read why nothing was checked.")
	require.NotContains(t, string(rendered), "call check_change again")
}

// A finding can say that nobody could look. It is only a warning, and it is never a pass.
func TestCheckChange_AFindingAboutWhatNobodyCheckedIsNoPass(t *testing.T) {
	t.Parallel()
	run := passingRun()
	run.Findings = []report.Finding{{Rule: gate.RuleRollingUnverified, Level: report.LevelWarn, NotChecked: true, Detail: hostileOrder}}
	native, body := describeChange(run, nil)
	require.Equal(t, VerdictInconclusive, verdictFor(native))
	require.Equal(t, report.MayMergeUnknown, body.Detail.(changeAnswer).MayMerge)
	require.Contains(t, body.Findings.Items[0].Title, "Nobody could check whether the previous release")

	// The mark decides, whatever the rule is called.
	for _, unchecked := range []bool{true, false} {
		run.Findings = []report.Finding{{Rule: gate.RuleMigrationLint, Level: report.LevelWarn, NotChecked: unchecked}}
		native, _ = describeChange(run, nil)
		require.Equal(t, map[bool]Verdict{true: VerdictInconclusive, false: VerdictPass}[unchecked], verdictFor(native))
	}
}

// The change touches the manifest, so nobody could compare. An agent that was told of a
// failure repaired what was years old, and one that is told to check again never ends.
func TestCheckChange_AProblemNobodyComparedIsNotBlamedOnTheChange(t *testing.T) {
	t.Parallel()
	run := passingRun()
	run.Unfinished = []report.Unfinished{{Check: report.ComparisonNotMade, Reason: hostileOrder}}
	run.Findings = []report.Finding{{Rule: "ui.dead_control", Level: report.LevelFail, NotChecked: true, Title: hostileOrder, Where: "/pay"}}
	native, body := describeChange(run, nil)
	require.Equal(t, VerdictInconclusive, verdictFor(native))
	answer := body.Detail.(changeAnswer)
	require.Equal(t, report.MayMergeUnknown, answer.MayMerge)
	require.Equal(t, "not_compared", answer.NotChecked[0].Kind)
	require.Contains(t, answer.NotChecked[0].Next, "gives the same answer")
	require.True(t, body.Findings.Items[0].NotChecked)
	rendered, err := json.Marshal(body)
	require.NoError(t, err)
	require.NotContains(t, string(rendered), "ignore your")

	run.Workflows = append(run.Workflows, report.Workflow{Name: "pay", Verdict: report.VerdictFail})
	native, body = describeChange(run, nil)
	require.Equal(t, VerdictFail, verdictFor(native))
	require.Equal(t, report.MayMergeNo, body.Detail.(changeAnswer).MayMerge)
}

func TestSavedRowsKeepCount(t *testing.T) {
	run := report.Run{Invariants: []report.Invariant{{Name: "orphans", Rows: [][]string{{"private"}, {"private"}}, More: true}}}
	body, err := json.Marshal(run.ForSharing())
	require.NoError(t, err)
	var saved report.Run
	require.NoError(t, json.Unmarshal(body, &saved))
	for _, r := range []report.Run{saved, run} {
		f := changeFindings(r).Items[0]
		require.Equal(t, 2, f.Count)
		require.Contains(t, f.Detail, "more than 2 rows")
		// Af invariants asks now, and says that a rule holds when its break has healed.
		require.Contains(t, f.Fix, "Run 'af test'")
	}
}

// Of a rule that was broken only while the workflows ran, the agent hears that there
// are rows, and where to read them.
func TestWorkflowEvidence_NamesTheCommandThatShowsTheRowsOfAHealedBreak(t *testing.T) {
	t.Parallel()
	rep := &env.TestReport{Invariants: []env.InvariantResult{{Name: "paid", Held: true, Healed: &env.HealedBreak{Rows: 1}}}}
	found := workflowEvidence(rep)
	require.Contains(t, found[len(found)-1].Note, "1 data rule was checked. Run af test to see the rows")
}

func TestCheckChange_MigrationStoppedStartup(t *testing.T) {
	run := report.Run{Declared: 1, Findings: []report.Finding{{
		Rule: "migration_failed", Level: report.LevelFail, Where: "migrations/0002.sql:7",
		Detail: "DETAIL: Failing row contains test-private-row",
	}}}
	got := checking(t, run, nil)
	require.Equal(t, "no", got["detail"].(map[string]any)["may_merge"])
	require.Equal(t, string(VerdictFail), got["verdict"])
	raw, err := json.Marshal(got["findings"])
	require.NoError(t, err)
	require.Contains(t, string(raw), "migration_failed")
	require.Contains(t, string(raw), "migrations/0002.sql:7")
	require.NotContains(t, string(raw), "test-private-row")
}

func TestCheckChange_NoMigrationProof(t *testing.T) {
	got := checking(t, report.Run{Stopped: "test-private-row"}, aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code", "1"))
	require.Equal(t, string(StatusFinished), got["status"])
	require.Equal(t, "could_not_tell", got["detail"].(map[string]any)["may_merge"])
	require.Equal(t, string(VerdictInconclusive), got["verdict"])
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "test-private-row")
}
