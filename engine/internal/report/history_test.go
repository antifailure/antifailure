package report_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// allOn is a policy with every rule on, so that what a run looked at follows
// only what it did.
var allOn = report.Policy{
	Masking: report.LevelFail, Cleanup: report.LevelFail, LoadRegression: report.LevelWarn,
	Coverage: report.LevelWarn, CoverageMinRatio: 0.5, EgressSurprise: report.LevelWarn,
	MigrationFailed: report.LevelFail, ChaosFailure: report.LevelFail,
}

var limits = report.HistoryOptions{Policy: allOn, P95Increase: 0.2, ErrorRate: 0.01}

var proved = &report.ChaosRecovery{}

func byKey(h report.History) map[string]report.HistoryCheck {
	out := map[string]report.HistoryCheck{}
	for _, c := range h.Checks {
		out[c.Key] = c
	}
	return out
}

func TestHistory_ACheckWithNoAnswerIsNoneAndNeverAPass(t *testing.T) {
	h := report.Run{
		Workflows: []report.Workflow{
			{Name: "pay", Verdict: "pass"}, {Name: "join", Verdict: "fail"}, {Name: "find", Verdict: "flaky"},
			{Name: "leave", Verdict: "blocked", Detail: "the page\ndid not load"},
			{Name: "look", Verdict: "unverified"}, {Name: "later", Verdict: "a word from a newer runner"},
		},
		Invariants: []report.Invariant{
			{Name: "held", Held: true}, {Name: "broken"}, {Name: "unasked", Held: true, Error: "no such table"},
		},
		Checks: []report.Check{{Name: "unit", Verdict: "pass"}, {Name: "lint", Verdict: "fail"}, {Name: "types", Verdict: "blocked"}},
	}.History(report.HistoryOptions{Policy: allOn})
	got := map[string]string{}
	for _, c := range h.Checks {
		got[c.Key] = c.Result
	}
	require.Equal(t, map[string]string{
		"workflow|pay": "pass", "workflow|join": "fail", "workflow|find": "flaky",
		"workflow|leave": "none", "workflow|look": "none", "workflow|later": "none",
		"invariant|held": "pass", "invariant|broken": "fail", "invariant|unasked": "none",
		"check|unit": "pass", "check|lint": "fail", "check|types": "none",
	}, got)
	require.Equal(t, "the page did not load", byKey(h)["workflow|leave"].Reason)
	require.True(t, h.Complete)
}

func TestHistory_AFindingKeepsItsNameWhenItsNumbersMove(t *testing.T) {
	name := func(f report.Finding) string {
		f.Level = report.LevelWarn
		h := report.Run{Findings: []report.Finding{f}}.History(report.HistoryOptions{Policy: allOn})
		require.Len(t, h.Checks, 1)
		return h.Checks[0].Key
	}
	require.Equal(t,
		name(report.Finding{Rule: "review.nil", Where: "src/pay.go:41:7", Title: "41"}),
		name(report.Finding{Rule: "review.nil", Where: "src/pay.go:58", Title: "58"}))
	require.Equal(t,
		name(report.Finding{Rule: "security.canary_leak.pii_in_response", Where: "a rendered page (#26)"}),
		name(report.Finding{Rule: "security.canary_leak.pii_in_response", Where: "a rendered page (#9)"}))
	require.NotEqual(t,
		name(report.Finding{Rule: "review.nil", Where: "src/pay.go:41"}),
		name(report.Finding{Rule: "review.nil", Where: "src/join.go:41"}))
}

func TestHistory_EachHostIsAProblemOfItsOwn(t *testing.T) {
	h := report.Run{Findings: []report.Finding{{
		Rule: "egress_surprise", Level: report.LevelWarn, Where: "a.example, b.example", Count: 2,
	}}}.History(report.HistoryOptions{Policy: allOn})
	require.Len(t, h.Checks, 2)
	require.Contains(t, byKey(h), "finding|egress_surprise|a.example")
	require.Contains(t, byKey(h), "finding|egress_surprise|b.example")
}

