package insights_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	afgate "github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	afreport "github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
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
	const noKey = "Not checked: changed values in public.t, because there is no primary key."
	for _, c := range []struct{ name, setup, sql, want string }{
		{"move", p, "ALTER TABLE live DETACH PARTITION part;ALTER TABLE archive ATTACH PARTITION part DEFAULT", "Not checked: public.live, because it is or was a partition"},
		{"attach", "CREATE TABLE live(i int) PARTITION BY LIST(i);CREATE TABLE part AS SELECT 1 i", "ALTER TABLE live ATTACH PARTITION part DEFAULT", "Not checked: public.part, because it is or was a partition"},
		{"swap", seed, "UPDATE t SET id=-1 WHERE id=1; UPDATE t SET id=1 WHERE id=50002; UPDATE t SET id=50002 WHERE id=-1", "1 value in column note of public.t was changed to another value."},
		{"widen", "CREATE TABLE t(amount int); INSERT INTO t VALUES(1)", "ALTER TABLE t ALTER amount TYPE bigint; INSERT INTO t VALUES(2)", ""},
		{"last", seed, "UPDATE t SET note=NULL WHERE id=50001", "column note of public.t has 1 fewer filled value"},
		{"count", "CREATE TABLE t AS SELECT 1 i,'x'::text s", "INSERT INTO t VALUES(2,NULL); UPDATE t SET s=NULL", noKey},
		{"rebuild", seed, "CREATE TABLE tmp AS TABLE t;DROP TABLE t;ALTER TABLE tmp RENAME TO t", ""},
		{"swap_tables", seed + ";CREATE TABLE t_next AS TABLE t", "DROP TABLE t;ALTER TABLE t_next RENAME TO t", ""},
		{"swap_fewer", seed + ";CREATE TABLE t_next AS SELECT * FROM t LIMIT 2", "DROP TABLE t;ALTER TABLE t_next RENAME TO t", "50002 before, 2 after"},
		{"fewer", seed, "CREATE TABLE tmp AS SELECT * FROM t LIMIT 2;DROP TABLE t;ALTER TABLE tmp RENAME TO t", "50002 before, 2 after"},
		{"late", seed, "UPDATE t SET note=NULL WHERE id=50000 OR id=50001", "column note of public.t has 2 fewer filled values"},
		{"empty_text", "CREATE TABLE t(s text); INSERT INTO t VALUES('x')", "UPDATE t SET s=''", noKey},
		{"sql_null", "CREATE TABLE t(s text); INSERT INTO t VALUES('')", "UPDATE t SET s=NULL", "column s of public.t has 1 fewer filled value"},
		{"json_null", "CREATE TABLE t(s jsonb);INSERT INTO t VALUES('null')", "UPDATE t SET s=NULL", "column s of public.t has 1 fewer filled value"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := db.conn.Exec(context.Background(), "DROP SCHEMA public CASCADE; CREATE SCHEMA public;"+c.setup)
			require.NoError(t, err)
			r := rehearse(t, db, map[string]string{"001_change.sql": c.sql})
			got := r.RecordSummary()
			if r.Failed || !strings.Contains(got, c.want) || c.want == "" && got != "" || c.want == noKey && got != noKey+"\n" || strings.Contains(got, "sampled") || strings.Contains(got, "partition") && strings.Contains(got, "Failure:") {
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
	require.Contains(t, strings.Join(r.RecordsUnread, " "), "public.locked", "the lock is not the project's own")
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
		_, err = tx.Exec(ctx, "UPDATE orders SET note=note WHERE id=1; "+lockLogins)
		require.NoError(t, err)
		counted, busy := insights.CountsRecords(ctx, db.conn, time.Second)
		require.NoError(t, tx.Rollback(ctx))
		require.True(t, counted, name)
		require.Equal(t, c.busy, busy, name)
	}
}

// A table that needs more than its share is counted with the time that is left.
func TestRecordCountOfALargerTable(t *testing.T) {
	db, done := requireDatabase(t, "record_share")
	defer done()
	counted, _ := insights.CountsRecords(context.Background(), db.conn, time.Millisecond)
	require.True(t, counted)
}

// cutOnce is a transaction whose first statement runs into the time limit.
type cutOnce struct {
	pgx.Tx
	cut bool
}

func (c *cutOnce) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if !c.cut {
		c.cut = true
		return c.Tx.Exec(ctx, "SELECT pg_sleep(5)")
	}
	return c.Tx.Exec(ctx, sql, args...)
}

