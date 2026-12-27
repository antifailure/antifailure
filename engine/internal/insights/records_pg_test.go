package insights_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func TestRecordTool(t *testing.T) {
	db, done := requireDatabase(t, "record_tool")
	defer done()
	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url, insights.MigrationSet{Tool: insights.ToolRails}, &opaqueApplier{url: db.url, sql: []string{"UPDATE orders SET note=NULL WHERE id=7"}}, insights.LargeTableRows)
	require.NoError(t, err)
	if r.Failed || !strings.Contains(r.Explain(), "column note of public.orders has 1 fewer filled value") || strings.Contains(r.Explain(), "nothing pending") {
		t.Error("the migration command erased a value without an accurate verdict")
	}
	if !strings.Contains(r.RecordSummary(), "If this is intended, set policy.migration_failed to warn for this change.") || strings.Contains(r.RecordSummary(), "antifailure: removes") {
		t.Error("wrong external hint")
	}
	body, err := json.Marshal(r)
	require.NoError(t, err)
	if strings.Contains(string(body)+r.Explain(), "note 7") {
		t.Error("a stored value reached the report")
	}
}

func TestRecordLossInRehearsal(t *testing.T) {
	db, done := requireDatabase(t, "record_loss")
	defer done()
	r := rehearse(t, db, map[string]string{"001_delete.sql": "DELETE FROM orders WHERE id <= 7"})
	require.False(t, r.Failed)
	var left int
	require.NoError(t, db.conn.QueryRow(context.Background(), "SELECT count(*) FROM orders").Scan(&left))
	if left != 49993 {
		t.Fatal("fixture did not lose seven records")
	}
	if !strings.Contains(r.Explain(), "public.orders lost 7 records") {
		t.Fatal("seven records gone without a loss count")
	}
}

func TestRecordPartialRun(t *testing.T) {
	db, done := requireDatabase(t, "partial_records")
	defer done()
	r := rehearse(t, db, map[string]string{"001_first.sql": "DELETE FROM orders WHERE id=1", "002_second.sql": "DELETE FROM orders; SELECT 1/0", "003_last.sql": "DROP TABLE orders"})
	if !r.Failed || !strings.Contains(r.RecordSummary(), "lost 1 record (50000 before, 49999 after)") {
		t.Error("the comparison did not isolate committed work")
	}
}

func TestRecordCoverage(t *testing.T) {
	db, done := requireDatabase(t, "record_coverage")
	defer done()
	ctx := context.Background()
	exec := func(sql string) { t.Helper(); _, err := db.conn.Exec(ctx, sql); require.NoError(t, err) }
	exec("DROP TABLE orders,users CASCADE")
	verify := func(want string) {
		t.Helper()
		r := rehearse(t, db, map[string]string{"001_check.sql": "SELECT 1"})
		if r.Failed || !strings.Contains(r.RecordSummary(), want) {
			t.Errorf("missing coverage note %q", want)
		}
	}
	exec("CREATE TABLE limited(n int); INSERT INTO limited VALUES(1)")
	tx, err := db.watch.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, "UPDATE limited SET n=2")
	require.NoError(t, err)
	verify("another session had an open transaction")
	require.NoError(t, tx.Rollback(ctx))
	exec("CREATE ROLE test_rows_reader")
	defer exec("RESET ROLE; DROP OWNED BY test_rows_reader; DROP ROLE test_rows_reader")
	exec("ALTER TABLE limited ENABLE ROW LEVEL SECURITY; GRANT SELECT ON limited TO test_rows_reader; SET ROLE test_rows_reader")
	verify("row security")
}

