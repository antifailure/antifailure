package cli

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The policy decides what a failing check does to the exit. The same table is
// read by af test through checksVerdict and by af ci through the gate, so each
// row is checked for both.
func TestChecksVerdict_ThePolicyDecidesTheExit(t *testing.T) {
	t.Parallel()
	results := []check.Result{
		{Name: "unit", Verdict: check.VerdictPass},
		{Name: "lint", Verdict: check.VerdictFail, Detail: "exited 1, expected 0", ExitCode: 1},
	}
	cases := []struct {
		name    string
		level   schema.PolicyLevel
		failure bool
		warning bool
	}{
		{name: "fail fails the command", level: schema.PolicyFail, failure: true},
		{name: "warn exits zero and says so", level: schema.PolicyWarn, warning: true},
		{name: "ignore exits zero and says nothing", level: schema.PolicyIgnore},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := &schema.Manifest{Policy: &schema.Policy{CheckFailed: c.level}}
			warning, failure := checksVerdict(m, results, time.Now())
			if c.failure {
				// silent keeps the exit code and drops the message, because the
				// check's own row already shows the detail. The exit code is what
				// a pipeline reads, so that is what this asserts.
				require.Error(t, failure)
				var se *silentError
				require.True(t, errors.As(failure, &se))
				require.Equal(t, aferrors.ExitTestFailure, se.code, "a failing check exits like a failing test")
			} else {
				require.NoError(t, failure)
			}
			if c.warning {
				require.NotEmpty(t, warning)
			} else {
				require.Empty(t, warning)
			}
		})
	}
}

// A blocked check never fails the command on its own, whatever the policy says,
// because it is a gap in the machine and not a finding about the change.
func TestChecksVerdict_ABlockedCheckAloneNeverFails(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{Policy: &schema.Policy{CheckFailed: schema.PolicyFail}}
	warning, failure := checksVerdict(m, []check.Result{
		{Name: "types", Verdict: check.VerdictBlocked, Detail: "command not found on PATH: tsc"},
	}, time.Now())
	require.NoError(t, failure)
	require.Empty(t, warning)
}