// The limit of a count still holds for the undo after it. When a busy server needed longer
// for that, the comparison of every table was dropped.
func TestRecordCountWhoseUndoIsCut(t *testing.T) {
	db, done := requireDatabase(t, "record_undo")
	defer done()
	ctx := context.Background()
	tx, err := db.conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "SET LOCAL statement_timeout='30s'; "+insights.CountSavepoint+"; SET LOCAL statement_timeout=1")
	require.NoError(t, err)
	slow := &cutOnce{Tx: tx}
	require.NoError(t, insights.UndoCount(ctx, slow))
	require.True(t, slow.cut)
	var limit string
	require.NoError(t, tx.QueryRow(ctx, "SHOW statement_timeout").Scan(&limit))
	require.Equal(t, "30s", limit, "the next count starts without the limit of this one")
}

// Somebody else's transaction that ends soon costs a moment, and not the comparison.
func TestRecordCountWaitsForAShortTransaction(t *testing.T) {
	db, done := requireDatabase(t, "record_short")
	defer done()
	ctx := context.Background()
	other, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	defer func() { _ = other.Close(ctx) }()
	tx, err := other.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, "UPDATE users SET full_name=full_name WHERE id=1")
	require.NoError(t, err)
	ended := make(chan error, 1)
	time.AfterFunc(300*time.Millisecond, func() { ended <- tx.Commit(ctx) })

	r := rehearse(t, db, map[string]string{"001_delete.sql": "DELETE FROM orders WHERE id=1"})
	require.NoError(t, <-ended)
	require.False(t, r.Failed, r.Error)
	require.Contains(t, r.RecordSummary(), "public.orders lost 1 record")
	require.Empty(t, r.RecordsUnread)
}

// leavesOneOpen is a migrate command that ends while a session it started still writes.
type leavesOneOpen struct {
	opaqueApplier
	left pgx.Tx
}

func (a *leavesOneOpen) Apply(ctx context.Context, url secrets.Value, m []insights.Migration) ([]insights.StatementTiming, error) {
	conn, err := pgx.Connect(ctx, url.Reveal())
	if err != nil {
		return nil, err
	}
	if a.left, err = conn.Begin(ctx); err != nil {
		return nil, err
	}
	if _, err := a.left.Exec(ctx, "UPDATE users SET full_name=full_name WHERE id=1"); err != nil {
		return nil, err
	}
	return a.opaqueApplier.Apply(ctx, url, m)
}

func TestRecordCountBesideASessionThatIsLeftOpen(t *testing.T) {
	db, done := requireDatabase(t, "record_left")
	defer done()
	ctx := context.Background()
	command := &leavesOneOpen{opaqueApplier: opaqueApplier{url: db.url, sql: []string{"DELETE FROM orders WHERE id=1"}}}
	r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, insights.MigrationSet{Tool: insights.ToolRails}, command, 0)
	require.NoError(t, err)
	defer func() { _ = command.left.Conn().Close(ctx) }()
	require.False(t, r.Failed, r.Error)
	require.Empty(t, r.Records)
	require.Equal(t, []string{"Not checked: lost records, because another session had an open transaction on this copy."}, r.RecordsUnread)

	for level, want := range map[schema.PolicyLevel]afreport.Level{"": afreport.LevelFail, schema.PolicyWarn: afreport.LevelWarn, "ignore": ""} {
		p := afreport.Configure(&schema.Policy{Unevaluated: level})
		findings, migration := afgate.MigrationFindings(insights.Full{Rehearsal: &r}, p)
		run := afreport.Run{Findings: findings, Migration: migration,
			Workflows: []afreport.Workflow{{Name: "checkout", Verdict: afreport.VerdictPass}}}
		out := run.Markdown()
		require.Equal(t, 1, strings.Count(out, "another session had an open transaction"), out)
		i := slices.IndexFunc(findings, func(f afreport.Finding) bool { return f.Rule == afgate.RuleRecordNotChecked })
		if want == "" {
			require.Equal(t, -1, i)
			continue
		}
		require.GreaterOrEqual(t, i, 0, "%+v", findings)
		require.Equal(t, want, findings[i].Level)
		require.NotContains(t, out, "Ready to merge")
	}
}