// A table can have a comma in its name. It is one problem, and its place is the name
// itself: the quotes around it are only for reading.
func TestHistory_ATableWithACommaInItsNameIsOneProblem(t *testing.T) {
	t.Parallel()
	r := report.Run{Findings: []report.Finding{{
		Rule: "migration_rewrite", Level: report.LevelWarn,
		Where: coverage.Names([]string{"customers", "lines, old", `say "hi"`, "two words"}),
	}}}
	var places []string
	for _, c := range r.History(report.HistoryOptions{Policy: allOn}).Checks {
		if c.Name == "migration_rewrite" {
			places = append(places, c.Place)
		}
	}
	require.ElementsMatch(t, []string{"customers", "lines, old", `say "hi"`, "two words"}, places)
}

func TestHistory_AProblemWithSeveralHostsNamesTheOneItIsAbout(t *testing.T) {
	const where = "a.example, b.example"
	for _, c := range []struct {
		name    string
		finding report.Finding
		title   string
	}{
		{"the browser", report.Finding{Rule: "egress_surprise", Setup: true},
			"A page asked the test browser for a.example, which antifailure.yaml does not mention."},
		{"the environment", report.Finding{Rule: "egress_surprise"},
			"The app copy tried to reach a.example, which antifailure.yaml does not mention."},
		{"a credential", report.Finding{Rule: "egress_unsubstituted_credential"},
			"A request to a.example left under a sandbox rule without the credential being replaced."},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := c.finding
			f.Level, f.Where, f.Count, f.Title = report.LevelWarn, where, 2, "2 hosts."
			h := report.Run{Findings: []report.Finding{f}}.History(report.HistoryOptions{Policy: allOn})
			require.Len(t, h.Checks, 2)
			// The control plane finds a check again by its key, in runs of every
			// version of the engine, so the words of a title are not in it.
			require.Equal(t, []string{"finding|" + f.Rule + "|a.example", "finding|" + f.Rule + "|b.example"},
				[]string{h.Checks[0].Key, h.Checks[1].Key})
			require.Equal(t, c.title, h.Checks[0].Title)
			require.Equal(t, strings.ReplaceAll(c.title, "a.example", "b.example"), h.Checks[1].Title)
		})
	}
}

func TestHistory_WhatOnlySaysThatNobodyLookedIsNotAProblem(t *testing.T) {
	h := report.Run{Findings: []report.Finding{
		{Rule: "unevaluated", Level: report.LevelFail},
		{Rule: "workflows_unverified", Level: report.LevelFail},
		{Rule: "check_failed", Level: report.LevelFail},
		{Rule: "chaos.fault.refused", Level: report.LevelWarn, Where: "kill"},
		{Rule: "security.new_thing", Level: report.LevelWarn, NotChecked: true},
		{Rule: "masking", Level: report.LevelIgnore},
		{Rule: "ui.server_error", Level: report.LevelFail, Where: "/orders"},
	}}.History(report.HistoryOptions{Policy: allOn})
	require.Empty(t, h.Checks)
}

