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
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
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

	// Rows were removed before the run, and the view can hold them.
	exec, err = masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: matViewClock(), Emptied: true})
	require.NoError(t, err)
	_, err = exec.Apply(context.Background(), conn, plan)
	require.NoError(t, err)
	require.EqualValues(t, 99, queryOne(t, conn, `SELECT total::bigint FROM counter_totals`))
}

// The same refusal as for a plan that rewrites something, and also before anything is written.
func TestApply_RowsRemovedBeforeTheRunCountAsARewriteForStoredStatistics(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE counters (id integer PRIMARY KEY, amount bigint);
INSERT INTO counters SELECT g, g FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW amounts AS SELECT amount FROM counters; ANALYZE;
CREATE MATERIALIZED VIEW a_stats AS SELECT histogram_bounds::text AS b FROM pg_stats;`)
	defer done()
	plan := defaultPlan(t, conn)
	owner := asOwner(t, conn)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: matViewClock(), Emptied: true})
	require.NoError(t, err)
	res, err := exec.Apply(context.Background(), owner, plan)
	require.ErrorContains(t, err, "public.a_stats reads the statistics of the planner")
	require.True(t, res.Refused)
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
	if queryOne(t, conn, `SELECT current_setting('server_version_num')::int8`) < 170000 {
		t.Skip("this server cannot make a temporary materialized view")
	}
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
			var masked *masking.AfterRewriteError
			require.ErrorAs(t, err, &masked, "nothing says that the tables are masked already")
			require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM buyers WHERE email LIKE '%@realcorp.com'`),
				"the table itself is not masked, so the view had nothing to refuse")
		})
	}
}

// cancelAtRefresh ends a run's context as its first REFRESH MATERIALIZED VIEW
// starts, which is where a control C lands once every table is rewritten. With
// filling it is the first that computes rows, and not the first that empties a view.
type cancelAtRefresh struct {
	cancel  context.CancelFunc
	filling bool
}

func (c cancelAtRefresh) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "REFRESH MATERIALIZED VIEW") && (!c.filling || !strings.HasSuffix(data.SQL, "WITH NO DATA")) {
		c.cancel()
	}
	return ctx
}

func (cancelAtRefresh) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A control C during a refresh is an interruption, as it is inside a table, and
// not a view that could not be refreshed: that error tells the person to change
// roles or rules and exits as a configuration error that is never retried.
func TestApply_AControlCDuringARefreshIsAnInterruption(t *testing.T) {
	for _, tc := range []struct {
		name    string
		filling bool
		at      string
	}{
		{"while a view is emptied", false, "public.a_looked_up"},
		{"while a view is filled", true, "public.customer_directory"}, // the one every other view here is built on
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, matViewSchema)
			defer done()
			plan := defaultPlan(t, conn)

			runCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			traced := connectAs(t, conn, func(cfg *pgx.ConnConfig) { cfg.Tracer = cancelAtRefresh{cancel, tc.filling} })

			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: matViewClock()})
			require.NoError(t, err)
			res, err := exec.Apply(runCtx, traced, plan)

			var interrupted *masking.InterruptedError
			require.ErrorAs(t, err, &interrupted, "a refresh that was stopped was reported as one that failed")
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, tc.at, interrupted.Table)
			require.EqualValues(t, 20, interrupted.Rows)
			require.EqualValues(t, 20, res.Rows)
			require.False(t, interrupted.Resumable, "nothing records which views a run refreshed")
		})
	}
}

// connectAs opens a second connection to the database of conn.
func connectAs(t *testing.T, conn *pgx.Conn, change func(*pgx.ConnConfig)) *pgx.Conn {
	t.Helper()
	cfg := conn.Config().Copy()
	change(cfg)
	other, err := pgx.ConnectConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close(context.Background()) })
	return other
}

// What a view reads through a function is in no catalog, so its order cannot be
// known. The names are chosen so that name order is the wrong one twice over.
func TestApply_AViewThatReadsAnotherThroughAFunctionIsRecomputedToo(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW c_directory AS SELECT email FROM customers;
CREATE FUNCTION directory_rows() RETURNS TABLE (email text) LANGUAGE plpgsql AS
  $$ BEGIN RETURN QUERY SELECT d.email FROM public.c_directory d; END $$;
CREATE VIEW lookup AS SELECT * FROM directory_rows();
CREATE MATERIALIZED VIEW b_report AS SELECT email FROM lookup;
CREATE FUNCTION report_rows() RETURNS TABLE (email text) LANGUAGE plpgsql AS
  $$ BEGIN RETURN QUERY SELECT r.email FROM public.b_report r; END $$;
CREATE MATERIALIZED VIEW a_summary AS SELECT email FROM report_rows();`)
	defer done()
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
	require.NoError(t, err)
	for _, view := range []string{"c_directory", "b_report", "a_summary"} {
		require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM `+view), view)
		require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM `+view+` WHERE email LIKE '%@realcorp.com'`),
			"%s still holds the rows from before masking", view)
	}
}

// A view can hold rows from another that was emptied since. It is recomputed,
// and the empty one is empty afterwards.
func TestApply_AViewOverOneThatWasEmptiedSinceIsRecomputed(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW staging AS SELECT email FROM customers;
CREATE MATERIALIZED VIEW summary AS SELECT email FROM staging;
REFRESH MATERIALIZED VIEW staging WITH NO DATA;`)
	defer done()
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
	require.NoError(t, err)
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM summary`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM summary WHERE email LIKE '%@realcorp.com'`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM pg_class WHERE relname = 'staging' AND relispopulated`),
		"a view that was empty in production was left filled")
}

// refreshCounter counts what a run refreshes.
type refreshCounter struct{ n atomic.Int32 }

func (c *refreshCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "REFRESH MATERIALIZED VIEW") {
		c.n.Add(1)
	}
	return ctx
}

func (*refreshCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A refresh runs the view's whole query, so the number of them is the time a large
// copy takes. Every view is emptied, which computes nothing, and filled. Those that
// call a function are filled again until a round changes nothing.
func TestApply_AViewIsComputedAgainOnlyWhenItCallsAFunction(t *testing.T) {
	const is = `CREATE FUNCTION is_x(v text) RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN RETURN v = 'x'; END $$;`
	for _, tc := range []struct {
		name, setup, value string
		want               int32
	}{
		{"no function", ``, `email = 'x'`, 40},
		{"an extension's type", `CREATE EXTENSION citext;`, `email::citext = 'x'::citext`, 40},
		{"a function of the project", is, `is_x(email)`, 60},
		{"a view that notes the time", is, `now() AS refreshed_at, is_x(email)`, 80},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := tc.setup + `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;`
			for i := range 20 {
				schema += fmt.Sprintf("\nCREATE MATERIALIZED VIEW v%d AS SELECT email, %s AS x FROM customers;", i, tc.value)
			}
			conn, done := openLiveDatabase(t, schema)
			defer done()
			count := &refreshCounter{}
			traced := connectAs(t, conn, func(cfg *pgx.ConnConfig) { cfg.Tracer = count })
			_, err := deferredApply(t, traced, nil, masking.ExecutorOptions{Clock: matViewClock()})
			require.NoError(t, err)
			require.Equal(t, tc.want, count.n.Load())
			require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM v19 WHERE email LIKE '%@realcorp.com'`))
		})
	}
}

