package insights_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	gates "github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	reports "github.com/antifailure/antifailure/engine/internal/report"
)

func waitOn(t *testing.T, waits []insights.Wait, table string) insights.Wait {
	t.Helper()
	for _, w := range waits {
		if w.Table == table {
			return w
		}
	}
	t.Fatalf("nobody waited for %s: %+v", table, waits)
	return insights.Wait{}
}

// A false waiting time is worse than none. Each of these runs for more than a second
// and stops nobody for longer than a moment.
func TestWaits_AHarmlessMigrationStaysQuiet(t *testing.T) {
	const nextFile = "-- the next file\n"
	for name, sql := range map[string]string{
		"new_table": "CREATE TABLE t (id int, order_id bigint);" + nextFile + "ALTER TABLE t ADD x int;\nSELECT pg_sleep(1.2);",
		"late_lock": "SELECT count(*) FROM orders;\nSELECT pg_sleep(1.2);\nALTER TABLE orders ADD COLUMN x text;",
		// Longer than the limit that fails a check, and nobody waited for more than a moment.
		"late_alter":   "UPDATE orders SET note = 'x' WHERE id < 100;\nSELECT pg_sleep(2.3);\nALTER TABLE orders ADD COLUMN z text;",
		"insert":       "INSERT INTO orders (user_id, status, total_cents) SELECT 1, 'paid', 1;\nSELECT pg_sleep(1.2);",
		"read":         "SELECT * FROM orders LIMIT 1;\nSELECT pg_sleep(1.2);",
		"concurrently": "CREATE INDEX CONCURRENTLY o_note ON orders (note);",
		"validate":     "BEGIN;\nALTER TABLE orders ADD CONSTRAINT c CHECK (total_cents > 0) NOT VALID;\nCOMMIT;\nALTER TABLE orders VALIDATE CONSTRAINT c;\nSELECT pg_sleep(1.2);",
		"ledger":       "UPDATE alembic_version SET v = 2 WHERE pg_sleep(0.7) IS NOT NULL;\nSELECT pg_sleep(1.2);",
		"constant":     "ALTER TABLE orders ADD COLUMN y int NOT NULL DEFAULT 5;",
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, "waits_quiet_"+name)
			defer done()
			_, err := db.conn.Exec(context.Background(), "CREATE TABLE alembic_version (v int); INSERT INTO alembic_version VALUES (1)")
			require.NoError(t, err)
			first, second, _ := strings.Cut(sql, nextFile)
			r := rehearse(t, db, map[string]string{"001.sql": first, "002.sql": second + "\nSELECT 1;"})
			require.False(t, r.Failed, r.Error)
			require.NotNil(t, r.Waits, "nobody looked")
			for _, w := range r.Waits {
				t.Logf("%s %s %.0fms", w.Table, w.Stops, w.MS)
				require.False(t, w.Matters(), "%+v", w)
			}
			found, _ := gates.MigrationFindings(insights.Full{Rehearsal: &r}, reports.Configure(nil))
			for _, f := range found {
				require.NotEqual(t, gates.RuleMigrationLock, f.Rule, "%+v", f)
			}
		})
	}
}

func TestWaits_SaysWhatWasNotPossibleAndWhichLineDidIt(t *testing.T) {
	const quick = "-- a comment; with 'marks\nCREATE TABLE fresh (id int);\n\n"
	for name, c := range map[string]struct {
		sql   string
		stops insights.Stops
		line  int
		kept  bool
		fix   string
	}{
		"index":  {quick + "CREATE INDEX o_note\n  ON orders (note);\nSELECT pg_sleep(1.2);", insights.StopsWrites, 4, true, "migration of its own"},
		"alter":  {quick + "ALTER TABLE orders ADD COLUMN x text;\nUPDATE orders SET x = 'secret' WHERE pg_sleep(1.2) IS NOT NULL AND id = 1;", insights.StopsAll, 4, true, "migration of its own"},
		"update": {quick + "UPDATE orders SET note = 'secret' WHERE id = 1 AND pg_sleep(1.2) IS NOT NULL;", insights.StopsRows, 4, false, "small steps"},
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, "waits_line_"+strings.NewReplacer(" ", "_", ",", "").Replace(name))
			defer done()
			files := map[string]string{"001.sql": c.sql}
			r := rehearse(t, db, files)
			require.False(t, r.Failed, r.Error)
			insights.Place(migrationsFS(files), r.Waits, nil)
			w := waitOn(t, r.Waits, "orders")
			require.Equal(t, c.stops, w.Stops)
			require.GreaterOrEqual(t, w.MS, 1000.0)
			require.Equal(t, "migrations/001.sql", w.Path)
			require.Equal(t, c.line, w.Line)
			require.Equal(t, c.kept, w.Kept)
			require.Contains(t, w.Fix, c.fix)
			require.NotContains(t, w.Detail(), "secret")
			t.Log(w.Title(), w.Detail())
		})
	}
}

