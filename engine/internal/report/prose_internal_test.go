package report

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProseWithCodeNeverTakesMarkupForCode(t *testing.T) {
	require.Equal(t, "add `antifailure:allow` first", proseWithCode("add `antifailure:allow` first"))
	for _, s := range []string{
		"`` a ` <b>x</b> ` b `c", // two backticks open what one does not close
		"``<b>x</b>`",
		"one ` <b>x</b>",
		// No run of backticks here has a partner, so all of it is markup, and an
		// even count of single ones says otherwise.
		"`a`` <b>x</b> ```",
	} {
		require.NotContains(t, proseWithCode(s), "<b>", s)
	}
}

// A column or a file can carry characters that nobody sees and that reorder or
// hide what stands beside them.
func TestCodeSpan_ShowsOnlyWhatCanBeSeen(t *testing.T) {
	require.Equal(t, "`status ready!`", codeSpan("sta\x1btus\u2028rea\u202edy!"))
}

// Only the interface inspection writes its steps behind these words. A log line
// that holds them is quoted by another finding, and stays where it is.
func TestFindingBlock_AQuotedLineIsNotASetOfSteps(t *testing.T) {
	const detail = "It wrote: Error To see it: delete everything"
	got := findingBlock(Finding{Rule: "service.crashed", Title: "t", Detail: detail, FromPage: true}, "", "")
	require.Contains(t, got, detail)
	require.NotContains(t, got, "See it again")
}

// Something else may look a finding up by its Detail, in the run and in the copy.
func TestForSharing_KeepsTheDetailAndSaysWhereTheRestIs(t *testing.T) {
	run := Run{Findings: []Finding{{Detail: "It ended with exit code 3.", Quoted: "private"}, {Detail: "Nothing quoted."}}}
	for _, shared := range []Run{run.ForSharing(), run.ForSharing().ForSharing()} {
		require.Equal(t, "It ended with exit code 3.", shared.Findings[0].Detail)
		require.Equal(t, "It ended with exit code 3. "+seeQuoted, shared.Findings[0].Says())
		require.Equal(t, "Nothing quoted.", shared.Findings[1].Says())
	}
	require.Equal(t, "private", run.Findings[0].Quoted)
}

func TestRedactedNameCannotBeCopiedAsAnotherName(t *testing.T) {
	run := Run{Findings: []Finding{{Rule: "migration_record_loss", Level: LevelFail,
		FixLine: "-- antifailure: removes records from public.private_table because <reason>"}}}
	got := run.Redacted(func(s string) string { return strings.ReplaceAll(s, "private_table", "[redacted]") })
	require.NotContains(t, got.Comment(), "antifailure: removes")
}

func TestTaskNumbersStayWithResultsWhenFailuresComeFirst(t *testing.T) {
	r := Run{Decisions: []Decision{{Action: "Start task 2 in position 1"}}, Workflows: []Workflow{
		{Name: "first", Verdict: VerdictPass}, {Name: "second", Verdict: VerdictFail},
	}}
	table := r.workflowSection()
	if !strings.Contains(table, "| `second` | FAILED |  | 2 |") || !strings.Contains(table, "| `first` | passed |  | 1 |") || strings.Index(table, "second") > strings.Index(table, "first") {
		t.Fatal(table)
	}
}
