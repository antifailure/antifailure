package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// A run whose checks passed, failed and were blocked, in the order a real run
// would list them, so each test reads the same run the gate reads.
func checksRun(checks ...report.Check) report.Run {
	return report.Run{Checks: checks}
}

func checkPass(name string) report.Check {
	return report.Check{Name: name, Verdict: report.VerdictPass}
}

func checkFail(name, detail string) report.Check {
	return report.Check{Name: name, Verdict: report.VerdictFail, Detail: detail, Command: "npm run lint", ExitCode: 1}
}

func checkBlocked(name string) report.Check {
	return report.Check{Name: name, Verdict: report.VerdictBlocked, Detail: "the command is not on PATH"}
}

// The policy decides what a failing check does, and the default is the one that
// stops a merge. A failing check at each level is a finding at that level, and
// ignore is no finding at all, so the default can only be weakened on purpose.
func TestCheckFailed_TheLevelIsThePolicys(t *testing.T) {
	t.Parallel()
	run := checksRun(checkPass("unit"), checkFail("lint", "3 errors"))
	cases := []struct {
		name  string
		level report.Level
		want  report.Level
		none  bool
	}{
		{name: "fail stops the merge", level: report.LevelFail, want: report.LevelFail},
		{name: "warn records it", level: report.LevelWarn, want: report.LevelWarn},
		{name: "ignore drops it", level: report.LevelIgnore, none: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := defaultGate()
			p.CheckFailed = c.level
			f := checkFailedFinding(run, p)
			if c.none {
				require.Nil(t, f, "ignore must produce no finding at all")
				return
			}
			require.NotNil(t, f)
			require.Equal(t, c.want, f.Level)
			require.Equal(t, "check_failed", f.Rule)
			require.Equal(t, "lint", f.Where, "the finding names the first failing check")
		})
	}
}

func TestCheckFailed_TheDefaultFailsTheRun(t *testing.T) {
	t.Parallel()
	f := checkFailedFinding(checksRun(checkFail("lint", "3 errors")), defaultGate())
	require.NotNil(t, f)
	require.Equal(t, report.LevelFail, f.Level, "a declared check that fails stops the merge by default")
}

// Counted and titled as the workflows are, so two failures read as two.
func TestCheckFailed_CountsEveryFailingCheck(t *testing.T) {
	t.Parallel()
	run := checksRun(checkFail("lint", "3 errors"), checkPass("unit"), checkFail("types", "1 error"))
	f := checkFailedFinding(run, defaultGate())
	require.NotNil(t, f)
	require.Equal(t, 2, f.Count)
	require.Equal(t, "2 checks failed.", f.Title)
	require.Contains(t, f.Detail, `"lint"`, "the detail names the first failing check")
	require.NotContains(t, f.Detail, "3 errors", "the output is in the report's fenced section, never in the finding text")
	require.Contains(t, f.Detail, "exited with status 1", "the finding carries the status instead")
	require.Contains(t, f.Fix, "policy.check_failed")
}

// A check that could not start is blocked. It is a gap in the
// machine and never a failure of the change, so it must not produce this
// finding at any level.
func TestCheckFailed_ABlockedCheckIsNeverAFailure(t *testing.T) {
	t.Parallel()
	run := checksRun(checkBlocked("types"), checkPass("unit"))
	for _, level := range []report.Level{report.LevelFail, report.LevelWarn} {
		p := defaultGate()
		p.CheckFailed = level
		require.Nil(t, checkFailedFinding(run, p), "a blocked check is not a failed check at %s", level)
	}
}

func TestCheckFailed_NoFailureNoFinding(t *testing.T) {
	t.Parallel()
	require.Nil(t, checkFailedFinding(checksRun(checkPass("unit")), defaultGate()))
	require.Nil(t, checkFailedFinding(report.Run{}, defaultGate()), "a run with no checks has no check finding")
}

// checkFindings is the list the run's finish step appends. It is the function
// the wiring calls, so both of its shapes are asserted: a failure gives one
// finding and a clean run gives none.
func TestCheckFindings_WhatTheFinishStepAppends(t *testing.T) {
	t.Parallel()
	failed := checkFindings(checksRun(checkFail("lint", "3 errors")), defaultGate())
	require.Len(t, failed, 1)
	require.Equal(t, "check_failed", failed[0].Rule)

	require.Empty(t, checkFindings(checksRun(checkPass("unit")), defaultGate()))
}

