package masking_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

const arraySessionsSchema = `
CREATE TABLE array_sessions (
  id       integer PRIMARY KEY,
  paths    text[] NOT NULL,
  labels   varchar(20)[],
  emails   text[],
  single   text
);
INSERT INTO array_sessions (id, paths, labels, emails, single) VALUES
  (1, ARRAY['/invite/abc123tokenvalue', '/home'], ARRAY['tag1', 'tag2'], ARRAY['user1@example.com', 'user2@example.com'], 'user1@example.com'),
  (2, ARRAY['/invite/def456tokenvalue', '/dashboard'], ARRAY['tag3,with,commas', 'tag"with"quotes'], ARRAY['user3@example.com', NULL], 'user3@example.com'),
  (3, '{}'::text[], '{}'::varchar(20)[], '{}'::text[], NULL),
  (4, ARRAY['/invite/ghi789tokenvalue'], NULL, ARRAY['user4@example.com'], 'user4@example.com'),
  (5, ARRAY['/settings', '/profile'], ARRAY['a', 'b'], ARRAY['user5@example.com', 'user6@example.com'], 'user5@example.com');
`

func applyArrayRules(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	ctx := context.Background()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	var targetTable masking.Table
	for _, tbl := range tables {
		if tbl.Name == "array_sessions" {
			targetTable = tbl
			break
		}
	}
	require.NotEmpty(t, targetTable.Name, "array_sessions table not found")

	rules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "array_sessions", Column: "paths", Transform: "each:hash_hex", Why: "opaque tokens"},
		{Table: "array_sessions", Column: "labels", Transform: "each:hash_hex", Why: "opaque tokens"},
		{Table: "array_sessions", Column: "emails", Transform: "each:email", Link: "mail", Why: "email addresses"},
		{Table: "array_sessions", Column: "single", Transform: "email", Link: "mail", Why: "email address"},
	})
	require.NoError(t, err)

	assignments := rules.Assign([]masking.Table{targetTable})
	plan := masking.BuildPlan([]masking.Table{targetTable}, assignments, "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key, Clock: clock.New()})
	require.NoError(t, err)

	res, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.Equal(t, int64(5), res.Rows)
}

func snapshot(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	ctx := context.Background()

	var s string
	err := conn.QueryRow(ctx, `
		SELECT string_agg(
			id::text || '|' ||
			coalesce(paths::text,'NULL') || '|' ||
			coalesce(labels::text,'NULL') || '|' ||
			coalesce(emails::text,'NULL') || '|' ||
			coalesce(single,'NULL'),
			E'\n'
			ORDER BY id
		) FROM array_sessions
	`).Scan(&s)
	require.NoError(t, err)
	if s == "" {
		return ""
	}
	return s
}

func cardinalityString(t *testing.T, conn *pgx.Conn) string {
	t.Helper()
	ctx := context.Background()

	var s string
	err := conn.QueryRow(ctx, `
		SELECT string_agg(
			id || ':' ||
			coalesce(cardinality(paths)::text,'n') || ':' ||
			coalesce(cardinality(labels)::text,'n') || ':' ||
			coalesce(cardinality(emails)::text,'n'),
			','
			ORDER BY id
		) FROM array_sessions
	`).Scan(&s)
	require.NoError(t, err)
	return s
}

func TestApply_RewritesArrayElementsOnARealDatabase(t *testing.T) {
	conn, done := openLiveDatabase(t, arraySessionsSchema)
	defer done()

	beforeSnap := snapshot(t, conn)
	require.NotEmpty(t, beforeSnap)

	beforeCard := cardinalityString(t, conn)

	applyArrayRules(t, conn)

	afterSnap := snapshot(t, conn)
	require.NotEqual(t, beforeSnap, afterSnap, "snapshot must change after masking")

	afterCard := cardinalityString(t, conn)
	require.Equal(t, beforeCard, afterCard, "array cardinalities must be preserved")

	// Zero rows have paths containing original tokenvalue.
	n := queryOne(t, conn, `SELECT count(*) FROM array_sessions WHERE paths::text LIKE '%tokenvalue%'`)
	require.Zero(t, n, "no paths should contain original tokenvalue")

	// Zero rows have emails containing original @example.com.
	n = queryOne(t, conn, `SELECT count(*) FROM array_sessions WHERE emails::text LIKE '%@example.com%'`)
	require.Zero(t, n, "no emails should contain original @example.com")

	// Row 2 emails[2] IS NULL (the second element is NULL).
	n = queryOne(t, conn, `SELECT count(*) FROM array_sessions WHERE id = 2 AND emails[2] IS NULL`)
	require.Equal(t, int64(1), n, "row 2 emails[2] must be NULL")

	// Row 4 labels IS NULL (the whole array is NULL).
	n = queryOne(t, conn, `SELECT count(*) FROM array_sessions WHERE id = 4 AND labels IS NULL`)
	require.Equal(t, int64(1), n, "row 4 labels must be NULL")

	// Row 3 paths = '{}' and emails = '{}' (empty arrays preserved).
	n = queryOne(t, conn, `SELECT count(*) FROM array_sessions WHERE id = 3 AND paths = '{}' AND emails = '{}'`)
	require.Equal(t, int64(1), n, "row 3 paths and emails must be empty arrays")

	// Row 2 labels cardinality is 2 and its elements do not contain 'commas' or 'quotes'.
	n = queryOne(t, conn, `SELECT count(*) FROM array_sessions WHERE id = 2 AND cardinality(labels) = 2`)
	require.Equal(t, int64(1), n, "row 2 labels must have cardinality 2")

	n = queryOne(t, conn, `SELECT count(*) FROM array_sessions WHERE id = 2 AND labels::text LIKE '%commas%'`)
	require.Zero(t, n, "row 2 labels must not contain 'commas'")

	n = queryOne(t, conn, `SELECT count(*) FROM array_sessions WHERE id = 2 AND labels::text LIKE '%quotes%'`)
	require.Zero(t, n, "row 2 labels must not contain 'quotes'")

	// Zero rows where emails IS NOT NULL AND cardinality(emails) > 0 AND emails[1] IS DISTINCT FROM single.
	// The same seeding: every seeded emails[1] equals single, and both are masked with link mail.
	n = queryOne(t, conn, `
		SELECT count(*)
		FROM array_sessions
		WHERE emails IS NOT NULL
		  AND cardinality(emails) > 0
		  AND emails[1] IS DISTINCT FROM single
	`)
	require.Zero(t, n, "emails[1] must equal single for all rows (same seeding via link mail)")
}

func TestApply_ArrayMaskingIsDeterministic(t *testing.T) {
	// First database.
	conn1, done1 := openLiveDatabase(t, arraySessionsSchema)
	defer done1()
	applyArrayRules(t, conn1)
	snap1 := snapshot(t, conn1)
	require.NotEmpty(t, snap1)

	// Second database, seeded identically.
	conn2, done2 := openLiveDatabase(t, arraySessionsSchema)
	defer done2()
	applyArrayRules(t, conn2)
	snap2 := snapshot(t, conn2)
	require.NotEmpty(t, snap2)

	require.Equal(t, snap1, snap2, "two runs on identically seeded databases must produce identical snapshots")

	// The masked snapshot must differ from the unmasked one.
	conn3, done3 := openLiveDatabase(t, arraySessionsSchema)
	defer done3()
	unmasked := snapshot(t, conn3)
	require.NotEqual(t, snap1, unmasked, "masked snapshot must differ from unmasked")
}