// The absence of a finding means something only when the run looked, so what a
// run says it looked at must follow what it did, one part at a time.
func TestHistory_SaysItLookedOnlyWhereItDid(t *testing.T) {
	cases := []struct {
		looked   string
		did, not report.Run
	}{
		{"masking", report.Run{Verification: &report.Verification{Clean: true, Columns: 1, RowsSampled: 1}},
			report.Run{Verification: &report.Verification{Unavailable: "no answer"}}},
		{"cleanup", report.Run{Cleanup: &report.Cleanup{}}, report.Run{}},
		{"masking", report.Run{Verification: &report.Verification{Columns: 102, RowsSampled: 1}},
			report.Run{Verification: &report.Verification{Columns: 102, RowsSampled: 1, Unread: make([]string, 101)}}},
		{"masking", report.Run{Verification: &report.Verification{Columns: 1, RowsSampled: 1}},
			report.Run{Verification: &report.Verification{Clean: true, Columns: 1}}},
		{"cleanup", report.Run{Cleanup: &report.Cleanup{}}, report.Run{Cleanup: &report.Cleanup{Error: "timed out"}}},
		{"load:errors0.01", report.Run{Load: &report.Load{Sent: 5}}, report.Run{Load: &report.Load{Sent: 5, Unavailable: "no source"}}},
		{"load:errors0.01", report.Run{Load: &report.Load{Sent: 5}}, report.Run{Load: &report.Load{}}},
		{"coverage:0.5", report.Run{Coverage: &coverage.Report{}}, report.Run{}},
		{"egress", report.Run{Egress: &report.Egress{}}, report.Run{}},
		{"migration:migration_failed", report.Run{Migration: &report.Migration{Tool: "sql"}}, report.Run{Migration: &report.Migration{}}},
		{"chaos:kill", report.Run{Chaos: &report.Chaos{Faults: []report.ChaosFault{{Name: "kill", Injected: true, Recovery: proved}}}},
			report.Run{Chaos: &report.Chaos{Faults: []report.ChaosFault{{Name: "kill", Injected: true, Recovery: proved, Error: "timed out"}}}}},
		{"chaos:kill", report.Run{Chaos: &report.Chaos{Faults: []report.ChaosFault{{Name: "kill", Injected: true, Recovery: proved}}}},
			report.Run{Chaos: &report.Chaos{Faults: []report.ChaosFault{{Name: "kill", Recovery: proved}}}}},
	}
	for i, c := range cases {
		t.Run(fmt.Sprintf("%d %s", i, c.looked), func(t *testing.T) {
			require.Equal(t, []string{c.looked}, c.did.History(limits).Looked)
			require.Empty(t, c.not.History(limits).Looked)
		})
	}
}

// A rule somebody turned off found nothing, and that repaired nothing.
func TestHistory_ARuleThatIsOffLookedNowhere(t *testing.T) {
	r := report.Run{
		Verification: &report.Verification{Clean: true, Columns: 1, RowsSampled: 1}, Cleanup: &report.Cleanup{}, Load: &report.Load{Sent: 5},
		Coverage: &coverage.Report{}, Egress: &report.Egress{}, Migration: &report.Migration{Tool: "sql"},
		Chaos: &report.Chaos{Faults: []report.ChaosFault{{Name: "kill", Injected: true, Recovery: proved}}},
	}
	require.Len(t, r.History(limits).Looked, 7)
	off := report.Policy{
		Masking: report.LevelIgnore, Cleanup: report.LevelIgnore, LoadRegression: report.LevelIgnore,
		Coverage: report.LevelIgnore, CoverageMinRatio: 0.5, EgressSurprise: report.LevelIgnore,
		MigrationFailed: report.LevelIgnore, MigrationRewrite: report.LevelIgnore, ChaosFailure: report.LevelIgnore,
	}
	require.Empty(t, r.History(report.HistoryOptions{Policy: off, P95Increase: 0.2, ErrorRate: 0.01}).Looked)
}

func TestHistory_ALooserLimitDidNotLookForWhatAStricterOneFound(t *testing.T) {
	r := report.Run{Load: &report.Load{Sent: 5, Routes: []report.LoadRoute{{Route: "GET /a", Sent: 5, Compared: true}}}, Coverage: &coverage.Report{}}
	looser := allOn
	looser.CoverageMinRatio = 0.1
	strict := r.History(report.HistoryOptions{Policy: allOn, P95Increase: 0.2, ErrorRate: 0.01}).Looked
	loose := r.History(report.HistoryOptions{Policy: looser, P95Increase: 0.9, ErrorRate: 0.5}).Looked
	require.Len(t, strict, 3)
	for _, s := range strict {
		require.NotContains(t, loose, s)
	}
}

