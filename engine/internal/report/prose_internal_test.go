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
