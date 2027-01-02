package report_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/report"
)

const (
	saysReady    = "### Antifailure: Ready to merge\n"
	saysNotReady = "### Antifailure: Not ready to merge\n"
	saysUnknown  = "### Antifailure: Could not tell if this is ready to merge\n"
)

func pass(name string) report.Workflow { return report.Workflow{Name: name, Verdict: "pass"} }

func goal(name string) explore.Exploration {
	x := explore.Exploration{Name: name, Visited: []string{"/runs"}}
	x.Outcome.Verdict = "pass"
	x.Evidence.Trace = "artifacts/" + name + ".zip"
	return x
}

func fails(rule string) report.Finding {
	return report.Finding{Rule: rule, Level: report.LevelFail, Title: "title of " + rule}
}

// The first line answers the only question most readers have. A run that did not
// look must never say ready, whatever the policy let through, and a check that
// did not run must not be told as one that failed.
func TestTheFirstLineSaysWhetherThisMayMerge(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		run  report.Run
		want string
	}{
		{"everything passed", run(pass("a")), saysReady},
		{"a warning", report.Run{Workflows: []report.Workflow{pass("a")}, Findings: []report.Finding{warning("plan_regression")}}, saysReady},
		{"checks alone passed", report.Run{Checks: []report.Check{passing("unit")}}, saysReady},

		{"a workflow failed", run(pass("a"), report.Workflow{Name: "b", Verdict: "fail"}), saysNotReady},
		{"an invariant is broken", runWithInvariants(report.Invariant{Name: "i"}), saysNotReady},
		{"a finding fails", report.Run{Workflows: []report.Workflow{pass("a")}, Findings: []report.Finding{fails("masking")}}, saysNotReady},
		{"a real failure beside a gap", report.Run{
			Workflows: []report.Workflow{{Name: "b", Verdict: "blocked"}}, Findings: []report.Finding{fails("masking")}}, saysNotReady},

		{"nothing ran", report.Run{}, saysUnknown},
		{"nothing ran and the policy only warns", report.Run{Findings: []report.Finding{warning("workflows_unverified")}}, saysUnknown},
		{"nothing ran and the policy fails it", report.Run{Findings: []report.Finding{fails("workflows_unverified")}}, saysUnknown},
		{"the app copy did not start", report.Run{Stopped: "boom", Workflows: []report.Workflow{pass("a")}}, saysUnknown},
		{"refused before it started", report.Run{Skipped: "a fork", Workflows: []report.Workflow{pass("a")}}, saysUnknown},
		{"one workflow blocked", run(pass("a"), report.Workflow{Name: "b", Verdict: "blocked"}), saysUnknown},
		{"one blocked beside a warning", report.Run{
			Workflows: []report.Workflow{pass("a"), {Name: "b", Verdict: "blocked"}},
			Findings:  []report.Finding{warning("plan_regression")}}, saysUnknown},
		{"one workflow proved nothing", run(pass("a"), report.Workflow{Name: "b", Verdict: "unverified"}), saysUnknown},
		{"a word from a newer runner", run(pass("a"), report.Workflow{Name: "b", Verdict: "invented"}), saysUnknown},
		{"flaky beside a pass", run(pass("a"), report.Workflow{Name: "b", Verdict: "flaky"}), saysUnknown},
		{"only flaky", run(report.Workflow{Name: "b", Verdict: "flaky"}), saysUnknown},
		{"a check could not start", report.Run{Workflows: []report.Workflow{pass("a")}, Checks: []report.Check{blocked("types")}}, saysUnknown},
		{"a check with no answer", report.Run{Workflows: []report.Workflow{pass("a")}, Checks: []report.Check{{Name: "c", Verdict: "unverified"}}}, saysUnknown},
		{"a check with no answer and nothing else", report.Run{Checks: []report.Check{{Name: "c", Verdict: "flaky"}}}, saysUnknown},
		{"every check blocked", report.Run{Checks: []report.Check{blocked("types")}}, saysUnknown},
		{"an invariant could not be asked", runWithInvariants(report.Invariant{Name: "i", Error: "refused"}), saysUnknown},
		{"the policy fails what nobody looked at", report.Run{
			Workflows: []report.Workflow{pass("a")}, Findings: []report.Finding{fails("ui.unverified")}}, saysUnknown},
		{"load did not finish", report.Run{Workflows: []report.Workflow{pass("a")}, Load: &report.Load{Unavailable: "interrupted", Sent: 3}}, saysUnknown},
		{"load sent nothing", report.Run{Workflows: []report.Workflow{pass("a")}, Load: &report.Load{}}, saysUnknown},
		{"an exploration did not finish", report.Run{Workflows: []report.Workflow{pass("a")},
			Exploration: &report.Exploration{Declared: []string{"g"}}}, saysUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			body := c.run.Markdown()
			require.True(t, strings.HasPrefix(body, c.want), "it opens with:\n%s", strings.SplitN(body, "\n\n", 3)[:2])
			require.Equal(t, c.want == saysUnknown, strings.Contains(body, "This is not a pass."))
		})
	}
}

