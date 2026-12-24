package masking_test

// A REWRITE THAT CHANGES NO ROW IS NOT A REWRITE.
//
// Each row is rewritten by a statement that names it, and Postgres answers
// UPDATE 0 without an error when something takes the row out of that
// statement's reach. The run counted the row as masked all the same.

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

// policySchema is a table every role may read and only half of which the
// masking role may update, which is what a policy written for the application
// looks like to a role it was not written for.
const policySchema = `
CREATE TABLE members (id integer PRIMARY KEY, full_name text NOT NULL);
INSERT INTO members SELECT g, 'Real Name ' || g FROM generate_series(1, 20) g;
ALTER TABLE members ENABLE ROW LEVEL SECURITY;
CREATE POLICY members_read ON members FOR SELECT USING (true);
CREATE POLICY members_write ON members FOR UPDATE USING (id <= 10);
`

// asRoleWithoutOwnership makes a role that owns nothing and may read and update
// the named table, switches the connection to it, and returns what switches
// back. A superuser and a table's owner are exempt from row security, so a
// policy only shows to a role that is neither.
//
// The role is dropped when the test ends, before the database is: cleanups run
// last registered first, and the database's was registered when it was opened.
// A test that uses this must not close the connection itself.
func asRoleWithoutOwnership(t *testing.T, conn *pgx.Conn, table string) func() {
	t.Helper()
	ctx := context.Background()
	var database string
	require.NoError(t, conn.QueryRow(ctx, `SELECT current_database()`).Scan(&database))
	// A role belongs to the server and not to the database, so it is named
	// after the database, which is already unique to this test and this run.
	role := pgx.Identifier{"role_" + database}.Sanitize()
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `RESET ROLE`)
		_, _ = conn.Exec(ctx, `DROP OWNED BY `+role)
		_, _ = conn.Exec(ctx, `DROP ROLE IF EXISTS `+role)
	})
	_, err := conn.Exec(ctx, `CREATE ROLE `+role+`; GRANT USAGE ON SCHEMA public TO `+role+
		`; GRANT SELECT, UPDATE ON `+pgx.Identifier{table}.Sanitize()+` TO `+role+`; SET ROLE `+role)
	require.NoError(t, err)
	return func() {
		_, err := conn.Exec(ctx, `RESET ROLE`)
		require.NoError(t, err)
	}
}

func TestApply_ARowTheRewriteDidNotChangeStopsTheRun(t *testing.T) {
	conn, _ := openLiveDatabase(t, policySchema)
	ctx := context.Background()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rules.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))

	back := asRoleWithoutOwnership(t, conn, "members")
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	back()

	require.Error(t, err, "ten rows the role may read and not update were counted as masked")
	require.Contains(t, err.Error(), "public.members")
	require.Contains(t, err.Error(), "changed no row")
	require.NotContains(t, err.Error(), "Real Name", "the refusal quotes a value")
	// The rows the role could update were written on the same transaction as
	// the ones it could not, and that transaction is not kept.
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM members WHERE full_name LIKE 'Real Name%'`),
		"the table was left partly rewritten by a run that reported it could not finish")
}

// A partitioned table with no primary key is read and rewritten through its
// parent, and a ctid names a row only inside one partition: the first row of
// each partition is at (0,1). Each row is rewritten on its own and with its own
// values, and the run finishes.
func TestApply_AKeylessPartitionedTableIsRewrittenOneRowAtATime(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE visits (occurred_at timestamptz NOT NULL, visitor_email text NOT NULL) PARTITION BY RANGE (occurred_at);
CREATE TABLE visits_2026_01 PARTITION OF visits FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
CREATE TABLE visits_2026_02 PARTITION OF visits FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
INSERT INTO visits VALUES ('2026-01-15', 'first.visitor@example.test'), ('2026-02-15', 'second.visitor@example.test');
`)
	defer done()
	ctx := context.Background()
	require.EqualValues(t, 1, queryOne(t, conn,
		`SELECT count(DISTINCT ctid) FROM visits`), "the fixture no longer has two rows at one ctid")

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "visits", Column: "occurred_at", Transform: "preserve", Why: "decided"},
	})
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rules.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM visits WHERE visitor_email LIKE '%.visitor@%'`))
	require.EqualValues(t, 2, queryOne(t, conn, `SELECT count(DISTINCT visitor_email) FROM visits`),
		"both rows hold the masked value of one of them")
}
