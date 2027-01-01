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

// Two copies of one database, as the change and the base branch have them. Each
// makes a table of its own first, as a migration does, so the same query has another
// queryid on each side.
func TestReadCounts_ALoopIsSeenBetweenTwoCopies(t *testing.T) {
	const attempts = 10
	for attempt := 1; attempt <= attempts; attempt++ {
		if countTwoCopies(t, attempt) {
			return
		}
		t.Logf("attempt %d: another test reset pg_stat_statements while this one counted", attempt)
	}
	t.Fatalf("pg_stat_statements was reset by another test during each of %d attempts", attempts)
}

func countTwoCopies(t *testing.T, attempt int) bool {
	t.Helper()
	ctx := context.Background()
	run := func(conn *pgx.Conn, times int) {
		for i := range times {
			var n int
			require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM carts WHERE id = $1", i).Scan(&n))
		}
	}
	start := time.Now()
	count := func(name, extra string, times int) (insights.Work, error) {
		db, done := requireDatabase(t, fmt.Sprintf("%s%d", name, attempt))
		defer done()
		_, err := db.conn.Exec(ctx, extra+"CREATE TABLE carts (id int)")
		require.NoError(t, err)
		// Before the count begins, as the masking scan is.
		run(db.conn, 70)
		before, err := insights.ReadCounts(ctx, db.conn, start)
		require.NoError(t, err)
		run(db.conn, times)
		var one int
		require.NoError(t, db.conn.QueryRow(ctx, "SELECT count(*) FROM users WHERE id = $1", 1).Scan(&one))
		after, err := insights.ReadCounts(ctx, db.conn, start.Add(time.Minute))
		require.NoError(t, err)
		return after.Since(before)
	}
	base, err := count("besidebase", "", 4)
	if err != nil {
		return false
	}
	same, err := count("besidesame", "CREATE TABLE extra (id int);", 4)
	if err != nil {
		return false
	}
	loop, err := count("besideloop", "CREATE TABLE extra (id int);", 60)
	if err != nil {
		return false
	}
	if len(base.Statements) == 0 {
		t.Skip("skipped: this server records no statements, so there is nothing to compare")
	}
	require.True(t, same.MoreThan(base, 1.5).Empty(), "the same steps on a copy with other table ids")
	d := loop.MoreThan(base, 1.5)
	require.Empty(t, d.NewQueries)
	require.Len(t, d.Busier, 1)
	require.True(t, strings.Contains(d.Busier[0].Text, "FROM carts"))
	require.Equal(t, 4.0, d.Busier[0].Before)
	require.Equal(t, 60.0, d.Busier[0].After)
	return true
}

// A copy that nobody asked anything yet has no count that could go down.
func TestReadCounts_ForgottenWhileACopyWasNew(t *testing.T) {
	ctx := context.Background()
	db, done := requireDatabase(t, "besideforgot")
	defer done()
	_, err := db.conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements")
	require.NoError(t, err)
	if _, err := db.conn.Exec(ctx, "SELECT stats_reset FROM pg_stat_statements_info"); err != nil {
		t.Skipf("skipped: this server does not say when it forgot its counts: %v", err)
	}
	_, err = db.conn.Exec(ctx, "SELECT pg_stat_statements_reset()")
	require.NoError(t, err)
	before, err := insights.ReadCounts(ctx, db.conn, time.Now())
	require.NoError(t, err)
	_, err = db.conn.Exec(ctx, "SELECT id FROM users WHERE id = $1", 1)
	require.NoError(t, err)
	_, err = db.conn.Exec(ctx, "SELECT pg_stat_statements_reset()")
	require.NoError(t, err)
	after, err := insights.ReadCounts(ctx, db.conn, time.Now())
	require.NoError(t, err)
	_, err = after.Since(before)
	require.ErrorContains(t, err, "dropped some of its query counts")
}

// The condition of a query changes. Once it can no longer use the index, and once it
// can, and Postgres itself says how much was read.
func TestReadCounts_AQueryThatLostItsIndex(t *testing.T) {
	ctx := context.Background()
	const by = "SELECT pad FROM mails WHERE email = $1"
	copyOf := func(name, query string, also ...string) (insights.Work, error) {
		db, done := requireDatabase(t, name)
		defer done()
		for _, sql := range append([]string{
			"CREATE TABLE mails (id serial, email text, pad text) WITH (autovacuum_enabled = off)",
			"INSERT INTO mails (email, pad) SELECT 'u' || i || '@shop', repeat('x', 100) FROM generate_series(1, 20000) i",
			"CREATE INDEX ON mails (email)", "ANALYZE mails"}, also...) {
			_, err := db.conn.Exec(ctx, sql)
			require.NoError(t, err)
		}
		before, err := insights.ReadCounts(ctx, db.conn, time.Now())
		require.NoError(t, err)
		for i := range 5 {
			_, err := db.conn.Exec(ctx, query, fmt.Sprintf("u%d@shop", i+1))
			require.NoError(t, err)
		}
		after, err := insights.ReadCounts(ctx, db.conn, time.Now())
		require.NoError(t, err)
		return after.Since(before)
	}
	try := func(attempt int) bool {
		base, err := copyOf(fmt.Sprintf("indexbase%d", attempt), by)
		if err != nil {
			return false
		}
		if len(base.Statements) == 0 {
			t.Skip("skipped: this server records no statements, so there is nothing to compare")
		}
		for name, c := range map[string]struct {
			query string
			also  []string
			found int
		}{
			"lost":     {"SELECT pad FROM mails WHERE lower(email) = $1", nil, 1},
			"dropped":  {by, []string{"DROP INDEX mails_email_idx"}, 1},
			"reworded": {"SELECT pad FROM mails WHERE id > 0 AND $1 = email", nil, 0},
			"analyzed": {"SELECT pad FROM mails WHERE lower(email) = $1", []string{"ANALYZE mails"}, 0},
			"larger": {"SELECT pad FROM mails WHERE lower(email) = $1",
				[]string{"INSERT INTO mails (email, pad) SELECT 'v' || i, repeat('x', 100) FROM generate_series(1, 20000) i"}, 0},
		} {
			now, err := copyOf(fmt.Sprintf("index%s%d", name, attempt), c.query, c.also...)
			if err != nil {
				return false
			}
			d := now.MoreThan(base, 1.5)
			require.Len(t, d.Heavier, c.found, "%s: %+v", name, now.Statements)
			require.Empty(t, d.NewQueries, name)
			require.Empty(t, d.Busier, name)
			if c.found == 1 {
				t.Logf("%s: %.0f blocks and then %.0f", name, d.Heavier[0].Before, d.Heavier[0].After)
				require.Less(t, d.Heavier[0].Before, 10.0)
				require.Greater(t, d.Heavier[0].After, 300.0)
			}
		}
		return true
	}
	for attempt := 1; attempt <= 10; attempt++ {
		if try(attempt) {
			return
		}
	}
	t.Fatal("pg_stat_statements was reset by another test during each of 10 attempts")
}