// A pull request that turns the proof off, or whose fault crashed nothing, has
// repaired nothing.
func TestHistory_AFaultThatProvedNothingLookedNowhere(t *testing.T) {
	kill := report.ChaosFault{Name: "kill", Injected: true, Undone: true, Recovery: proved, Invariants: []report.ChaosInvariant{{Name: "paid-once"}}}
	other := kill
	other.Name, other.Invariants = "freeze", nil
	looked := func(rule, where string, faults ...report.ChaosFault) []string {
		r := report.Run{Chaos: &report.Chaos{Faults: faults}}
		if rule != "" {
			r.Findings = []report.Finding{{Rule: rule, Where: where, Level: report.LevelWarn}}
		}
		return r.History(limits).Looked
	}
	require.Equal(t, []string{"chaos:freeze", "chaos:kill", "chaos:kill:invariants"}, looked("", "", kill, other))
	require.Equal(t, []string{"chaos:freeze", "chaos:kill", "chaos:kill:invariants"},
		looked("chaos.durability.lost_commit", "fault kill", kill, other), "a problem is not a gap")

	off := kill
	off.Recovery = nil
	require.Empty(t, looked("", "", off), "crash_recovery is off")
	for _, rule := range []string{
		"chaos.recovery.no_crash", "chaos.recovery.no_replay", "chaos.durability.inconsistent_ledger",
		"chaos.integrity.checksums_off", "chaos.invariant.already_violated", "chaos.fault.unsafe",
	} {
		require.Equal(t, []string{"chaos:freeze"}, looked(rule, "fault kill", kill, other), rule)
	}
	for _, rule := range []string{"chaos.fault.refused", "chaos.fault.not_undone"} {
		require.Empty(t, looked(rule, "fault kill", kill, other), "%s reaches every other fault", rule)
	}
}

func TestHistory_EachColumnIsAProblemOfItsOwn(t *testing.T) {
	r := report.Run{
		Verification: &report.Verification{
			Columns: 4, RowsSampled: 3, Findings: []string{"a", "b", "c"}, Open: []string{"public.users.email", "public.users.email", "public.orders.note"},
			Unread: []string{"public.users.photo", "public.orders.note"},
		},
		Findings: []report.Finding{{Rule: "masking", Level: report.LevelFail, Title: "3 columns."}},
	}
	h := r.History(limits)
	require.Len(t, h.Checks, 3)
	require.Equal(t, "fail", byKey(h)["finding|masking|public.orders.note"].Result, "open is an answer, read or not")
	require.Equal(t, "public.users.email still holds what looks like real data.", byKey(h)["finding|masking|public.users.email"].Title)
	photo := byKey(h)["finding|masking|public.users.photo"]
	require.Equal(t, "none", photo.Result)
	require.Equal(t, "masking", photo.GoneScope)
	require.Contains(t, h.Looked, "masking")

	md := compared(r, map[string]string{
		"finding|masking|public.users.email": "known", "finding|masking|public.orders.note": "new"})
	require.Contains(t, md, "New: `main` does not have it (`public.orders.note`). Already on `main` (`public.users.email`).")

	r.Verification.Unavailable = "no answer"
	r.Findings = nil
	require.Empty(t, r.History(limits).Checks)
}