func TestRecordExact(t *testing.T) {
	db, done := requireDatabase(t, "exact")
	defer done()
	const seed = "CREATE TABLE t(id int PRIMARY KEY,note text); INSERT INTO t SELECT i,'x' FROM generate_series(1,50002)i; UPDATE t SET note=NULL WHERE id=50002;"
	const p = "CREATE TABLE live(i int) PARTITION BY LIST(i);CREATE TABLE archive(i int) PARTITION BY LIST(i);CREATE TABLE part PARTITION OF live DEFAULT;INSERT INTO live VALUES(1);"
	for _, c := range []struct{ name, setup, sql, want string }{
		{"move", p, "ALTER TABLE live DETACH PARTITION part;ALTER TABLE archive ATTACH PARTITION part DEFAULT", "Not checked: public.live, because it is or was a partition"},
		{"attach", "CREATE TABLE live(i int) PARTITION BY LIST(i);CREATE TABLE part AS SELECT 1 i", "ALTER TABLE live ATTACH PARTITION part DEFAULT", "Not checked: public.part, because it is or was a partition"},
		{"swap", seed, "UPDATE t SET id=-1 WHERE id=1; UPDATE t SET id=1 WHERE id=50002; UPDATE t SET id=50002 WHERE id=-1", ""},
		{"widen", "CREATE TABLE t(amount int); INSERT INTO t VALUES(1)", "ALTER TABLE t ALTER amount TYPE bigint; INSERT INTO t VALUES(2)", ""},
		{"last", seed, "UPDATE t SET note=NULL WHERE id=50001", "column note of public.t has 1 fewer filled value"},
		{"count", "CREATE TABLE t AS SELECT 1 i,'x'::text s", "INSERT INTO t VALUES(2,NULL); UPDATE t SET s=NULL", ""},
		{"rebuild", seed, "CREATE TABLE tmp AS TABLE t;DROP TABLE t;ALTER TABLE tmp RENAME TO t", ""},
		{"swap_tables", seed + ";CREATE TABLE t_next AS TABLE t", "DROP TABLE t;ALTER TABLE t_next RENAME TO t", ""},
		{"swap_fewer", seed + ";CREATE TABLE t_next AS SELECT * FROM t LIMIT 2", "DROP TABLE t;ALTER TABLE t_next RENAME TO t", "50002 before, 2 after"},
		{"fewer", seed, "CREATE TABLE tmp AS SELECT * FROM t LIMIT 2;DROP TABLE t;ALTER TABLE tmp RENAME TO t", "50002 before, 2 after"},
		{"late", seed, "UPDATE t SET note=NULL WHERE id=50000 OR id=50001", "column note of public.t has 2 fewer filled values"},
		{"empty_text", "CREATE TABLE t(s text); INSERT INTO t VALUES('x')", "UPDATE t SET s=''", ""},
		{"sql_null", "CREATE TABLE t(s text); INSERT INTO t VALUES('')", "UPDATE t SET s=NULL", "column s of public.t has 1 fewer filled value"},
		{"json_null", "CREATE TABLE t(s jsonb);INSERT INTO t VALUES('null')", "UPDATE t SET s=NULL", "column s of public.t has 1 fewer filled value"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := db.conn.Exec(context.Background(), "DROP SCHEMA public CASCADE; CREATE SCHEMA public;"+c.setup)
			require.NoError(t, err)
			r := rehearse(t, db, map[string]string{"001_change.sql": c.sql})
			got := r.RecordSummary()
			if r.Failed || !strings.Contains(got, c.want) || c.want == "" && got != "" || strings.Contains(got, "sampled") || strings.Contains(got, "partition") && strings.Contains(got, "Failure:") {
				t.Fatal("wrong count verdict")
			}
		})
	}
}

func TestRecordTimeout(t *testing.T) {
	db, done := requireDatabase(t, "record_timeout")
	defer done()
	ctx := context.Background()
	_, err := db.conn.Exec(ctx, "CREATE TABLE locked(i int);INSERT INTO locked VALUES(1)")
	require.NoError(t, err)
	tx, err := db.watch.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "LOCK TABLE locked IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	r := rehearse(t, db, map[string]string{"001_run.sql": "SELECT 1"})
	if r.Failed || !strings.Contains(r.RecordSummary(), "Not checked: public.locked, because the full count timed out") {
		t.Error("missing timeout gap", r.RecordSummary())
	}
}

// A session in another database of the same server can lock what all of them share. The
// comparison then never ran, and a migration that lost a record read as a clean one.
func TestRecordCountWhileTheLoginsAreLocked(t *testing.T) {
	db, done := requireDatabase(t, "record_logins")
	defer done()
	other, closeOther := requireDatabase(t, "record_logins_other")
	defer closeOther()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	for name, c := range map[string]struct {
		conn *pgx.Conn
		busy bool
	}{"in another database": {other.conn, false}, "in this database": {db.watch, true}} {
		tx, err := c.conn.Begin(ctx)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, "UPDATE orders SET note=note WHERE id=1; LOCK TABLE pg_catalog.pg_authid IN ACCESS EXCLUSIVE MODE")
		require.NoError(t, err)
		counted, busy := insights.CountsRecords(ctx, db.conn)
		require.NoError(t, tx.Rollback(ctx))
		require.True(t, counted, name)
		require.Equal(t, c.busy, busy, name)
	}
}
