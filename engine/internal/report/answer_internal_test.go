package report

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAnswer_EveryGapThatStopsAYesHasASentence(t *testing.T) {
	t.Parallel()
	for kind, rule := range gapRules {
		require.Equal(t, !rule.expected, gapSays[kind] != "", string(kind))
	}
	require.Len(t, gapSays, 16)
}