func TestHistory_EachLeftoverAndEachLimitIsAProblemOfItsOwn(t *testing.T) {
	r := report.Run{
		Cleanup: &report.Cleanup{Pending: []string{"x 1: no", "x 2: no", "y 3: no"}, Kinds: []string{"runtime", "runtime", "database"}},
		Load: &report.Load{Sent: 9, Regressed: []string{"error rate", "GET /a"}, Routes: []report.LoadRoute{
			{Route: "GET /a", Sent: 3, Compared: true}, {Route: "GET /new", Sent: 3}, {Route: "GET /refused", Compared: true}}},
		Findings: []report.Finding{{Rule: "cleanup", Level: report.LevelWarn}, {Rule: "load_regression", Level: report.LevelWarn}},
	}
	h := r.History(limits)
	keys := make([]string, 0, len(h.Checks))
	for _, c := range h.Checks {
		keys = append(keys, c.Key)
	}
	require.Equal(t, []string{"finding|cleanup|database", "finding|cleanup|runtime",
		"finding|load_regression|GET /a", "finding|load_regression|error rate"}, keys)
	// A route that was not sent, or had nothing to be compared with, was not looked at.
	require.Equal(t, []string{"cleanup", "load:errors0.01", "load:p95+0.2:GET /a"}, h.Looked)
	r.Cleanup.Error = "timed out"
	require.Contains(t, byKey(r.History(limits)), "finding|cleanup|teardown")
}

func TestHistory_OnlyWhatCanBeShownRepairedSaysHow(t *testing.T) {
	for _, c := range []struct{ rule, where, isNew, isGone string }{
		{"masking", "", "masking", "masking"},
		{"cleanup", "", "cleanup", "cleanup"},
		{"load_regression", "GET /a", "load:p95+0.2:GET /a", "load:p95+0.2:GET /a"},
		{"load_regression", "error rate", "load:errors0.01", "load:errors0.01"},
		{"route_coverage_below_minimum", "", "coverage:0.5", "coverage:0.5"},
		{"chaos.durability.lost_commit", "fault kill", "chaos:kill", "chaos:kill"},
		{"chaos.invariant.broken", "fault kill", "chaos:kill:invariants", "chaos:kill:invariants"},
		// Not called this time, and not pending this time, are not fixed.
		{"egress_surprise", "a.example", "egress", ""},
		{"migration_lock", "users", "migration:migration_lock", ""},
		// Nothing records whether the family that found it looked again.
		{"security.injection.sql", "/find", "", ""},
	} {
		h := report.Run{Findings: []report.Finding{{Rule: c.rule, Where: c.where, Level: report.LevelFail}}}.History(limits)
		require.Len(t, h.Checks, 1, c.rule)
		require.Equal(t, c.isNew, h.Checks[0].NewScope, c.rule)
		require.Equal(t, c.isGone, h.Checks[0].GoneScope, c.rule)
	}
}

func TestHistory_ARunThatNeverStartedIsNotComplete(t *testing.T) {
	require.False(t, report.Run{Skipped: "a fork"}.History(report.HistoryOptions{Policy: allOn}).Complete)
	require.False(t, report.Run{Stopped: "the build failed"}.History(report.HistoryOptions{Policy: allOn}).Complete)
}

func TestHistory_MoreThanFitsIsSaid(t *testing.T) {
	run := func(n int) report.History {
		var r report.Run
		for i := range n {
			r.Workflows = append(r.Workflows, report.Workflow{Name: fmt.Sprint("w", i), Verdict: "pass"})
		}
		return r.History(report.HistoryOptions{Policy: allOn})
	}
	require.False(t, run(report.MaxHistoryChecks).Truncated)
	over := run(report.MaxHistoryChecks + 1)
	require.True(t, over.Truncated)
	require.Len(t, over.Checks, report.MaxHistoryChecks)
}

func compared(r report.Run, relations map[string]string, fixed ...report.NamedCheck) string {
	r.Compare(r.History(report.HistoryOptions{Policy: allOn}), &report.Comparison{
		Base:      &report.ComparisonBase{Branch: "main", Source: "branch", Commit: "abcdef1234567"},
		Relations: relations, Fixed: fixed,
	})
	return r.Markdown()
}

