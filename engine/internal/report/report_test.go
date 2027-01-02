package report_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func run(workflows ...report.Workflow) report.Run {
	return report.Run{
		Environment: "shop-feature-x-9f0e", URL: "http://127.0.0.1:46000",
		Branch: "feature/x", Commit: "9f0edc1234567", Workflows: workflows,
	}
}

func TestVerdict_AFailureOutranksEverything(t *testing.T) {
	t.Parallel()
	r := run(
		report.Workflow{Name: "a", Verdict: "pass"},
		report.Workflow{Name: "b", Verdict: "blocked"},
		report.Workflow{Name: "c", Verdict: "fail"},
	)
	require.Equal(t, "fail", r.Verdict())
}

func TestVerdict_FlakyOutranksBlocked(t *testing.T) {
	t.Parallel()
	// A flaky workflow is a real signal about the application; a blocked one
	// is a signal about us, and burying the first under the second is how the
	// comment stops being useful.
	r := run(
		report.Workflow{Name: "a", Verdict: "blocked"},
		report.Workflow{Name: "b", Verdict: "flaky"},
	)
	require.Equal(t, "flaky", r.Verdict())
}

func TestVerdict_NothingRanIsBlocked(t *testing.T) {
	t.Parallel()
	require.Equal(t, "blocked", run().Verdict())
	require.Equal(t, "Nothing ran.", run().Headline())
}

func TestMarkdown_FailuresComeFirst(t *testing.T) {
	t.Parallel()
	// Somebody scrolling to find the failure is the same as somebody not
	// seeing it.
	body := run(
		report.Workflow{Name: "passing", Verdict: "pass"},
		report.Workflow{Name: "blocked-one", Verdict: "blocked", Detail: "no fixture"},
		report.Workflow{Name: "broken", Verdict: "fail", Detail: "still the free plan"},
	).Markdown()

	require.Less(t, strings.Index(body, "`broken`"), strings.Index(body, "`blocked-one`"))
	require.Less(t, strings.Index(body, "`blocked-one`"), strings.Index(body, "`passing`"))
	require.Contains(t, body, "1 task failed.")
}

func TestMarkdown_ABlockedRunSaysItDoesNotCount(t *testing.T) {
	t.Parallel()
	// A comment that reads as a wall of red on a pull request that is fine is
	// a comment people mute, and a muted comment is a check everybody believes
	// is running.
	body := run(report.Workflow{Name: "a", Verdict: "blocked", Detail: "the browser closed"}).Markdown()
	require.Contains(t, body, "Nothing here counts against the change.")
	require.Contains(t, body, "not counted against this change")
}

func TestMarkdown_AFailuresStepsAreAboveTheFoldAndAPassHasNone(t *testing.T) {
	t.Parallel()
	body := run(
		report.Workflow{Name: "passing", Verdict: "pass", Steps: []string{"1. do a thing"}},
		report.Workflow{Name: "broken", Verdict: "fail", Steps: []string{"1. open /", "2. press Buy"},
			Trace: "/tmp/broken.trace.zip"},
	).Markdown()

	above, _, folded := strings.Cut(body, "<details>")
	require.True(t, folded)
	require.Contains(t, above, "**Task `broken` failed.**")
	require.Contains(t, above, "1. open /\n2. press Buy\n")
	require.Contains(t, above, "/tmp/broken.trace.zip")
	require.NotContains(t, body, "do a thing", "a passing workflow needs no reproduction steps")
}

func TestMarkdown_ATableCellStaysACell(t *testing.T) {
	t.Parallel()
	// A detail with a newline or a pipe in it breaks the table, and a broken
	// table is unreadable rather than merely ugly.
	body := run(report.Workflow{
		Name: "broken", Verdict: "fail",
		Detail: "line one\nline two | with a pipe",
	}).Markdown()

	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "| `broken`") {
			require.Equal(t, 4, strings.Count(line, "|")-strings.Count(line, "\\|"),
				"the row has exactly the cells it should: %s", line)
			require.Contains(t, line, "line one line two")
		}
	}
}