// The checks-only verdict table for af ci. Each row assembles the run the way
// finish does (the check findings, then the workflows-unverified finding), reads
// the verdict, the headline and the exit, and asserts the exit code and the
// error code the command would return. A checks-only run reaches this path
// without creating an environment, and that part cannot be driven in-process
// without Docker, so the verdict arithmetic is what is tested here; the compiled
// binary is driven separately.
func TestCIChecksOnly_VerdictTable(t *testing.T) {
	t.Parallel()
	pass := func(n string) check.Result { return check.Result{Name: n, Verdict: check.VerdictPass} }
	fail := func(n string) check.Result {
		return check.Result{Name: n, Verdict: check.VerdictFail, Detail: "exited 1, expected 0", ExitCode: 1}
	}
	timedOut := func(n string) check.Result {
		return check.Result{Name: n, Verdict: check.VerdictFail, Detail: "timed out after 10m0s; the command and everything it started were stopped"}
	}
	blocked := func(n string) check.Result {
		return check.Result{Name: n, Verdict: check.VerdictBlocked, Detail: "command not found on PATH: tsc"}
	}
	cases := []struct {
		name    string
		results []check.Result
		policy  schema.PolicyLevel
		// unevaluated is policy.unevaluated; empty is the default, which fails.
		unevaluated schema.PolicyLevel
		exitCode    int // 0 means the command exits zero
		code        aferrors.Code
		title       string
		headline    string
		verdict     string
	}{
		{name: "all pass exits zero",
			results: []check.Result{pass("unit"), pass("types")}, policy: schema.PolicyFail,
			headline: "All 2 checks passed.", verdict: report.VerdictPass},
		{name: "one pass and one blocked fails under the default unevaluated policy",
			results: []check.Result{pass("unit"), blocked("types")}, policy: schema.PolicyFail,
			code: aferrors.AFAGT007, verdict: report.VerdictFail},
		{name: "one pass and one blocked under unevaluated warn exits zero",
			results: []check.Result{pass("unit"), blocked("types")}, policy: schema.PolicyFail,
			unevaluated: schema.PolicyWarn, verdict: report.VerdictWarn},
		{name: "one pass and one blocked under unevaluated ignore exits zero and says so",
			results: []check.Result{pass("unit"), blocked("types")}, policy: schema.PolicyFail,
			unevaluated: schema.PolicyIgnore,
			headline:    "1 check passed, and 1 check could not be run. Nothing here counts against the change.", verdict: report.VerdictBlocked},
		{name: "every check blocked exits nonzero with the new title",
			results: []check.Result{blocked("unit"), blocked("types")}, policy: schema.PolicyFail,
			code: aferrors.AFAGT007, title: "No check could be run, so nothing about the change was checked.",
			verdict: report.VerdictFail},
		{name: "one fail under fail exits nonzero with the check code",
			results: []check.Result{pass("unit"), fail("lint")}, policy: schema.PolicyFail,
			code: aferrors.AFAGT026, verdict: report.VerdictFail},
		{name: "one fail under warn exits zero",
			results: []check.Result{pass("unit"), fail("lint")}, policy: schema.PolicyWarn,
			verdict: report.VerdictWarn},
		{name: "one fail under ignore exits zero",
			results: []check.Result{pass("unit"), fail("lint")}, policy: schema.PolicyIgnore,
			verdict: report.VerdictPass},
		{name: "every check fails under ignore exits zero and does not say they passed",
			results: []check.Result{fail("unit"), fail("lint")}, policy: schema.PolicyIgnore,
			headline: "2 checks failed, and policy.check_failed does not count them.", verdict: report.VerdictPass},
		{name: "a timeout is a failure and fails under fail",
			results: []check.Result{timedOut("slow")}, policy: schema.PolicyFail,
			code: aferrors.AFAGT026, verdict: report.VerdictFail},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			gate := report.Configure(&schema.Policy{CheckFailed: c.policy, Unevaluated: c.unevaluated})
			run := report.Run{Checks: reportChecks(c.results, time.Now())}
			run.Findings = append(run.Findings, checkFindings(run, gate)...)
			if f := workflowsUnverifiedFinding(run, gate); f != nil {
				run.Findings = append(run.Findings, *f)
			}
			if f := unevaluatedFinding(run, gate); f != nil {
				run.Findings = append(run.Findings, *f)
			}
			require.Equal(t, c.verdict, run.Verdict(), "verdict")

			err := ciExit(run)
			if c.code == "" {
				require.NoError(t, err, "exit must be zero")
			} else {
				require.Error(t, err, "exit must be nonzero")
				worst, ok := run.Worst()
				require.True(t, ok)
				coded := gateError(worst)
				var e *aferrors.Error
				require.True(t, aferrors.As(coded, &e))
				require.Equal(t, c.code, e.Entry.Code, "the error code names the cause")
				if c.title != "" {
					require.Equal(t, c.title, worst.Title)
				}
				var se *silentError
				require.True(t, errors.As(err, &se))
				require.Equal(t, e.ExitCode(), se.code, "the exit code is the cause's own")
			}
			if c.headline != "" {
				require.Equal(t, c.headline, run.Headline())
			}
		})
	}
}

// Cached results say how long ago they were recorded, in words a report reads.
func TestCheckAgo_ReadsInWords(t *testing.T) {
	t.Parallel()
	require.Equal(t, "under a minute ago", checkAgo(20*time.Second))
	require.Equal(t, "1 minute ago", checkAgo(time.Minute))
	require.Equal(t, "45 minutes ago", checkAgo(45*time.Minute))
	require.Equal(t, "2 hours ago", checkAgo(2*time.Hour+10*time.Minute))
}