// gate says which chaos rules mean nobody could look, and this package cannot
// import it. Every chaos rule in either source has to get the same answer here.
func TestARuleThatCouldNotLookIsNeverToldAsAFailure(t *testing.T) {
	t.Parallel()
	rules := map[string]bool{}
	for _, file := range []string{"../gate/chaos.go", "../pgcrash/pgcrash.go"} {
		src, err := os.ReadFile(file)
		require.NoError(t, err)
		for _, m := range regexp.MustCompile(`"(chaos\.[a-z_]+\.[a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
			rules[m[1]] = true
		}
	}
	require.Greater(t, len(rules), 14, "the rules were not found, so nothing below was compared")
	var unlooked int
	for rule := range rules {
		want := saysNotReady
		if gate.ChaosUnverified(rule) {
			unlooked++
			want = saysUnknown
		}
		got := report.Run{Workflows: []report.Workflow{pass("a")}, Findings: []report.Finding{fails(rule)}}.Markdown()
		require.True(t, strings.HasPrefix(got, want), "%s opens with %q", rule, strings.SplitN(got, "\n", 2)[0])
	}
	require.Greater(t, unlooked, 5)
	require.Less(t, unlooked, len(rules))
}

func fullReport() report.Run {
	inventory := coverage.Inventory{Routes: []coverage.Route{
		{Kind: coverage.KindPage, Method: "GET", Pattern: "/about"},
		{Kind: coverage.KindPage, Method: "GET", Pattern: "/runs"},
	}}
	rep := coverage.Compute(inventory, []coverage.Visit{{Source: "workflow:a", Method: "GET", Path: "/runs", Observed: true}}, coverage.Options{})
	return report.Run{
		Environment: "env-1", URL: "http://127.0.0.1:46000", Branch: "main", Commit: "125a5860b7cf",
		Declared: 1, Workflows: []report.Workflow{pass("open-a-run")},
		Checks:     []report.Check{passing("unit")},
		Invariants: []report.Invariant{{Name: "i", Held: true}},
		Findings: []report.Finding{
			{Rule: "ui.layout_shift", Level: report.LevelWarn, Title: "Layout shift on /members", FromPage: true, Where: "/members",
				Detail: "The page moved. To see it: Open /members."},
			{Rule: "ui.server_error", Level: report.LevelFail, Title: "Server error on /runs", FromPage: true, Where: "/runs",
				Detail: "POST /trpc/agents.run answered HTTP 500. To see it: Follow user 5, then press Start.", Fix: "Read af logs."},
			{Rule: "masking", Level: report.LevelFail, Title: "A column holds real data.", Detail: "customers.email"},
		},
		Migration:    &report.Migration{Pending: 1, TotalMS: 3, Notes: []string{"every lock timing here was measured against this branch's own row counts, and no volume profile"}},
		Load:         &report.Load{Sent: 11, Source: "safe_routes", Routes: []report.LoadRoute{{Route: "GET /", Sent: 11}}},
		Egress:       &report.Egress{Refused: 3},
		Verification: &report.Verification{Clean: true, Columns: 4, RowsSampled: 9},
		Cleanup:      &report.Cleanup{Removed: 13},
		Insights:     &report.Insights{},
		Coverage:     &rep,
		Exploration:  &report.Exploration{Declared: []string{"g"}, Results: []explore.Exploration{goal("g")}},
		Notes:        []string{"no baseline, so query counts are not compared. " + strings.Repeat("a long reason ", 20) + "and its last word"},
	}
}

// Above the fold is the answer, the problems and one line of counts. Everything
// else is under one fold, warnings first, and none of it is lost.
func TestTheProblemsAreAboveOneFoldAndEverythingElseIsUnderIt(t *testing.T) {
	t.Parallel()
	body := fullReport().Markdown()
	require.Equal(t, 1, strings.Count(body, "<details>"))
	require.Equal(t, 1, strings.Count(body, "</details>"))
	above, rest, _ := strings.Cut(body, "<details>")
	under, footer, _ := strings.Cut(rest, "</details>")

	order := []string{"Not ready to merge", "2 problems to fix.", "**Server error on /runs**", "HTTP 500",
		"- See it again: Follow user 5, then press Start. Or check out `125a586` and run `af ci`.", "- Fix: Read af logs.",
		"**A column holds real data.**", "- See it again: check out `125a586` and run `af ci`.", "**Checked:**", "**Normal limits:**"}
	at := -1
	for _, want := range order {
		next := strings.Index(above, want)
		require.Greater(t, next, at, "%q is missing or out of order above the fold:\n%s", want, above)
		at = next
	}
	require.NotContains(t, above, "To see it")
	require.Less(t, strings.Count(above, "\n"), 30, "one screen")

	order = []string{"**Warnings**", "Layout shift on /members", "- See it again: Open /members.", "`policy` block",
		"| `open-a-run` | passed |", "| `unit` | passed |", "Data rules: 1 data rule held.", "**Normal limits of this run**", "and its last word",
		"no volume profile", "1 migration tried", "env-1", "The app copy's database passed the scan", "Insights:", "Outbound: 0 allowed, 3 refused",
		"Cleaned up: 13", "Load: 11 requests", "\n\n- GET /: 11 requests, 0 errors.\n\n", "Goal `g`", "## Route coverage", "GET /about"}
	at = -1
	for _, want := range order {
		require.NotContains(t, above, want)
		next := strings.Index(under, want)
		require.Greater(t, next, at, "%q is missing or out of order under the fold:\n%s", want, under)
		at = next
	}
	require.Contains(t, footer, "main at `125a586`")
}

func TestTheCountsSayInWordsWhatWasNotChecked(t *testing.T) {
	t.Parallel()
	body := fullReport().Markdown()
	require.Contains(t, body, "**Checked:** 1 task passed, 1 check passed, 1 data rule held, 2 problems found, 1 warning. "+
		"Every check that was meant to run has an answer. "+
		"**Normal limits:** 1 of 2 routes were not opened, and 2 more are listed below.\n")

	gaps := report.Run{
		Declared:     4,
		Workflows:    []report.Workflow{pass("a"), {Name: "b", Verdict: "blocked"}, {Name: "c", Verdict: "unverified"}},
		Checks:       []report.Check{blocked("types")},
		Invariants:   []report.Invariant{{Name: "i", Error: "refused"}},
		Load:         &report.Load{Unavailable: "interrupted"},
		Exploration:  &report.Exploration{Declared: []string{"g"}},
		Verification: &report.Verification{Unavailable: "no branch"},
		Chaos:        &report.Chaos{Skipped: "no docker"},
	}.Markdown()
	require.Contains(t, gaps, "**Checked:** 1 task passed. **Not checked:** "+
		"1 task that never ran; 2 tasks that did not reach an answer; 1 check that could not be run; "+
		"1 data rule that could not be checked; how your app behaves under load; all of the exploration; "+
		"whether personal data was replaced; recovery from a fault.\n")

	require.Contains(t, run(pass("a")).Markdown(), "**Checked:** 1 task passed. Every check that was meant to run has an answer.\n")
	require.Contains(t, report.Run{}.Markdown(), "**Checked:** nothing. **Not checked:** your app, because no task ran.\n")
	require.NotContains(t, report.Run{}.Markdown(), "has an answer")
	require.Contains(t, report.Run{}.Markdown(), "- No task ran, because antifailure.yaml has none.\n")
	require.Contains(t, report.Run{Declared: 3}.Markdown(), "- 3 tasks in antifailure.yaml never ran.\n")
}

// A reader has to be able to tell what failed from what never ran, so the second
// has its own heading and its own words.
func TestWhatFailedAndWhatNeverRanAreToldApart(t *testing.T) {
	t.Parallel()
	timeout := "locator.fill: Timeout 10000ms exceeded."
	r := run(
		report.Workflow{Name: "buy", Verdict: "fail", Detail: "the page shows an error"},
		report.Workflow{Name: "one", Verdict: "blocked", Detail: timeout, Steps: []string{"1. open /one"}},
		report.Workflow{Name: "two", Verdict: "blocked", Detail: timeout},
		report.Workflow{Name: "three", Verdict: "unverified"},
	)
	r.Findings = []report.Finding{fails("unevaluated")}
	above, under, _ := strings.Cut(r.Markdown(), "<details>")
	failed, never, found := strings.Cut(above, "**Could not be checked.** These checks have no answer. They are separate from the problems above.\n\n")
	require.True(t, found, above)
	require.Contains(t, failed, "1 task failed.\n")
	require.Contains(t, failed, "**Task `buy` failed.** the page shows an error")
	require.NotContains(t, failed, "`one`")
	require.Contains(t, never, "- Tasks `one` and `two` did not finish: "+timeout+"\n")
	require.Contains(t, never, "- Task `three` ran and proved nothing either way.\n")
	require.Contains(t, never, "**title of unevaluated** `unevaluated`")
	require.NotContains(t, never, "`buy`")
	require.Less(t, strings.Index(never, "title of unevaluated"), strings.Index(never, "**Checked:**"))
	require.Contains(t, under, "**How to see `one` yourself**\n\n1. open /one\n")

	many := make([]report.Workflow, 19)
	for i := range many {
		many[i] = report.Workflow{Name: "w" + strings.Repeat("x", i), Verdict: "blocked", Detail: timeout}
	}
	above, under, _ = strings.Cut(run(many...).Markdown(), "<details>")
	require.Contains(t, above, "- 19 tasks, named in the table below, did not finish: "+timeout+"\n")
	for _, w := range many {
		require.Contains(t, under, "| `"+w.Name+"` | blocked |")
	}

	require.Contains(t, run(report.Workflow{Name: "one", Verdict: "blocked"}).Markdown(), "**Could not be checked**\n\n- Task `one` did not finish.\n")
}

// The runner's last step repeats the detail that is already printed. The copy
// goes, and a detail too long for one paragraph is still whole under the fold.
func TestTheStepsOfAFailureDoNotRepeatItAndLoseNothing(t *testing.T) {
	t.Parallel()
	steps := func(detail string) []string {
		return []string{"Bring it up, then follow these:", "1. Open /", "2. Press Buy", "Expected: Thanks", "Got: " + detail}
	}
	short, _, _ := strings.Cut(run(report.Workflow{Name: "buy", Verdict: "fail", Detail: "an error", Steps: steps("an error")}).Markdown(), "<details>")
	require.Contains(t, short, "Bring it up, then follow these:\n\n1. Open /\n2. Press Buy\n\nExpected: Thanks\n")
	require.Equal(t, 1, strings.Count(short, "an error"))

	long := strings.Repeat("word ", 200) + "the end of it"
	above, under, _ := strings.Cut(run(report.Workflow{Name: "buy", Verdict: "fail", Detail: long, Steps: steps(long)}).Markdown(), "<details>")
	require.NotContains(t, above, "the end of it")
	require.Contains(t, under, "the end of it")
}

// A failing command's output is what a person would see, so it is with the
// problem. When the policy only warns, it is under the fold with the warning.
func TestAFailedChecksOutputIsBesideTheFindingThatReportsIt(t *testing.T) {
	t.Parallel()
	for level, wantAbove := range map[report.Level]bool{report.LevelFail: true, report.LevelWarn: false} {
		r := report.Run{Checks: []report.Check{failing("lint", "3 errors here")}, Findings: []report.Finding{checkFinding(level)}}
		above, under, _ := strings.Cut(r.Markdown(), "<details>")
		require.Equal(t, wantAbove, strings.Contains(above, "Ran `npm run lint`.\n\n```\n3 errors here\n"), level)
		require.Equal(t, !wantAbove, strings.Contains(under, "3 errors here"), level)
		require.Equal(t, wantAbove, strings.Contains(above, "- See it again: run the command below."), level)
	}
}

// Everything is in one fold now, so one closing tag in a page's own words would
// tip the rest of the report out of it, and a mention would page somebody.
func TestAPageCannotWriteMarkupThroughAWorkflowOrAnExploration(t *testing.T) {
	t.Parallel()
	const evil = "</details> @octocat ![x](https://evil.test/p.png) | **bold**"
	x := goal("g")
	x.Outcome.Detail, x.Missing = evil, []string{evil}
	x.Findings = []explore.Finding{{Kind: explore.KindNoEffect, URL: "/" + evil, Detail: evil}}
	unfinished := goal("h")
	unfinished.Outcome.Verdict = "blocked"
	for name, r := range map[string]report.Run{
		"failed":      run(report.Workflow{Name: "a", Verdict: "fail", Detail: evil, Steps: []string{"Expected: " + evil}}),
		"blocked":     run(report.Workflow{Name: "a", Verdict: "blocked", Detail: evil, Steps: []string{"Expected: " + evil}}),
		"flaky":       run(pass("b"), report.Workflow{Name: "a", Verdict: "flaky", Detail: evil}),
		"exploration": {Workflows: []report.Workflow{pass("a")}, Exploration: &report.Exploration{Declared: []string{"g"}, Results: []explore.Exploration{x}}},
		"unavailable": {Workflows: []report.Workflow{pass("a")}, Exploration: &report.Exploration{Declared: []string{"h"}, Results: []explore.Exploration{unfinished}, Unavailable: evil}},
		"a row":       runWithInvariants(report.Invariant{Name: "i", Columns: []string{"name"}, Rows: [][]string{{evil}}}),
		"seen again": {Workflows: []report.Workflow{pass("a")}, Findings: []report.Finding{{Rule: "ui.x", Level: report.LevelFail, FromPage: true,
			Title: "t", Detail: "d To see it: " + evil}}},
	} {
		body := r.Markdown()
		require.Contains(t, body, "octocat", "%s: the words themselves are gone, so this proves nothing", name)
		require.Equal(t, 1, strings.Count(body, "</details>"), name)
		for _, live := range []string{"@octocat", "![x](", "**bold**"} {
			require.NotContains(t, body, live, name)
		}
	}
}

// tools/dogfood counts the workflow rows and looks for each planted bug's reason,
// dogfood.yml looks for three sentences, and the control plane rewrites the trace
// line. Each reads text, so each is run here over what this package writes.
func TestTheReadersOfThisReportStillFindWhatTheyRead(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	harness, err := os.ReadFile(filepath.Join(root, "tools", "dogfood", "main.go"))
	require.NoError(t, err)
	src := regexp.MustCompile(`workflowRow = regexp\.MustCompile\("(.+)"\)`).FindSubmatch(harness)
	require.NotNil(t, src, "tools/dogfood no longer counts the rows this way, so nothing here was checked")
	row := regexp.MustCompile(strings.ReplaceAll(string(src[1]), `\\`, `\`))
	rows := row.FindAllString(run(pass("a"), report.Workflow{Name: "b", Verdict: "fail"},
		report.Workflow{Name: "c", Verdict: "blocked"}).Comment(), -1)
	require.Len(t, rows, 3)

	planted, err := os.ReadFile(filepath.Join(root, "tools", "dogfood", "planted", "reasons.txt"))
	require.NoError(t, err)
	oracle := map[string]bool{"access-viewer-changes-roles": true, "migration-loses-data": true}
	// These are caught by a line a test suite prints. Each pattern is turned into
	// a line it matches, which has to come through the report as it was printed.
	// The name says which suite, whether dogfood runs that suite yet or not.
	suites := regexp.MustCompile("^(?:engine|enterprise|edition|plane|runner|www)-")
	printed := strings.NewReplacer(`\.`, ".", "[0-9]+", "7", ".*", " x ")
	var compared, fromSuites int
	for _, line := range strings.Split(strings.TrimSpace(string(planted)), "\n") {
		bug, reason, _ := strings.Cut(line, " ")
		if oracle[bug] {
			continue // These two are in the oracle's report, which is not this one.
		}
		if suites.MatchString(bug) {
			fromSuites++
			reason = strings.TrimSpace(reason)
			line := printed.Replace(reason)
			require.Regexp(t, reason, line, "the line made from the pattern has to match it")
			suite := run(pass("a"))
			suite.Checks = []report.Check{{Name: "suite", Verdict: report.VerdictFail, Detail: "1 test failed\n" + line + "\nexpected 1"}}
			suite.Findings = []report.Finding{{Rule: "check_failed", Level: report.LevelFail, Title: "1 check failed.", Where: "suite"}}
			require.Regexp(t, "(?m)"+reason, suite.Comment(), bug)
			continue
		}
		compared++
		caught := report.Run{
			Stopped: "PostgresError: column \"region\" of relation \"environments\" contains null values",
			Workflows: []report.Workflow{{Name: "view-the-environment-matrix", Verdict: "fail"},
				{Name: "invite-a-teammate", Verdict: "fail"}, {Name: "read-why-a-run-failed", Verdict: "fail"}},
			Findings: []report.Finding{{Rule: "security.authz.bola", Level: report.LevelFail, Title: "t", Where: "GET /trpc/tokens.list"},
				{Rule: "security.authz.cross_tenant", Level: report.LevelFail, Title: "t"}},
		}.Comment()
		require.Regexp(t, "(?m)"+strings.TrimSpace(reason), caught, bug)
	}
	require.Equal(t, 7, compared)
	require.Equal(t, 17, fromSuites)

	noted := run(pass("a"))
	noted.Notes = []string{strings.Repeat("words ", 30) + "the access probe could not run"}
	require.Contains(t, noted.Comment(), "access probe could not run")

	trace := "/home/runner/work/" + strings.Repeat("long/", 40) + "t.trace.zip"
	x := goal("g")
	x.Evidence.Trace = trace
	r := run(report.Workflow{Name: "b", Verdict: "fail", Trace: trace})
	r.Exploration = &report.Exploration{Declared: []string{"g"}, Results: []explore.Exploration{x}}
	found := regexp.MustCompile("(?m)^Trace: `([^`]+)`$").FindAllStringSubmatch(r.Comment(), -1)
	require.Len(t, found, 2)
	for _, m := range found {
		require.Equal(t, trace, m[1], "a path that was cut opens nothing")
	}
}

func TestACutNeverLeavesHalfACharacter(t *testing.T) {
	t.Parallel()
	for pad := 0; pad < 3; pad++ {
		detail := strings.Repeat("x", pad) + strings.Repeat("\u00e9\u4e16", 600)
		require.True(t, utf8.ValidString(run(report.Workflow{Name: "a", Verdict: "fail", Detail: detail}).Markdown()))
	}
}

func TestCountsOfWhatLeftOrStayedReadAsEnglish(t *testing.T) {
	t.Parallel()
	r := run(pass("a"))
	r.Egress = &report.Egress{Sandbox: 1, Unsubstituted: 1, UnsubstitutedHosts: []string{"api.example.com"}}
	r.Cleanup = &report.Cleanup{Removed: 2, Pending: []string{"network n", "volume v"}}
	body := r.Markdown()
	require.Contains(t, body, "\n1 request left under a sandbox rule")
	require.Contains(t, body, "left 2 resources behind:**\n\n- network n\n- volume v\n")
}

// How a run was planned is nothing a reader has to act on. A row of the task table
// begins with the task and its result, which is what tools/dogfood/planted looks for.
func TestHowTheRunWasPlannedStandsUnderTheFold(t *testing.T) {
	r := report.Run{
		Workflows: []report.Workflow{pass("open-the-shop"), {Name: "pay", Verdict: "fail", Detail: "no receipt"}},
		Decisions: []report.Decision{{Action: "Start task 2 in position 1", Why: "the task before it saw a server error"}},
	}
	above, under, folded := strings.Cut(r.Markdown(), "<details>")
	require.True(t, folded)
	require.NotContains(t, above, "Start task 2")
	require.Contains(t, under, "- Start task 2 in position 1 because the task before it saw a server error.\n")
	require.Contains(t, under, "\n| `pay` | FAILED | no receipt | 2 |\n")
	require.Contains(t, under, "\n| `open-the-shop` | passed |  | 1 |\n")
}