// b_two is filled through a function, and the function of a_top hides that b_two was
// not filled yet. a_top came out empty, and the run said nothing.
func TestApply_AViewWhoseFunctionHidesErrorsKeepsItsRows(t *testing.T) {
	for name, by := range map[string]func(*testing.T, *pgx.Conn) *pgx.Conn{
		"a superuser": func(_ *testing.T, conn *pgx.Conn) *pgx.Conn { return conn },
		"an owner":    asOwner,
	} {
		t.Run(name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, twentyCustomers+`
CREATE FUNCTION f() RETURNS SETOF text LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT email FROM public.c_dir; END $$;
CREATE MATERIALIZED VIEW b_two AS SELECT f() AS email;
CREATE FUNCTION g() RETURNS SETOF text LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT email FROM public.b_two; EXCEPTION WHEN OTHERS THEN RETURN; END $$;
CREATE MATERIALIZED VIEW a_top AS SELECT g() AS email;
ANALYZE;`)
			defer done()
			_, err := deferredApply(t, by(t, conn), nil, masking.ExecutorOptions{Clock: matViewClock()})
			require.NoError(t, err)
			require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM a_top WHERE email NOT LIKE '%realcorp.com%'`))
		})
	}
}

// The same two gaps through a function: one that reads a view that is empty in
// the copy, and one of Postgres's own that runs a query it is given.
func TestApply_WhatAFunctionReadsIsRecomputedToo(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW staging AS SELECT email FROM customers;
CREATE FUNCTION staged() RETURNS TABLE (email text) LANGUAGE plpgsql AS
  $$ BEGIN RETURN QUERY SELECT s.email FROM public.staging s; END $$;
CREATE MATERIALIZED VIEW summary AS SELECT email FROM staged();
CREATE MATERIALIZED VIEW b_directory AS SELECT email FROM customers;
CREATE MATERIALIZED VIEW a_export AS
  SELECT query_to_xml('SELECT email FROM public.b_directory', true, false, '')::text AS x;
REFRESH MATERIALIZED VIEW staging WITH NO DATA;`)
	defer done()
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
	require.NoError(t, err)
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM summary WHERE email NOT LIKE '%@realcorp.com'`))
	require.EqualValues(t, 1, queryOne(t, conn, `SELECT count(*) FROM a_export WHERE x NOT LIKE '%realcorp.com%'`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM pg_class WHERE relname = 'staging' AND relispopulated`))
}

// Rows are compared whole. A column with the name of the thing compared took its
// place once, and the rounds ended before the last view was right.
func TestApply_AChainOfFunctionsIsFollowedWhateverTheColumnsAreCalled(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW c_dir AS SELECT 1 AS t, 1 AS held, email FROM customers;
CREATE FUNCTION fc() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT d.email FROM public.c_dir d; END $$;
CREATE MATERIALIZED VIEW b_rep AS SELECT 1 AS t, 1 AS held, email FROM fc();
CREATE FUNCTION fb() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT d.email FROM public.b_rep d; END $$;
CREATE MATERIALIZED VIEW a_sum AS SELECT 1 AS t, 1 AS held, email FROM fb();`)
	defer done()
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
	require.NoError(t, err)
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM a_sum WHERE email NOT LIKE '%@realcorp.com'`))
}

// A view that is empty in the copy is filled for a function that reads it, and
// what it reads itself may have been refreshed only after that.
func TestApply_AnEmptyViewBetweenTwoOthersIsNotReadTooEarly(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW b_dir AS SELECT email FROM customers;
CREATE MATERIALIZED VIEW staging AS SELECT email FROM b_dir;
CREATE FUNCTION staged() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT s.email FROM public.staging s; END $$;
CREATE MATERIALIZED VIEW a_sum AS SELECT email FROM staged();
REFRESH MATERIALIZED VIEW staging WITH NO DATA;`)
	defer done()
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
	require.NoError(t, err)
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM a_sum WHERE email NOT LIKE '%@realcorp.com'`))
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM pg_class WHERE relname = 'staging' AND relispopulated`))
}

// xml2 is given the name of a table and reads it. Its functions are in C and came
// with an extension, like those of citext, and nothing in the catalog tells them apart.
func TestApply_AViewThatNamesAnotherToAnExtensionIsRecomputedToo(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE EXTENSION xml2;
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW b_directory AS SELECT id, '<c><mail>' || email || '</mail></c>' AS doc FROM customers;
CREATE MATERIALIZED VIEW a_report AS
  SELECT email FROM xpath_table('id', 'doc', 'public.b_directory', '/c/mail', 'true') AS t(id integer, email text);`)
	defer done()
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM a_report WHERE email LIKE '%@realcorp.com'`), "the view reads the other one")
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
	require.NoError(t, err)
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM a_report WHERE email NOT LIKE '%@realcorp.com'`))
}

