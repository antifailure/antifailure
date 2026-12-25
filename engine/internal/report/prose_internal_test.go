package report

import (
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
	got := findingBlock(Finding{Rule: "service.crashed", Title: "t", Detail: detail, FromPage: true}, "")
	require.Contains(t, got, detail)
	require.NotContains(t, got, "See it again")
}
