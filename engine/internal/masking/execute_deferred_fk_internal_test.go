package masking

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// This is an internal test because the hook it drives (Executor.beforeKeyCheck) is
// unexported. The hook is a test seam that production code never sets.

// fkMismatchDB creates a scratch database on AF_MASKING_TEST_PG, runs ddl on it and
// returns a connection to it. The database is dropped on cleanup.
func fkMismatchDB(t *testing.T, ddl string) *pgx.Conn {
	t.Helper()
	url := os.Getenv("AF_MASKING_TEST_PG")
	if url == "" {
		t.Skip("AF_MASKING_TEST_PG is not set; this test needs a scratch Postgres")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	defer func() { _ = admin.Close(ctx) }()
	name := fmt.Sprintf("afkeymismatch_%d", time.Now().UnixNano())
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)

	cfg, err := pgx.ParseConfig(url)
	require.NoError(t, err)
	cfg.Database = name
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, ddl)
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = conn.Close(ctx)
		drop, err := pgx.Connect(ctx, url)
		if err == nil {
			_, _ = drop.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
			_ = drop.Close(ctx)
		}
	})
	return conn
}

// fkMismatchQuery reads one column of values as text, in a fixed order.
func fkMismatchQuery(t *testing.T, conn *pgx.Conn, q string) []string {
	t.Helper()
	rows, err := conn.Query(context.Background(), q)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v *string
		require.NoError(t, rows.Scan(&v))
		if v == nil {
			out = append(out, "<null>")
		} else {
			out = append(out, *v)
		}
	}
	require.NoError(t, rows.Err())
	return out
}

// fkMismatchState is everything the run must leave exactly as it found it.
type fkMismatchState struct {
	parents, kids []string
	def           string
	deferrable    bool
	deferred      bool
}

func readFKMismatchState(t *testing.T, conn *pgx.Conn) fkMismatchState {
	t.Helper()
	var s fkMismatchState
	s.parents = fkMismatchQuery(t, conn, `SELECT ref::text FROM parents ORDER BY id`)
	s.kids = fkMismatchQuery(t, conn, `SELECT coalesce(parent_ref::text, '<null>') FROM kids ORDER BY id`)
	err := conn.QueryRow(context.Background(),
		`SELECT pg_get_constraintdef(oid), condeferrable, condeferred FROM pg_constraint WHERE conname = 'kids_parent_fk'`).
		Scan(&s.def, &s.deferrable, &s.deferred)
	require.NoError(t, err)
	return s
}

// TestDeferredKeysForeignKeyMismatchRollsEverythingBack breaks one child row between
// the rewrite and the key check, so the foreign key itself must refuse the group.
// The error names the group's tables and no value, and the data and the constraint
// come back exactly as they were, which a fresh connection reads back.
func TestDeferredKeysForeignKeyMismatchRollsEverythingBack(t *testing.T) {
	const realA = "11111111-1111-4111-8111-111111111111"
	const realB = "22222222-2222-4222-8222-222222222222"
	const noParent = "44444444-4444-4444-8444-444444444444"
	conn := fkMismatchDB(t, `
CREATE TABLE parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE kids (id integer PRIMARY KEY, parent_ref uuid,
  CONSTRAINT kids_parent_fk FOREIGN KEY (parent_ref) REFERENCES parents(ref));
INSERT INTO parents VALUES (1, '`+realA+`'), (2, '`+realB+`');
INSERT INTO kids VALUES (1, '`+realA+`'), (2, '`+realB+`'), (3, NULL);`)
	ctx := context.Background()

	fresh, err := pgx.ConnectConfig(ctx, conn.Config().Copy())
	require.NoError(t, err)
	defer func() { _ = fresh.Close(ctx) }()
	before := readFKMismatchState(t, fresh)

	tables, err := ReadCatalog(ctx, conn)
	require.NoError(t, err)
	for i := range tables {
		tables[i].ReferencedBy = nil
		tables[i].UpdateTriggers = nil
		tables[i].TriggersControllable = false
		tables[i].ReplicaAllowed = false
	}
	rs, err := NewRuleSet([]Rule{
		{Table: "parents", Column: "ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "kids", Column: "parent_ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
	})
	require.NoError(t, err)
	plan := BuildPlan(tables, rs.Assign(tables), "test")
	require.True(t, plan.Runnable(), DescribeProblems(plan.Problems))

	key, err := NewKeyFromBytes([]byte("a-test-key-that-is-long-enough-32"))
	require.NoError(t, err)
	exec, err := NewExecutor(ExecutorOptions{Key: key, AllowDeferredKeys: true})
	require.NoError(t, err)
	exec.beforeKeyCheck = func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE public.kids SET parent_ref = '`+noParent+`' WHERE id = 1`)
		return err
	}

	_, err = exec.Apply(ctx, conn, plan)
	require.Error(t, err)
	require.Contains(t, err.Error(), "SQLSTATE 23503", "the foreign key itself refused the group")
	require.Contains(t, err.Error(), "public.parents")
	require.Contains(t, err.Error(), "public.kids")
	for _, v := range []string{realA, realB, noParent} {
		require.NotContains(t, err.Error(), v, "no data value in the error")
	}

	after := readFKMismatchState(t, fresh)
	require.Equal(t, before, after, "data, definition and deferrability are exactly as before, read from a fresh connection")

	_, err = fresh.Exec(ctx, `INSERT INTO kids VALUES (9, '`+noParent+`')`)
	require.Error(t, err, "an orphan child is still rejected")
	require.True(t, strings.Contains(err.Error(), "kids_parent_fk"))
}