// Each of these locks something of the app for longer than the limit that fails a check.
func TestWaits_NoLongLockIsLeftOutInSilence(t *testing.T) {
	const long, nextFile = "\nSELECT pg_sleep(2.4);", "-- the next file\n"
	for name, c := range map[string]struct{ sql, table string }{
		"renamed_here":    {"ALTER TABLE orders RENAME TO purchases;" + long, "orders"},
		"renamed_before":  {"ALTER TABLE orders RENAME TO purchases;" + nextFile + "ALTER TABLE purchases ADD COLUMN x text;" + long, "purchases"},
		"made_again":      {"DROP TABLE bird_migrations; CREATE TABLE bird_migrations (id int);" + nextFile + "CREATE INDEX i ON bird_migrations (id);" + long, "bird_migrations"},
		"name_of_the_app": {"ALTER TABLE bird_migrations ADD COLUMN x text;" + long, "bird_migrations"},
		"a_view":          {"DROP VIEW seen;" + long, "seen"},
		"a_sequence":      {"ALTER SEQUENCE numbers RESTART;" + long, "numbers"},
		"with_a_sequence": {"ALTER TABLE birds ALTER COLUMN id TYPE bigint;" + long, "birds"},
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, "waits_all_"+name)
			defer done()
			_, err := db.conn.Exec(context.Background(), `CREATE TABLE bird_migrations (id int); CREATE VIEW seen AS SELECT 1 AS id;
CREATE SEQUENCE numbers; CREATE TABLE birds (id int GENERATED ALWAYS AS IDENTITY)`)
			require.NoError(t, err)
			first, second, _ := strings.Cut(c.sql, nextFile)
			r := rehearse(t, db, map[string]string{"001.sql": first, "002.sql": second + "\nSELECT 1;"})
			require.False(t, r.Failed, r.Error)
			found, _ := gates.MigrationFindings(insights.Full{Rehearsal: &r}, reports.Configure(nil))
			var locked []string
			for _, f := range found {
				if f.Rule == gates.RuleMigrationLock && f.Level == reports.LevelFail {
					locked = append(locked, f.Where)
					t.Log(f.Title, f.Detail)
				}
			}
			require.Equal(t, []string{c.table}, locked, "%+v", r.Waits)
		})
	}
}

// A role that may not see the sessions of others still sees their locks.
func TestWaits_AWatcherThatMayNotSeeTheMigration(t *testing.T) {
	db, done := requireDatabase(t, "waits_role")
	defer done()
	ctx := context.Background()
	const role = "af_insights_waits_watcher"
	_, err := db.conn.Exec(ctx, "DROP ROLE IF EXISTS "+role+"; CREATE ROLE "+role)
	require.NoError(t, err)
	defer func() { _, _ = db.conn.Exec(ctx, "DROP ROLE IF EXISTS "+role) }()
	_, err = db.watch.Exec(ctx, "SET ROLE "+role)
	require.NoError(t, err)
	r := rehearse(t, db, map[string]string{"001.sql": "ALTER TABLE orders ADD COLUMN x text;\nSELECT pg_sleep(1.2);"})
	require.False(t, r.Failed, r.Error)
	w := waitOn(t, r.Waits, "orders")
	require.GreaterOrEqual(t, w.MS, 1000.0)
	require.NotContains(t, w.Detail(), "privilege")
}

// The rewrite is real here, and nothing sleeps.
func TestWaits_ARewriteOfABigTable(t *testing.T) {
	db, done := requireDatabase(t, "waits_big")
	defer done()
	_, err := db.conn.Exec(context.Background(), "CREATE TABLE big AS SELECT g AS id, md5(g::text) AS a FROM generate_series(1, 1500000) g; ANALYZE big")
	require.NoError(t, err)
	files := map[string]string{"001.sql": "ALTER TABLE big ALTER COLUMN id TYPE bigint;"}
	r := rehearse(t, db, files)
	require.False(t, r.Failed, r.Error)
	w := waitOn(t, r.Waits, "big")
	t.Log(w.Title(), w.MS, r.Statements[0].MS, r.TotalMS)
	require.Equal(t, insights.StopsAll, w.Stops)
	require.Greater(t, w.MS, r.Statements[0].MS/2)
	require.LessOrEqual(t, w.MS, r.TotalMS+5, "more than the statement and its COMMIT took")
	require.InDelta(t, 1500000, w.Rows, 50000)
	require.False(t, w.Kept)
	require.Contains(t, w.Fix, "new type")
}

