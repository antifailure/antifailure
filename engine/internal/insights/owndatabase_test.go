package insights_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

// pg_stat_statements is one view for the whole server, and a server holds more
// databases than the one being measured: the pgurl provider makes every golden
// and every branch a database on one host server, so the rehearsal branch, a
// baseline twin and another pull request's environment sit beside this one.
// Copies of one golden share its OIDs, so they share each statement's queryid
// too, and a statement the neighbour ran forty times came back as a second row
// with this database's own queryid on it.
func TestCollect_CountsOnlyWhatItsOwnDatabaseRan(t *testing.T) {
	db, done := requireDatabase(t, "insightsowndb")
	defer done()
	neighbour, doneNeighbour := requireDatabase(t, "insightsneighbour")
	defer doneNeighbour()
	ctx := context.Background()

	if _, err := db.conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"); err != nil {
		t.Skipf("skipped: pg_stat_statements is not available here: %v", err)
	}
	if _, err := db.conn.Exec(ctx, "SELECT pg_stat_statements_reset()"); err != nil {
		t.Skipf("skipped: pg_stat_statements is present but not tracking: %v", err)
	}

	const shared = "SELECT id FROM orders WHERE user_id = $1 LIMIT 1"
	for i := 0; i < 4; i++ {
		var id int64
		require.NoError(t, db.conn.QueryRow(ctx, shared, i+1).Scan(&id))
	}
	for i := 0; i < 40; i++ {
		var id int64
		require.NoError(t, neighbour.conn.QueryRow(ctx, shared, i+1).Scan(&id))
		var n int64
		require.NoError(t, neighbour.conn.QueryRow(ctx,
			"SELECT count(*) FROM users WHERE email LIKE $1", "user%").Scan(&n))
	}

	// Asked of the view directly, so a server that records nothing skips here
	// and a Collect that drops this database's own rows still fails below.
	var recorded int64
	require.NoError(t, db.conn.QueryRow(ctx,
		"SELECT count(*) FROM pg_stat_statements WHERE query LIKE 'SELECT id FROM orders WHERE user_id%'").
		Scan(&recorded))
	if recorded == 0 {
		t.Skip("skipped: this server records no statements, so there is nothing to compare")
	}

	// A limit far above what either database ran, so nothing is left out by
	// the cut and every row the view returns is in the report.
	r, err := insights.Collect(ctx, db.conn, 500)
	require.NoError(t, err)

	var own []insights.Query
	for _, q := range r.Queries {
		require.NotContains(t, q.Text, "email LIKE",
			"a statement only the neighbouring database ran is in this database's report")
		if strings.Contains(q.Text, "FROM orders WHERE user_id") {
			own = append(own, q)
		}
	}
	require.Len(t, own, 1, "the neighbour's row for the same statement is in this database's report: %+v", own)
	require.Equal(t, int64(4), own[0].Calls, "the calls are this database's own")
}
