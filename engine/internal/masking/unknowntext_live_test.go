package masking_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// "Zanzibar" is in every column that can hold text. After masking with no rule
// at all it is nowhere, and every constraint still holds.
const unknownTextSchema = `
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS hstore;
CREATE EXTENSION IF NOT EXISTS ltree;
CREATE DOMAIN short_label AS text NOT NULL CHECK (length(VALUE) BETWEEN 1 AND 12);
CREATE DOMAIN handle AS citext;
CREATE TYPE pair AS (a text, b integer);
CREATE TABLE holder (
  id      text PRIMARY KEY,
  code    text NOT NULL UNIQUE
);
CREATE TABLE holds (
  id        integer PRIMARY KEY,
  holder_id text NOT NULL REFERENCES holder (id),
  c_text    text NOT NULL,
  c_varchar varchar(8) NOT NULL,
  c_char    char(8) NOT NULL,
  c_citext  citext NOT NULL,
  c_domain  short_label,
  c_handle  handle NOT NULL,
  c_json    json NOT NULL,
  c_jsonb   jsonb NOT NULL,
  c_xml     xml NOT NULL,
  c_hstore  hstore NOT NULL,
  c_bytea   bytea NOT NULL,
  c_list    text[] NOT NULL,
  c_jsons   jsonb[] NOT NULL,
  c_vector  tsvector NOT NULL,
  c_tree    ltree NOT NULL,
  c_pair    pair,
  c_inet    inet NOT NULL,
  c_low     text NOT NULL,
  c_part    text NOT NULL,
  c_num     integer[] NOT NULL,
  UNIQUE (holder_id, c_part)
);
CREATE UNIQUE INDEX ON holds (lower(c_low));
CREATE TABLE follower (
  id        integer PRIMARY KEY,
  holder_id text NOT NULL REFERENCES holder (id) ON UPDATE CASCADE
);
INSERT INTO holder SELECT 'Zanzibar-' || i, chr(65 + i / 26) || chr(65 + i % 26) FROM generate_series(0, 599) i;
INSERT INTO holds SELECT i, 'Zanzibar-' || (i % 600), 'Zanzibar ' || i, 'Zanzibar', 'Zanzibar', 'Zanzibar' || i, 'Zanzibar', 'Zanzibar' || i,
  '{"a":"Zanzibar"}', '["Zanzibar"]', '<a>Zanzibar</a>', 'k=>Zanzibar', 'Zanzibar', ARRAY['Zanzibar', NULL], ARRAY['{"a":"Zanzibar"}'::jsonb],
  to_tsvector('simple', 'Zanzibar'), 'Top.Zanzibar', ROW('Zanzibar', 1)::pair, '81.2.69.142', 'Zanzibar' || i, 'z' || (i / 600), ARRAY[1,2]
FROM generate_series(0, 1799) i;
INSERT INTO follower SELECT i, 'Zanzibar-' || i FROM generate_series(0, 99) i;
`