// The migration is quick, and everybody waits behind it all the same.
func TestWaits_AMigrationThatWaitsMakesOthersWait(t *testing.T) {
	db, done := requireDatabase(t, "waits_queue")
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	reader, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	defer func() { _ = reader.Close(ctx) }()
	app, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	defer func() { _ = app.Close(ctx) }()
	reading := make(chan error, 1)
	go func() {
		_, err := reader.Exec(ctx, "SELECT pg_sleep(2.5), 'secret' FROM orders LIMIT 1")
		reading <- err
	}()
	served := make(chan error, 1)
	go func() {
		// It comes after the ALTER, or it would not have to wait.
		for ctx.Err() == nil {
			var queued bool
			if err := app.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted)").Scan(&queued); err != nil || queued {
				break
			}
		}
		_, err := app.Exec(ctx, "SELECT note FROM orders WHERE note = 'secret'")
		served <- err
	}()
	time.Sleep(300 * time.Millisecond)
	r := rehearse(t, db, map[string]string{"001.sql": "ALTER TABLE orders ADD COLUMN x text;"})
	require.NoError(t, <-reading)
	require.NoError(t, <-served)
	require.False(t, r.Failed, r.Error)
	w := waitOn(t, r.Waits, "orders")
	t.Log(w.Title(), w.Detail(), w.Fix)
	require.Equal(t, insights.StopsAll, w.Stops)
	require.Greater(t, w.QueuedMS, 700.0)
	require.Less(t, w.MS, 2500.0)
	require.Contains(t, w.Behind, "pg_sleep")
	require.Less(t, w.HeldMS, 300.0, "it had to wait, and then it was quick")
	found, _ := gates.MigrationFindings(insights.Full{Rehearsal: &r}, reports.Policy{LockWarnMS: 500, LockFailMS: 600})
	lock := slices.IndexFunc(found, func(f reports.Finding) bool { return f.Rule == gates.RuleMigrationLock })
	require.GreaterOrEqual(t, lock, 0)
	require.Equal(t, reports.LevelWarn, found[lock].Level, "what is slow is the query of somebody else")
	require.Contains(t, w.Fix, "lock_timeout")
	require.NotContains(t, w.Detail(), "secret")
}