// An owner still sees every record of a table under row security, so the usual way to turn
// it on is no gap. A migration that hides the records from the owner too is one.
func TestRecordCountAfterTheMigrationChangedWhoMayRead(t *testing.T) {
	db, done := requireDatabase(t, "record_owner")
	defer done()
	ctx := context.Background()
	exec := func(sql string) { t.Helper(); _, err := db.conn.Exec(ctx, sql); require.NoError(t, err) }
	exec("CREATE ROLE test_rows_owner; GRANT ALL ON SCHEMA public TO test_rows_owner")
	defer exec("RESET ROLE; DROP OWNED BY test_rows_owner; DROP ROLE test_rows_owner")
	const remove = "DELETE FROM kept WHERE i=1;"
	for name, c := range map[string]struct{ sql, finds, unread string }{
		"row security":              {sql: "ALTER TABLE kept ENABLE ROW LEVEL SECURITY"},
		"row security and a delete": {sql: remove + "ALTER TABLE kept ENABLE ROW LEVEL SECURITY", finds: "public.kept lost 1 record"},
		"row security also for the owner": {sql: remove + "ALTER TABLE kept ENABLE ROW LEVEL SECURITY; ALTER TABLE kept FORCE ROW LEVEL SECURITY",
			unread: "since the migration, row security can hide records"},
		"the right taken away": {sql: remove + "REVOKE ALL ON kept FROM test_rows_owner",
			unread: "since the migration, this login may not read it"},
	} {
		t.Run(name, func(t *testing.T) {
			exec("RESET ROLE; DROP SCHEMA public CASCADE; CREATE SCHEMA public; GRANT ALL ON SCHEMA public TO test_rows_owner; SET ROLE test_rows_owner")
			exec("CREATE TABLE kept(i int); INSERT INTO kept VALUES(1),(2)")
			r := rehearse(t, db, map[string]string{"001_change.sql": c.sql})
			require.False(t, r.Failed, r.Error)
			if c.finds == "" {
				require.Empty(t, r.Records)
			} else {
				require.Contains(t, r.RecordSummary(), c.finds)
			}
			got := strings.Join(r.RecordsUnread, " ")
			if c.unread == "" {
				require.Empty(t, got)
				return
			}
			require.Contains(t, got, "public.kept, because "+c.unread)
			require.Contains(t, got, "set policy.unevaluated to warn for this change.")
		})
	}
}

func TestGoMigrationLocksAndData(t *testing.T) {
	db, done := requireDatabase(t, "reader_command")
	defer done()
	fs := fstest.MapFS{"internal/database/migrations.go": file("package database\nvar steps []func() error\n")}
	m := &schema.Manifest{Services: []schema.Service{{Name: "web", Migrate: "/reader -migrate"}}}
	full, err := insights.Run(t.Context(), insights.Options{
		Config: insights.Configure(nil), Branch: db.conn, Limit: 5,
		Rehearsal: &insights.Target{
			Conn: db.conn, Watch: db.watch, URL: db.url, Set: insights.Locate(fs, m),
			Applier: &opaqueApplier{url: db.url, sql: []string{
				"BEGIN", "LOCK TABLE orders IN ACCESS EXCLUSIVE MODE",
				"DELETE FROM orders WHERE id=7", "SELECT pg_sleep(0.5)", "COMMIT",
			}},
		},
	})
	require.NoError(t, err)
	r := full.Rehearsal
	require.NotNil(t, r)
	require.False(t, r.Failed, r.Error)
	require.True(t, r.External)
	require.NotEmpty(t, r.Locks)
	require.Contains(t, r.RecordSummary(), "lost 1 record")
	require.Contains(t, full.Missing, insights.NoMigrationFiles)
	require.NotContains(t, full.Explain(), "nothing pending")
	findings, migration := afgate.MigrationFindings(full, afreport.Configure(nil))
	require.Nil(t, migration.PendingCount())
	require.True(t, slices.ContainsFunc(findings, func(f afreport.Finding) bool { return f.Rule == afgate.RuleRecordLoss }))
	run := afreport.Run{Migration: migration, Findings: findings, Workflows: []afreport.Workflow{{Name: "home", Verdict: afreport.VerdictPass}}}
	require.Contains(t, run.Markdown(), "Migration command tried")
	require.NotContains(t, run.Markdown(), "nothing pending")
}

func TestMissingMigrationCommandIsNotAPass(t *testing.T) {
	const reason = "The migration checks did not run because no service declares a migrate command."
	full := insights.Full{Blocked: []string{reason}, Missing: []string{reason}}
	findings, migration := afgate.MigrationFindings(full, afreport.Configure(nil))
	require.Len(t, findings, 1)
	require.True(t, findings[0].NotChecked)
	require.Equal(t, reason, findings[0].Title)
	require.NotContains(t, migration.Notes, reason)
	require.Nil(t, migration.PendingCount())

	// An application without migrations has nothing to check, so it still gets a yes.
	none := insights.Full{Blocked: []string{insights.NoMigrations}, Missing: []string{insights.NoMigrations}}
	findings, migration = afgate.MigrationFindings(none, afreport.Configure(nil))
	require.Empty(t, findings)
	require.Contains(t, migration.Notes, insights.NoMigrations)

	// It does not hide another reason beside it.
	none.Blocked = append(none.Blocked, reason)
	findings, _ = afgate.MigrationFindings(none, afreport.Configure(nil))
	require.Len(t, findings, 1)
	require.Equal(t, reason, findings[0].Title)
}