func TestApply_NoUnknownTextSurvivesAndEveryConstraintHolds(t *testing.T) {
	conn, done := openLiveDatabase(t, unknownTextSchema)
	defer done()
	ctx := context.Background()

	all, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	mine := map[string]bool{"holder": true, "holds": true, "follower": true}
	var tables []masking.Table
	for _, tb := range all {
		if mine[tb.Name] {
			tables = append(tables, tb)
		}
	}
	require.Len(t, tables, 3)

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Equal(t, []string{"public.holds.c_num"}, plan.CopiedUnchangedNames(), "a list of numbers is counted and nothing else")

	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New(), AllowDeferredKeys: true})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	for _, name := range []string{"holder", "holds", "follower"} {
		left := queryOne(t, conn, `SELECT count(*) FROM `+name+` x WHERE x::text ILIKE '%zanzibar%'`)
		require.Zero(t, left, name)
	}
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM holds WHERE position('Zanzibar'::bytea in c_bytea) > 0`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM holds WHERE c_inet = '81.2.69.142'`))
	require.Equal(t, int64(1800), queryOne(t, conn, `SELECT count(*) FROM holds JOIN holder ON holder.id = holds.holder_id`))
	require.Equal(t, int64(100), queryOne(t, conn, `SELECT count(*) FROM follower JOIN holder ON holder.id = follower.holder_id`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM holds WHERE c_text IS NULL OR c_domain IS NULL OR length(c_text) < 5`))

	// What af mask init writes reads back as a plan that runs.
	drafted, err := masking.NewRuleSet(masking.DraftRules(tables, rs.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables)))
	require.NoError(t, err)
	again := masking.BuildPlan(tables, drafted.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables), "test")
	require.True(t, again.Runnable(), masking.DescribeProblems(again.Problems))
}

// Two indexes that no list of single column constraints shows.
func TestReadCatalog_UniqueIndexesOverSeveralColumnsAndExpressions(t *testing.T) {
	conn, done := openLiveDatabase(t, `CREATE TABLE u (a text, b text, c text, d text, e text);
CREATE UNIQUE INDEX ON u (a, b); CREATE UNIQUE INDEX ON u (lower(c)); CREATE INDEX ON u (d);`)
	defer done()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, tb := range tables {
		if tb.Name == "u" {
			for _, c := range tb.Columns {
				got[c.Name] = c.InUnique
			}
		}
	}
	require.Equal(t, map[string]bool{"a": true, "b": true, "c": true, "d": false, "e": false}, got)
}

// A parent is written alone and the table below it by its own plan, where a rule for the
// parent holds as well. The number has no default, so only that rule masks it, and a
// column the table below adds is none of the rule's business. Leaving a column of the
// parent as it is says nothing about the rows below.
func TestApply_ARuleForAParentCoversTheTablesThatInherit(t *testing.T) {
	conn, done := openLiveDatabase(t, `CREATE SCHEMA far;
CREATE TABLE staff (id int, pay int, word text NOT NULL, note text NOT NULL);
CREATE TABLE far.manager (bonus int) INHERITS (staff);
CREATE TABLE director (pay int) INHERITS (far.manager);
INSERT INTO staff SELECT i, 987654, 'Zanzibar ' || i, 'Zanzibar kept' FROM generate_series(1, 5) i;
INSERT INTO far.manager SELECT i, 987654, 'Zanzibar ' || i, 'Zanzibar ' || i, 987654 FROM generate_series(6, 9) i;
INSERT INTO director SELECT i, 987654, 'Zanzibar ' || i, 'Zanzibar ' || i, 987654 FROM generate_series(10, 12) i;`)
	defer done()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rs, err := masking.NewRuleSet([]masking.Rule{
		{Table: "staff", Column: "pay", Transform: "nullify"}, {Table: "staff", Column: "note", Transform: "preserve"},
	})
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, masking.BuildPlan(tables, rs.Assign(tables), "test"))
	require.NoError(t, err)
	var rows, pay, words, notes, bonus int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*), count(pay), count(*) FILTER (WHERE word LIKE 'Zanzibar%'), count(*) FILTER (WHERE note LIKE 'Zanzibar%') FROM staff`).Scan(&rows, &pay, &words, &notes))
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(bonus) FROM far.manager`).Scan(&bonus))
	require.Equal(t, 12, rows)
	require.Zero(t, pay, "a table that inherits kept the numbers a rule for its parent names")
	require.Zero(t, words)
	require.Equal(t, 5, notes, "only the parent's own rows are left as they are")
	require.Equal(t, 7, bonus)
}

// A rule that swallows every update is switched off while the values are written and is
// back afterwards. Before, the update changed no row and the run had to stop.
func TestApply_ATableWhoseRuleSwallowsUpdatesIsMaskedAndKeepsItsRule(t *testing.T) {
	conn, done := openLiveDatabase(t, `CREATE TABLE swallowed (id int PRIMARY KEY, word text NOT NULL);
