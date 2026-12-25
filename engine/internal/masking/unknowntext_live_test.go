package masking_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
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

// A rewrite rule swallows the update without an error, and the table was
// reported as masked with every row still real.
func TestApply_ARowTheUpdateDoesNotReachStopsTheRun(t *testing.T) {
	conn, done := openLiveDatabase(t, `CREATE TABLE swallowed (id int PRIMARY KEY, word text NOT NULL);
INSERT INTO swallowed SELECT i, 'Zanzibar ' || i FROM generate_series(1, 5) i;
CREATE RULE keep AS ON UPDATE TO swallowed DO INSTEAD NOTHING;`)
	defer done()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	var mine []masking.Table
	for _, tb := range tables {
		if tb.Name == "swallowed" {
			mine = append(mine, tb)
		}
	}
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, masking.BuildPlan(mine, rs.Assign(mine), "test"))
	require.ErrorContains(t, err, "changed no row")
	require.NotContains(t, err.Error(), "Zanzibar")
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