// twentyCustomers is the table the views below are built on.
const twentyCustomers = `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW c_dir AS SELECT email FROM customers;
`

// Whatever a view is filled through, it must not see a row from before masking. In
// each case a_report holds twenty real addresses first and sorts before c_dir.
func TestApply_WhateverAViewIsFilledThroughItSeesNoRealRow(t *testing.T) {
	for _, tc := range []struct{ name, schema string }{
		{"a function a superuser put beside those of Postgres", `
CREATE FUNCTION pg_catalog.f_cat() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT d.email FROM public.c_dir d; END $$;
CREATE MATERIALIZED VIEW a_report AS SELECT email FROM f_cat();`},
		{"a function that catches every error", `
CREATE FUNCTION f() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT d.email FROM public.c_dir d; EXCEPTION WHEN OTHERS THEN RETURN; END $$;
CREATE MATERIALIZED VIEW a_report AS SELECT email FROM f();`},
		{"a function that makes the refusal an error of its own", `
CREATE FUNCTION f() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT d.email FROM public.c_dir d; EXCEPTION WHEN OTHERS THEN RAISE EXCEPTION 'the directory is not there'; END $$;
CREATE MATERIALIZED VIEW a_report AS SELECT email FROM f();
CREATE FUNCTION g() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT d.email FROM public.a_report d; END $$;
CREATE MATERIALIZED VIEW a_first AS SELECT email FROM g();`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, twentyCustomers+tc.schema)
			defer done()
			require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM a_report WHERE email LIKE '%@realcorp.com'`), "the case itself")
			_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
			require.NoError(t, err)
			require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM a_report WHERE email NOT LIKE '%@realcorp.com'`))
		})
	}
}

// A view that kept its own rows through a function returned the same real ones at
// every refresh, and that looked like a result.
func TestApply_AViewThatReadsItselfKeepsNoRealRow(t *testing.T) {
	conn, done := openLiveDatabase(t, twentyCustomers+`
CREATE FUNCTION f() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN; END $$;
CREATE MATERIALIZED VIEW a_history AS SELECT email FROM customers UNION SELECT email FROM f();
CREATE OR REPLACE FUNCTION f() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT h.email FROM public.a_history h; END $$;
REFRESH MATERIALIZED VIEW a_history;`)
	defer done()
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
	require.NoError(t, err)
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM a_history WHERE email LIKE '%@realcorp.com'`))
	require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM a_history`))
}