// af test's own verdict: a checks-only run that verified nothing is not an error
// (its blocked checks already said so), while a mixed run with workflows that
// verified nothing still is.
func TestTestVerdict_ChecksOnlyVerifiesNothingWithoutFailing(t *testing.T) {
	t.Parallel()
	rep := &env.TestReport{Checks: []env.CheckResult{{Name: "types", Verdict: "blocked"}}}
	require.NoError(t, testVerdict(rep, nil, true))
	require.Error(t, testVerdict(rep, nil, false), "a run with workflows that verified nothing still fails the exit")
}

// --no-cache is declared on both commands, the two that run checks. Its arrival
// at the runner is asserted in the env package, where MarkNoCache is tested.
func TestNoCacheFlag_IsDeclaredOnBothCommands(t *testing.T) {
	t.Parallel()
	require.NotNil(t, newTestCommand(&Env{}).Flags().Lookup("no-cache"))
	require.NotNil(t, newCICommand(&Env{}).Flags().Lookup("no-cache"))
}

// The terminal reads a failure as its reason and then the last lines of what the
// command printed, exactly as it did when the tail lived in Detail. The check
// package no longer puts the tail in Detail, so checkDetailText adds it back here.
func TestCheckDetailText_TheTerminalReadsTheSameTailAsBefore(t *testing.T) {
	t.Parallel()
	fail := check.Result{Name: "lint", Verdict: check.VerdictFail, Detail: "exited 1, expected 0", ExitCode: 1,
		Output: "one\ntwo\nthree\n"}
	require.Equal(t, "exited 1, expected 0:\none\ntwo\nthree", checkDetailText(fail),
		"the trailing newline of the output does not make an empty row")

	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, "line "+strconv.Itoa(i))
	}
	long := check.Result{Name: "lint", Verdict: check.VerdictFail, Detail: "exited 1, expected 0", ExitCode: 1,
		Output: strings.Join(lines, "\n")}
	require.Equal(t, "exited 1, expected 0:\n"+strings.Join(lines[5:], "\n"), checkDetailText(long),
		"only the last twenty lines are shown")

	named := check.Result{Name: "unit", Verdict: check.VerdictFail, Detail: "exited 1, expected 0", ExitCode: 1,
		Output: strings.Join(lines, "\n"), Failures: "FAILED adds\n  2 is not 3"}
	require.Equal(t, "exited 1, expected 0:\nFAILED adds\n  2 is not 3", checkDetailText(named),
		"a suite that names its failing test shows that and not the end of its output")

	noOutput := check.Result{Name: "lint", Verdict: check.VerdictFail, Detail: "exited 1, expected 0", ExitCode: 1}
	require.Equal(t, "exited 1, expected 0", checkDetailText(noOutput), "no output, no colon")

	timedOut := check.Result{Name: "e2e", Verdict: check.VerdictFail,
		Detail: "timed out after 5m0s; the command and everything it started were stopped", Output: "partial"}
	require.Equal(t, timedOut.Detail, checkDetailText(timedOut), "a timeout shows its reason alone")

	timedOut.Failures = "FAILED adds"
	require.Equal(t, timedOut.Detail+":\nFAILED adds", checkDetailText(timedOut), "a timeout names what had failed by then")

	blocked := check.Result{Name: "types", Verdict: check.VerdictBlocked, Detail: "command not found on PATH: tsc", Output: "x"}
	require.Equal(t, blocked.Detail, checkDetailText(blocked), "a blocked check shows its reason alone")

	pass := check.Result{Name: "unit", Verdict: check.VerdictPass, Output: "ok"}
	require.Empty(t, checkDetailText(pass))
}

// A check whose cache entry failed its integrity check says so under its row, for
// any verdict, so a person reading the run knows why the check ran again.
func TestPrintCheckRows_ShowsTheCacheNoteUnderTheRow(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}
	note := "a cached result for this check failed its integrity check and was ignored; the check ran"
	printCheckRows(e, []check.Result{
		{Name: "unit", Verdict: check.VerdictPass, CacheNote: note},
	}, time.Now())
	require.Contains(t, buf.String(), "failed its integrity check and was ignored")
}