// The engine's half of a contract the runner writes against.
//
// oneLine caps a workflow row at 120 characters, so a detail that names the
// thing at fault after that names it to nobody: the full text survives only on
// the Got line inside the folded details block. The runner leads its detail
// with the quoted expectation for exactly that reason, and
// runner/test/execute.test.ts holds the other half.
//
// This pins the number. A cap that moved would leave the runner writing against
// a width that no longer exists, and nothing else in either tree would notice:
// the row would still render, the build would still pass, and the sentence
// would quietly stop arriving. The long name is the case that matters, because
// a cap that keeps a short name and eats a long one is a diagnostic that works
// in the test and fails on the report somebody actually gets.
func TestMarkdown_ACellCapKeepsALeadingQuotedName(t *testing.T) {
	t.Parallel()
	const name = `"is it not that this was as it was before and was it not that this is as it is"`
	body := run(report.Workflow{
		Name: "read-own-orders", Verdict: "unverified",
		Detail: name + " could never match any page, so this workflow can neither pass nor fail. " +
			"It carries no word this can look for. Quote a string to require it exactly, or write " +
			"words of three letters or more. Nothing on this page moves the workflow forward.",
	}).Markdown()

	var row string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "| `read-own-orders`") {
			row = line
		}
	}
	require.NotEmpty(t, row, "the workflow row is missing entirely")
	require.Contains(t, row, name,
		"the cell cap ate the expectation the detail exists to name: %s", row)
	// And the cap is still doing its job, so this is not passing because the
	// cell stopped truncating at all.
	require.Contains(t, row, "…", "the cell no longer truncates, so this proves nothing: %s", row)
}

func TestMarkdown_ReportsUnverifiedMasking(t *testing.T) {
	t.Parallel()
	r := run(report.Workflow{Name: "a", Verdict: "pass"})
	r.Verification = &report.Verification{
		Clean: false, Findings: []string{"public.customers.email holds email."},
	}
	body := r.Markdown()
	require.Contains(t, body, "**The app copy's database did not pass the scan.**")
	require.Contains(t, body, "customers.email")
}

func TestMarkdown_NamesRefusedHostsNothingMentions(t *testing.T) {
	t.Parallel()
	// Usually a dependency somebody added without noticing, which is the one
	// line in the whole comment that teaches somebody something.
	r := run(report.Workflow{Name: "a", Verdict: "pass"})
	r.Egress = &report.Egress{Allowed: 12, Refused: 3, Surprises: []string{"api.newthing.com"}}
	body := r.Markdown()
	require.Contains(t, body, "api.newthing.com")
	require.Contains(t, body, "add a rule")
}

func TestComment_CarriesAMarkerSoAnUpdateReplacesIt(t *testing.T) {
	t.Parallel()
	// A check that adds a comment per push turns a pull request with twelve
	// pushes into one with twelve comments, and the twelfth is the only one
	// that is true.
	body := run(report.Workflow{Name: "a", Verdict: "pass"}).Comment()
	require.True(t, strings.HasPrefix(body, report.Marker))
}

func TestMarkdown_DocsLinkCanPointAtASelfHostedCopy(t *testing.T) {
	t.Parallel()
	r := run(report.Workflow{Name: "a", Verdict: "blocked"})
	r.DocsBase = "https://docs.internal.example"
	require.Contains(t, r.Markdown(), "https://docs.internal.example/concepts/verdicts")
	require.NotContains(t, r.Markdown(), "antifailure.dev")
}

func TestMarkdown_FooterCarriesWhatWasTested(t *testing.T) {
	t.Parallel()
	r := run(report.Workflow{Name: "a", Verdict: "pass"})
	r.Duration, r.Golden = "2m14s", "gv_20260826"
	body := r.Markdown()
	require.Contains(t, body, "feature/x")
	require.Contains(t, body, "`9f0edc1`", "the commit is short, the way everybody writes it")
	require.Contains(t, body, "2m14s")
	require.Contains(t, body, "gv_20260826")
}

// The masking section renders when something fills it in.
//
// It could not, before. Run.Verification was rendered here and assigned by
// nothing outside a test, so the section that tells a reviewer the data was
// proved masked was unreachable in a real comment. That is the product's
// central promise, and it was a field nobody filled in.
func TestMarkdown_ReportsVerifiedMasking(t *testing.T) {
	r := run(report.Workflow{Name: "sign in", Verdict: "pass"})
	r.Verification = &report.Verification{Clean: true, Columns: 84, RowsSampled: 2620}
	md := r.Markdown()
	require.Contains(t, md, "The app copy's database passed the scan")
	require.Contains(t, md, "84 columns")
	require.Contains(t, md, "2620 rows")
}

// The insights section says what the database noticed.
func TestMarkdown_ReportsWhatTheDatabaseNoticed(t *testing.T) {
	r := run(report.Workflow{Name: "sign in", Verdict: "pass"})
	r.Insights = &report.Insights{
		Sequential: []report.Scan{{Table: "audit_entries", Scans: 12, Rows: 41000}},
		Slowest:    "select * from environments", SlowestMs: 412,
		Unused: []string{"events.events_env_idx"},
	}
	md := r.Markdown()
	require.Contains(t, md, "audit_entries")
	require.Contains(t, md, "41000 rows")
	require.Contains(t, md, "412ms")
	require.Contains(t, md, "1 indexes nothing read")
}

