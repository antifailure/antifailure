package masking_test

// A MATERIALIZED VIEW HOLDS WHAT ITS TABLES HELD WHEN IT WAS LAST REFRESHED.
//
// The copy refreshes every one from the tables as production had them. Masking
// rewrites the tables, and a view that is not refreshed afterwards keeps the
// values the rewrite replaced: the table says fake addresses and the directory
// built from it says real ones.

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

// matViewSchema has a view over the table, a second view over the first whose
// name sorts before it, so refreshing in name order would recompute the second
// from the first one's unmasked rows, a third that reads the first through an
// ordinary view and sorts before it too, and a view that was never populated.
const matViewSchema = `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW customer_directory AS SELECT id, email FROM customers;
CREATE MATERIALIZED VIEW a_recent_customers AS SELECT email FROM customer_directory WHERE id > 10;
CREATE VIEW directory_lookup AS SELECT id, email FROM customer_directory;
CREATE MATERIALIZED VIEW a_looked_up AS SELECT email FROM directory_lookup WHERE id <= 5;
CREATE MATERIALIZED VIEW never_filled AS SELECT email FROM customers WITH NO DATA;
`

// matViewClock is the run's clock. Only Result.Duration reads it.
func matViewClock() clock.Clock { return clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) }

// defaultPlan is the plan the built in rules make for whatever conn holds.
func defaultPlan(t *testing.T, conn *pgx.Conn) masking.Plan {
	t.Helper()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rules.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	return plan
}

func TestApply_AMaterializedViewIsRecomputedFromTheMaskedTables(t *testing.T) {
	conn, done := openLiveDatabase(t, matViewSchema)
	defer done()
	ctx := context.Background()
	plan := defaultPlan(t, conn)

	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: matViewClock()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM customers WHERE email LIKE '%@realcorp.com'`),
		"the table itself is not masked, so nothing below is measured")
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM customer_directory`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM customer_directory WHERE email LIKE '%@realcorp.com'`),
		"the view still holds the addresses production had")
	require.Zero(t, queryOne(t, conn,
		`SELECT count(*) FROM customer_directory d JOIN customers c ON c.id = d.id WHERE c.email <> d.email`),
		"the view does not hold what its table holds now")
	require.EqualValues(t, 10, queryOne(t, conn, `SELECT count(*) FROM a_recent_customers`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM a_recent_customers WHERE email LIKE '%@realcorp.com'`),
		"a view built on another view was refreshed before the one it reads, and kept its rows")
	require.EqualValues(t, 5, queryOne(t, conn, `SELECT count(*) FROM a_looked_up`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM a_looked_up WHERE email LIKE '%@realcorp.com'`),
		"a view that reads another through an ordinary view was refreshed before the one it reads, and kept its rows")
	require.Zero(t, queryOne(t, conn,
		`SELECT count(*) FROM pg_class WHERE relname = 'never_filled' AND relispopulated`),
		"a view that was never populated was populated by the run")
}

// A plan that rewrites nothing leaves the views alone: they hold what the
// tables hold, and refreshing them would be work for no change.
func TestApply_APlanThatRewritesNothingRefreshesNoView(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE counters (id integer PRIMARY KEY, amount bigint);
INSERT INTO counters VALUES (1, 10);
CREATE MATERIALIZED VIEW counter_totals AS SELECT sum(amount) AS total FROM counters;
UPDATE counters SET amount = 99;`)
	defer done()
	plan := defaultPlan(t, conn)
	require.Empty(t, plan.Tables, "the fixture is meant to hold nothing a rule rewrites")

	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: matViewClock()})
	require.NoError(t, err)
	_, err = exec.Apply(context.Background(), conn, plan)
	require.NoError(t, err)
	require.EqualValues(t, 10, queryOne(t, conn, `SELECT total::bigint FROM counter_totals`),
		"the view was refreshed by a run that rewrote nothing")
}

// A parallel run has its own way out of Apply, so it has its own place to
// forget the views. This one reads two tables that are rewritten on different
// connections, which is why the refresh waits for every worker.
func TestParallelMasking_AMaterializedViewIsRecomputedOnceEveryWorkerHasFinished(t *testing.T) {
	conn, _ := openLiveDatabase(t, `
CREATE TABLE buyers (id integer PRIMARY KEY, email text NOT NULL);
CREATE TABLE sellers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO buyers SELECT g, 'buyer' || g || '@realcorp.com' FROM generate_series(1, 30) g;
INSERT INTO sellers SELECT g, 'seller' || g || '@realcorp.com' FROM generate_series(1, 30) g;
CREATE MATERIALIZED VIEW everybody AS SELECT email FROM buyers UNION ALL SELECT email FROM sellers;`)

	var opened atomic.Int32
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{
		Clock: matViewClock(), Parallel: 4, Connect: connectTo(conn, &opened),
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, opened.Load(), int32(2), "the run was serial, so the parallel way out was not taken")

	require.EqualValues(t, 60, queryOne(t, conn, `SELECT count(*) FROM everybody`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM everybody WHERE email LIKE '%@realcorp.com'`),
		"the view still holds the addresses production had")
}

// A temporary view belongs to the session that made it and is not part of the
// copy. Postgres lets another session refresh it, so the run has to leave it
// alone itself: a refresh gives a view new storage, so its relfilenode is what
// says whether the run touched it.
func TestApply_AnotherSessionsTemporaryViewIsLeftAlone(t *testing.T) {
	conn, done := openLiveDatabase(t, matViewSchema)
	defer done()
	ctx := context.Background()
	plan := defaultPlan(t, conn)

	other, err := pgx.ConnectConfig(ctx, conn.Config().Copy())
	require.NoError(t, err)
	defer func() { _ = other.Close(context.Background()) }()
	_, err = other.Exec(ctx, `CREATE MATERIALIZED VIEW pg_temp.session_directory AS SELECT email FROM public.customers`)
	require.NoError(t, err)
	storage := `SELECT relfilenode::int8 FROM pg_class WHERE oid = 'pg_temp.session_directory'::regclass`
	before := queryOne(t, other, storage)

	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: matViewClock()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM customer_directory WHERE email LIKE '%@realcorp.com'`),
		"the run did not refresh the copy's own views, so nothing below is measured")
	require.Equal(t, before, queryOne(t, other, storage), "the run refreshed a temporary view another session owns")
}