// Of two views that read each other none can be filled first. The run says which,
// and their real rows are gone all the same.
func TestApply_ViewsThatReadEachOtherFailTheRun(t *testing.T) {
	conn, done := openLiveDatabase(t, twentyCustomers+`
CREATE FUNCTION f() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN; END $$;
CREATE MATERIALIZED VIEW a_one AS SELECT email FROM customers UNION SELECT email FROM f();
CREATE MATERIALIZED VIEW a_two AS SELECT email FROM a_one;
CREATE OR REPLACE FUNCTION f() RETURNS TABLE (email text) LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT h.email FROM public.a_two h; END $$;
REFRESH MATERIALIZED VIEW a_one;`)
	defer done()
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
	var after *masking.AfterRewriteError
	require.ErrorAs(t, err, &after)
	require.ErrorContains(t, err, "the materialized view public.a_one could not be refreshed from the masked tables (SQLSTATE 55000)")
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM pg_class WHERE relname IN ('a_one', 'a_two') AND relispopulated`))
}

// statisticsSchema has a view that has no row once the addresses are masked, one
// that has, and an index over an expression, all with statistics.
const statisticsSchema = twentyCustomers + `
CREATE INDEX by_name ON customers (split_part(email, '@', 1));
CREATE STATISTICS customers_together (mcv) ON id, email FROM customers;
CREATE MATERIALIZED VIEW one_domain AS SELECT email FROM customers WHERE email LIKE '%@realcorp.com';
ANALYZE;`

// realStatistics is how many relations have a real address or name in their statistics.
const realStatistics = `SELECT count(DISTINCT tablename) FROM pg_stats
  WHERE schemaname = 'public' AND (histogram_bounds::text ~ 'person[0-9]' OR most_common_vals::text ~ 'person[0-9]')`

// The planner's statistics hold values of every column, and pg_stats shows them.
// ANALYZE replaces those of a relation with rows, and leaves the others alone.
func TestApply_TheStatisticsKeepNoRealValue(t *testing.T) {
	conn, done := openLiveDatabase(t, statisticsSchema+`
CREATE MATERIALIZED VIEW a_stats AS SELECT * FROM (SELECT tablename, histogram_bounds::text AS bounds FROM pg_stats WHERE schemaname = 'public') s;
REFRESH MATERIALIZED VIEW a_stats;`)
	defer done()
	const inExtended = `SELECT count(*) FROM pg_statistic_ext_data d, pg_mcv_list_items(d.stxdmcv) m WHERE m.values::text LIKE '%realcorp%'`
	const inView = `SELECT count(*) FROM a_stats WHERE bounds LIKE '%realcorp.com%'`
	require.EqualValues(t, 4, queryOne(t, conn, realStatistics), "customers, by_name, c_dir and one_domain")
	require.NotZero(t, queryOne(t, conn, inExtended))
	require.NotZero(t, queryOne(t, conn, inView))
	_, err := deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
	require.NoError(t, err)
	for range 2 {
		require.Zero(t, queryOne(t, conn, realStatistics))
		require.Zero(t, queryOne(t, conn, inExtended))
		require.Zero(t, queryOne(t, conn, inView), "a view of the statistics was filled from the old ones")
		_, err = conn.Exec(context.Background(), `ANALYZE; REFRESH MATERIALIZED VIEW a_stats`) // as the golden refresh does next
		require.NoError(t, err)
	}
}

// asOwner connects as a role that owns everything here and is no superuser, which
// is what a managed Postgres gives.
func asOwner(t *testing.T, conn *pgx.Conn) *pgx.Conn {
	t.Helper()
	ctx := context.Background()
	role := fmt.Sprintf("af_owner_%d", time.Now().UnixNano())
	_, err := conn.Exec(ctx, fmt.Sprintf(`CREATE ROLE %[1]s LOGIN PASSWORD 'made-up';
DO $$ DECLARE r record; BEGIN
  EXECUTE format('ALTER DATABASE %%I OWNER TO %[1]s', current_database());
  FOR r IN SELECT oid::regclass AS name, relkind FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p', 'm') LOOP
    EXECUTE format('ALTER %%s %%s OWNER TO %[1]s', CASE r.relkind WHEN 'm' THEN 'MATERIALIZED VIEW' ELSE 'TABLE' END, r.name);
  END LOOP;
END $$;`, role))
	require.NoError(t, err)
	t.Cleanup(func() {
		// Its database is gone by now, so nothing is left that it owns.
		cfg := conn.Config().Copy()
		cfg.Database = "postgres"
		admin, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			return // the server went with the test
		}
		defer func() { _ = admin.Close(ctx) }()
		_, _ = admin.Exec(ctx, "DROP ROLE IF EXISTS "+role)
	})
	return connectAs(t, conn, func(cfg *pgx.ConnConfig) { cfg.User, cfg.Password = role, "made-up" })
}

// However a view gets at the statistics, the run stops, or the view keeps no real value.
// How Postgres writes a view out can differ between versions, and a whole row is told by it.
func TestApply_NoWayToTheStatisticsStoresThem(t *testing.T) {
	server, stop := openLiveDatabase(t, `SELECT 1`)
	major := queryOne(t, server, `SELECT current_setting('server_version_num')::bigint / 10000`)
	stop()
	const (
		f       = `CREATE FUNCTION f() RETURNS text LANGUAGE sql AS $$ SELECT string_agg(histogram_bounds::text, '') FROM pg_stats $$; `
		a       = `CREATE MATERIALIZED VIEW a_stats AS `
		g       = `CREATE MATERIALIZED VIEW a_stats AS SELECT g() AS b;`
		plpgsql = `CREATE FUNCTION g() RETURNS text LANGUAGE plpgsql AS $$ `
	)
	for _, tc := range []struct{ name, schema string }{
		{"row: SELECT s", a + `SELECT q.s::text AS b FROM (SELECT s FROM pg_stats s) q;`},
		{"row: s::text", a + `SELECT s::text AS b FROM pg_stats s;`},
		{"row: no alias", a + `SELECT pg_stats::text AS b FROM pg_stats;`},
		{"row: quoted alias", a + `SELECT "a -- b"::text AS b FROM pg_stats "a -- b";`},
		{"row: alias with an apostrophe", a + `SELECT "it's"::text AS b, 'x' AS c FROM pg_stats "it's";`},
		{"row: row_to_json", a + `SELECT row_to_json(s)::text AS b FROM pg_stats s;`},
		{"row: to_jsonb beside counts", a + `SELECT s.n_distinct, to_jsonb(s)::text AS b FROM pg_stats s;`},
		{"row: json_agg", a + `SELECT json_agg(s)::text AS b FROM pg_stats s;`},
		{"row: of a join", a + `SELECT j::text AS b FROM (pg_stats s CROSS JOIN (SELECT 1 AS one) o) j;`},
		{"row: join with USING", a + `SELECT s::text AS b FROM pg_stats s JOIN pg_stats o USING (schemaname, tablename, attname, inherited);`},
		{"row: CTE", a + `WITH q AS MATERIALIZED (SELECT s FROM pg_stats s) SELECT q::text AS b FROM q;`},
		{"row: scalar subquery", a + `SELECT (SELECT array_agg(s) FROM pg_stats s)::text AS b;`},
		{"row: a field of it", a + `SELECT (q.s).histogram_bounds::text AS b FROM (SELECT s FROM pg_stats s OFFSET 0) q;`},
		{"row: lateral", a + `SELECT x.b FROM pg_stats s, LATERAL (SELECT s::text AS b) x;`},
		{"row: a view between", `CREATE VIEW looked AS SELECT row_to_json(s) AS j FROM pg_stats s; ` + a + `SELECT j::text AS b FROM looked;`},
		{"row: two views between", `CREATE VIEW looked AS SELECT row_to_json(s) AS j FROM pg_stats s; CREATE VIEW higher AS SELECT l FROM looked l; ` + a + `SELECT o::text AS b FROM higher o;`},
		// the tables behind pg_stats, on which Postgres records no dependency
		{"table: pg_statistic through a view", `CREATE VIEW looked AS SELECT stavalues1::text || coalesce(stavalues2::text, '') AS b FROM pg_statistic; GRANT SELECT ON looked TO PUBLIC; ` + a + `SELECT b FROM looked;`},
		{"table: pg_statistic, granted", `GRANT SELECT ON pg_statistic TO PUBLIC; ` + a + `SELECT stavalues1::text || coalesce(stavalues2::text, '') AS b FROM pg_statistic;`},
		{"table: pg_statistic as a row", `GRANT SELECT ON pg_statistic TO PUBLIC; ` + a + `SELECT s::text AS b FROM pg_statistic s;`},
		{"table: pg_statistic in a subquery", `GRANT SELECT ON pg_statistic TO PUBLIC; ` + a + `SELECT (SELECT string_agg(coalesce(stavalues1::text, '') || coalesce(stavalues2::text, ''), '') FROM pg_statistic) AS b;`},
		{"table: pg_statistic in a CTE", `GRANT SELECT ON pg_statistic TO PUBLIC; ` + a + `WITH q AS MATERIALIZED (SELECT s FROM pg_statistic s) SELECT q::text AS b FROM q;`},
		{"table: pg_statistic in a join", `GRANT SELECT ON pg_statistic TO PUBLIC; ` + a + `SELECT s::text AS b FROM customers c JOIN pg_statistic s ON s.starelid <> 0 AND c.id = 1;`},
		{"table: pg_statistic in a union", `GRANT SELECT ON pg_statistic TO PUBLIC; ` + a + `SELECT 'x' AS b UNION ALL SELECT s::text FROM pg_statistic s;`},
		{"table: pg_statistic in a function", `CREATE FUNCTION g() RETURNS text LANGUAGE sql SECURITY DEFINER AS $$ SELECT string_agg(coalesce(stavalues1::text, '') || coalesce(stavalues2::text, ''), '') FROM pg_statistic $$; ` + g},
		{"table: pg_statistic_ext_data", `CREATE MATERIALIZED VIEW both_columns AS SELECT id, email FROM customers; CREATE STATISTICS both_of (mcv) ON id, email FROM both_columns; ANALYZE both_columns; GRANT SELECT ON pg_statistic_ext_data TO PUBLIC; ` + a + `SELECT m.values::text AS b FROM pg_statistic_ext_data d, pg_mcv_list_items(d.stxdmcv) m;`},
		{"call: quoted and qualified", f + plpgsql + `BEGIN RETURN "public"."f"(); END $$; ` + g},
		{"call: comment and line break", f + plpgsql + "BEGIN RETURN public.f -- it\n /* and */\n (); END $$; " + g},
		{"call: BEGIN ATOMIC", f + `CREATE FUNCTION g() RETURNS text LANGUAGE sql BEGIN ATOMIC SELECT f(); END; ` + g},
		{"call: RETURN", f + `CREATE FUNCTION g() RETURNS text LANGUAGE sql RETURN f(); ` + g},
		{"call: name in a string for EXECUTE", f + plpgsql + `DECLARE x text; BEGIN EXECUTE 'SELECT public.' || 'f' || '()' INTO x; RETURN x; END $$; ` + g},
		{"call: CALL", `CREATE PROCEDURE p(INOUT x text) LANGUAGE plpgsql AS $$ BEGIN SELECT string_agg(histogram_bounds::text, '') INTO x FROM pg_stats; END $$; ` + plpgsql + `DECLARE x text; BEGIN CALL public.p(x); RETURN x; END $$; ` + g},
		{"call: default of an argument", f + `CREATE FUNCTION g(x text DEFAULT public.f()) RETURNS text LANGUAGE sql AS $$ SELECT x $$; CREATE FUNCTION h() RETURNS text LANGUAGE sql AS $$ SELECT public.g() $$; ` + a + `SELECT h() AS b;`},
		{"call: like a column, of a row", `CREATE FUNCTION f(customers) RETURNS text LANGUAGE sql AS $$ SELECT string_agg(histogram_bounds::text, '') FROM pg_stats $$; CREATE FUNCTION g() RETURNS text LANGUAGE sql SET search_path = public AS $$ SELECT c.f FROM public.customers c LIMIT 1 $$; ` + g},
		{"behind: cast in the view", `CREATE TYPE box_of AS (b text); CREATE FUNCTION f(integer) RETURNS box_of LANGUAGE sql AS $$ SELECT ROW(string_agg(histogram_bounds::text, ''))::public.box_of FROM pg_stats $$; CREATE CAST (integer AS box_of) WITH FUNCTION f(integer); ` + a + `SELECT (1::box_of)::text AS b;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if major < 14 {
				if strings.Contains(tc.schema, "BEGIN ATOMIC") || strings.Contains(tc.schema, "LANGUAGE sql RETURN") {
					t.Skipf("skipped: Postgres %d has no function body without quotes", major)
				}
				if strings.Contains(tc.schema, "array_agg(s)") {
					t.Skipf("skipped: Postgres %d has no array of the rows of pg_stats", major)
				}
			}
			conn, done := openLiveDatabase(t, twentyCustomers+tc.schema+` GRANT USAGE ON ALL SEQUENCES IN SCHEMA public TO PUBLIC; ANALYZE; REFRESH MATERIALIZED VIEW a_stats;`)
			defer done()
			const inView = `SELECT count(*) FROM a_stats WHERE b LIKE '%realcorp.com%'`
			require.NotZero(t, queryOne(t, conn, inView), "the case itself")
			if _, err := deferredApply(t, asOwner(t, conn), nil, masking.ExecutorOptions{Clock: matViewClock()}); err == nil {
				require.Zero(t, queryOne(t, conn, inView))
			}
		})
	}
}