func TestCompare_EachProblemSaysWhetherTheBaseHasIt(t *testing.T) {
	r := report.Run{
		Workflows:  []report.Workflow{{Name: "pay", Verdict: "fail"}, {Name: "find", Verdict: "pass"}},
		Declared:   2,
		Invariants: []report.Invariant{{Name: "paid-once"}},
		Findings: []report.Finding{
			{Rule: "masking", Level: report.LevelFail, Title: "Real data is in the copy."},
			{Rule: "migration_lock", Level: report.LevelWarn, Title: "A lock was held.", Where: "users"},
			{Rule: "security.injection.sql", Level: report.LevelWarn, Title: "A query was built from input.", Where: "/find"},
		},
	}
	before := r.Markdown()
	require.NotContains(t, before, "main", "without an answer nothing is said")
	md := compared(r, map[string]string{
		"workflow|pay": "new", "invariant|paid-once": "returned", "finding|masking|": "known",
		"finding|migration_lock|users": "new", "finding|security.injection.sql|/find": "unknown",
	}, report.NamedCheck{Kind: "finding", Name: "ui.server_error", Title: "Server error on /orders @team"},
		report.NamedCheck{Kind: "workflow", Name: "join"})
	require.Contains(t, md, "**Task `pay` failed.** New: `main` does not have it.")
	require.Contains(t, md, "**Data rule `paid-once` does not hold.** Back again: not on `main`, and there before.")
	require.Contains(t, md, "**Real data is in the copy.** `masking`. Already on `main`.")
	require.Contains(t, md, "A lock was held. `migration_lock` on `users`. New: `main` does not have it.")
	require.Contains(t, md, "A query was built from input. `security.injection.sql` on `/find`\n",
		"what cannot be told is not said")
	require.Contains(t, md, "**Fixed since `main`**\n\n- Server error on /orders @\u200bteam `ui.server_error`\n- Workflow `join`\n")
	require.Contains(t, md, "Compared with the last finished run of `main` at `abcdef1`.")
	require.Less(t, strings.Index(md, "**Fixed since"), strings.Index(md, "<details>"))
	require.Equal(t, strings.SplitN(before, "\n", 2)[0], strings.SplitN(md, "\n", 2)[0], "the answer does not change")
}

func TestCompare_AFailedCommandSaysItBesideItsOutput(t *testing.T) {
	r := report.Run{
		Checks:   []report.Check{{Name: "unit", Verdict: "fail", Command: "npm test", Detail: "exited 1"}},
		Findings: []report.Finding{{Rule: "check_failed", Level: report.LevelFail, Title: "1 check failed.", Where: "unit"}},
	}
	require.Contains(t, compared(r, map[string]string{"check|unit": "new"}),
		"**Check `unit` failed.** Ran `npm test`. New: `main` does not have it.")
}

func TestCompare_AFindingWhoseHostsDisagreeSaysWhichIsWhich(t *testing.T) {
	r := report.Run{Findings: []report.Finding{{
		Rule: "egress_surprise", Level: report.LevelWarn, Title: "Two hosts.", Where: "a.example, b.example",
	}}}
	md := compared(r, map[string]string{"finding|egress_surprise|a.example": "new", "finding|egress_surprise|b.example": "known"})
	require.Contains(t, md, "New: `main` does not have it (`a.example`). Already on `main` (`b.example`).")
	md = compared(r, map[string]string{"finding|egress_surprise|b.example": "known"})
	require.Contains(t, md, "Cannot tell (`a.example`). Already on `main` (`b.example`).")
	md = compared(r, map[string]string{"finding|egress_surprise|a.example": "new", "finding|egress_surprise|b.example": "new"})
	require.Contains(t, md, "New: `main` does not have it.")
}

func TestCompare_WithNothingToCompareWithTheReportIsAsItWas(t *testing.T) {
	r := report.Run{Workflows: []report.Workflow{{Name: "pay", Verdict: "fail"}}}
	before := r.Markdown()
	r.Compare(r.History(report.HistoryOptions{Policy: allOn}), nil)
	require.Equal(t, before, r.Markdown())
	r.Compare(r.History(report.HistoryOptions{Policy: allOn}), &report.Comparison{Branch: "main", Relations: map[string]string{"workflow|pay": "new"}})
	require.Equal(t, before, r.Markdown())
}