// Looked and found nothing is not the same as could not look.
//
// Both are four words on a pull request and only one of them is evidence. A
// section that reports a clean bill of health because the extension was not
// installed is the worst possible answer, because it is the one somebody
// trusts.
func TestMarkdown_SaysWhenInsightsCouldNotLook(t *testing.T) {
	r := run(report.Workflow{Name: "sign in", Verdict: "pass"})
	r.Insights = &report.Insights{Missing: []string{"pg_stat_statements is not installed"}}
	md := r.Markdown()
	require.Contains(t, md, "could not look")
	require.Contains(t, md, report.AsText("pg_stat_statements is not installed"))
	require.NotContains(t, md, "no table read end to end")

	clean := run(report.Workflow{Name: "sign in", Verdict: "pass"})
	clean.Insights = &report.Insights{}
	require.Contains(t, clean.Markdown(), "no table read end to end")
}

// The comment is the only part of this most people see, so what it says when
// the workflows pass and the data is broken is the thing to get right.
func TestACleanRunOfWorkflowsWithBrokenDataDoesNotReadAsAPass(t *testing.T) {
	run := report.Run{
		Environment: "pr-42",
		Workflows: []report.Workflow{
			{Name: "checkout", Verdict: "pass"},
			{Name: "signup", Verdict: "pass"},
		},
		Invariants: []report.Invariant{
			{
				Name:        "no-orphan-orders",
				Description: "Every order belongs to a user that exists.",
				Columns:     []string{"order_id", "user_id"},
				Rows:        [][]string{{"900", "4242"}, {"901", "4243"}},
			},
		},
	}

	require.Equal(t, "fail", run.Verdict(),
		"a violated invariant fails the run even when every workflow passed")
	require.Equal(t, "Every task passed and 1 data rule did not hold.", run.Headline())

	md := run.Markdown()
	require.Contains(t, md, "**Data rule `no-orphan-orders` does not hold.**")
	require.Contains(t, md, "Every order belongs to a user that exists.")
	// The rows are the diagnosis, so they are in the comment rather than
	// behind an instruction to go and run the query.
	require.Contains(t, md, "| order_id | user_id |")
	require.Contains(t, md, "| 900 | 4242 |")
	require.Contains(t, md, "| 901 | 4243 |")
	require.NotContains(t, md, "All 2 tasks passed")
}

func TestAnInvariantThatHeldCostsTheReaderOneLine(t *testing.T) {
	run := report.Run{
		Workflows:  []report.Workflow{{Name: "checkout", Verdict: "pass"}},
		Invariants: []report.Invariant{{Name: "no-orphan-orders", Held: true}},
	}
	require.Equal(t, "pass", run.Verdict())
	require.Equal(t, "All 1 tasks passed, and 1 data rule held.", run.Headline())
	require.Contains(t, run.Markdown(), "Data rules: 1 data rule held.")
}

// An invariant that could not be asked is ours, not the change's, and the
// comment has to say so or an incomplete environment reads as broken data.
func TestAnInvariantThatCouldNotBeCheckedIsNotHeldAgainstTheChange(t *testing.T) {
	run := report.Run{
		Workflows: []report.Workflow{{Name: "checkout", Verdict: "pass"}},
		Invariants: []report.Invariant{
			{Name: "no-orphan-orders", Error: "AF-AGT-010 Data rule no-orphan-orders did not finish within 30s."},
		},
	}
	require.Equal(t, "blocked", run.Verdict(), "an invariant that could not be checked blocks the run; it never reads as a pass")
	require.Zero(t, run.InvariantsViolated())

	md := run.Markdown()
	require.Contains(t, md, "could not be checked")
	require.Contains(t, md, "The policy.unevaluated setting in antifailure.yaml decides whether this fails the check.")
	require.NotContains(t, md, "does not hold")
}

func TestMoreRowsThanKeptIsSaidRatherThanImplied(t *testing.T) {
	run := report.Run{
		Workflows: []report.Workflow{{Name: "checkout", Verdict: "pass"}},
		Invariants: []report.Invariant{{
			Name:    "no-orphan-orders",
			Columns: []string{"order_id"},
			Rows:    [][]string{{"1"}, {"2"}},
			More:    true,
		}},
	}
	require.Contains(t, run.Markdown(), "More rows than these.")
}

