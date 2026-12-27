package masking

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// A chunk rewritten on a caller's transaction is visible to that transaction
// only. Nothing in the chunk commits behind the caller's back, so a rollback
// leaves the table exactly as it was. Other connections see the original values
// the whole time, because the rewrite never committed.
func TestApplyChunkOnWritesOnlyToTheCallersTransaction(t *testing.T) {
	pgURL := os.Getenv("AF_MASKING_TEST_PG")
	if pgURL == "" {
		t.Skip("skipped: AF_MASKING_TEST_PG is not set, and these tests need a scratch Postgres")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, pgURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })

	// A schema of its own keeps the table out of the way of other tests on the
	// same server. Cleanups run last in first out, so the drop runs before the
	// connection closes.
	schema := fmt.Sprintf("af_chunk_on_%d", time.Now().UnixNano())
	_, err = conn.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE") })
	_, err = conn.Exec(ctx, fmt.Sprintf(`
CREATE TABLE %[1]s.people (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO %[1]s.people VALUES
  (1, 'ada@example.com'), (2, 'grace@example.com'), (3, 'alan@example.com');`, schema))
	require.NoError(t, err)

	key, err := NewKeyFromBytes([]byte("a-test-key-that-is-long-enough-32"))
	require.NoError(t, err)
	exec, err := NewExecutor(ExecutorOptions{Key: key})
	require.NoError(t, err)

	table := Table{
		Engine: "postgres", Schema: schema, Name: "people",
		PrimaryKey: []string{"id"}, Rows: 3,
		Columns: []ColumnInfo{{Name: "id", Type: "integer"}, {Name: "email", Type: "text"}},
	}
	tp := TablePlan{
		Table:     table,
		Columns:   []Assignment{{Table: table, Column: table.Columns[1], Transform: "email"}},
		ChunkSize: 100,
		OrderBy:   []string{"id"},
	}

	const originals = `SELECT string_agg(email, ',' ORDER BY id) FROM ` + "%s.people"
	before := ""
	require.NoError(t, conn.QueryRow(ctx, fmt.Sprintf(originals, schema)).Scan(&before))
	require.Equal(t, "ada@example.com,grace@example.com,alan@example.com", before)

	// The caller owns the transaction.
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	chunk, err := exec.applyChunkOn(ctx, tx, tp, nil)
	require.NoError(t, err)
	require.EqualValues(t, 3, chunk.rows)
	require.Equal(t, []string{"3"}, chunk.last)

	// Inside the transaction the values have changed.
	var inside int
	require.NoError(t, tx.QueryRow(ctx, fmt.Sprintf(
		`SELECT count(*) FROM %s.people WHERE email IN ('ada@example.com','grace@example.com','alan@example.com')`,
		schema)).Scan(&inside))
	require.Zero(t, inside, "the chunk rewrote every row on the caller's transaction")

	// Another connection sees the originals, because nothing has committed.
	other, err := pgx.Connect(ctx, pgURL)
	require.NoError(t, err)
	defer func() { _ = other.Close(ctx) }()
	seen := ""
	require.NoError(t, other.QueryRow(ctx, fmt.Sprintf(originals, schema)).Scan(&seen))
	require.Equal(t, before, seen, "an uncommitted chunk is invisible to other connections")

	// Roll back, and the table is unchanged.
	require.NoError(t, tx.Rollback(ctx))
	after := ""
	require.NoError(t, conn.QueryRow(ctx, fmt.Sprintf(originals, schema)).Scan(&after))
	require.Equal(t, before, after, "nothing in the chunk committed")
}

// Postgres reports no error for an update that changes nothing, and the row then
// still holds its real values. Whatever keeps an update from its row, the run
// stops, and says which table it was without quoting a value.
func TestWriteChunkStopsForARowItsUpdateDidNotReach(t *testing.T) {
	pgURL := os.Getenv("AF_MASKING_TEST_PG")
	if pgURL == "" {
		t.Skip("skipped: AF_MASKING_TEST_PG is not set, and these tests need a scratch Postgres")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, pgURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	_, err = tx.Exec(ctx, `CREATE TEMP TABLE swallowed (id integer PRIMARY KEY, word text NOT NULL);
INSERT INTO swallowed VALUES (1, 'Zanzibar'), (2, 'Zanzibar');
CREATE RULE keep AS ON UPDATE TO swallowed WHERE OLD.id = 2 DO INSTEAD NOTHING`)
	require.NoError(t, err)

	key, err := NewKeyFromBytes([]byte("a-test-key-that-is-long-enough-32"))
	require.NoError(t, err)
	exec, err := NewExecutor(ExecutorOptions{Key: key})
	require.NoError(t, err)
	table := Table{
		Engine: "postgres", Schema: "pg_temp", Name: "swallowed", PrimaryKey: []string{"id"},
		Columns: []ColumnInfo{{Name: "id", Type: "integer"}, {Name: "word", Type: "text"}},
	}
	tp := TablePlan{
		Table: table, ChunkSize: 100, OrderBy: []string{"id"},
		Columns: []Assignment{{Table: table, Column: table.Columns[1], Transform: "free_text"}},
	}
	real := "Zanzibar"
	_, err = exec.writeChunk(ctx, tx, tp, []chunkRow{{key: []string{"1"}, values: []*string{&real}}})
	require.NoError(t, err, "the control: an update that reaches its row")
	_, err = exec.writeChunk(ctx, tx, tp, []chunkRow{{key: []string{"2"}, values: []*string{&real}}})
	require.ErrorContains(t, err, "a row of pg_temp.swallowed was read and its update changed no row")
	require.NotContains(t, err.Error(), real)
}
