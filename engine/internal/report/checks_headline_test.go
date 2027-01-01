package report_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func failedChecks(n int, level report.Level) ([]report.Check, []report.Finding) {
	var checks []report.Check
	for i := range n {
		checks = append(checks, failing(fmt.Sprintf("suite-%d", i), "exited 1, expected 0"))
	}
	if level == report.LevelIgnore {
		return checks, nil
	}
	title := fmt.Sprintf("%d checks failed.", n)
	if n == 1 {
		title = "1 check failed."
	}
	return checks, []report.Finding{{Rule: "check_failed", Level: level, Count: n, Where: "suite-0", Title: title}}
}

// secondLine is the sentence under the answer.
func secondLine(r report.Run) string {
	return strings.Split(r.Markdown(), "\n")[2]
}

// Six failed checks were "1 other problem to fix", because one finding stands
// for all of them, and people read that line and missed them.
func TestChecks_TheFirstLinesCountEachFailedCheck(t *testing.T) {
	t.Parallel()
	checks, findings := failedChecks(6, report.LevelFail)
	flow := func(verdict string) []report.Workflow {
		return []report.Workflow{{Name: "checkout", Verdict: verdict}}
	}
	broken := []report.Invariant{{Name: "no-orphans"}}
	other := report.Finding{Rule: "masking", Level: report.LevelFail, Title: "Real data was found."}
	cases := []struct {
		name           string
		run            report.Run
		line, headline string
	}{
		{"beside a failed task", report.Run{Declared: 1, Workflows: flow("fail"), Checks: checks, Findings: findings},
			"1 task failed and 6 checks failed.", "1 task and 6 checks failed."},
		{"beside a task that passed", report.Run{Declared: 1, Workflows: flow("pass"), Checks: checks, Findings: findings},
			"6 checks failed.", "6 checks failed."},
		{"beside another problem", report.Run{Declared: 1, Workflows: flow("pass"), Checks: checks,
			Findings: append([]report.Finding{other}, findings...)},
			"6 checks failed and 1 other problem to fix.", "Real data was found."},
		{"beside a broken data rule", report.Run{Declared: 1, Workflows: flow("pass"), Checks: checks, Findings: findings, Invariants: broken},
			"6 checks failed and 1 data rule did not hold.", "6 checks failed, and 1 data rule did not hold."},
		{"beside both", report.Run{Declared: 1, Workflows: flow("fail"), Checks: checks, Findings: findings, Invariants: broken},
			"1 task failed, 6 checks failed, and 1 data rule did not hold.", "1 task and 6 checks failed, and 1 data rule did not hold."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, c.line, secondLine(c.run))
			require.Equal(t, c.headline, c.run.Headline())
		})
	}
	require.NotContains(t, cases[0].run.Markdown(), "1 problem found",
		"the counts say 6 checks failed, and the finding for them is not one more problem")
}

// A project may let a failed check through. That is no reason to write that
// nothing failed, or that the checks passed.
func TestChecks_AFailedCheckThatThePolicyAllowsIsStillSaid(t *testing.T) {
	t.Parallel()
	warned, warning := failedChecks(2, report.LevelWarn)
	ignored, _ := failedChecks(1, report.LevelIgnore)
	warn := report.Finding{Rule: "masking", Level: report.LevelWarn, Title: "A column was not read."}
	question := report.Finding{Rule: "ui.changed", Level: report.LevelWarn, Ask: true, Title: "A page looks different."}
	flow := []report.Workflow{{Name: "checkout", Verdict: "pass"}, {Name: "sign-in", Verdict: "pass"}}
	cases := []struct {
		name string
		run  report.Run
		want string
	}{
		{"warn", report.Run{Declared: 2, Workflows: flow, Checks: warned, Findings: warning},
			"2 checks failed, which policy.check_failed allows."},
		{"warn, beside another warning", report.Run{Declared: 2, Workflows: flow, Checks: warned, Findings: append([]report.Finding{warn}, warning...)},
			"2 checks failed, which policy.check_failed allows, with 1 other warning."},
		{"warn, beside a question", report.Run{Declared: 2, Workflows: flow, Checks: warned, Findings: append([]report.Finding{question}, warning...)},
			"2 checks failed, which policy.check_failed allows."},
		{"ignore, beside two warnings", report.Run{Declared: 2, Workflows: flow, Checks: ignored, Findings: []report.Finding{warn, warn}},
			"1 check failed, which policy.check_failed allows, with 2 warnings."},
		{"nothing failed, and there is a question", report.Run{Declared: 2, Workflows: flow, Findings: []report.Finding{question}},
			"Nothing failed, with 1 question to answer."},
		{"ignore, only a failed check", report.Run{Checks: ignored},
			"1 check failed, which policy.check_failed allows."},
		{"ignore, only a failed check and a rule", report.Run{Checks: ignored, Invariants: []report.Invariant{{Name: "no-orphans", Held: true}}},
			"1 check failed, which policy.check_failed allows, and 1 data rule held."},
		{"ignore, with tasks", report.Run{Declared: 2, Workflows: flow, Checks: append(ignored, passing("unit"))},
			"All 2 tasks passed, 1 check passed, and 1 check failed, which policy.check_failed allows."},
		{"ignore, only checks", report.Run{Checks: append(ignored, passing("unit"), passing("types"))},
			"2 checks passed, and 1 check failed, which policy.check_failed allows."},
		{"ignore, and one that could not be run", report.Run{Checks: append(ignored, blocked("types"))},
			"1 check failed, which policy.check_failed allows, and 1 check could not be run. Nothing here counts against the change."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, c.want, c.run.Headline())
		})
	}

	require.Contains(t, cases[0].run.Markdown(), "**Checked:** 2 tasks passed, 2 checks failed. ",
		"the warning for the two failed checks is not one more thing")
	require.Contains(t, cases[1].run.Markdown(), "**Checked:** 2 tasks passed, 2 checks failed, 1 warning. ")

	gap := cases[0].run
	gap.Checks = append(gap.Checks[:2:2], blocked("types"))
	require.Equal(t, "2 checks failed, which policy.check_failed allows, and some checks have no answer. This is not a pass.",
		secondLine(gap))
}