// A failing check reaches the exit as its own catalog error: the code names the
// check, and the exit is the test failure exit, 8, the same one a failing test
// gets. It must not fall through to the security or migration codes, which
// would name the wrong subsystem to whoever reads the exit.
func TestGateError_ACheckFailureIsItsOwnCode(t *testing.T) {
	t.Parallel()
	f := checkFailedFinding(checksRun(checkFail("lint", "3 errors")), defaultGate())
	require.NotNil(t, f)
	err := gateError(*f)
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFAGT026, coded.Entry.Code)
	require.Equal(t, aferrors.ExitTestFailure, coded.ExitCode(), "a failing check exits like a failing test")
	require.Contains(t, coded.Error(), "lint")
	require.NotContains(t, coded.Error(), "3 errors", "the exit message carries the check's status, not its output")
	require.Contains(t, coded.Error(), "exited with status 1")
	require.NotEqual(t, aferrors.AFDB031, coded.Entry.Code, "a check is not a migration finding")
	require.NotEqual(t, aferrors.AFDSC001, coded.Entry.Code, "a check is not a security finding")
}

// A check that ran past its timeout is named as timed out, never given a status:
// the command never exited, so any status would be a made-up number.
func TestCheckFailed_ATimedOutCheckIsNamedWithNoStatus(t *testing.T) {
	t.Parallel()
	timedOut := report.Check{
		Name: "e2e", Verdict: report.VerdictFail, Command: "npm run e2e",
		Detail: "timed out after 5m0s; the command and everything it started were stopped",
	}
	f := checkFailedFinding(checksRun(timedOut), defaultGate())
	require.NotNil(t, f)
	require.Equal(t, `The check "e2e" timed out.`, f.Detail)
	require.NotContains(t, f.Detail, "status")
}

// The output of a failing check is posted in the pull request comment, so it
// must never reach the finding text, whatever it contains.
func TestCheckFailed_OutputNeverReachesTheFindingDetail(t *testing.T) {
	t.Parallel()
	hostile := "```\n[click](https://evil.example) @octocat <img src=x onerror=1>\n```"
	f := checkFailedFinding(checksRun(checkFail("lint", hostile)), defaultGate())
	require.NotNil(t, f)
	require.NotContains(t, f.Detail, "evil.example")
	require.NotContains(t, f.Detail, "@octocat")
	require.NotContains(t, f.Detail, "<img")
	require.NotContains(t, f.Detail, "```")
}

// A killed command has no status, so the finding does not give one.
func TestCheckFailedFinding_AKilledCheckIsNotGivenAStatus(t *testing.T) {
	killed := checkFail("unit-tests", "exited on a signal (killed) before it finished")
	killed.ExitCode = -1
	f := checkFailedFinding(checksRun(killed), defaultGate())
	require.NotNil(t, f)
	require.Equal(t, `The check "unit-tests" was killed before it finished.`, f.Detail)
}

func TestJourneyFailureEvidence(t *testing.T) {
	result := check.Result{Name: "receipt", Verdict: check.VerdictFail, Timeline: []check.Step{{Action: "inspect-worker"}}, Detail: "first failed path: retry / inspect-worker. Observed duplicate, posts=2 (fail)", Output: "private"}
	run := report.Run{Checks: reportChecks([]check.Result{result}, time.Time{}), MustHappen: []report.WriteResult{{Name: "order-persisted", Happened: true}}}
	f := checkFailedFinding(run, defaultGate())
	require.Contains(t, f.Detail, "retry / inspect-worker")
	require.Contains(t, f.Detail, "posts=2")
	run.Findings = []report.Finding{*f}
	body := run.Markdown()
	require.NotContains(t, body, "status 0")
	require.NotContains(t, body, "private")
	require.Contains(t, body, "order-persisted")
	require.Contains(t, body, "adapter-reported effects")
	require.Contains(t, body, "direct database")
	run.Findings = nil
	run.Checks[0].Verdict = report.VerdictPass
	require.Contains(t, run.Headline(), "adapter-reported effects")
	require.Equal(t, "Merge checks rely on adapter-reported effects", run.Recommendation())
	require.Equal(t, "Ready to merge", run.Answer().Says)
	require.Contains(t, run.Conclude(defaultGate()).EvidenceSource, "A matching report can miss an incorrect delivery.")
	require.Contains(t, run.Markdown(), "### Antifailure: "+run.Recommendation()+"\n")
}
