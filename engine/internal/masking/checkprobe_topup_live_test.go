package masking_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// topUpEventsDDL is a synthetic analytics_events table with the CHECK of the
// setup fixture. Every name in it is invented.
const topUpEventsDDL = `
CREATE TABLE analytics_events (
  id bigint PRIMARY KEY,
  name text NOT NULL CHECK (name ~ '^\$?[a-z][a-z0-9_.:-]{0,79}$'),
  props jsonb NOT NULL DEFAULT '{}'
);
INSERT INTO analytics_events (id, name, props) VALUES
  (1, 'page_view', '{}'),
  (2, 'signup_done', '{}'),
  (3, '$pageview', '{}'),
  (4, 'checkout_started', '{}'),
  (5, 'button_click', '{}');`

// topUpEventsWinner is the transform the CHECK implies for analytics_events.name.
const topUpEventsWinner = `matches:^\$?[a-z][a-z0-9_.:-]{0,79}$`

// TestTopUp_AnalyticsEventNameWinnerIsStableAcrossProbeKeys runs the probe 40
// times, each with a fresh RuleSet and so a fresh probe key. Five real rows
// used to let some keys pick free_text; the top up must make every run pick
// the matches: transform.
func TestTopUp_AnalyticsEventNameWinnerIsStableAcrossProbeKeys(t *testing.T) {
	conn, done := openLiveDatabase(t, topUpEventsDDL)
	defer done()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	const runs = 40
	winners := map[string]int{}
	for i := 0; i < runs; i++ {
		rs, err := masking.NewRuleSet(nil)
		require.NoError(t, err)
		assignments := rs.Probing(masking.NewPostgresProber(conn)).Assign(tables)
		found := false
		for _, a := range assignments {
			if a.Table.Name == "analytics_events" && a.Column.Name == "name" {
				winners[a.Transform]++
				found = true
			}
		}
		require.True(t, found, "analytics_events.name should be assigned")
	}
	require.Equal(t, map[string]int{topUpEventsWinner: runs}, winners,
		"every one of the %d fresh probe keys should choose the CHECK's matches: transform", runs)
}