// The rehearsal lets a migration stand before its COMMIT until somebody has looked, and
// production does not. Here each look takes long, and the lock itself is short.
func TestWaits_OurOwnLooksAreNotCounted(t *testing.T) {
	db, done := requireDatabase(t, "waits_ours")
	defer done()
	looks := insights.SlowLooks(context.Background(), db.watch, 700*time.Millisecond)
	tx, err := db.conn.Begin(context.Background())
	require.NoError(t, err)
	_, err = tx.Exec(context.Background(), "LOCK TABLE orders IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	looks.BeforeCommit(context.Background())
	looks.BeforeCommit(context.Background())
	require.NoError(t, tx.Commit(context.Background()))
	w := waitOn(t, looks.Waits(), "orders")
	require.Less(t, w.MS, 400.0, "the wait for the looks was counted")
}

// Two schemas have a table of the same name, and nobody can tell which one it is.
func TestWaits_TwoTablesOfOneName(t *testing.T) {
	db, done := requireDatabase(t, "waits_twice")
	defer done()
	ctx := context.Background()
	const index = "CREATE INDEX a_note ON log (note);"
	of := func(other string) (insights.Wait, string) {
		_, err := db.conn.Exec(ctx, `DROP SCHEMA IF EXISTS old CASCADE; DROP TABLE IF EXISTS log; CREATE SCHEMA old;
CREATE TABLE log AS SELECT g AS id, g::text AS note FROM generate_series(1, 20000) g; `+other+"; ANALYZE")
		require.NoError(t, err)
		schema, err := insights.CaptureSchema(ctx, db.conn)
		require.NoError(t, err)
		fix := ""
		for _, l := range insights.Lint(insights.Split("1.sql", index), schema, 1) {
			if l.Rule == insights.RuleIndexNotConcurrent {
				fix = l.Fix
			}
		}
		r := rehearse(t, db, map[string]string{"001.sql": index})
		require.False(t, r.Failed, r.Error)
		return waitOn(t, r.Waits, "log"), fix
	}
	one, fix := of("SELECT 1")
	require.Positive(t, one.Rows)
	require.Contains(t, one.Fix+fix, "CONCURRENTLY")
	require.NotEmpty(t, fix)
	same, fix := of("CREATE TABLE old.log (id int)")
	require.Zero(t, same.Rows, "the rows of which one")
	require.NotEmpty(t, fix, "neither has partitions")
	mixed, fix := of("CREATE TABLE old.log (id int) PARTITION BY RANGE (id)")
	require.Empty(t, mixed.Fix)
	require.Empty(t, fix)
}

// Our own advice for a view that is slow to refresh stops nobody who reads it.
func TestWaits_ARefreshThatLetsPeopleRead(t *testing.T) {
	db, done := requireDatabase(t, "waits_view")
	defer done()
	_, err := db.conn.Exec(context.Background(), `CREATE MATERIALIZED VIEW sums AS SELECT 1 AS id, pg_sleep(0.7)::text AS slow; CREATE UNIQUE INDEX ON sums (id)`)
	require.NoError(t, err)
	for how, waits := range map[string]bool{"": true, "CONCURRENTLY ": false} {
		r := rehearse(t, db, map[string]string{"001.sql": "REFRESH MATERIALIZED VIEW " + how + "sums;"})
		require.False(t, r.Failed, r.Error)
		require.Equal(t, waits, slices.ContainsFunc(r.Waits, insights.Wait.Matters), "%s%+v", how, r.Waits)
	}
}

// Every partition is locked with its table, and that is one wait and not three.
func TestWaits_ATableWithPartitionsIsOneTable(t *testing.T) {
	db, done := requireDatabase(t, "waits_parts")
	defer done()
	_, err := db.conn.Exec(context.Background(), `CREATE TABLE log (id int, note text) PARTITION BY RANGE (id);
CREATE TABLE log_a PARTITION OF log FOR VALUES FROM (0) TO (10); CREATE TABLE log_b PARTITION OF log FOR VALUES FROM (10) TO (20)`)
	require.NoError(t, err)
	r := rehearse(t, db, map[string]string{"001.sql": "CREATE INDEX log_note ON log (note);\nSELECT pg_sleep(1);"})
	require.False(t, r.Failed, r.Error)
	require.Len(t, r.Waits, 1, "%+v", r.Waits)
	require.Equal(t, "log", r.Waits[0].Table)
}

// Nobody may read "no lock" where nobody looked. The limit that fails a check is 2s.
func TestWaits_ALookThatFailedIsNotAnAnswer(t *testing.T) {
	const held = "LOCK TABLE orders IN SHARE MODE;\nSELECT pg_sleep(2.4);"
	for name, sql := range map[string]string{
		"lost_in_the_middle":  "LOCK TABLE customers IN SHARE MODE;\nSELECT pg_sleep(0.4);\nSELECT pg_terminate_backend(%d);\n" + held,
		"lost_before_a_look":  "SELECT pg_sleep(2.4);\n" + held,
		"only_the_waits_fail": "SELECT %d;\nLOCK TABLE pg_catalog.pg_index IN ACCESS EXCLUSIVE MODE;\n" + held,
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, "waits_"+name)
			defer done()
			ctx := context.Background()
			_, err := db.conn.Exec(ctx, "CREATE TABLE IF NOT EXISTS customers (id int)")
			require.NoError(t, err)
			var pid int
			require.NoError(t, db.watch.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid))
			if name == "lost_before_a_look" {
				_, err = db.conn.Exec(ctx, "SELECT pg_terminate_backend($1)", pid)
				require.NoError(t, err)
			} else {
				sql = fmt.Sprintf(sql, pid)
			}
			r := rehearse(t, db, map[string]string{"001.sql": sql})
			require.False(t, r.Failed, r.Error)
			require.GreaterOrEqual(t, r.LocksUnreadMS, 2300.0)
			require.Equal(t, name != "only_the_waits_fail", r.LocksCutOff)
			if name == "lost_before_a_look" {
				require.Nil(t, r.Waits)
			}
			found, m := gates.MigrationFindings(insights.Full{Rehearsal: &r}, reports.Configure(nil))
			run := reports.Run{Findings: found, Migration: m, Workflows: []reports.Workflow{{Name: "w", Verdict: reports.VerdictPass}}}
			require.Contains(t, run.Markdown(), "Nobody could check how long the migrations held their locks.")
			require.Contains(t, run.Markdown(), "The first look that failed said: ")
			require.NotContains(t, run.Markdown(), "Ready to merge")
		})
	}
}