INSERT INTO swallowed SELECT i, 'Zanzibar ' || i FROM generate_series(1, 5) i;
CREATE RULE keep AS ON UPDATE TO swallowed DO INSTEAD NOTHING;`)
	defer done()
	ctx := context.Background()
	require.NoError(t, maskEverything(t, conn))

	var rows, real int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE word LIKE '%Zanzibar%') FROM swallowed`).Scan(&rows, &real))
	require.Equal(t, 5, rows)
	require.Zero(t, real, "the rule kept the real values in place")

	var state string
	require.NoError(t, conn.QueryRow(ctx, `SELECT ev_enabled::text FROM pg_rewrite WHERE rulename = 'keep' AND ev_class = 'swallowed'::regclass`).Scan(&state))
	require.Equal(t, "O", state, "the rule is in force again")
	tag, err := conn.Exec(ctx, `UPDATE swallowed SET word = 'changed'`)
	require.NoError(t, err)
	require.Zero(t, tag.RowsAffected(), "the rule swallows updates again")
}

// A parent is read and rewritten with the rows of every table under it, and a table with
// a column of its own is masked once more by itself. Two workers did both at once: the
// later one found the row moved, changed nothing, and the run stopped.
func TestApply_InheritingTablesAreMaskedByOneWorkerWithAndWithoutAKey(t *testing.T) {
	for _, key := range []string{"PRIMARY KEY", "NOT NULL"} {
		t.Run(key, func(t *testing.T) {
			conn, done := openLiveDatabase(t, `CREATE TABLE base_row (id int `+key+`, word text NOT NULL);
CREATE TABLE child_row (id int `+key+`, own text NOT NULL) INHERITS (base_row);
CREATE TABLE sibling_row (id int `+key+`, own text NOT NULL) INHERITS (base_row);
CREATE TABLE grandchild_row (id int `+key+`, deep text NOT NULL) INHERITS (child_row);
CREATE TABLE apart_row (id int PRIMARY KEY, word text NOT NULL);
INSERT INTO base_row SELECT i, 'Zanzibar ' || i FROM generate_series(1, 900) i;
INSERT INTO child_row SELECT i, 'Zanzibar ' || i, 'Zanzibar own ' || i FROM generate_series(1001, 1900) i;
INSERT INTO sibling_row SELECT i, 'Zanzibar ' || i, 'Zanzibar own ' || i FROM generate_series(2001, 2900) i;
INSERT INTO grandchild_row SELECT i, 'Zanzibar ' || i, 'Zanzibar own ' || i, 'Zanzibar deep ' || i FROM generate_series(3001, 3900) i;
INSERT INTO apart_row SELECT i, 'Zanzibar ' || i FROM generate_series(1, 900) i;`)
			defer done()
			ctx := context.Background()
			tables, err := masking.ReadCatalog(ctx, conn)
			require.NoError(t, err)
			rs, err := masking.NewRuleSet(nil)
			require.NoError(t, err)
			var opened atomic.Int32
			exec, err := masking.NewExecutor(masking.ExecutorOptions{
				Key: testKey(t), Clock: clock.New(), Parallel: 4, Connect: connectTo(conn, &opened),
			})
			require.NoError(t, err)
			_, err = exec.Apply(ctx, conn, masking.BuildPlan(tables, rs.Assign(tables), "test"))
			require.NoError(t, err)
			require.GreaterOrEqual(t, opened.Load(), int32(2), "a serial run proves nothing here")

			var rows, real int
			require.NoError(t, conn.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE r::text LIKE '%Zanzibar%') FROM (
SELECT b::text AS r FROM ONLY base_row b UNION ALL SELECT c::text FROM ONLY child_row c UNION ALL SELECT s::text FROM sibling_row s
UNION ALL SELECT g::text FROM grandchild_row g UNION ALL SELECT a::text FROM apart_row a) r`).Scan(&rows, &real))
			require.Equal(t, 4500, rows)
			require.Zero(t, real)
		})
	}
}

func TestReadCatalog_KnowsAConstraintNobodyValidated(t *testing.T) {
	conn, done := openLiveDatabase(t, `CREATE TABLE p (id text PRIMARY KEY); CREATE TABLE c (p_id text NOT NULL, q_id text NOT NULL REFERENCES p (id));
ALTER TABLE c ADD CONSTRAINT loose FOREIGN KEY (p_id) REFERENCES p (id) NOT VALID;`)
	defer done()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	child, parent := map[string]bool{}, map[string]bool{}
	for _, tb := range tables {
		for _, r := range tb.References {
			child[r.ChildColumns[0]] = r.NotValid
		}
		for _, r := range tb.ReferencedBy {
			parent[r.ChildColumns[0]] = r.NotValid
		}
	}
	want := map[string]bool{"p_id": true, "q_id": false}
	require.Equal(t, want, child)
	require.Equal(t, want, parent)
}

// A key that accepts NULL, under a CHECK that asks for it in some rows, beside a
// mail's Message-ID and a card shaped number under unique indexes. The key was
// emptied, no longer matched the one it references, and the whole copy was
// refused for that. The other two were replaced by values that still read as an
// address and a card, so the scan refused a copy with nothing real in it.
func TestApply_ANullableKeyFollowsItsParentAndNothingReadsAsReal(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE clients (id integer PRIMARY KEY, client_id text NOT NULL UNIQUE);
CREATE TABLE tokens (
  id        integer PRIMARY KEY,
  kind      text NOT NULL CHECK (kind IN ('cli', 'mcp')),
  client_id text REFERENCES clients (client_id) ON DELETE CASCADE,
  CHECK (kind <> 'mcp' OR client_id IS NOT NULL)
);
CREATE TABLE mails (id integer PRIMARY KEY, reference text UNIQUE, serial text NOT NULL UNIQUE);
INSERT INTO clients SELECT i, 'Zanzibar-client-' || i FROM generate_series(0, 49) i;
INSERT INTO tokens SELECT i, CASE WHEN i % 2 = 0 THEN 'mcp' ELSE 'cli' END, CASE WHEN i % 2 = 0 THEN 'Zanzibar-client-' || i END FROM generate_series(0, 49) i;
INSERT INTO mails SELECT i, '<zanzibar-' || i || '@mail.example.test>', '4111 1111 1111 1111 ' || lpad(i::text, 3, '0') FROM generate_series(0, 999) i;`)
	defer done()
	ctx := context.Background()
	all, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	var tables []masking.Table
	for _, tb := range all {
		if tb.Name == "clients" || tb.Name == "tokens" || tb.Name == "mails" {
			tables = append(tables, tb)
		}
	}
	require.Len(t, tables, 3)
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New(), AllowDeferredKeys: true})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	for _, name := range []string{"clients", "tokens", "mails"} {
		require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM `+name+` x WHERE x::text ILIKE '%zanzibar%'`), name)
	}
	require.Equal(t, int64(25), queryOne(t, conn, `SELECT count(*) FROM tokens JOIN clients USING (client_id)`))
	require.Equal(t, int64(25), queryOne(t, conn, `SELECT count(*) FROM tokens WHERE client_id IS NULL`))
	rows, err := conn.Query(ctx, `SELECT reference FROM mails UNION ALL SELECT serial FROM mails`)
	require.NoError(t, err)
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var v string
		require.NoError(t, rows.Scan(&v))
		for _, d := range verify.Detectors() {
			require.False(t, d.Match(v), "%s reads as %s", v, d.Name)
		}
		seen++
	}
	require.NoError(t, rows.Err())
	require.Equal(t, 2000, seen)
}
