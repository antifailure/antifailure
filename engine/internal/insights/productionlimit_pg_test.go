package insights_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

func onDatabase(ms int64) *verify.ProductionLimits {
	longer := false
	return &verify.ProductionLimits{Statement: verify.TimeLimit{MS: ms, Source: "database", SomeLonger: &longer}}
}

func runWithLimits(t *testing.T, db testDB, set insights.MigrationSet, by insights.Applier, l *verify.ProductionLimits) insights.Full {
	t.Helper()
	on, off := true, false
	config := insights.Configure(nil)
	config.MigrationRehearsal, config.PlanDiff, config.QueryRegression = on, off, off
	full, err := insights.Run(t.Context(), insights.Options{Config: config, Branch: db.conn, Limit: 1,
		Rehearsal: &insights.Target{Conn: db.conn, Watch: db.watch, URL: db.url, Set: set, Applier: by, Limits: l}})
	require.NoError(t, err)
	require.NotNil(t, full.Rehearsal)
	require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
	return full
}

// The copy has no limit, so only the comparison can tell. Each wait is far from the next
// bound, because a busy machine makes it longer and never shorter.
func TestASlowStatementIsPutBesideTheLimitOfProduction(t *testing.T) {
	const slow, near = "SELECT pg_sleep(1.1);", "SELECT pg_sleep(0.6);"
	for _, tc := range []struct {
		name   string
		files  map[string]string
		limits *verify.ProductionLimits
		// want is the statement found, over whether it is past the limit.
		want         string
		over, unread bool
	}{
		{"over", map[string]string{"001_a.sql": "SELECT 1; " + slow}, onDatabase(1000), "001_a.sql 2", true, false},
		{"close", map[string]string{"001_a.sql": near}, onDatabase(1000), "001_a.sql 1", false, false},
		{"far from it", map[string]string{"001_a.sql": near}, onDatabase(60_000), "", false, false},
		{"no limit in production", map[string]string{"001_a.sql": near}, onDatabase(0), "", false, false},
		{"an older copy", map[string]string{"001_a.sql": near}, nil, "", false, false},
		{"its own limit", map[string]string{"001_a.sql": "SET statement_timeout = '9s'; " + slow}, onDatabase(1000), "", false, false},
		{"its own limit off, as a function", map[string]string{"001_a.sql": "SELECT set_config('statement_timeout', '0', false); " + slow}, onDatabase(1000), "", false, false},
		{"its own limit ended with the file", map[string]string{
			"001_a.sql": "SET LOCAL statement_timeout = 0; " + near, "002_b.sql": near}, onDatabase(1000), "002_b.sql 1", false, false},
		{"its own limit was reset", map[string]string{
			"001_a.sql": "SET statement_timeout = '9s'; RESET statement_timeout; " + near}, onDatabase(1000), "001_a.sql 3", false, false},
		{"another setting", map[string]string{"001_a.sql": "SET lock_timeout = '9s'; " + near}, onDatabase(1000), "001_a.sql 2", false, false},
		{"nobody can read it", map[string]string{
			"001_a.sql": "SAVEPOINT s; ROLLBACK TO SAVEPOINT s; " + near}, onDatabase(1000), "001_a.sql 3", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, done := requireDatabase(t, "insightslimit")
			defer done()
			full := runWithLimits(t, db, insights.Discover(migrationsFS(tc.files)), &insights.SQLApplier{}, tc.limits)
			found := full.Rehearsal.Slow
			if tc.want == "" {
				require.Empty(t, found)
				require.NotContains(t, full.Explain(), "production stop")
				return
			}
			require.Len(t, found, 1)
			file, index, _ := strings.Cut(tc.want, " ")
			require.Equal(t, file, found[0].Migration)
			require.Equal(t, index, string(rune('0'+found[0].Index)))
			require.Equal(t, tc.over, found[0].Over)
			require.Equal(t, tc.unread, found[0].Unread)
			require.False(t, full.Clean())
			require.Contains(t, full.Explain(), "after 1s.")
		})
	}
}

// A tool sends its own statements. The server says which of them ran with a limit that the
// tool had set, and how long the schema changes took. Nobody can time the rest one by one.
func TestTheLimitOfProductionWithAMigrationTool(t *testing.T) {
	db, done := requireDatabase(t, "insightslimittool")
	defer done()
	full := runWithLimits(t, db, insights.MigrationSet{Tool: insights.ToolRails}, &opaqueApplier{url: db.url, sql: []string{
		"SET statement_timeout = '9s'", "CREATE TABLE own_limit AS SELECT pg_sleep(0.6) IS NULL AS x",
		"RESET statement_timeout", "CREATE TABLE no_limit AS SELECT pg_sleep(0.6) IS NULL AS x",
		"SELECT pg_sleep(1.1)",
	}}, onDatabase(1000))
	require.Len(t, full.Rehearsal.Slow, 1)
	require.Contains(t, full.Rehearsal.Slow[0].SQL, "no_limit")
	require.NotContains(t, full.Rehearsal.Slow[0].SQL, "sent together")
	require.Contains(t, strings.Join(full.Missing, "\n"), "production stops a statement after 1s, and only schema changes could be timed")
}

// The server times every statement of one text and names only the text, so the first of
// them must not be blamed for the slow one.
func TestTheSlowOneOfSeveralIsNotCalledTheFirst(t *testing.T) {
	db, done := requireDatabase(t, "insightslimittext")
	defer done()
	full := runWithLimits(t, db, insights.MigrationSet{Tool: insights.ToolRails}, &opaqueApplier{url: db.url, sql: []string{
		"CREATE TABLE quick (id int); CREATE TABLE slow AS SELECT pg_sleep(0.6) IS NULL AS x",
	}}, onDatabase(1000))
	require.Len(t, full.Rehearsal.Slow, 1)
	require.Contains(t, full.Rehearsal.Slow[0].Detail(), "one of 2 statements that were sent together, and the first is CREATE TABLE quick")
}
