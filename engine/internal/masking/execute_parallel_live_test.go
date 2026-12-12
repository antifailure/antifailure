package masking_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// Live tests for parallel masking (execute_parallel.go). Every database is a
// scratch one from openLiveDatabase and is dropped afterwards. The data is
// synthetic: its uuids come from md5, and no real value is in any fixture.

// parallelDDL is a Supabase shaped fixture with several independent tables, a
// cascade pair, a deferred group, a child with an unrewritten key to a hub, a
// table with a user UPDATE trigger, and evTables tables of rows each. The seven
// fixed tables are at full size; the measure test uses it as it is.
func parallelDDL(evTables, rows int) string {
	return parallelDDLScaled(evTables, rows, 1)
}

// parallelDDLSmall is parallelDDL with the seven fixed tables at a tenth of their
// size, so a row-for-row run costs a fraction of a second. Same tables, same keys,
// same units.
func parallelDDLSmall(evTables, rows int) string {
	return parallelDDLScaled(evTables, rows, 10)
}

// parallelFixedRows is the row total of the seven fixed tables that
// parallelDDLScaled builds with the same divisor.
func parallelFixedRows(div int) int {
	return 2000/div + 4000/div + 2000/div + 4000/div + 50/div + 2000/div + 500/div
}

// parallelDDLScaled builds the fixture with the fixed tables divided by div.
func parallelDDLScaled(evTables, rows, div int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `
CREATE TABLE profiles (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL, display text);
CREATE TABLE profile_notes (id integer PRIMARY KEY,
  profile_ref uuid NOT NULL REFERENCES profiles(ref) ON UPDATE CASCADE, body text);
INSERT INTO profiles SELECT g, md5('profile-' || g)::uuid, 'Profile ' || g FROM generate_series(1, %[1]d) g;
INSERT INTO profile_notes SELECT g, md5('profile-' || ((g - 1) %% %[1]d + 1))::uuid, 'note ' || g FROM generate_series(1, %[2]d) g;

CREATE TABLE ledger_accounts (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE ledger_entries (id integer PRIMARY KEY,
  account_ref uuid REFERENCES ledger_accounts(ref), amount text);
INSERT INTO ledger_accounts SELECT g, md5('account-' || g)::uuid FROM generate_series(1, %[3]d) g;
INSERT INTO ledger_entries SELECT g, md5('account-' || ((g - 1) %% %[3]d + 1))::uuid, '12.50' FROM generate_series(1, %[4]d) g;

CREATE TABLE hub_sites (id integer PRIMARY KEY, label text);
CREATE TABLE site_visits (id integer PRIMARY KEY, site_id integer REFERENCES hub_sites(id), note text);
INSERT INTO hub_sites SELECT g, 'Site ' || g FROM generate_series(1, %[5]d) g;
INSERT INTO site_visits SELECT g, (g - 1) %% %[5]d + 1, 'visit ' || g FROM generate_series(1, %[6]d) g;

CREATE TABLE audit_rows (id integer PRIMARY KEY, note text);
INSERT INTO audit_rows SELECT g, 'audit ' || g FROM generate_series(1, %[7]d) g;
CREATE FUNCTION audit_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'audit rows are append only'; END $$;
CREATE TRIGGER audit_guard BEFORE UPDATE ON audit_rows FOR EACH ROW EXECUTE FUNCTION audit_guard();
`, 2000/div, 4000/div, 2000/div, 4000/div, 50/div, 2000/div, 500/div)
	for i := 0; i < evTables; i++ {
		fmt.Fprintf(&b, "CREATE TABLE ev_%d (id integer PRIMARY KEY, owner uuid, memo text);\n", i)
		fmt.Fprintf(&b, "INSERT INTO ev_%d SELECT g, md5('owner-%d-' || g)::uuid, 'memo ' || g FROM generate_series(1, %d) g;\n",
			i, i, rows)
	}
	return b.String()
}

// parallelTables names every table parallelDDL creates, for a dump.
func parallelTables(evTables int) []string {
	names := []string{"profiles", "profile_notes", "ledger_accounts", "ledger_entries", "hub_sites", "site_visits", "audit_rows"}
	for i := 0; i < evTables; i++ {
		names = append(names, fmt.Sprintf("ev_%d", i))
	}
	return names
}