// A run on a drafted manifest says so before anything else, because every
// line under the headline describes a configuration nobody wrote.
func TestMarkdown_ADraftedManifestIsSaidRightUnderTheHeadline(t *testing.T) {
	t.Parallel()
	r := run(report.Workflow{Name: "sign-up", Verdict: "pass"})
	r.Drafted = true
	body := r.Markdown()

	require.Contains(t, body, report.DraftedSentence)
	headline := strings.Index(body, "### Antifailure:")
	sentence := strings.Index(body, report.DraftedSentence)
	table := strings.Index(body, "| Task |")
	require.Less(t, headline, sentence)
	require.Less(t, sentence, table, "the sentence has to come before the table, not after it")
	require.Contains(t, report.DraftedSentence, "`af init`", "the one command that changes it")

	require.NotContains(t, run().Markdown(), "drafted",
		"a run on a committed manifest must not be described as drafted")
}

// A drafted manifest whose workflows reached no verdict verified nothing, and
// the headline must not read as though the runner was at fault.
func TestHeadline_ADraftedRunThatVerifiedNothingSaysSo(t *testing.T) {
	t.Parallel()
	r := run(report.Workflow{Name: "sign-up", Verdict: "unverified"})
	r.Drafted = true
	require.Equal(t, "Nothing was verified. The tasks were drafted, not written for this app.", r.Headline())

	blocked := run(report.Workflow{Name: "sign-up", Verdict: "blocked"})
	blocked.Drafted = true
	require.Contains(t, blocked.Headline(), "Nothing was verified")

	passed := run(report.Workflow{Name: "sign-up", Verdict: "pass"})
	passed.Drafted = true
	require.Equal(t, "All 1 tasks passed.", passed.Headline(),
		"a verdict is a verdict whichever manifest asked for it")

	require.Equal(t, "Nothing ran.", (&report.Run{Drafted: true}).Headline(),
		"with no workflows at all the ordinary headline already says nothing ran")
}

// An empty database is said before the workflow table. A workflow that
// passed against no rows has not passed against production's shape, and a
// reader who takes the table first takes away the wrong thing.
func TestMarkdown_AnEmptySourceIsSaidBeforeTheWorkflowTable(t *testing.T) {
	t.Parallel()
	r := run(report.Workflow{Name: "checkout", Verdict: "pass"})
	r.EmptySource = true
	body := r.Markdown()

	require.Contains(t, body, report.EmptySourceSentence)
	require.Less(t, strings.Index(body, report.EmptySourceSentence), strings.Index(body, "| Task |"))
	for _, way := range []string{"`database.seed`", "`database.source_url_env: PRODUCTION_DATABASE_URL`", "`af golden pull`", "`database.golden.storage`"} {
		require.Contains(t, report.EmptySourceSentence, way, "production is one of three ways to get rows")
	}
	require.NotContains(t, run().Markdown(), "empty database")
}

// The JSON a control plane reads carries both facts under the names it
// expects, and false is written rather than omitted so an absent key cannot
// be read as false by accident.
func TestJSON_CarriesDraftedAndEmptySource(t *testing.T) {
	t.Parallel()
	body, err := json.Marshal(report.Run{Drafted: true, EmptySource: true})
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(body, &decoded))
	require.Equal(t, true, decoded["drafted"])
	require.Equal(t, true, decoded["empty_source"])

	body, err = json.Marshal(report.Run{})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(body, &decoded))
	require.Equal(t, false, decoded["drafted"])
	require.Equal(t, false, decoded["empty_source"])
}

// The runner calls an exploration a pass when it finished. A goal is a sentence, and a
// page can answer it in other words, so a goal nobody saw does not block a change.
func TestAnExplorationThatFinishedIsCompleteWhetherOrNotItsGoalWasSeen(t *testing.T) {
	x := explore.Exploration{Name: "receipt", Goal: "expected receipt", Visited: []string{"/done"}}
	x.Evidence.Trace = "trace"
	x.Outcome.Verdict = report.VerdictPass
	r := report.Exploration{Declared: []string{x.Name}, Results: []explore.Exploration{x}}
	run := &report.Run{Exploration: &r, Workflows: []report.Workflow{{Name: "other", Verdict: report.VerdictPass}}}
	require.Equal(t, report.VerdictPass, run.Verdict())
	require.False(t, r.Incomplete())
	require.True(t, r.GoalsUnseen())
	r.Results[0].Reached = true
	require.False(t, r.GoalsUnseen())
	require.False(t, r.Incomplete())
	r.Results[0].Reached = false
	r.Results[0].Evidence.Trace = ""
	require.True(t, r.Incomplete(), "a goal without a trace is not proved to have run")
	require.False(t, r.GoalsUnseen())
	require.Equal(t, report.VerdictBlocked, run.Verdict())
}