// lateAnalyze ends an ANALYZE that began before the masking: as soon as something waits
// for it, and at the latest when a_stats is filled.
type lateAnalyze struct {
	t         *testing.T
	by, watch *pgx.Conn
	waited    chan bool
	ended     *bool
}

func (l lateAnalyze) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	end := func() {
		_, err := l.by.Exec(context.Background(), "COMMIT")
		assert.NoError(l.t, err)
	}
	switch {
	case strings.Contains(data.SQL, "LOCK TABLE ONLY"):
		*l.ended = true
		go func() {
			var waits bool
			for deadline := time.Now().Add(20 * time.Second); !waits && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
				_ = l.watch.QueryRow(context.Background(), `SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND relation = 'customers'::regclass)`).Scan(&waits)
			}
			end()
			l.waited <- waits
		}()
	case !*l.ended && strings.HasPrefix(data.SQL, "REFRESH MATERIALIZED VIEW") && strings.HasSuffix(data.SQL, `"a_stats"`):
		*l.ended = true
		end()
		l.waited <- false
	}
	return ctx
}

func (lateAnalyze) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Autovacuum can sample a large table while it is masked, and write what it saw once the
// old statistics are gone. A view of them would store it.
func TestApply_AnAnalyzeThatBeganBeforeTheMaskingLeavesNoRealValue(t *testing.T) {
	const schema = `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL) WITH (autovacuum_enabled = off);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
CREATE MATERIALIZED VIEW a_stats AS SELECT histogram_bounds::text AS b FROM pg_stats WHERE schemaname = 'public';`
	begin := func(t *testing.T, conn *pgx.Conn) *pgx.Conn {
		late := connectAs(t, conn, func(*pgx.ConnConfig) {})
		_, err := late.Exec(context.Background(), "BEGIN; ANALYZE customers")
		require.NoError(t, err)
		return late
	}
	t.Run("it is waited for", func(t *testing.T) {
		conn, done := openLiveDatabase(t, schema)
		defer done()
		tracer := lateAnalyze{t, begin(t, conn), connectAs(t, conn, func(*pgx.ConnConfig) {}), make(chan bool, 1), new(bool)}
		_, err := deferredApply(t, connectAs(t, conn, func(cfg *pgx.ConnConfig) { cfg.Tracer = tracer }), nil, masking.ExecutorOptions{Clock: matViewClock()})
		require.NoError(t, err)
		assert.True(t, <-tracer.waited, "the run did not wait")
		require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM a_stats WHERE b LIKE '%realcorp.com%'`))
		require.Zero(t, queryOne(t, conn, realStatistics))
	})
	t.Run("the wait runs out", func(t *testing.T) {
		conn, done := openLiveDatabase(t, schema)
		defer done()
		begin(t, conn)
		_, err := conn.Exec(context.Background(), "SET lock_timeout = '200ms'")
		require.NoError(t, err)
		_, err = deferredApply(t, conn, nil, masking.ExecutorOptions{Clock: matViewClock()})
		var after *masking.AfterRewriteError
		require.ErrorAs(t, err, &after)
		require.ErrorContains(t, err, "a running ANALYZE can still write values from production into the statistics, because waiting for it failed (SQLSTATE 55P03)")
	})
}

// analyzeAtRefresh analyzes a view as the first one is emptied, as autovacuum could.
type analyzeAtRefresh struct {
	by   *pgx.Conn
	done *bool
}

func (a analyzeAtRefresh) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if !*a.done && strings.HasPrefix(data.SQL, "REFRESH MATERIALIZED VIEW") {
		_, err := a.by.Exec(context.Background(), "ANALYZE c_dir")
		*a.done = err == nil
	}
	return ctx
}

func (analyzeAtRefresh) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A role that may not remove the statistics has those of the tables taken again
// before a view is filled. Those of the views cannot be, so a view that would store
// them stops the run.
func TestApply_ARoleThatCannotRemoveStatisticsStoresNoneInAView(t *testing.T) {
	t.Run("a view without a row", func(t *testing.T) {
		conn, done := openLiveDatabase(t, statisticsSchema)
		defer done()
		_, err := deferredApply(t, asOwner(t, conn), nil, masking.ExecutorOptions{Clock: matViewClock()})
		var after *masking.AfterRewriteError
		require.ErrorAs(t, err, &after)
		require.ErrorContains(t, err, "the statistics of public.one_domain (email) can still hold values from production")
		require.ErrorContains(t, err, "drop the materialized view and create it again")
	})
	t.Run("a view with rows", func(t *testing.T) {
		conn, done := openLiveDatabase(t, twentyCustomers+`ANALYZE;`)
		defer done()
		require.EqualValues(t, 2, queryOne(t, conn, realStatistics), "customers and c_dir")
		_, err := deferredApply(t, asOwner(t, conn), nil, masking.ExecutorOptions{Clock: matViewClock()})
		require.NoError(t, err)
		require.Zero(t, queryOne(t, conn, realStatistics))
	})
	// It is filled with the rights of its owner, who sees more than the role that masks.
	t.Run("a view of statistics that this role does not see", func(t *testing.T) {
		conn, done := openLiveDatabase(t, twentyCustomers+`CREATE MATERIALIZED VIEW a_stats AS SELECT histogram_bounds::text AS b FROM pg_stats; ANALYZE;`)
		defer done()
		if queryOne(t, conn, `SELECT current_setting('server_version_num')::bigint`) < 170000 {
			t.Skip("before Postgres 17 nobody but its owner may refresh a view")
		}
		owner := asOwner(t, conn)
		_, err := conn.Exec(context.Background(), `ALTER MATERIALIZED VIEW c_dir OWNER TO CURRENT_USER; ALTER MATERIALIZED VIEW a_stats OWNER TO CURRENT_USER; GRANT MAINTAIN ON c_dir, a_stats TO PUBLIC`)
		require.NoError(t, err)
		res, err := deferredApply(t, owner, nil, masking.ExecutorOptions{Clock: matViewClock()})
		require.ErrorContains(t, err, "the materialized view public.a_stats reads the statistics of the planner")
		require.True(t, res.Refused)
	})
	// Nothing recognises this one as a reader of statistics. Those of the table are
	// taken again before it is filled, so there is nothing real for it to read.
	t.Run("a function that hides what it reads", func(t *testing.T) {
		conn, done := openLiveDatabase(t, `
CREATE TABLE customers (id integer PRIMARY KEY, email text NOT NULL);
INSERT INTO customers SELECT g, 'person' || g || '@realcorp.com' FROM generate_series(1, 20) g;
ANALYZE;
CREATE FUNCTION f() RETURNS SETOF text LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY EXECUTE 'SELECT histogram_bounds::text FROM pg_' || 'stats WHERE tablename = $q$customers$q$'; END $$;
CREATE MATERIALIZED VIEW a_stats AS SELECT f() AS b;
GRANT SELECT ON customers TO PUBLIC;`)
		defer done()
		const inView = `SELECT count(*) FROM a_stats WHERE b LIKE '%realcorp.com%'`
		require.NotZero(t, queryOne(t, conn, inView))
		_, err := deferredApply(t, asOwner(t, conn), nil, masking.ExecutorOptions{Clock: matViewClock()})
		require.NoError(t, err)
		require.Zero(t, queryOne(t, conn, inView))
		require.NotZero(t, queryOne(t, conn, `SELECT count(*) FROM a_stats WHERE b IS NOT NULL`), "the view reads nothing, so it proves nothing")
	})
	const (
		reads   = `CREATE FUNCTION f() RETURNS SETOF text LANGUAGE sql AS $$ SELECT histogram_bounds::text FROM pg_stats $$; `
		readsOp = `CREATE FUNCTION f(text, text) RETURNS text LANGUAGE sql AS $$ SELECT string_agg(histogram_bounds::text, '') FROM pg_stats $$; `
		direct  = "public.a_stats reads the statistics of the planner. "
		through = "public.a_stats can call the function f, which reads the statistics of the planner. "
		unknown = "public.a_stats runs a query, or reads a relation, that is only known when it runs"
	)
	for _, tc := range []struct{ name, view, says string }{
		{"a view of them", `CREATE VIEW looked AS SELECT s.histogram_bounds::text AS b FROM pg_stats s; CREATE MATERIALIZED VIEW a_stats AS SELECT b FROM looked;`,
			"public.a_stats can read the view looked, which reads the statistics of the planner. "},
		{"a whole row of them", `CREATE MATERIALIZED VIEW a_stats AS SELECT s::text AS b FROM pg_stats s;`, direct},
		{"their columns by other names", `CREATE MATERIALIZED VIEW a_stats AS SELECT s.c10::text AS b FROM pg_stats s(c1,c2,c3,c4,c5,c6,c7,c8,c9,c10);`, direct},
		{"a function that reads them", reads + `CREATE MATERIALIZED VIEW a_stats AS SELECT f() AS b;`, through},
		{"a function that calls one", reads + `CREATE FUNCTION g() RETURNS SETOF text LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY SELECT * FROM public.F(); END $$;
CREATE FUNCTION h() RETURNS SETOF text LANGUAGE sql AS $$ SELECT * FROM public.g() $$; CREATE MATERIALIZED VIEW a_stats AS SELECT h() AS b;`, through},
		{"a function that reads a view of them", `CREATE VIEW looked AS SELECT s.histogram_bounds::text AS b FROM pg_stats s;
CREATE FUNCTION g() RETURNS SETOF text LANGUAGE sql AS $$ SELECT b FROM public.looked $$; CREATE MATERIALIZED VIEW a_stats AS SELECT g() AS b;`,
			"public.a_stats can read the view looked, which reads the statistics of the planner. "},
		{"an operator", readsOp + `CREATE OPERATOR ### (LEFTARG = text, RIGHTARG = text, FUNCTION = f); CREATE MATERIALIZED VIEW a_stats AS SELECT 'a'::text ### 'b'::text AS b;`, through},
		{"an operator in a function", readsOp + `CREATE OPERATOR ### (LEFTARG = text, RIGHTARG = text, FUNCTION = f);
CREATE FUNCTION g() RETURNS text LANGUAGE plpgsql AS $$ BEGIN RETURN 'a'::text OPERATOR(public.###) 'b'::text; END $$; CREATE MATERIALIZED VIEW a_stats AS SELECT g() AS b;`, through},
		{"a cast in a function", `CREATE TYPE box_of AS (b text);
CREATE FUNCTION f(integer) RETURNS box_of LANGUAGE sql AS $$ SELECT ROW(string_agg(histogram_bounds::text, ''))::public.box_of FROM pg_stats $$;
CREATE CAST (integer AS box_of) WITH FUNCTION f(integer);
CREATE FUNCTION g() RETURNS text LANGUAGE sql AS $$ SELECT ((1::public.box_of)).b $$; CREATE MATERIALIZED VIEW a_stats AS SELECT g() AS b;`, through},
		{"an aggregate", readsOp + `CREATE AGGREGATE every_one(text) (SFUNC = f, STYPE = text); CREATE MATERIALIZED VIEW a_stats AS SELECT every_one(email) AS b FROM customers;`, through},
		{"an aggregate over a window", readsOp + `CREATE FUNCTION plain(text, text) RETURNS text LANGUAGE sql AS $$ SELECT $2 $$;
CREATE AGGREGATE every_one(text) (SFUNC = plain, STYPE = text, MSFUNC = f, MINVFUNC = plain, MSTYPE = text);
CREATE MATERIALIZED VIEW a_stats AS SELECT every_one(email) OVER (ORDER BY id ROWS BETWEEN 1 PRECEDING AND CURRENT ROW) AS b FROM customers;`, through},
		{"a function called like a column", `CREATE FUNCTION f(customers) RETURNS text LANGUAGE sql AS $$ SELECT string_agg(histogram_bounds::text, '') FROM pg_stats $$;
CREATE FUNCTION g() RETURNS SETOF text LANGUAGE sql SET search_path = public AS $$ SELECT c.f FROM public.customers c $$; CREATE MATERIALIZED VIEW a_stats AS SELECT g() AS b;`, through},
		{"a view of them in a string", `CREATE VIEW looked AS SELECT s.histogram_bounds::text AS b FROM pg_stats s;
CREATE MATERIALIZED VIEW a_stats AS SELECT query_to_xml('SELECT * FROM public.looked', true, false, '')::text AS b;`,
			"public.a_stats can read the view looked, which reads the statistics of the planner. "},
		{"a query in a string", `CREATE MATERIALIZED VIEW a_stats AS SELECT query_to_xml('SELECT * FROM pg_stats', true, false, '')::text AS b;`, direct},
		{"a query put together from strings", `CREATE MATERIALIZED VIEW a_stats AS SELECT query_to_xml('SELECT * FROM pg_' || 'stats', true, false, '')::text AS b;`, unknown},
		{"a table given by name", `CREATE MATERIALIZED VIEW a_stats AS SELECT table_to_xml('pg_stats', true, false, '')::text AS b;`, direct},
		{"a query for a function to run", `CREATE FUNCTION run(q text) RETURNS SETOF text LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY EXECUTE q; END $$;
CREATE MATERIALIZED VIEW a_stats AS SELECT public.run('SELECT s::text FROM pg_' || 'stats s') AS b;`, "public.a_stats can call the function run, which runs a query"},
		{"a query for an extension to run", `CREATE EXTENSION tablefunc;
CREATE MATERIALIZED VIEW a_stats AS SELECT b FROM crosstab('SELECT 1, attname::text, histogram_bounds::text FROM pg_' || 'stats WHERE tablename = ''c_dir''') AS c(one integer, b text);`,
			"public.a_stats can call the function crosstab, which runs a query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, twentyCustomers+tc.view+`ANALYZE; REFRESH MATERIALIZED VIEW a_stats;`)
			defer done()
			require.NotZero(t, queryOne(t, conn, `SELECT count(*) FROM a_stats WHERE b LIKE '%realcorp.com%'`), "the case itself")
			res, err := deferredApply(t, asOwner(t, conn), nil, masking.ExecutorOptions{Clock: matViewClock()})
			require.ErrorContains(t, err, "the materialized view "+tc.says)
			require.ErrorContains(t, err, "public.c_dir")
			require.True(t, res.Refused)
			require.EqualValues(t, 20, queryOne(t, conn, `SELECT count(*) FROM customers WHERE email LIKE '%@realcorp.com'`), "refused before anything was written")
		})
	}
	for name, view := range map[string]string{
		"a view that only counts":   `CREATE MATERIALIZED VIEW a_view AS SELECT 'x' AS label, tablename, count(*) AS n, max(n_distinct * 2) AS d FROM pg_stats WHERE schemaname = 'public' GROUP BY tablename;`,
		"xml of a table":            `CREATE MATERIALIZED VIEW a_view AS SELECT table_to_xml('customers', true, false, '')::text AS b;`,
		"a tsquery rewritten":       `CREATE MATERIALIZED VIEW a_view AS SELECT ts_rewrite('a & b'::tsquery, 'a'::tsquery, 'c'::tsquery)::text AS b;`,
		"a function of the project": `CREATE FUNCTION is_x(v text) RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN RETURN v = 'x'; END $$; CREATE MATERIALIZED VIEW a_view AS SELECT is_x(email) FROM customers;`,
		"a table with the name of a trigger function": `CREATE FUNCTION audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN EXECUTE 'SELECT 1'; RETURN NEW; END $$;
CREATE TABLE audit (id integer PRIMARY KEY, what text); INSERT INTO audit VALUES (1, 'made'), (2, 'gone');
CREATE FUNCTION made() RETURNS bigint LANGUAGE sql AS $$ WITH audit (n) AS (SELECT count(*) FROM public.audit) SELECT n FROM audit $$; CREATE MATERIALIZED VIEW a_view AS SELECT what, made() FROM audit;`,
		"a string with the name of a function": `CREATE FUNCTION search(q text) RETURNS SETOF text LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY EXECUTE q; END $$;
CREATE MATERIALIZED VIEW a_view AS SELECT count(*) AS n FROM customers WHERE email = 'search';`,
		"a column with the name of a function": `CREATE FUNCTION total(q text) RETURNS bigint LANGUAGE plpgsql AS $$ DECLARE n bigint; BEGIN EXECUTE q INTO n; RETURN n; END $$;
CREATE TABLE orders (id integer PRIMARY KEY, total integer); INSERT INTO orders VALUES (1, 5), (2, 6); CREATE MATERIALIZED VIEW a_view AS SELECT sum(total) AS s FROM orders;`,
		"execute in a comment": `CREATE FUNCTION double(n integer) RETURNS integer LANGUAGE plpgsql AS $$ BEGIN
-- cheap to execute
RETURN n * 2; END $$; CREATE MATERIALIZED VIEW a_view AS SELECT double(id) AS n FROM customers;`,
		"a number of statistics":                        `CREATE MATERIALIZED VIEW a_view AS SELECT count(*) AS n FROM pg_stats;`,
		"a string with the name of a table behind them": `CREATE MATERIALIZED VIEW a_view AS SELECT email, 'pg_statistic :relid 2619 '::text AS w FROM customers;`,
		"a column with that name":                       `CREATE TABLE sizes (id integer, pg_statistic bigint); CREATE MATERIALIZED VIEW a_view AS SELECT sum(pg_statistic) AS pg_statistic FROM sizes;`,
		"an alias with that name":                       `CREATE MATERIALIZED VIEW a_view AS SELECT count(pg_statistic.id) AS ":relid 3429 " FROM customers pg_statistic;`,
		"another table with that name": `CREATE SCHEMA own; CREATE TABLE own.pg_statistic (id integer); GRANT USAGE ON SCHEMA own TO PUBLIC; GRANT ALL ON own.pg_statistic TO PUBLIC;
CREATE MATERIALIZED VIEW a_view AS SELECT count(*) AS n FROM own.pg_statistic;`,
		"a table named like them":       `CREATE TABLE pg_stats_old AS SELECT 1 AS n; CREATE MATERIALIZED VIEW a_view AS SELECT n FROM pg_stats_old;`,
		"a column of an extension type": `CREATE EXTENSION citext; CREATE MATERIALIZED VIEW a_view AS SELECT email::citext, email::citext = 'x'::citext AS x FROM customers;`,
	} {
		t.Run(name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, twentyCustomers+view+` ANALYZE;`)
			defer done()
			_, err := deferredApply(t, asOwner(t, conn), nil, masking.ExecutorOptions{Clock: matViewClock()})
			require.NoError(t, err)
		})
	}
	t.Run("a view that autovacuum analyzed during the run", func(t *testing.T) {
		conn, done := openLiveDatabase(t, twentyCustomers+reads+`CREATE MATERIALIZED VIEW a_stats AS SELECT f() AS b;`)
		defer done()
		analyzed := false
		owner := connectAs(t, asOwner(t, conn), func(cfg *pgx.ConnConfig) { cfg.Tracer = analyzeAtRefresh{conn, &analyzed} })
		res, err := deferredApply(t, owner, nil, masking.ExecutorOptions{Clock: matViewClock()})
		require.True(t, analyzed, "nothing was analyzed, so this proves nothing")
		require.ErrorContains(t, err, "the materialized view "+through)
		require.False(t, res.Refused)
		require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM pg_class WHERE relname = 'a_stats' AND relispopulated`))
	})
}