// parallelRules rewrites the fixture. Every id and every key is preserved, so
// the only changes are the values a person would call personal.
func parallelRules(evTables int) []masking.Rule {
	rules := []masking.Rule{
		{Table: "profiles", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "profiles", Column: "ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "profiles", Column: "display", Transform: "name", Why: "decided"},
		{Table: "profile_notes", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "profile_notes", Column: "profile_ref", Transform: "preserve", Why: "decided"},
		{Table: "profile_notes", Column: "body", Transform: "name", Why: "decided"},
		{Table: "ledger_accounts", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "ledger_accounts", Column: "ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "ledger_entries", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "ledger_entries", Column: "account_ref", Transform: "uuid_remap", Link: "customer", Why: "decided"},
		{Table: "ledger_entries", Column: "amount", Transform: "name", Why: "decided"},
		{Table: "hub_sites", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "hub_sites", Column: "label", Transform: "name", Why: "decided"},
		{Table: "site_visits", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "site_visits", Column: "site_id", Transform: "preserve", Why: "decided"},
		{Table: "site_visits", Column: "note", Transform: "name", Why: "decided"},
		{Table: "audit_rows", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "audit_rows", Column: "note", Transform: "name", Why: "decided"},
	}
	for i := 0; i < evTables; i++ {
		t := fmt.Sprintf("ev_%d", i)
		rules = append(rules,
			masking.Rule{Table: t, Column: "id", Transform: "preserve", Why: "decided"},
			masking.Rule{Table: t, Column: "owner", Transform: "uuid_remap", Link: "customer", Why: "decided"},
			masking.Rule{Table: t, Column: "memo", Transform: "name", Why: "decided"},
		)
	}
	return rules
}

// dumpTables reads every row of each table, in primary key order, as JSON text.
func dumpTables(t *testing.T, conn *pgx.Conn, names []string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, n := range names {
		out[n] = selectAll(t, conn, fmt.Sprintf(`SELECT row_to_json(x)::text FROM (SELECT * FROM %s ORDER BY id) x`, n))
	}
	return out
}

// connectTo opens another connection to the database conn is on, and counts how
// many it opened. The count is what shows a run was parallel.
func connectTo(conn *pgx.Conn, opened *atomic.Int32) func(context.Context) (*pgx.Conn, error) {
	cfg := conn.Config()
	return func(ctx context.Context) (*pgx.Conn, error) {
		opened.Add(1)
		return pgx.ConnectConfig(ctx, cfg.Copy())
	}
}

// Parallel and serial runs of the same plan, with the same key, leave every row
// exactly as the other, and every linked pair still joins.
func TestParallelMaskingIsRowForRowIdenticalToSerial(t *testing.T) {
	const evTables = 6
	ddl := parallelDDLSmall(evTables, 300)
	rules := parallelRules(evTables)
	names := parallelTables(evTables)

	serial, _ := openLiveDatabase(t, ddl)
	serialRes, err := deferredApply(t, serial, rules, masking.ExecutorOptions{AllowDeferredKeys: true, Parallel: 1})
	require.NoError(t, err)

	parallel, _ := openLiveDatabase(t, ddl)
	var opened atomic.Int32
	parRes, err := deferredApply(t, parallel, rules, masking.ExecutorOptions{
		AllowDeferredKeys: true, Parallel: 4, Connect: connectTo(parallel, &opened),
	})
	require.NoError(t, err, "checkForeignKeys passed, so every key still joins after the parallel run")
	require.GreaterOrEqual(t, opened.Load(), int32(2), "the parallel run opened worker connections")

	require.Equal(t, serialRes.Rows, parRes.Rows)
	require.Equal(t, serialRes.Tables, parRes.Tables)
	// Every row of every rewritten table: the seven fixed tables hold parallelFixedRows rows.
	require.EqualValues(t, parallelFixedRows(10)+evTables*300, parRes.Rows, "every row of every rewritten table")

	require.Equal(t, dumpTables(t, serial, names), dumpTables(t, parallel, names),
		"every table is row for row identical to the serial run")

	require.Equal(t, []string{"0"}, selectAll(t, parallel, `SELECT count(*)::text FROM profiles WHERE ref = md5('profile-1')::uuid`),
		"the parallel run really masked the key it was given")
	require.Equal(t, selectAll(t, parallel, `SELECT count(*)::text FROM profile_notes`),
		selectAll(t, parallel, `SELECT count(*)::text FROM profile_notes n JOIN profiles p ON p.ref = n.profile_ref`),
		"every note still joins its profile")
	require.Equal(t, selectAll(t, parallel, `SELECT count(*)::text FROM ledger_entries`),
		selectAll(t, parallel, `SELECT count(*)::text FROM ledger_entries e JOIN ledger_accounts a ON a.ref = e.account_ref`),
		"every ledger entry still joins its account")
	require.Equal(t, selectAll(t, parallel, `SELECT count(*)::text FROM site_visits`),
		selectAll(t, parallel, `SELECT count(*)::text FROM site_visits v JOIN hub_sites h ON h.id = v.site_id`),
		"every visit still joins its hub")
}

// A rewrite that orphans a child is still refused after a parallel run: the
// foreign key check runs once every worker has finished, and it names the key.
func TestParallelMaskingStillRefusesAnOrphanedChild(t *testing.T) {
	const evTables = 4
	ddl := `
CREATE TABLE orphan_parents (id integer PRIMARY KEY, ref uuid UNIQUE NOT NULL);
CREATE TABLE orphan_kids (id integer PRIMARY KEY,
  parent_ref uuid REFERENCES orphan_parents(ref));
INSERT INTO orphan_parents VALUES (1, '` + realA + `');
INSERT INTO orphan_kids VALUES (1, '` + realA + `');
`
	for i := 0; i < evTables; i++ {
		ddl += fmt.Sprintf("CREATE TABLE ev_%d (id integer PRIMARY KEY, owner uuid, memo text);\n", i)
		ddl += fmt.Sprintf("INSERT INTO ev_%d SELECT g, md5('owner-%d-' || g)::uuid, 'memo ' || g FROM generate_series(1, 50) g;\n", i, i)
	}
	rules := []masking.Rule{
		{Table: "orphan_parents", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "orphan_kids", Column: "id", Transform: "preserve", Why: "decided"},
		// The child is rewritten under a different link from its parent, so the two
		// no longer agree and the key has no parent for the child's new value.
		{Table: "orphan_kids", Column: "parent_ref", Transform: "uuid_remap", Link: "elsewhere", Why: "decided"},
	}
	for i := 0; i < evTables; i++ {
		t := fmt.Sprintf("ev_%d", i)
		rules = append(rules,
			masking.Rule{Table: t, Column: "id", Transform: "preserve", Why: "decided"},
			masking.Rule{Table: t, Column: "owner", Transform: "uuid_remap", Link: "customer", Why: "decided"},
			masking.Rule{Table: t, Column: "memo", Transform: "name", Why: "decided"},
		)
	}
	for _, parallel := range []int{1, 4} {
		conn, _ := openLiveDatabase(t, ddl)
		var opened atomic.Int32
		_, err := deferredApply(t, conn, rules, masking.ExecutorOptions{
			Parallel: parallel, Connect: connectTo(conn, &opened),
		})
		require.Error(t, err, "parallel %d", parallel)
		require.Contains(t, err.Error(), "masking broke 1 foreign keys", "parallel %d", parallel)
		require.NotContains(t, err.Error(), realA, "the error names no value")
	}
}

// One worker fails and the run reports that failure, not a cancellation a sibling
// caused, and the rest of the run stops rather than writing its whole table.
func TestParallelMaskingWorkerFailureStopsTheRest(t *testing.T) {
	const bigRows = 200000
	ddl := fmt.Sprintf(`
CREATE TABLE big_rows (id integer PRIMARY KEY, memo text);
INSERT INTO big_rows SELECT g, 'memo ' || g FROM generate_series(1, %d) g;
CREATE TABLE broken_rows (id integer PRIMARY KEY, memo text);
INSERT INTO broken_rows SELECT g, 'memo ' || g FROM generate_series(1, 10) g;
ALTER TABLE broken_rows ADD CONSTRAINT never_valid CHECK (false) NOT VALID;
`, bigRows)
	rules := []masking.Rule{
		{Table: "big_rows", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "big_rows", Column: "memo", Transform: "name", Why: "decided"},
		{Table: "broken_rows", Column: "id", Transform: "preserve", Why: "decided"},
		{Table: "broken_rows", Column: "memo", Transform: "name", Why: "decided"},
	}
	conn, _ := openLiveDatabase(t, ddl)
	var opened atomic.Int32
	res, err := deferredApply(t, conn, rules, masking.ExecutorOptions{
		Parallel: 4, Connect: connectTo(conn, &opened),
	})
	require.Error(t, err, "a worker's failure fails the run")
	require.Contains(t, err.Error(), "broken_rows", "the error names the table that failed")
	require.NotErrorIs(t, err, context.Canceled, "the sibling's cancellation is not what gets reported")
	require.Less(t, res.Rows, int64(bigRows), "the other worker stopped before it finished its table")
	require.True(t, res.Rows%20000 == 0 || res.Rows == 0, "committed rows are whole chunks, got %d", res.Rows)
}

// A run is serial, with no worker connection opened, when the plan has one unit,
// when checkpoints are kept, when Parallel is one, and when there is no Connect.
func TestParallelMaskingFallsBackToSerialWithOneUnitOrCheckpointsOrNoConnect(t *testing.T) {
	t.Run("one unit", func(t *testing.T) {
		conn, _ := openLiveDatabase(t, `
CREATE TABLE audit_rows (id integer PRIMARY KEY, note text);
INSERT INTO audit_rows SELECT g, 'audit ' || g FROM generate_series(1, 500) g;`)
		rules := []masking.Rule{
			{Table: "audit_rows", Column: "id", Transform: "preserve", Why: "decided"},
			{Table: "audit_rows", Column: "note", Transform: "name", Why: "decided"},
		}
		var opened atomic.Int32
		res, err := deferredApply(t, conn, rules, masking.ExecutorOptions{Parallel: 4, Connect: connectTo(conn, &opened)})
		require.NoError(t, err)
		require.EqualValues(t, 500, res.Rows)
		require.Zero(t, opened.Load())
	})

	t.Run("checkpoints are kept", func(t *testing.T) {
		const evTables = 4
		conn, _ := openLiveDatabase(t, parallelDDLSmall(evTables, 100))
		cp := &recordingCheckpoints{}
		var opened atomic.Int32
		res, err := deferredApply(t, conn, parallelRules(evTables), masking.ExecutorOptions{
			AllowDeferredKeys: true, Parallel: 4, Connect: connectTo(conn, &opened), Checkpoints: cp,
		})
		require.NoError(t, err)
		require.Zero(t, opened.Load(), "checkpoints are shared state, so the run is serial")
		require.NotEmpty(t, cp.loads, "the serial path consulted the checkpoints")
		require.Positive(t, res.Rows)
	})

	t.Run("parallel of one", func(t *testing.T) {
		const evTables = 4
		conn, _ := openLiveDatabase(t, parallelDDLSmall(evTables, 100))
		var opened atomic.Int32
		_, err := deferredApply(t, conn, parallelRules(evTables), masking.ExecutorOptions{
			AllowDeferredKeys: true, Parallel: 1, Connect: connectTo(conn, &opened),
		})
		require.NoError(t, err)
		require.Zero(t, opened.Load())
	})

	t.Run("no connect", func(t *testing.T) {
		const evTables = 4
		conn, _ := openLiveDatabase(t, parallelDDLSmall(evTables, 100))
		res, err := deferredApply(t, conn, parallelRules(evTables), masking.ExecutorOptions{
			AllowDeferredKeys: true, Parallel: 4,
		})
		require.NoError(t, err, "without Connect the run is serial and still complete")
		require.Positive(t, res.Rows)
	})
}

// recordingCheckpoints has no saved progress and records each load.
type recordingCheckpoints struct{ loads []string }

func (c *recordingCheckpoints) Save(context.Context, string, string) error { return nil }

func (c *recordingCheckpoints) Load(_ context.Context, table string) (string, bool, error) {
	c.loads = append(c.loads, table)
	return "", false, nil
}

func (c *recordingCheckpoints) Clear(context.Context) error { return nil }

// Progress reaches the callback one report at a time, so a plain counter in the
// caller is safe under -race even with workers reporting at once.
func TestParallelMaskingSerializesProgress(t *testing.T) {
	const evTables = 12
	conn, _ := openLiveDatabase(t, parallelDDLSmall(evTables, 100))
	finished := 0
	var opened atomic.Int32
	res, err := deferredApply(t, conn, parallelRules(evTables), masking.ExecutorOptions{
		AllowDeferredKeys: true, Parallel: 4, Connect: connectTo(conn, &opened),
		Progress: func(p masking.Progress) {
			if p.Finished {
				finished++
			}
		},
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, opened.Load(), int32(2))
	require.Equal(t, res.Tables, finished, "one finished report per table, counted without a lock")
}

// TestParallelMaskingMeasure logs rows a second for a serial and a parallel run of
// the same fixture, at about 400 thousand rows. It runs only when AF_MASK_MEASURE is 1.
func TestParallelMaskingMeasure(t *testing.T) {
	if os.Getenv("AF_MASK_MEASURE") != "1" {
		t.Skip("set AF_MASK_MEASURE=1 to measure serial against parallel masking")
	}
	const evTables = 12
	ddl := parallelDDL(evTables, 33334)
	rules := parallelRules(evTables)

	serial, _ := openLiveDatabase(t, ddl)
	start := time.Now()
	serialRes, err := deferredApply(t, serial, rules, masking.ExecutorOptions{AllowDeferredKeys: true, Parallel: 1})
	require.NoError(t, err)
	serialTook := time.Since(start)

	parallel, _ := openLiveDatabase(t, ddl)
	var opened atomic.Int32
	start = time.Now()
	parRes, err := deferredApply(t, parallel, rules, masking.ExecutorOptions{
		AllowDeferredKeys: true, Parallel: 4, Connect: connectTo(parallel, &opened),
	})
	require.NoError(t, err)
	parTook := time.Since(start)

	t.Logf("rows %d (serial) and %d (parallel), %d worker connections", serialRes.Rows, parRes.Rows, opened.Load())
	t.Logf("serial:   %s, %.0f rows/s", serialTook.Round(time.Millisecond), float64(serialRes.Rows)/serialTook.Seconds())
	t.Logf("parallel: %s, %.0f rows/s, %.2fx", parTook.Round(time.Millisecond),
		float64(parRes.Rows)/parTook.Seconds(), serialTook.Seconds()/parTook.Seconds())
}