func TestCompare_AMergedPullRequestIsNamed(t *testing.T) {
	var r report.Run
	r.Compare(r.History(report.HistoryOptions{Policy: allOn}), &report.Comparison{Base: &report.ComparisonBase{Branch: "main", Source: "merged", PullRequest: 41}})
	require.Contains(t, r.Markdown(), "Compared with pull request #41, the last one merged into `main`. `main` has no run of its own.")
}

func TestCompare_ALongListOfFixedOnesIsCounted(t *testing.T) {
	var fixed []report.NamedCheck
	for i := range 13 {
		fixed = append(fixed, report.NamedCheck{Kind: "workflow", Name: fmt.Sprint("w", i)})
	}
	md := compared(report.Run{}, nil, fixed...)
	require.Contains(t, md, "- and 3 others\n")
	require.NotContains(t, md, "`w10`")
}

// A branch that is never checked itself is never said to have or not to have
// anything: only a pull request merged into it was looked at.
func TestCompare_ABranchWithNoRunIsNeverSaidToHaveAnything(t *testing.T) {
	for relation, want := range map[string]string{
		"new":      "Not in pull request #41, the last one merged into `main`.",
		"known":    "Already in pull request #41, the last one merged into `main`.",
		"worse":    "Comes and goes in pull request #41, the last one merged into `main`, and fails every time here.",
		"returned": "Back again: not in pull request #41, the last one merged into `main`, and in one merged before it.",
	} {
		r := report.Run{Workflows: []report.Workflow{{Name: "pay", Verdict: "fail"}}}
		r.Compare(r.History(report.HistoryOptions{Policy: allOn}), &report.Comparison{
			Base:      &report.ComparisonBase{Branch: "main", Source: "merged", PullRequest: 41},
			Relations: map[string]string{"workflow|pay": relation},
			Fixed:     []report.NamedCheck{{Key: "workflow|join", Kind: "workflow", Name: "join"}},
		})
		md := r.Markdown()
		require.Contains(t, md, "**Task `pay` failed.** "+want)
		require.Contains(t, md, "**Gone now, and there in pull request #41, the last one merged into `main`**\n\n- Workflow `join`\n")
		require.NotContains(t, md, "`main` does not have it")
		require.NotContains(t, md, "Already on")
		require.NotContains(t, md, "Fixed since")
	}
}

func TestCompare_TheRunThatHadTheLastAnswerIsNamed(t *testing.T) {
	say := func(relation, source string) string {
		r := report.Run{Workflows: []report.Workflow{{Name: "pay", Verdict: "fail"}}}
		r.Compare(r.History(report.HistoryOptions{Policy: allOn}), &report.Comparison{
			Base:      &report.ComparisonBase{Branch: "main", Source: source, Commit: "fffffff0", PullRequest: 41},
			Relations: map[string]string{"workflow|pay": relation},
			Fixed:     []report.NamedCheck{{Key: "workflow|join", Kind: "workflow", Name: "join"}},
			Decided: map[string]report.ComparisonRun{
				"workflow|pay": {Commit: "abcdef1234", PullRequest: 38}, "workflow|join": {Commit: "1234567890", PullRequest: 37}},
		})
		return r.Markdown()
	}
	require.Contains(t, say("new", "branch"), "New: not on `main` at `abcdef1`, the last run that looked.")
	require.Contains(t, say("known", "branch"), "Already on `main` at `abcdef1`, the last run that looked.")
	require.Contains(t, say("worse", "branch"), "Comes and goes on `main` at `abcdef1`, the last run that looked, and fails every time here.")
	require.Contains(t, say("returned", "branch"), "Back again: not on `main` at `abcdef1`, the last run that looked, and there before.")
	require.Contains(t, say("known", "branch"), "- Workflow `join`, last seen in `main` at `1234567`\n")
	require.Contains(t, say("new", "merged"), "Not in pull request #38, merged into `main`, the last run that looked.")
}