// fragileViewSchema has a view whose query takes the rows the copy holds and
// refuses the masked ones: once an address is no longer at realcorp.com it casts
// a string to an integer, and Postgres puts that string in its message.
const fragileViewSchema = `
CREATE TABLE buyers (id integer PRIMARY KEY, email text NOT NULL);
CREATE TABLE sellers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO buyers SELECT g, 'buyer' || g || '@realcorp.com' FROM generate_series(1, 30) g;
INSERT INTO sellers SELECT g, 'seller' || g || '@realcorp.com' FROM generate_series(1, 30) g;
CREATE MATERIALIZED VIEW fragile AS
  SELECT CASE WHEN email LIKE '%@realcorp.com' THEN 0 ELSE ('kept-' || id)::int END AS n FROM buyers
  UNION ALL SELECT 0 FROM sellers;`

// A view that cannot be refreshed after masking still holds rows computed from
// production's, so the run fails, serial or parallel. The error names the view
// and the SQLSTATE and carries nothing Postgres quoted from a row.
func TestApply_AMaterializedViewThatCannotBeRefreshedFailsTheRun(t *testing.T) {
	for _, tc := range []struct {
		name     string
		parallel bool
	}{{"serial", false}, {"parallel", true}} {
		t.Run(tc.name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, fragileViewSchema)
			defer done()

			opts := masking.ExecutorOptions{Clock: matViewClock()}
			var opened atomic.Int32
			if tc.parallel {
				opts.Parallel, opts.Connect = 4, connectTo(conn, &opened)
			}
			_, err := deferredApply(t, conn, nil, opts)
			if tc.parallel {
				require.GreaterOrEqual(t, opened.Load(), int32(2), "the run was serial, so the parallel way out was not taken")
			}

			require.Error(t, err, "a run reported success over a view that still holds rows computed before masking")
			require.Contains(t, err.Error(), "materialized view public.fragile")
			require.Contains(t, err.Error(), "SQLSTATE 22P02")
			require.NotContains(t, err.Error(), "kept-", "the error carried a value from the view's rows")
			var interrupted *masking.InterruptedError
			require.False(t, errors.As(err, &interrupted), "a run nobody stopped was reported as interrupted")
			require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM buyers WHERE email LIKE '%@realcorp.com'`),
				"the table itself is not masked, so the view had nothing to refuse")
		})
	}
}

// cancelAtRefresh ends a run's context as its first REFRESH MATERIALIZED VIEW
// starts, which is where a control C lands once every table is rewritten.
type cancelAtRefresh struct{ cancel context.CancelFunc }

func (c cancelAtRefresh) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "REFRESH MATERIALIZED VIEW") {
		c.cancel()
	}
	return ctx
}

func (cancelAtRefresh) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A control C during a refresh is an interruption, as it is inside a table, and
// not a view that could not be refreshed: that error tells the person to change
// roles or rules and exits as a configuration error that is never retried.
func TestApply_AControlCDuringARefreshIsAnInterruption(t *testing.T) {
	conn, done := openLiveDatabase(t, matViewSchema)
	defer done()
	plan := defaultPlan(t, conn)

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := conn.Config().Copy()
	cfg.Tracer = cancelAtRefresh{cancel: cancel}
	traced, err := pgx.ConnectConfig(context.Background(), cfg)
	require.NoError(t, err)
	defer func() { _ = traced.Close(context.Background()) }()

	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: matViewClock()})
	require.NoError(t, err)
	res, err := exec.Apply(runCtx, traced, plan)

	var interrupted *masking.InterruptedError
	require.ErrorAs(t, err, &interrupted, "a refresh that was stopped was reported as one that failed")
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, "public.customer_directory", interrupted.Table,
		"the first view refreshed is the one every other view here is built on")
	require.EqualValues(t, 20, interrupted.Rows)
	require.EqualValues(t, 20, res.Rows)
	require.False(t, interrupted.Resumable, "nothing records which views a run refreshed")
}