// The linter knows the same statements. Measured, there is one finding with one cure.
func TestWaits_ASlowIndexIsOneFinding(t *testing.T) {
	db, done := requireDatabase(t, "waits_one")
	defer done()
	_, err := db.conn.Exec(context.Background(), `CREATE TABLE empty (id bigint);
CREATE FUNCTION slowly(i bigint) RETURNS bigint IMMUTABLE LANGUAGE plpgsql AS
$$ BEGIN IF i = 1 THEN PERFORM pg_sleep(0.9); END IF; RETURN i; END $$`)
	require.NoError(t, err)
	of := func(table string, p reports.Policy) []reports.Finding {
		sql := "SELECT 1;\nCREATE INDEX by_id ON " + table + " (slowly(id));"
		r := rehearse(t, db, map[string]string{"001.sql": sql})
		require.False(t, r.Failed, r.Error)
		insights.Place(fstest.MapFS{"001.sql": {Data: []byte(sql)}}, r.Waits, nil)
		found, _ := gates.MigrationFindings(insights.Full{Rehearsal: &r}, p)
		_, err := db.conn.Exec(context.Background(), "DROP INDEX by_id")
		require.NoError(t, err)
		return found
	}
	p := reports.Configure(nil)
	slow := of("orders", p)
	require.Len(t, slow, 1)
	require.Equal(t, gates.RuleMigrationLock, slow[0].Rule)
	require.Equal(t, reports.LevelWarn, slow[0].Level)
	require.Contains(t, slow[0].Title, "Nobody can change orders for at least ")
	require.Contains(t, slow[0].Detail, "001.sql, line 2: CREATE INDEX")
	require.Equal(t, 1, strings.Count(slow[0].Fix, "CREATE INDEX CONCURRENTLY"))

	p.MigrationLint = reports.LevelFail
	slow = of("orders", p)
	require.Len(t, slow, 1)
	require.Equal(t, reports.LevelFail, slow[0].Level, "the project wants this rule to stop a merge")

	quick := of("empty", reports.Configure(nil))
	require.Len(t, quick, 2)
	require.Equal(t, "no_lock_timeout", quick[0].Rule)
	require.Equal(t, "index_not_concurrent", quick[1].Rule)
	require.Equal(t, slow[0].Fix, quick[1].Fix, "one list of cures")
}

// So is the same statement in many transactions, as in a migration that works in steps.
func TestWaits_TheSameStatementInManyTransactionsIsOneFinding(t *testing.T) {
	db, done := requireDatabase(t, "waits_again")
	defer done()
	// The steps do not take the same time. On a slow machine they never do.
	_, err := db.conn.Exec(context.Background(), "CREATE SEQUENCE steps")
	require.NoError(t, err)
	step := "BEGIN;\nLOCK TABLE orders IN ACCESS EXCLUSIVE MODE;\nSELECT pg_sleep(0.6 + 0.3 * (nextval('steps') % 3));\nCOMMIT;\n"
	r := rehearse(t, db, map[string]string{"001.sql": strings.Repeat(step, 4)})
	require.False(t, r.Failed, r.Error)
	found, _ := gates.MigrationFindings(insights.Full{Rehearsal: &r}, reports.Configure(nil))
	locks := slices.DeleteFunc(found, func(f reports.Finding) bool { return f.Rule != gates.RuleMigrationLock })
	require.Len(t, locks, 1, "%+v", found)
	require.Len(t, r.Waits, 1, "%+v", r.Waits)
	require.Greater(t, r.Waits[0].MS, 1000.0, "the longest step is the one that is told")
	require.NotContains(t, locks[0].Detail, "The same goes for", "it is one table")
}

func TestWaits_AForeignKeyIsOneStatement(t *testing.T) {
	db, done := requireDatabase(t, "waits_fk")
	defer done()
	_, err := db.conn.Exec(context.Background(), "CREATE TABLE buyers (id bigint PRIMARY KEY); ALTER TABLE orders ADD COLUMN buyer bigint")
	require.NoError(t, err)
	r := rehearse(t, db, map[string]string{"001.sql": "ALTER TABLE orders ADD CONSTRAINT b FOREIGN KEY (buyer) REFERENCES buyers (id);\nSELECT pg_sleep(0.8);"})
	require.False(t, r.Failed, r.Error)
	require.Len(t, r.Waits, 1, "%+v", r.Waits)
	require.ElementsMatch(t, []string{"orders", "buyers"}, append(r.Waits[0].Also, r.Waits[0].Table))
	require.Contains(t, r.Waits[0].Detail(), "The same goes for "+r.Waits[0].Also[0])
}
