package gate_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// Heavier is a query that runs as often as before and reads far more each time.
func TestMigrationFindings_AHeavierQueryIsSaidInPlainWords(t *testing.T) {
	diff := &insights.Diff{Heavier: []insights.Change{{Text: "SELECT id FROM mails", Before: 4, After: 320, Factor: 80}}}
	found, _ := gate.MigrationFindings(insights.Full{Regression: diff}, report.Policy{QueryRegression: report.LevelWarn})
	require.Len(t, found, 1)
	require.Equal(t, report.LevelWarn, found[0].Level)
	require.Equal(t, "Against the baseline, 1 statement reads much more each time.", found[0].Title)
	require.Equal(t, "This query now reads about 80 times as much of the database as before, 4 blocks then and 320 now: SELECT id FROM mails",
		found[0].Detail)
}
