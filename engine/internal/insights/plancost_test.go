package insights_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func costFinding(factor, before, after float64) []insights.PlanFinding {
	return insights.DiffPlans(
		[]insights.Plan{{Statement: "SELECT 1", Cost: before}},
		[]insights.Plan{{Statement: "SELECT 1", Cost: after}},
		insights.PlanOptions{CostFactor: factor})
}

// A report said that an estimate went "from 0 to 0, a factor of 2.0". The two
// numbers have to show the growth that the sentence claims.
func TestDiffPlans_ACostIsPrintedSoThatItsGrowthCanBeSeen(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		factor, before, after float64
		want                  string
	}{
		{1.5, 0.15, 0.3, "went from 0.15 to 0.30, a factor of 2.0."},
		{1.5, 8.31, 25, "went from 8.31 to 25.00, a factor of 3.0."},
		{1.5, 120.4, 1500.6, "went from 120.40 to 1500.60, a factor of 12.5."},
		{1, 1234.1, 1234.3, "went from 1234.10 to 1234.30, "},
	} {
		found := costFinding(c.factor, c.before, c.after)
		require.Len(t, found, 1)
		require.Contains(t, found[0].Detail, c.want)
	}
}

// Postgres gives a cost with two decimals, so a small one can seem to have grown by
// half when nothing did.
func TestDiffPlans_AGrowthThatRoundingCanMakeIsNotReported(t *testing.T) {
	t.Parallel()
	for _, c := range [][3]float64{{1.5, 0.01, 0.02}, {1.5, 0.02, 0.03}, {1.5, 0.03, 0.05}, {1, 120.4, 120.4}} {
		require.Empty(t, costFinding(c[0], c[1], c[2]), "%v", c)
	}
	for _, c := range [][3]float64{{1.5, 0.01, 0.03}, {1.5, 0.03, 0.06}, {1.5, 100, 150.1}} {
		require.Len(t, costFinding(c[0], c[1], c[2]), 1, "%v", c)
	}
}
