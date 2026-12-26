package insights_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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
//
// The test never resets the view. `go test ./...` runs other packages against
// the same server at the same time, and the sqlload fixture resets the whole
// view for every database it makes, so a reset here would zero their counts
// and theirs would zero ours. It does not need one either: both databases are
// new, so no row in the view carries their dbid until this test runs a
// statement. What it cannot stop is somebody else's reset landing while it
// measures, so it reads the view's reset time around each attempt and measures
// again on fresh databases when that time moved.
func TestCollect_CountsOnlyWhatItsOwnDatabaseRan(t *testing.T) {
	const attempts = 10
	for attempt := 1; attempt <= attempts; attempt++ {
		if measureOwnDatabase(t, attempt) {
			return
		}
		t.Logf("attempt %d: another test reset pg_stat_statements while this one measured; measuring again", attempt)
	}
	t.Fatalf("pg_stat_statements was reset by another test during each of %d attempts", attempts)
}

// measureOwnDatabase runs one attempt on two fresh databases. It returns false
// when the view was reset while it measured, which says nothing about Collect,
// and asserts on everything else.
func measureOwnDatabase(t *testing.T, attempt int) bool {
	t.Helper()
	db, done := requireDatabase(t, fmt.Sprintf("insightsowndb%d", attempt))
	defer done()
	neighbour, doneNeighbour := requireDatabase(t, fmt.Sprintf("insightsneighbour%d", attempt))
	defer doneNeighbour()
	ctx := context.Background()

	if _, err := db.conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"); err != nil {
		t.Skipf("skipped: pg_stat_statements is not available here: %v", err)
	}
	before := statementsResetAt(t, db.conn)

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

	// A limit far above what either database ran, so nothing is left out by
	// the cut and every row the view returns is in the report.
	r, err := insights.Collect(ctx, db.conn, 500)
	require.NoError(t, err)

	if !statementsResetAt(t, db.conn).Equal(before) {
		return false
	}
	if recorded == 0 {
		t.Skip("skipped: this server records no statements, so there is nothing to compare")
	}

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
	return true
}

// statementsResetAt is when the whole view was last reset, from the
// pg_stat_statements_info view that Postgres 14 added. A server without it
// cannot say whether a reset landed mid-measurement, so the test skips there.
func statementsResetAt(t *testing.T, conn *pgx.Conn) time.Time {
	t.Helper()
	var at time.Time
	if err := conn.QueryRow(context.Background(),
		"SELECT stats_reset FROM pg_stat_statements_info").Scan(&at); err != nil {
		t.Skipf("skipped: pg_stat_statements_info is not readable here: %v", err)
	}
	return at
}