func TestCompare_WhatComesAndGoesIsNotCalledFixed(t *testing.T) {
	var r report.Run
	r.Compare(r.History(report.HistoryOptions{Policy: allOn}), &report.Comparison{
		Base:  &report.ComparisonBase{Branch: "main", Commit: "abcdef1234"},
		Quiet: []report.NamedCheck{{Key: "workflow|pay", Kind: "workflow", Name: "pay"}},
	})
	md := r.Markdown()
	require.NotContains(t, md, "Fixed since")
	require.Contains(t, md, "Did not fail this time, and comes and goes there: Workflow `pay`. One good run does not show that it is fixed.")
}

func TestCompare_TheSentenceIsStillThereInTheRedactedCopy(t *testing.T) {
	r := report.Run{Findings: []report.Finding{{Rule: "masking", Level: report.LevelFail, Title: "Real data is in the copy."}}}
	r.Compare(r.History(report.HistoryOptions{Policy: allOn}), &report.Comparison{
		Base: &report.ComparisonBase{Branch: "main"}, Relations: map[string]string{"finding|masking|": "known"},
	})
	md := r.Redacted(func(s string) string { return strings.ReplaceAll(s, "Real", "[redacted]") }).Markdown()
	require.Contains(t, md, "data is in the copy.** `masking`. Already on `main`.")
}

// The history is sent, and the report is posted and kept. What a data check read
// stays on the machine in all of them, and the reader is still told what is new.
func TestCompare_WhatADataCheckReadStaysOnTheMachine(t *testing.T) {
	const row = "ada@private.example"
	broken := report.Finding{
		Rule: "chaos.invariant.broken_by_fault", Level: report.LevelFail, Where: "fault kill",
		Title: "A rule broke.", Detail: "paid: before the fault held, after the recovery violated by 1 row.",
	}
	run := report.Run{
		Invariants: []report.Invariant{
			{Name: "broken", Description: row, Columns: []string{row}, Rows: [][]string{{row}}, Note: "Our own words.", WatchError: row},
			{Name: "unasked", Error: "invalid input syntax for type integer: " + row},
		},
		Findings: []report.Finding{
			broken,
			{Rule: "chaos.invariant.unevaluated", Level: report.LevelFail, Where: "fault kill", Title: "Not asked.", Detail: row},
			{Rule: "unevaluated", Level: report.LevelFail, Title: "One was not asked.", Detail: row},
		},
	}
	h := run.History(report.HistoryOptions{Policy: allOn})
	require.Equal(t, "none", byKey(h)["invariant|unasked"].Result)
	require.Contains(t, byKey(h)["invariant|unasked"].Reason, "Run af ci locally")
	sent, err := json.Marshal(h)
	require.NoError(t, err)
	require.NotContains(t, string(sent), row)

	relations := map[string]string{}
	for _, c := range h.Checks {
		relations[c.Key] = "new"
	}
	run.Compare(h, &report.Comparison{Base: &report.ComparisonBase{Branch: "main"}, Relations: relations})
	body := run.Comment()
	require.NotContains(t, body, row)
	require.Contains(t, body, "**Data rule `broken` does not hold.** New: `main` does not have it.")
	require.Contains(t, body, "Our own words.", "a note is ours, and what the database said stands in WatchError")
	require.Contains(t, body, "on `fault kill`. New: `main` does not have it.")
	kept, err := json.Marshal(run.ForSharing())
	require.NoError(t, err)
	require.NotContains(t, string(kept), row)
}

func TestCompare_OnlyFlakyOnMainAndFailingEveryTimeHereIsNotAlreadyThere(t *testing.T) {
	r := report.Run{Workflows: []report.Workflow{{Name: "pay", Verdict: "fail"}}}
	md := compared(r, map[string]string{"workflow|pay": "worse"})
	require.Contains(t, md, "**Task `pay` failed.** Comes and goes on `main`, fails every time here.")
	require.NotContains(t, md, "Already on")
}
