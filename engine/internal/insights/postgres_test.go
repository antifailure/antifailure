package insights_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// productionShaped is a schema big enough for the planner to have a choice to
// make. That is the whole point of comparing plans on a branch: on an empty
// database Postgres picks a sequential scan for everything because a
// sequential scan of nothing is free, so both sides of the diff are plans that
// will never run in production and the comparison says nothing.
//
// 50,000 orders is enough for an index scan to beat a sequential scan by a
// wide margin, and small enough that copying the template is quick.
const productionShaped = `
CREATE TABLE users (
  id        bigserial PRIMARY KEY,
  email     varchar(64) NOT NULL UNIQUE,
  full_name text NOT NULL
);
CREATE TABLE orders (
  id          bigserial PRIMARY KEY,
  user_id     bigint NOT NULL REFERENCES users(id),
  status      text NOT NULL,
  total_cents int NOT NULL,
  note        text,
  placed_at   timestamp NOT NULL DEFAULT now()
);
INSERT INTO users (email, full_name)
  SELECT 'user' || g || '@example.test', 'User ' || g FROM generate_series(1, 5000) g;
INSERT INTO orders (user_id, status, total_cents, note)
  SELECT (g % 5000) + 1,
         CASE WHEN g % 7 = 0 THEN 'refunded' ELSE 'paid' END,
         (g % 5000) + 100,
         'note ' || g
  FROM generate_series(1, 50000) g;
CREATE INDEX orders_user_id_idx ON orders (user_id);
CREATE VIEW order_notes AS SELECT id, note FROM orders;
ANALYZE;
`

type testDB struct {
	conn  *pgx.Conn
	watch *pgx.Conn
	url   secrets.Value
}

// testDatabaseURL is the Postgres the whole project's tests share, the one
// `just db` starts. AF_TEST_DATABASE_URL overrides it, and the name and the
// default are the ones web/apps/api/test/harness.ts already uses, because two
// conventions for the same server is one too many.
//
// These tests need a real server rather than a real provider. What they prove
// is what Postgres does with a migration, an EXPLAIN and a lock, and none of
// that is different for a database the Docker provider made. Standing up a
// provider and committing a golden image per test would spend minutes on
// machinery none of the assertions are about.
const testDatabaseURL = "postgres://postgres:test@127.0.0.1:15432/antifailure"

// templateDB holds the schema once. Every test copies it with CREATE DATABASE
// ... TEMPLATE, which Postgres does by copying the files, so the rows, the
// indexes and the planner statistics all arrive together and the copy takes
// about as long as a connection does.
const templateDB = "af_insights_template"

var shared struct {
	url  string
	skip string
}

func TestMain(m *testing.M) {
	code := func() int {
		defer setupShared()()
		// A machine with no test Postgres has not found a bug, so the default
		// is to skip. A machine that was SUPPOSED to have one has found a very
		// large bug, and skipping there is the worst outcome available: `go
		// test` prints nothing for a skip, so the package reports ok having
		// examined almost nothing.
		//
		// This is not hypothetical. The engine job in CI had no Postgres at
		// all, so every test in this file skipped on every run while the job
		// went green. AF_REQUIRE_DATABASE is what makes that state loud instead.
		if shared.skip != "" && os.Getenv("AF_REQUIRE_DATABASE") != "" {
			fmt.Fprintf(os.Stderr,
				"AF_REQUIRE_DATABASE is set and there is no usable Postgres, so these tests "+
					"would have skipped silently: %s\n", shared.skip)
			return 1
		}
		return m.Run()
	}()
	// G3, after the teardown above rather than instead of it. goleak.
	// VerifyTestMain cannot be used here because this package already owns
	// TestMain, and the check has to run once the deferred provider teardown
	// has closed its containers and connections, or every run would report the
	// suite's own fixtures as leaks.
	//
	// This was taken out once, when it passed on a workstation and failed in
	// CI with net/http persistConn readLoop and writeLoop pairs whose stacks
	// carried no frame from this repository. They were this package's, by a
	// longer route than reading it suggests: waiting on the rehearsal
	// container abandoned the wait when the deadline landed at the same moment
	// as the result, which parks the goroutine that closes the response body
	// and strands its connection where Client.Close cannot reach it. That is
	// fixed at the source, in dockerutil.AwaitExit, which no caller can
	// abandon. The check belongs back here now, because a check that is off is
	// a check that finds nothing.
	if code == 0 {
		if err := goleak.Find(); err != nil {
			fmt.Fprintf(os.Stderr, "goroutines outlived the suite: %v\n", err)
			code = 1
		}
	}
	os.Exit(code)
}

func maintenanceURL() string {
	if u := os.Getenv("AF_TEST_DATABASE_URL"); u != "" {
		return u
	}
	return testDatabaseURL
}

// setupShared builds the template database and returns the teardown.
func setupShared() func() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	shared.url = maintenanceURL()

	admin, err := pgx.Connect(ctx, shared.url)
	if err != nil {
		cancel()
		shared.skip = fmt.Sprintf("no Postgres at %s: %v", redactURL(shared.url), err)
		return func() {}
	}

	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+templateDB+" WITH (FORCE)"); err != nil {
		_ = admin.Close(ctx)
		cancel()
		shared.skip = fmt.Sprintf("the template database could not be cleared: %v", err)
		return func() {}
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+templateDB); err != nil {
		_ = admin.Close(ctx)
		cancel()
		shared.skip = fmt.Sprintf("the template database could not be created: %v", err)
		return func() {}
	}

	loader, err := pgx.Connect(ctx, databaseURL(templateDB))
	if err != nil {
		_ = admin.Close(ctx)
		cancel()
		shared.skip = fmt.Sprintf("the template database could not be reached: %v", err)
		return func() {}
	}
	_, err = loader.Exec(ctx, productionShaped)
	// The loader is closed either way: CREATE DATABASE ... TEMPLATE refuses
	// while anything is connected to the template.
	_ = loader.Close(ctx)
	if err != nil {
		_ = admin.Close(ctx)
		cancel()
		shared.skip = fmt.Sprintf("the fixture schema could not be loaded: %v", err)
		return func() {}
	}

	return func() {
		c, cancel2 := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel2()
		_, _ = admin.Exec(c, "DROP DATABASE IF EXISTS "+templateDB+" WITH (FORCE)")
		_ = admin.Close(c)
		cancel()
	}
}

// databaseURL points the shared server's connection string at one database.
func databaseURL(name string) string {
	if i := strings.LastIndex(shared.url, "/"); i > 0 {
		return shared.url[:i+1] + name
	}
	return shared.url
}

// redactURL keeps a password out of a skip message. A test that names the
// reason it skipped must not name the credential as well.
func redactURL(u string) string {
	at := strings.LastIndex(u, "@")
	scheme := strings.Index(u, "://")
	if at < 0 || scheme < 0 {
		return u
	}
	return u[:scheme+3] + "..." + u[at:]
}

// requireDatabase copies the template into a database of its own.
//
// A database per test rather than a shared one, because a rehearsal applies
// migrations and a plan diff drops an index, and a test that leaves either
// behind changes what the next one measures. It skips rather than fails when
// there is no server, because a machine with no test Postgres has not found a
// bug.
func requireDatabase(t *testing.T, name string) (testDB, func()) {
	t.Helper()
	if shared.skip != "" {
		t.Skip("skipped: " + shared.skip)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	db := "af_insights_" + name

	admin, err := pgx.Connect(ctx, shared.url)
	require.NoError(t, err)
	_, err = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)")
	require.NoError(t, err)
	_, err = admin.Exec(ctx, "CREATE DATABASE "+db+" TEMPLATE "+templateDB)
	require.NoError(t, err)

	url := secrets.New(databaseURL(db))
	conn, err := pgx.Connect(ctx, url.Reveal())
	require.NoError(t, err)
	watch, err := pgx.Connect(ctx, url.Reveal())
	require.NoError(t, err)

	return testDB{conn: conn, watch: watch, url: url}, func() {
		_ = watch.Close(context.Background())
		_ = conn.Close(context.Background())
		c, cancel2 := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel2()
		_, _ = admin.Exec(c, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)")
		_ = admin.Close(c)
		cancel()
	}
}

func migrationsFS(files map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for name, body := range files {
		out["migrations/"+name] = &fstest.MapFile{Data: []byte(body)}
	}
	return out
}

func rehearse(t *testing.T, db testDB, files map[string]string) insights.Rehearsal {
	t.Helper()
	set := insights.Discover(migrationsFS(files))
	require.Equal(t, insights.ToolSQLDir, set.Tool)
	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url,
		set, &insights.SQLApplier{}, insights.LargeTableRows)
	require.NoError(t, err)
	return r
}

// The three numbers the assertions below turn on.
//
// The FLOOR can only be crossed by a statement that slept for less time than
// it was told to, which does not happen. Contention only ever pushes a duration
// up, so a busy runner cannot drive the planted statement under its floor. That
// is the property the assertion this replaces did not have.
//
// The CEILING is the one that has to be earned, and earning it is what decides
// the shape of the fixture. A ceiling is only safe over a statement whose cost
// is bounded, and the cost of real work is not bounded: it is set by whatever
// else the machine is doing. Adding a nullable column is catalogue only and
// measured 1.5ms to 4.2ms here, so 1500ms is several hundred times its worst.
//
// The backfill of 50,000 rows is the counter-example, and it is measured rather
// than assumed. Run on its own it took 299ms to 444ms. Run thirty times back to
// back it reached 2058ms, a factor of 4.6. So it sits at the END of the file
// where nothing needs a ceiling over it, and the planted statement's neighbours
// are both catalogue-only work. Moving it was the fix; raising the ceiling over
// it would have been the same mistake in a new place, since no fixed number is
// above a duration that has no upper bound.
const (
	plantedSleep     = 2
	plantedFloor     = 1800.0
	neighbourCeiling = 1500.0
	// Bookkeeping between statements, not a share of the run. See the sum
	// assertion at the end of the test for why this must not scale.
	windowSlack = 50.0
)

func TestRehearse_TimesEveryStatementSeparately(t *testing.T) {
	db, done := requireDatabase(t, "insightstiming")
	defer done()

	// A planted statement whose duration is a FACT rather than a measurement,
	// in the MIDDLE, which is what makes this an attribution test.
	//
	// The assertion this replaces was `update.MS > add.MS`, on the premise
	// that backfilling 50,000 rows outruns adding a nullable column. That is
	// true and it is not the claim in the test's name, which is that each
	// statement is timed SEPARATELY. Comparing two real wall clock
	// measurements measures the runner: its sibling assertion, on the server
	// side path, failed in CI with "33.12 is not greater than 84.532" on a
	// pull request that changed one file mode bit and one markdown file.
	//
	// Distinctness alone is not enough either. A duration shifted by one, and
	// a running total, both produce three different numbers and would survive
	// a test that only asked whether the numbers differ. Asking WHERE a known
	// duration landed catches both, and catches them by name.
	//
	// pg_sleep returns void, so it cannot be a column on its own. The cast is
	// what makes the view legal, not decoration.
	r := rehearse(t, db, map[string]string{
		"001_add.sql": "ALTER TABLE orders ADD COLUMN currency text;\n" +
			fmt.Sprintf(
				"CREATE MATERIALIZED VIEW af_rehearsal_clock AS SELECT pg_sleep(%d)::text AS slept;\n",
				plantedSleep) +
			"ALTER TABLE orders ADD COLUMN refunded_at timestamptz;\n" +
			"UPDATE orders SET currency = 'usd';\n",
	})
	require.False(t, r.Failed, r.Error)
	require.Len(t, r.Statements, 4)

	before, planted, after, update :=
		r.Statements[0], r.Statements[1], r.Statements[2], r.Statements[3]
	require.Contains(t, before.SQL, "ADD COLUMN currency")
	require.Contains(t, planted.SQL, "MATERIALIZED VIEW")
	require.Contains(t, after.SQL, "ADD COLUMN refunded_at")
	require.Contains(t, update.SQL, "UPDATE")
	for i, s := range r.Statements {
		require.Equal(t, i+1, s.Index, "statements are numbered in the order they ran")
	}

	// Every statement carries a duration of its own. A zero here is a
	// statement that was listed and never timed, which is the shape of a
	// duration read from the transaction clock rather than the wall clock.
	for _, s := range r.Statements {
		require.Greater(t, s.MS, 0.0,
			"statement %d carries no duration, so it was listed rather than timed: %s",
			s.Index, s.SQL)
	}

	// One total copied onto every row. Two durations measured to the
	// microsecond do not agree by chance, so equality is a copy.
	seen := map[float64]int{}
	for _, s := range r.Statements {
		if first, ok := seen[s.MS]; ok {
			require.Failf(t, "two statements report the identical duration",
				"statements %d and %d both report %v, which is one number copied rather "+
					"than two measured", first, s.Index, s.MS)
		}
		seen[s.MS] = s.Index
	}

	// The planted seconds landed on the statement that slept, and on neither
	// statement beside it. This is the whole test. A duration shifted by one
	// fails the floor, and a running total fails the ceiling over the statement
	// that follows the sleep.
	require.Greater(t, planted.MS, plantedFloor,
		"the statement that slept for %ds is not reported as taking about that long",
		plantedSleep)
	require.Less(t, before.MS, neighbourCeiling,
		"adding a nullable column is not seconds of work, so a duration near the sleeping "+
			"statement's is that statement's time charged to the wrong row")
	require.Less(t, after.MS, neighbourCeiling,
		"adding a nullable column is not seconds of work, so a duration near the sleeping "+
			"statement's is that statement's time charged to the wrong row")

	// The backfill gets no ceiling, deliberately. It is here because a real
	// production-shaped statement has to be attributed too, and the assertions
	// it can carry honestly are the ones above: it ran, it was timed, and its
	// number is its own. How long 50,000 rows take is a fact about the machine.

	// The run as a whole contains the statement it is made of.
	require.Greater(t, r.TotalMS, planted.MS,
		"the whole rehearsal cannot be shorter than one statement inside it")

	// The statements fit inside the window the applier ran in. What this line
	// catches, and nothing else here does, is a fixed overhead charged to every
	// statement: measured on this fixture, adding 200ms to each of the four
	// durations leaves the floor, both ceilings, the distinctness check and the
	// total below all green, and fails only here.
	//
	// A uniform multiplier is a different shape and it is worth being exact
	// about which line earns it, because the answer differs between the two
	// timing paths. Agent flaky-timing measured on the SERVER side path that
	// doubling every duration left every assertion in THEIR test green. It does
	// not reach this line here: the planted sleep is most of the window, so
	// doubling it fails the total assertion above first. Measured limit, stated
	// rather than papered over: a multiplier small enough to stay under that
	// total, around 1.05 on this fixture, is caught by nothing in this test.
	// The overhead shape above is what this assertion is worth having for.
	//
	// It holds by construction rather than by luck. TotalMS is wall clock
	// measured in Go around Apply, and the SQL applier times each statement
	// with the same Go clock over non-overlapping intervals strictly inside
	// that window, so the sum cannot exceed it. The slack covers the bookkeeping
	// between statements and is a CONSTANT rather than a fraction of the
	// window, because a fraction grows with the window and would forgive
	// exactly the inflation this is here to catch.
	var sum float64
	for _, s := range r.Statements {
		sum += s.MS
	}
	require.Less(t, sum, r.TotalMS+windowSlack,
		"the statements add up to more time than the applier was running, so the durations "+
			"are inflated rather than measured")
}

func TestRehearse_ReportsAMigrationThatDoesNotApply(t *testing.T) {
	db, done := requireDatabase(t, "insightsfail")
	defer done()

	// A duplicate unique index, which is the AF-DB-030 case: a migration that
	// fails here is a migration that would have failed in production, found
	// before merge rather than during a deploy window.
	r := rehearse(t, db, map[string]string{
		"001_dup.sql": "CREATE UNIQUE INDEX users_email_key ON users (email);",
	})
	require.True(t, r.Failed)
	require.Contains(t, r.Error, "users_email_key")

	// And the branch is left as a failed deploy leaves production: the
	// migration ran in a transaction, so nothing from it survived. The
	// fixture's own UNIQUE constraint is what the name collides with, so the
	// assertion is that the index count did not change rather than that the
	// name is absent.
	var indexes int
	require.NoError(t, db.conn.QueryRow(context.Background(),
		"SELECT count(*) FROM pg_indexes WHERE tablename = 'users'").Scan(&indexes))
	require.Equal(t, 2, indexes,
		"a failed migration must not leave half of itself behind: the fixture's "+
			"primary key and unique constraint are the only two indexes on users")
}

func TestRehearse_StopsAtTheFirstFailure(t *testing.T) {
	db, done := requireDatabase(t, "insightsstop")
	defer done()

	r := rehearse(t, db, map[string]string{
		"001_ok.sql":    "ALTER TABLE orders ADD COLUMN a text;",
		"002_bad.sql":   "ALTER TABLE nothing_here ADD COLUMN b text;",
		"003_never.sql": "ALTER TABLE orders ADD COLUMN c text;",
	})
	require.True(t, r.Failed)
	for _, s := range r.Statements {
		require.NotContains(t, s.SQL, "COLUMN c",
			"a migration after a failure must not run; that is not what a deploy does")
	}
}

func TestRehearse_DetectsARewriteFromTheDatabaseRatherThanTheStatement(t *testing.T) {
	db, done := requireDatabase(t, "insightsrewrite")
	defer done()

	// int to bigint is the classic one. It looks like a widening and Postgres
	// copies all 50,000 rows under a lock nothing can read through. The
	// event trigger is Postgres saying so, which is a stronger answer than
	// any amount of reading the statement.
	r := rehearse(t, db, map[string]string{
		"001_widen.sql": "ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint;",
	})
	require.False(t, r.Failed, r.Error)
	require.Contains(t, r.Rewrote(), "orders")
	require.Contains(t, r.Explain(), "rewrote")
}

// The gate looks a rewritten table up under this name, among the locks and the row counts.
func TestRehearse_NamesARewrittenTableAsTheCatalogueDoes(t *testing.T) {
	db, done := requireDatabase(t, "insightsrewritename")
	defer done()
	_, err := db.conn.Exec(context.Background(),
		`CREATE TABLE "Order" (n int); CREATE SCHEMA old; CREATE TABLE old."lines, v1.0" (n int)`)
	require.NoError(t, err)

	r := rehearse(t, db, map[string]string{
		"001_widen.sql": `ALTER TABLE "Order" ALTER COLUMN n TYPE bigint; ALTER TABLE old."lines, v1.0" ALTER COLUMN n TYPE bigint;`,
	})
	require.False(t, r.Failed, r.Error)
	require.Equal(t, []string{"Order", "lines, v1.0"}, r.Rewrote())
}

func TestRehearse_DoesNotClaimARewriteWhenPostgresSkipsIt(t *testing.T) {
	db, done := requireDatabase(t, "insightsnorewrite")
	defer done()

	// varchar to text shares an on disk representation, so Postgres changes
	// the catalogue and touches no rows. Reporting a rewrite here would be a
	// false alarm on the exact change somebody made to avoid one.
	r := rehearse(t, db, map[string]string{
		"001_totext.sql": "ALTER TABLE users ALTER COLUMN email TYPE text;",
	})
	require.False(t, r.Failed, r.Error)
	require.Empty(t, r.Rewrote())
}

func TestRehearse_SamplesTheLockAMigrationHolds(t *testing.T) {
	db, done := requireDatabase(t, "insightslocks")
	defer done()

	// A deliberately long held lock. pg_sleep inside the same transaction as
	// the ALTER keeps the ACCESS EXCLUSIVE lock held for long enough that the
	// sampler, which asks every 50 milliseconds, cannot miss it.
	r := rehearse(t, db, map[string]string{
		"001_slow.sql": "ALTER TABLE orders ADD COLUMN slow_col text;\nSELECT pg_sleep(1);\n",
	})
	require.False(t, r.Failed, r.Error)

	var found *insights.LockHold
	for i := range r.Locks {
		if r.Locks[i].Table == "orders" {
			found = &r.Locks[i]
		}
	}
	require.NotNil(t, found, "the lock on the table being altered was not seen at all")
	require.Equal(t, "AccessExclusiveLock", found.Mode,
		"ALTER TABLE ADD COLUMN takes the strongest lock there is, and that is the point")
	require.GreaterOrEqual(t, found.HeldMS, 500.0,
		"a lock held for a second must be reported as held for most of a second")
}

// A migration that is over before the first periodic sample is the
// common case, not the edge one. 0052 of this repository took 54ms to 73ms and
// held ACCESS EXCLUSIVE on two tables until its COMMIT, and the rehearsal
// reported no table locked and a longest lock of 0ms, which a reader takes as
// a measurement. Nothing is slept here: the two statements are catalogue only,
// so the whole file is over in milliseconds, which is the shape being tested.
func TestRehearse_SeesTheLocksOfAMigrationShorterThanOneSample(t *testing.T) {
	db, done := requireDatabase(t, "insightsshortlock")
	defer done()

	r := rehearse(t, db, map[string]string{
		"001_quick.sql": "ALTER TABLE orders ADD COLUMN quick text;\n" +
			"ALTER TABLE users ADD COLUMN quick text;\n",
	})
	require.False(t, r.Failed, r.Error)
	t.Logf("the migrations took %.3fms and held %+v", r.TotalMS, r.Locks)

	for _, table := range []string{"orders", "users"} {
		var found *insights.LockHold
		for i := range r.Locks {
			if r.Locks[i].Table == table {
				found = &r.Locks[i]
			}
		}
		require.NotNil(t, found,
			"%s was held in ACCESS EXCLUSIVE until COMMIT and the rehearsal saw no lock on it; "+
				"locks seen: %+v, the run took %.1fms", table, r.Locks, r.TotalMS)
		require.Equal(t, "AccessExclusiveLock", found.Mode, table)
	}
	for _, note := range r.Missing {
		require.NotContains(t, note, "pg_locks",
			"every lock was seen before COMMIT, so nothing about them is missing")
	}
}

// The time before a lock is not time under it, and nine files that each hold a
// table for a moment do not hold it for the length of the whole run.
func TestRehearse_ALockTakenLateIsNotCountedFromTheStart(t *testing.T) {
	db, done := requireDatabase(t, "insightslatelock")
	defer done()

	files := map[string]string{}
	for i := 1; i <= 4; i++ {
		files[fmt.Sprintf("00%d_late.sql", i)] = fmt.Sprintf(
			"SELECT pg_sleep(0.24);\nALTER TABLE users ADD COLUMN late%d text;\n", i)
	}
	// The mistake adds the wait of every file in every run, so it exceeds the limit
	// in all three. A COMMIT that is slow, which holds the lock too, does not.
	var r insights.Rehearsal
	var altering float64
	for attempt := 1; attempt <= 3; attempt++ {
		if attempt > 1 {
			_, err := db.conn.Exec(context.Background(), "ALTER TABLE users DROP COLUMN late1, DROP COLUMN late2, DROP COLUMN late3, DROP COLUMN late4")
			require.NoError(t, err)
		}
		r = rehearse(t, db, files)
		require.False(t, r.Failed, r.Error)
		altering = 0
		for _, s := range r.Statements {
			if strings.HasPrefix(s.SQL, "ALTER") {
				altering += s.MS
			}
		}
		require.Len(t, r.Locks, 1)
		if r.Locks[0].HeldMS <= 3*250+altering {
			break
		}
		t.Logf("run %d: held %.1fms, the ALTERs took %.1fms", attempt, r.Locks[0].HeldMS, altering)
	}
	// Every file waits 240 milliseconds before its ALTER, so counting that wait
	// gives 960 and more.
	require.LessOrEqual(t, r.Locks[0].HeldMS, 3*250+altering,
		"the ALTERs took %.1fms together", altering)
}

// A migration can lock what the sampler's own query reads. The two then wait
// for each other where Postgres cannot see it.
func TestRehearse_AMigrationThatLocksTheCatalogueStillEnds(t *testing.T) {
	for name, sql := range map[string]string{
		"insightsreindex": "REINDEX TABLE pg_catalog.pg_class;",
		"insightsauthid":  lockLogins,
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, name)
			defer done()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			set := insights.Discover(migrationsFS(map[string]string{
				"001_system.sql": sql + "\nALTER TABLE orders ADD COLUMN q text;\n",
			}))
			r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, set,
				&insights.SQLApplier{}, insights.LargeTableRows)
			require.NoError(t, err)
			require.NoError(t, ctx.Err(), "the rehearsal waited for itself")
			require.False(t, r.Failed, r.Error)
			require.Contains(t, strings.Join(r.Missing, "\n"), "pg_locks could not be read")
		})
	}
}

// refusedReads watches the connection the lock sampler reads on, and brings about the
// one moment the test is about, by what it sees and not by the clock. The migration
// waits at a gate until a read has started that the locked catalogue will refuse. When
// that read ends, the sampler is held until the migration is done and waits for it.
type refusedReads struct {
	side *pgx.Conn
	db   uint32 // The database, as the server numbers it.

	mu     sync.Mutex
	opened bool
	after  int // Reads refused once the gate was open.
	err    error
	// The sampler's settings are its first query and the migrations' clock starts
	// right after them. It goes on once the migration has waited for waitedFor.
	settled, goesOn time.Time
}

// Advisory locks, because taking one reads nothing that REINDEX of pg_class locks.
const (
	catalogueLocked = 1 // The migration takes it once it has the catalogue.
	gate            = 2 // The test holds it, and the migration's last statement wants it.
)

// waitedFor is how long the migration is left waiting. Its commit has to take less, or
// its own time could not be told from the wait.
const waitedFor = 2 * time.Second

func (w *refusedReads) TraceQueryStart(
	ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData,
) context.Context {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.opened || w.err != nil || !strings.Contains(q.SQL, "pg_locks") {
		return ctx
	}
	var free bool
	if w.err = w.side.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", catalogueLocked).Scan(&free); w.err != nil {
		return ctx
	}
	open := gate
	if free {
		open = catalogueLocked
	}
	_, w.err = w.side.Exec(ctx, "SELECT pg_advisory_unlock($1)", open)
	w.opened = !free
	return ctx
}

func (w *refusedReads) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.settled.IsZero() {
		w.settled = time.Now()
	}
	var pg *pgconn.PgError
	if !w.opened || !errors.As(q.Err, &pg) || pg.Code != "55P03" {
		return
	}
	if w.after > 0 {
		// Once the migration goes on, its COMMIT still has the catalogue, and a read
		// that is refused then keeps nobody waiting.
		var waits bool
		if waits, w.err = w.migrationIsDone(ctx); !waits {
			return
		}
	}
	if w.after++; w.after > 1 {
		return
	}
	for done := false; !done && w.err == nil; {
		done, w.err = w.migrationIsDone(ctx)
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(waitedFor)
	w.goesOn = time.Now()
}

// migrationIsDone reports whether the last statement was answered and the transaction
// is still open. It asks the function under pg_stat_activity, because the view reads
// more of the catalogue.
func (w *refusedReads) migrationIsDone(ctx context.Context) (done bool, err error) {
	err = w.side.QueryRow(ctx, `SELECT count(*) > 0 FROM pg_stat_get_activity(NULL)
		WHERE datid = $1 AND state = 'idle in transaction' AND query = $2`,
		w.db, lastStatement()).Scan(&done)
	return done, err
}

func lastStatement() string { return fmt.Sprintf("SELECT pg_advisory_lock(%d)", gate) }

// The read that is refused costs the migration a second at most, however many
// reads fall due meanwhile, and none of it counts as the migration's own time.
//
// The reads are counted and not timed. The length of the whole rehearsal is also
// connecting and planning, and on a slow machine those alone took longer than the
// read that the limit was there to catch. The server ends each read after its
// lock_timeout, so one read of a second is a second at most.
func TestRehearse_AReadThatIsRefusedDoesNotHoldTheMigrationUp(t *testing.T) {
	db, done := requireDatabase(t, "insightsrefused")
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	side, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	defer func() { _ = side.Close(context.Background()) }()
	_, err = side.Exec(ctx, "SELECT pg_advisory_lock($1)", gate)
	require.NoError(t, err)

	reads := &refusedReads{side: side}
	require.NoError(t, side.QueryRow(ctx,
		"SELECT oid FROM pg_database WHERE datname = current_database()").Scan(&reads.db))
	// Asked once now, so that nothing about the question is looked up under the lock.
	early, err := reads.migrationIsDone(ctx)
	require.NoError(t, err)
	require.False(t, early)
	cfg, err := pgx.ParseConfig(db.url.Reveal())
	require.NoError(t, err)
	cfg.Tracer = reads
	watch, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer func() { _ = watch.Close(context.Background()) }()

	set := insights.Discover(migrationsFS(map[string]string{"001_reindex.sql": fmt.Sprintf(
		"REINDEX TABLE pg_catalog.pg_class;\nALTER TABLE orders ADD COLUMN q text;\n"+
			"SELECT pg_advisory_lock(%d);\n%s;\n", catalogueLocked, lastStatement())}))
	r, err := insights.Rehearse(ctx, db.conn, watch, db.url, set,
		&insights.SQLApplier{}, insights.LargeTableRows)
	require.NoError(t, reads.err)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)
	require.True(t, reads.opened, "no read started while the catalogue was locked")

	require.Equal(t, 1, reads.after,
		"the migration was done and waited for more than the one read under way")
	var limit string
	require.NoError(t, watch.QueryRow(ctx, "SHOW lock_timeout").Scan(&limit))
	require.Equal(t, "1s", limit, "how long the server lets one read wait")
	// The migration commits after the sampler went on. Its own time would reach that far
	// if the wait were counted, and stops waitedFor short of it otherwise.
	require.Less(t, r.TotalMS, float64(reads.goesOn.Sub(reads.settled).Milliseconds()-100),
		"the wait for the read is not the migration's")
	require.Contains(t, strings.Join(r.Missing, "\n"), "pg_locks could not be read")
}

// A lock that a block of code gave back is not one the migration still has.
func TestRehearse_ALockThatWasGivenBackIsNotHeldUntilTheEnd(t *testing.T) {
	db, done := requireDatabase(t, "insightsgivenback")
	defer done()
	r := rehearse(t, db, map[string]string{"001_block.sql": "DO $$ BEGIN " +
		"LOCK TABLE orders IN ACCESS EXCLUSIVE MODE; PERFORM pg_sleep(0.3); RAISE EXCEPTION 'x'; " +
		"EXCEPTION WHEN OTHERS THEN NULL; END $$;\nSELECT pg_sleep(1.2);\n"})
	require.False(t, r.Failed, r.Error)
	// The block has given the lock back before the sleep begins, so its time and the sleep
	// both fit into the run. How long the block takes is up to the machine.
	for _, l := range r.Locks {
		require.LessOrEqual(t, l.HeldMS, r.TotalMS-1200+clocks, "%+v", l)
	}
}

// A command that finds nothing to do has no locks to have missed.
func TestRehearse_AnOwnCommandWithNothingToDoMissedNoLock(t *testing.T) {
	db, done := requireDatabase(t, "insightsnothing")
	defer done()
	_, err := db.conn.Exec(context.Background(), "CREATE TABLE schema_migrations (version varchar PRIMARY KEY)")
	require.NoError(t, err)
	set := insights.Discover(fstest.MapFS{"db/migrate/1_a.rb": {Data: []byte("x")}})
	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url, set,
		&opaqueApplier{url: db.url, sql: []string{"CREATE TABLE IF NOT EXISTS schema_migrations (version varchar)"}},
		insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.LocksNotObserved)
	require.NotContains(t, strings.Join(r.Missing, "\n"), "pg_locks")
}

// A project's own command has no pending SQL files, so what it did is known
// only from the server.
func TestRehearse_SaysTheLocksOfAnOwnCommandWereNotObserved(t *testing.T) {
	db, done := requireDatabase(t, "insightsrailsquick")
	defer done()
	set := insights.Discover(fstest.MapFS{"db/migrate/1_a.rb": {Data: []byte("x")}})
	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url, set,
		&opaqueApplier{url: db.url, sql: []string{"ALTER TABLE orders ADD COLUMN quick text"}},
		insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)
	require.Empty(t, r.Pending)
	require.Equal(t, len(r.Locks) == 0, r.LocksNotObserved)
	if r.LocksNotObserved {
		require.Contains(t, strings.Join(r.Missing, "\n"), "does not mean no lock was taken")
	}
}

// A statement that cannot run in a transaction ends the one before it, so a file can
// commit in the middle. The lock taken before that commit is seen like any other.
func TestRehearse_SeesALockTakenBeforeAStatementThatRunsAlone(t *testing.T) {
	db, done := requireDatabase(t, "insightsmidfile")
	defer done()
	r := rehearse(t, db, map[string]string{"001_mixed.sql": "LOCK TABLE orders IN ACCESS EXCLUSIVE MODE;\n" +
		"CREATE TABLE beside (id int);\nCREATE INDEX CONCURRENTLY beside_id ON beside (id);\n"})
	require.False(t, r.Failed, r.Error)
	var modes []string
	for _, l := range r.Locks {
		if l.Table == "orders" || l.Table == "public.orders" {
			modes = append(modes, l.Mode)
		}
	}
	require.Contains(t, modes, "AccessExclusiveLock", "%+v", r.Locks)
}

// It also has no COMMIT of its own to look before, so when no read landed on its
// lock the empty list is not evidence that there was none.
func TestRehearse_SaysTheLocksOfAStatementThatRunsAloneWereNotObserved(t *testing.T) {
	db, done := requireDatabase(t, "insightsalone")
	defer done()
	r := rehearse(t, db, map[string]string{"001_alone.sql": "CREATE INDEX CONCURRENTLY quick_total ON orders (id);\n"})
	require.False(t, r.Failed, r.Error)
	require.Equal(t, len(r.Locks) == 0, r.LocksNotObserved)
	if r.LocksNotObserved {
		require.Contains(t, strings.Join(r.Missing, "\n"), "no lock was seen in")
	}
}

// ownTool applies the migrations the way a project's own migrate command does:
// on its own connection, committing when it likes, with no way for the
// rehearsal to ask it to wait before COMMIT.
type ownTool struct{}

func (ownTool) Name() string { return "own-tool" }

func (ownTool) Apply(
	ctx context.Context, url secrets.Value, pending []insights.Migration,
) ([]insights.StatementTiming, error) {
	conn, err := pgx.Connect(ctx, url.Reveal())
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	for _, m := range pending {
		if _, err := conn.Exec(ctx, m.SQL); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// The same short migration, applied by a tool the rehearsal does not drive.
// Nothing can see its lock unless a periodic sample happens to land on it, so
// an empty list is not evidence, and the rehearsal has to say so instead of
// reporting no table locked.
func TestRehearse_SaysTheLocksWereNotObservedWhenNothingCouldSeeThem(t *testing.T) {
	db, done := requireDatabase(t, "insightsunseen")
	defer done()

	set := insights.Discover(migrationsFS(map[string]string{
		"001_quick.sql": "ALTER TABLE orders ADD COLUMN quick text;",
	}))
	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url,
		set, ownTool{}, insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)

	if len(r.Locks) > 0 {
		// A periodic sample landed on the lock, which a machine that takes a
		// quarter of a second over one catalogue change can do. Then it was
		// observed, and saying it was not would be the opposite untruth.
		require.False(t, r.LocksNotObserved)
		return
	}
	require.True(t, r.LocksNotObserved,
		"no lock was seen and nothing could have seen one, which is not the same as none")
	require.Contains(t, strings.Join(r.Missing, "\n"), "does not mean no lock was taken")
}

func TestRehearse_LintsAgainstTheBranchesRealRowCounts(t *testing.T) {
	db, done := requireDatabase(t, "insightslint")
	defer done()

	// large_table_rows is set below this branch's size so the rule has
	// something real to fire on. This is the difference between linting SQL
	// and linting a migration against the database it will meet.
	set := insights.Discover(migrationsFS(map[string]string{
		"001_unsafe.sql": "ALTER TABLE orders DROP COLUMN note;",
	}))
	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url,
		set, &insights.SQLApplier{}, 1000)
	require.NoError(t, err)

	// A stock Postgres sets no lock_timeout, so that rule fires here too. It
	// is looked up by rule rather than by position for that reason: an
	// assertion on r.Lint[0] is an assertion about which rules happen to
	// exist.
	dropped := findingFor(t, r.Lint, insights.RuleDropColumnInView)
	require.Contains(t, dropped.Detail, "order_notes",
		"the view that reads the column has to be named, or the finding is not actionable")
	require.Greater(t, dropped.Rows, int64(10000),
		"the row count comes from the branch, not from a guess")
}

// findingFor picks one rule's finding out of a report.
func findingFor(
	t *testing.T, findings []insights.LintFinding, rule insights.Rule,
) insights.LintFinding {
	t.Helper()
	for _, f := range findings {
		if f.Rule == rule {
			return f
		}
	}
	require.FailNowf(t, "rule did not fire", "%s is not among %v", rule, rulesIn(findings))
	return insights.LintFinding{}
}

func TestRehearse_ReadsLockTimeoutFromTheServerRatherThanGuessing(t *testing.T) {
	db, done := requireDatabase(t, "insightslocktimeout")
	defer done()

	// The lock is held long enough for the sampler to see it, because the
	// point of this rule on a rehearsal is that the finding carries the real
	// length of the window rather than an argument about one.
	r := rehearse(t, db, map[string]string{
		"001_slow.sql": "ALTER TABLE orders ADD COLUMN region text;\nSELECT pg_sleep(1);\n",
	})
	require.False(t, r.Failed, r.Error)

	f := findingFor(t, r.Lint, insights.RuleNoLockTimeout)
	require.Equal(t, "orders", f.Table)
	require.Greater(t, f.Rows, int64(10000),
		"the row count comes from the branch, and it is what makes a queued lock an outage")
	require.Contains(t, f.Detail, "ACCESS EXCLUSIVE")
	require.Contains(t, f.Detail, "AccessExclusiveLock",
		"the sampler's own observation has to reach the finding, or the rule is only an "+
			"argument about what a migration might do")

	// And the rule goes quiet when the server already sets it, which is how
	// most projects that set it do it. ALTER DATABASE reaches a session at the
	// moment it connects, so this is proved on fresh connections rather than
	// on the ones the first rehearsal used.
	ctx := context.Background()
	var name string
	require.NoError(t, db.conn.QueryRow(ctx, "SELECT current_database()").Scan(&name))
	_, err := db.conn.Exec(ctx, "ALTER DATABASE "+name+" SET lock_timeout = '3s'")
	require.NoError(t, err)

	conn, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	watch, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	defer func() { _ = watch.Close(ctx) }()

	set := insights.Discover(migrationsFS(map[string]string{
		"002_more.sql": "ALTER TABLE orders ADD COLUMN currency text;",
	}))
	quiet, err := insights.Rehearse(ctx, conn, watch, db.url, set,
		&insights.SQLApplier{}, insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, quiet.Failed, quiet.Error)
	require.NotContains(t, rulesIn(quiet.Lint), insights.RuleNoLockTimeout,
		"the setting is on the database, so warning that nothing sets it would be false")
}

// The lint follows lock_timeout through the migrations by reading them, and
// that model is only worth anything if it is Postgres's. So each ordering the
// rule's own tests describe runs here on a real session, with the timeout read
// back immediately before every ALTER TABLE. The lint has to name exactly the
// first ALTER TABLE that Postgres ran with no timeout, and nothing when there is
// none.
//
// Each file runs in its own transaction, and its statements are sent one at a
// time over the simple protocol, so a BEGIN, COMMIT or ROLLBACK written inside a
// file does what it does for a runner that sends the file as written. The
// orderings the lint cannot know statically, a parameter, an expression or a
// savepoint, are left to the unit tests: Postgres has an answer for them and
// the lint deliberately does not claim one.
func TestLint_FollowsLockTimeoutTheWayPostgresDoes(t *testing.T) {
	db, done := requireDatabase(t, "insightstimeoutorder")
	defer done()
	ctx := context.Background()
	simple := pgx.QueryExecModeSimpleProtocol

	type file struct{ name, body string }
	one := func(body string) []file { return []file{{"001_change.sql", body}} }
	cases := []struct {
		name  string
		files []file
		// fails is the SQLSTATE a fixture that Postgres refuses stops with.
		fails string
	}{
		{name: "nothing sets it", files: one("ALTER TABLE orders ADD COLUMN c01 text;")},
		{name: "SET before the lock", files: one("SET lock_timeout = '3s';\nALTER TABLE orders ADD COLUMN c02 text;")},
		{name: "SET SESSION before the lock", files: one("SET SESSION lock_timeout = 3000;\nALTER TABLE orders ADD COLUMN c03 text;")},
		{name: "SET LOCAL before the lock", files: one("SET LOCAL lock_timeout TO '3s';\nALTER TABLE orders ADD COLUMN c04 text;")},
		{name: "SET after the lock", files: one("ALTER TABLE orders ADD COLUMN c05 text;\nSET lock_timeout = '3s';")},
		{name: "SET then RESET", files: one("SET lock_timeout = '3s';\nRESET lock_timeout;\nALTER TABLE orders ADD COLUMN c06 text;")},
		{name: "SET then RESET ALL", files: one("SET lock_timeout = '3s';\nRESET ALL;\nALTER TABLE orders ADD COLUMN c07 text;")},
		{name: "SET 3s then SET 0", files: one("SET lock_timeout = '3s';\nSET lock_timeout = '0';\nALTER TABLE orders ADD COLUMN c08 text;")},
		{name: "a SET carries into the next file", files: []file{
			{"001_timeout.sql", "SET lock_timeout = '3s';"},
			{"002_change.sql", "ALTER TABLE orders ADD COLUMN c09 text;"},
		}},
		{name: "a SET LOCAL ends with its file", files: []file{
			{"001_first.sql", "SET LOCAL lock_timeout = '3s';\nALTER TABLE orders ADD COLUMN c10 text;"},
			{"002_second.sql", "ALTER TABLE orders ADD COLUMN c11 text;"},
		}},
		{name: "a SET LOCAL ends at a COMMIT inside the file", files: one(
			"BEGIN;\nSET LOCAL lock_timeout = '3s';\nCOMMIT;\nBEGIN;\nALTER TABLE orders ADD COLUMN c12 text;\nCOMMIT;")},
		{name: "a ROLLBACK undoes the SET", files: one(
			"BEGIN;\nSET lock_timeout = '3s';\nROLLBACK;\nALTER TABLE orders ADD COLUMN c13 text;")},
		{name: "a ROLLBACK keeps an earlier file's SET", files: []file{
			{"001_timeout.sql", "SET lock_timeout = '3s';"},
			{"002_change.sql", "ROLLBACK;\nALTER TABLE orders ADD COLUMN c14 text;"},
		}},
		{name: "a ROLLBACK keeps a SET made before its BEGIN", files: one(
			"BEGIN;\nCOMMIT;\nSET lock_timeout = '3s';\nBEGIN;\nROLLBACK;\nALTER TABLE orders ADD COLUMN c15 text;")},
		{name: "set_config for the session", files: []file{
			{"001_timeout.sql", "SELECT set_config('lock_timeout', '3s', false);"},
			{"002_change.sql", "ALTER TABLE orders ADD COLUMN c16 text;"},
		}},
		{name: "set_config with is_local true ends with its file", files: []file{
			{"001_first.sql", "SELECT set_config('lock_timeout', '3s', true);\nALTER TABLE orders ADD COLUMN c17 text;"},
			{"002_second.sql", "ALTER TABLE orders ADD COLUMN c18 text;"},
		}},
		{name: "set_config to 0", files: one("SELECT set_config('lock_timeout', '0', false);\nALTER TABLE orders ADD COLUMN c19 text;")},
		{name: "set_config without is_local", fails: "42883",
			files: one("SELECT set_config('lock_timeout', '3s');\nALTER TABLE orders ADD COLUMN c20 text;")},
		// Last, because it changes what every later session on this database
		// starts with.
		{name: "ALTER DATABASE reaches only later sessions", files: one(
			"ALTER DATABASE af_insights_insightstimeoutorder SET lock_timeout = '3s';\n" +
				"ALTER TABLE orders ADD COLUMN c21 text;")},
	}

	for _, c := range cases {
		conn, err := pgx.Connect(ctx, db.url.Reveal())
		require.NoError(t, err)
		schema, err := insights.CaptureSchema(ctx, conn)
		require.NoError(t, err)

		var stmts []insights.Statement
		for _, f := range c.files {
			stmts = append(stmts, insights.Split(f.name, f.body)...)
		}

		uncovered, failed := "", ""
	run:
		for _, f := range c.files {
			_, err := conn.Exec(ctx, "BEGIN", simple)
			require.NoError(t, err, c.name)
			for _, st := range insights.Split(f.name, f.body) {
				if strings.HasPrefix(strings.ToUpper(st.SQL), "ALTER TABLE") {
					var now string
					require.NoError(t, conn.QueryRow(ctx,
						"SELECT current_setting('lock_timeout')", simple).Scan(&now), c.name)
					if now == "0" && uncovered == "" {
						uncovered = st.SQL
					}
				}
				if _, err := conn.Exec(ctx, st.SQL, simple); err != nil {
					failed = err.Error()
					_, _ = conn.Exec(ctx, "ROLLBACK", simple)
					break run
				}
			}
			_, err = conn.Exec(ctx, "COMMIT", simple)
			require.NoError(t, err, c.name)
		}
		require.NoError(t, conn.Close(ctx))

		named := ""
		for _, f := range insights.Lint(stmts, schema, insights.LargeTableRows) {
			if f.Rule == insights.RuleNoLockTimeout {
				named = f.Statement
			}
		}
		if c.fails != "" {
			require.Contains(t, failed, "(SQLSTATE "+c.fails+")", c.name)
			require.NotEmpty(t, named, "%s: a migration Postgres refuses covers no lock", c.name)
			continue
		}
		require.Empty(t, failed, c.name)
		require.Equal(t, uncovered, named,
			"%s: the lint and Postgres disagree about which lock ran with no timeout", c.name)
	}
}

func TestRehearse_OnlyAppliesWhatThePendingSetSays(t *testing.T) {
	db, done := requireDatabase(t, "insightspending")
	defer done()
	ctx := context.Background()

	// A plain SQL directory has no history table we know how to read, so
	// everything is pending. Prove the applier honours the set it is given
	// rather than reaching for the whole directory.
	set := insights.Discover(migrationsFS(map[string]string{
		"001_a.sql": "ALTER TABLE orders ADD COLUMN col_a text;",
		"002_b.sql": "ALTER TABLE orders ADD COLUMN col_b text;",
	}))
	only := insights.MigrationSet{Tool: set.Tool, Dir: set.Dir, Migrations: set.Migrations[1:]}
	r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, only,
		&insights.SQLApplier{}, insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)

	var cols []string
	rows, err := db.conn.Query(ctx,
		"SELECT column_name FROM information_schema.columns WHERE table_name = 'orders'")
	require.NoError(t, err)
	for rows.Next() {
		var c string
		require.NoError(t, rows.Scan(&c))
		cols = append(cols, c)
	}
	rows.Close()
	require.Contains(t, cols, "col_b")
	require.NotContains(t, cols, "col_a")
}

func TestApplied_AMissingHistoryTableIsNotAnError(t *testing.T) {
	db, done := requireDatabase(t, "insightshistory")
	defer done()

	// A fresh branch of a project that keeps its schema elsewhere. Treating
	// this as an error would refuse to rehearse the one case where every
	// migration is pending.
	set := insights.MigrationSet{Tool: insights.ToolPrisma}
	applied, err := set.Applied(context.Background(), db.conn)
	require.NoError(t, err)
	require.Empty(t, applied)
}

func TestApplied_ReadsARealHistoryTable(t *testing.T) {
	db, done := requireDatabase(t, "insightshistory2")
	defer done()
	ctx := context.Background()

	_, err := db.conn.Exec(ctx, `
CREATE TABLE _prisma_migrations (
  id text PRIMARY KEY, migration_name text NOT NULL, finished_at timestamptz);
INSERT INTO _prisma_migrations VALUES
  ('1', '20240101120000_init', now()),
  ('2', '20240202090000_half', NULL);`)
	require.NoError(t, err)

	set := insights.MigrationSet{Tool: insights.ToolPrisma, Migrations: []insights.Migration{
		{Version: "20240101120000_init", Name: "a"},
		{Version: "20240202090000_half", Name: "b"},
		{Version: "20240303080000_new", Name: "c"},
	}}
	applied, err := set.Applied(ctx, db.conn)
	require.NoError(t, err)

	pending := set.Pending(applied)
	require.Len(t, pending, 2)
	// The half applied one is pending. finished_at is null, which is what
	// Prisma writes for a migration that started and did not land, and
	// treating it as applied would skip the migration that needs rerunning
	// most.
	require.Equal(t, "b", pending[0].Name)
	require.Equal(t, "c", pending[1].Name)
}

func TestPlanDiff_FindsTheDroppedIndex(t *testing.T) {
	db, done := requireDatabase(t, "insightsplan")
	defer done()
	ctx := context.Background()

	// The classic finding, planted. A query that reaches orders by its
	// user_id index before the migration reaches it end to end afterwards,
	// and nothing about the query changed.
	statements := []string{"SELECT id, status FROM orders WHERE user_id = $1"}

	before, err := insights.CapturePlans(ctx, db.conn, statements)
	require.NoError(t, err)
	require.Empty(t, before[0].Error, before[0].Error)
	require.NotEmpty(t, before[0].IndexScans["orders"],
		"the fixture is wrong: this query has to use the index before the migration")

	_, err = db.conn.Exec(ctx, "DROP INDEX orders_user_id_idx")
	require.NoError(t, err)

	after, err := insights.CapturePlans(ctx, db.conn, statements)
	require.NoError(t, err)
	require.Contains(t, after[0].SeqScans, "orders")

	schema, err := insights.CaptureSchema(ctx, db.conn)
	require.NoError(t, err)
	findings := insights.DiffPlans(before, after, insights.PlanOptions{
		LargeTableRows: 1000, CostFactor: 2, Rows: schema.Rows,
	})
	require.NotEmpty(t, findings)
	require.Equal(t, insights.PlanNewSeqScan, findings[0].Kind)
	require.Equal(t, "orders", findings[0].Table)
	require.Contains(t, findings[0].Detail, "orders_user_id_idx",
		"a finding that does not name the index that was lost is not actionable")
	require.Greater(t, findings[0].After, findings[0].Before)
}

func TestPlanDiff_SaysNothingWhenNothingChanged(t *testing.T) {
	db, done := requireDatabase(t, "insightsplanquiet")
	defer done()
	ctx := context.Background()

	// The half that decides whether anybody keeps the check on. Two captures
	// of the same database must produce no findings at all, including no cost
	// drift from statistics being gathered between them.
	statements := []string{
		"SELECT id, status FROM orders WHERE user_id = $1",
		"SELECT count(*) FROM orders WHERE status = $1",
	}
	before, err := insights.CapturePlans(ctx, db.conn, statements)
	require.NoError(t, err)
	after, err := insights.CapturePlans(ctx, db.conn, statements)
	require.NoError(t, err)

	require.Empty(t, insights.DiffPlans(before, after, insights.PlanOptions{
		LargeTableRows: 1000, CostFactor: 2,
	}))
}

func TestPlanDiff_IgnoresASequentialScanOnASmallTable(t *testing.T) {
	db, done := requireDatabase(t, "insightsplansmall")
	defer done()
	ctx := context.Background()

	_, err := db.conn.Exec(ctx,
		"CREATE TABLE flags (id int primary key, name text); "+
			"INSERT INTO flags SELECT g, 'f' || g FROM generate_series(1, 40) g; ANALYZE flags;")
	require.NoError(t, err)

	statements := []string{"SELECT name FROM flags WHERE name = $1"}
	before, err := insights.CapturePlans(ctx, db.conn, statements)
	require.NoError(t, err)
	after, err := insights.CapturePlans(ctx, db.conn, statements)
	require.NoError(t, err)

	schema, err := insights.CaptureSchema(ctx, db.conn)
	require.NoError(t, err)
	// On a table of forty rows a sequential scan is the right plan, and
	// flagging it is the noise that gets a check turned off.
	require.Empty(t, insights.DiffPlans(before, after, insights.PlanOptions{
		LargeTableRows: 1000, CostFactor: 2, Rows: schema.Rows,
	}))
}

func TestCapturePlans_ExplainsAParameterisedStatement(t *testing.T) {
	db, done := requireDatabase(t, "insightsgeneric")
	defer done()

	// pg_stat_statements normalises every literal to $1, so if a
	// parameterised statement cannot be explained then nothing can be. This
	// is what GENERIC_PLAN is for and it is the load bearing assumption of
	// the whole plan diff.
	plans, err := insights.CapturePlans(context.Background(), db.conn,
		[]string{"SELECT id FROM orders WHERE user_id = $1 AND status = $2"})
	require.NoError(t, err)
	require.Empty(t, plans[0].Error,
		"a statement with parameters must be explainable, or the plan diff has nothing to read")
	require.Greater(t, plans[0].Cost, 0.0)
}

func TestCapturePlans_ReportsAStatementItCouldNotExplain(t *testing.T) {
	db, done := requireDatabase(t, "insightsbadplan")
	defer done()

	plans, err := insights.CapturePlans(context.Background(), db.conn,
		[]string{"SELECT * FROM a_table_that_does_not_exist"})
	require.NoError(t, err, "one unexplainable statement must not discard the rest")
	require.NotEmpty(t, plans[0].Error)
}

func TestCaptureSchema_ReadsWhatTheLintNeeds(t *testing.T) {
	db, done := requireDatabase(t, "insightsschema")
	defer done()

	s, err := insights.CaptureSchema(context.Background(), db.conn)
	require.NoError(t, err)
	require.Greater(t, s.Rows["orders"], int64(10000))
	require.Equal(t, "varchar(64)", s.Columns["users.email"])
	require.Equal(t, "int4", s.Columns["orders.total_cents"])
	require.Contains(t, s.ViewsUsing["orders.note"], "order_notes")
	require.Contains(t, s.IndexesUsing["orders.user_id"], "orders_user_id_idx")
}

func TestCollect_FindsThePlantedNPlusOne(t *testing.T) {
	db, done := requireDatabase(t, "insightsnplus1")
	defer done()
	ctx := context.Background()

	if _, err := db.conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"); err != nil {
		t.Skipf("skipped: pg_stat_statements is not available here: %v", err)
	}
	// The extension has to be preloaded to record anything. On an image where
	// it is not, saying so is the honest outcome, and the report says so too.
	if _, err := db.conn.Exec(ctx, "SELECT pg_stat_statements_reset()"); err != nil {
		t.Skipf("skipped: pg_stat_statements is present but not tracking: %v", err)
	}

	baselineRun := func(times int) insights.Report {
		_, err := db.conn.Exec(ctx, "SELECT pg_stat_statements_reset()")
		require.NoError(t, err)
		for i := 0; i < times; i++ {
			var id int64
			_ = db.conn.QueryRow(ctx,
				"SELECT id FROM orders WHERE user_id = $1 LIMIT 1", i+1).Scan(&id)
		}
		r, err := insights.Collect(ctx, db.conn, 20)
		require.NoError(t, err)
		return r
	}

	base := baselineRun(4)
	if len(base.Queries) == 0 {
		t.Skip("skipped: this server records no statements, so there is nothing to compare")
	}
	branch := baselineRun(412)

	diff := branch.CompareTo(base, insights.Thresholds{CallGrowth: 2, TimeGrowth: 2, MinMS: 10})
	require.NotEmpty(t, diff.Busier, "412 calls where there were 4 is the bug this exists for")
	require.Contains(t, diff.Busier[0].Text, "orders")
	require.Greater(t, diff.Busier[0].Factor, 50.0)
}

// The same workload, run twice and read with a cut that is shorter than the
// workload. The statements that land above the cut differ between the two
// runs: one of them costs a fraction of a millisecond the first five times it
// runs on a connection and several milliseconds after that, so it is under the
// cut in the first report and above it in every later one. It ran in both, and
// must not be called new.
//
// Only this test's own statements are asserted on. The statistics view is one
// for the whole server, so a neighbour's CREATE DATABASE lands in these
// reports too, and whether that is new is not this test's question. Each
// statement carries the alias undercut, which no other statement has.
func TestCollect_RemembersTheStatementsUnderItsCut(t *testing.T) {
	db, done := requireDatabase(t, "insightsbelowcut")
	defer done()
	ctx := context.Background()

	if _, err := db.conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"); err != nil {
		t.Skipf("skipped: pg_stat_statements is not available here: %v", err)
	}
	if _, err := db.conn.Exec(ctx, "SELECT 1 FROM pg_stat_statements LIMIT 1"); err != nil {
		t.Skipf("skipped: pg_stat_statements is present but not tracking: %v", err)
	}

	// Six statements the server tells apart, each run the same number of
	// times in both runs.
	workload := []string{
		"SELECT undercut.id FROM orders undercut WHERE undercut.user_id = $1 LIMIT 1",
		"SELECT count(*) FROM orders undercut WHERE undercut.user_id = $1",
		"SELECT undercut.id FROM users undercut WHERE undercut.id = $1",
		"SELECT count(*) FROM users undercut WHERE undercut.id > $1",
		"SELECT max(undercut.id) FROM orders undercut WHERE undercut.user_id < $1",
		"SELECT min(undercut.id) FROM users undercut WHERE undercut.id < $1",
	}
	mine := func(list []insights.Query) (out []insights.Query) {
		for _, q := range list {
			if strings.Contains(q.Text, "undercut") {
				out = append(out, q)
			}
		}
		return out
	}
	run := func() insights.Report {
		for i := 0; i < 5; i++ {
			for _, statement := range workload {
				var got any
				_ = db.conn.QueryRow(ctx, statement, i+1).Scan(&got)
			}
		}
		// A cut of one puts five of the six under it whatever else the
		// server is running, and a depth past anything the view can hold
		// keeps the report whole on a server other tests have filled.
		r, err := insights.CollectTo(ctx, db.conn, 1, 1<<20)
		require.NoError(t, err)
		return r
	}

	base := run()
	if len(base.Queries) == 0 {
		t.Skip("skipped: this server records no statements, so there is nothing to compare")
	}
	require.Len(t, base.Queries, 1, "the report shows what it was asked to show")
	require.Equal(t, insights.ReachAll, base.Reach)
	// At least, because an earlier run of this test on the same server left
	// its own six behind under another database.
	require.GreaterOrEqual(t, len(mine(append(append([]insights.Query{}, base.Queries...), base.Below...))), len(workload),
		"every statement the workload ran is in the report or remembered under its cut")
	require.GreaterOrEqual(t, len(mine(base.Below)), len(workload)-1)

	again := run()
	// Read with a cut that shows all of them, so each is compared.
	again.Queries = append(again.Queries, again.Below...)
	diff := again.CompareTo(base, insights.Thresholds{})
	require.Empty(t, mine(diff.NewQueries),
		"every statement ran in the baseline too; being under its cut does not make one new")
	require.Zero(t, diff.Unjudged, "and a baseline that holds everything leaves nothing unjudged")

	// The comparison this replaces: the baseline's shown list alone.
	old := insights.Report{Queries: base.Queries}
	old.Reach = insights.ReachAll
	require.NotEmpty(t, mine(again.CompareTo(old, insights.Thresholds{}).NewQueries),
		"matched against only what the baseline showed, the same statements are called new, which was the defect")
}

// The cut itself, against a real server: a report that keeps three statements
// of a workload of six says it was cut, and one that keeps them all says it
// has everything unless the server holds more than that for other reasons.
func TestCollect_SaysWhenTheServerHeldMoreThanItKept(t *testing.T) {
	db, done := requireDatabase(t, "insightsreach")
	defer done()
	ctx := context.Background()

	if _, err := db.conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"); err != nil {
		t.Skipf("skipped: pg_stat_statements is not available here: %v", err)
	}
	for i, statement := range []string{
		"SELECT reachtest.id FROM orders reachtest WHERE reachtest.user_id = $1 LIMIT 1",
		"SELECT count(*) FROM orders reachtest WHERE reachtest.user_id = $1",
		"SELECT reachtest.id FROM users reachtest WHERE reachtest.id = $1",
		"SELECT count(*) FROM users reachtest WHERE reachtest.id > $1",
		"SELECT max(reachtest.id) FROM orders reachtest WHERE reachtest.user_id < $1",
		"SELECT min(reachtest.id) FROM users reachtest WHERE reachtest.id < $1",
	} {
		var got any
		_ = db.conn.QueryRow(ctx, statement, i+1).Scan(&got)
	}

	r, err := insights.CollectTo(ctx, db.conn, 2, 3)
	require.NoError(t, err)
	if len(r.Queries) == 0 {
		t.Skip("skipped: this server records no statements, so there is nothing to cut")
	}
	require.Len(t, r.Queries, 2)
	require.Len(t, r.Below, 1)
	require.Equal(t, insights.ReachCut, r.Reach,
		"six statements were recorded and three kept; a report that calls that everything makes every later comparison a guess")
}

// Collect makes the view itself. The module records from server start whether
// or not the view exists, so a branch whose Postgres was started with the
// preload and nothing else has every statement the environment ran waiting
// behind one CREATE EXTENSION. The rehearsal reported "statement timing
// unavailable" on every Docker branch until this ran it.
func TestCollect_CreatesTheStatisticsViewItself(t *testing.T) {
	db, done := requireDatabase(t, "insightsmakesview")
	defer done()
	ctx := context.Background()

	_, _ = db.conn.Exec(ctx, "DROP EXTENSION IF EXISTS pg_stat_statements")
	var preload string
	require.NoError(t, db.conn.QueryRow(ctx, "SHOW shared_preload_libraries").Scan(&preload))
	if !strings.Contains(preload, "pg_stat_statements") {
		t.Skipf("skipped: this server was started without the preload (%q), so the view "+
			"cannot record and the case cannot be shown here", preload)
	}

	var id int64
	_ = db.conn.QueryRow(ctx, "SELECT id AS run_before_collect FROM orders WHERE user_id = $1 LIMIT 1", 7).Scan(&id)
	invariant.Run(ctx, db.conn, []schema.Invariant{{Name: "ours", SQL: "SELECT id AS asked_by_us FROM orders WHERE total_cents < 0"}}, invariant.Options{})
	// Every statement, not the slowest twenty. The view covers the whole server,
	// and suites running beside this one pushed the query above off the list.
	r, err := insights.Collect(ctx, db.conn, 5000)
	require.NoError(t, err)
	for _, m := range r.Missing {
		require.NotContains(t, m, "pg_stat_statements",
			"the view should have been created rather than reported missing")
	}
	var seen bool
	for _, q := range r.Queries {
		require.NotContains(t, q.Text, "asked_by_us", "an invariant is our question and not the project's query")
		// By a name only that statement has. "orders" is also in the statements
		// that fill the table, so the report could drop every read and pass.
		if strings.Contains(q.Text, "run_before_collect") {
			seen = true
		}
	}
	require.True(t, seen, "the statement run before Collect must be in the report: %+v", r.Queries)
}

// Where the view cannot be created, the report says which of the three reasons
// it was, because they have three different fixes.
func TestCollect_SaysWhyWhenTheExtensionCannotBeCreated(t *testing.T) {
	db, done := requireDatabase(t, "insightsnostats")
	defer done()
	ctx := context.Background()

	_, _ = db.conn.Exec(ctx, "DROP EXTENSION IF EXISTS pg_stat_statements")
	// A role that may connect and read, and may not CREATE anything in the
	// database, which is what a hosted branch's application role looks like.
	_, _ = db.conn.Exec(ctx, "DROP ROLE IF EXISTS af_insights_reader")
	_, err := db.conn.Exec(ctx, "CREATE ROLE af_insights_reader LOGIN PASSWORD 'reader'")
	require.NoError(t, err)
	defer func() { _, _ = db.conn.Exec(ctx, "DROP ROLE IF EXISTS af_insights_reader") }()

	u := db.url.Reveal()
	at := strings.LastIndex(u, "@")
	scheme := strings.Index(u, "://")
	require.True(t, at > 0 && scheme > 0)
	readerURL := u[:scheme+3] + "af_insights_reader:reader" + u[at:]
	reader, err := pgx.Connect(ctx, readerURL)
	require.NoError(t, err)
	defer func() { _ = reader.Close(ctx) }()

	r, err := insights.Collect(ctx, reader, 20)
	require.NoError(t, err)

	// An insight that silently reports nothing because an extension is
	// missing looks exactly like a clean bill of health.
	joined := strings.Join(r.Missing, " ")
	require.Contains(t, joined, "statement timing is unavailable")
	require.Contains(t, joined, "pg_stat_statements")
	require.Contains(t, joined, "this role may not create it",
		"the reason has to be the one that leads to the fix")
}

// The pending set for a plain SQL directory comes from the ledger the project's
// own runner keeps, read the way the runner reads it.
//
// This repository's runner records the filename in schema_migrations.name.
// Before the ledger was read, every file from 0001 was pending against a
// branch that already held forty of them, and the rehearsal would have failed
// on the first CREATE TABLE and reported a broken migration.
func TestApplied_ReadsAHandWrittenLedgerByFilename(t *testing.T) {
	db, done := requireDatabase(t, "insightsledger")
	defer done()
	ctx := context.Background()

	_, err := db.conn.Exec(ctx, `
CREATE TABLE schema_migrations (
  name        text PRIMARY KEY,
  digest      text NOT NULL,
  applied_at  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO schema_migrations (name, digest) VALUES ('0001_init.sql', 'x'), ('0002_rls.sql', 'y');`)
	require.NoError(t, err)

	files := fstest.MapFS{
		"web/packages/db/migrations/0001_init.sql":   file("CREATE TABLE users (id int);"),
		"web/packages/db/migrations/0002_rls.sql":    file("ALTER TABLE users ENABLE ROW LEVEL SECURITY;"),
		"web/packages/db/migrations/0003_orders.sql": file("ALTER TABLE orders ADD COLUMN ledger_col text;"),
	}
	declared := &schema.Manifest{Database: &schema.Database{Migrations: &schema.Migrations{
		Dir: "web/packages/db/migrations", Table: "schema_migrations",
	}}}
	set := insights.Locate(files, declared)

	applied, err := set.Applied(ctx, db.conn)
	require.NoError(t, err)
	require.True(t, applied["0001_init.sql"])
	require.True(t, applied["0002_rls.sql"])
	pending := set.Pending(applied)
	require.Len(t, pending, 1, "two of three are in the ledger")
	require.Equal(t, "0003_orders.sql", pending[0].Name)

	// Unnamed, the usual names are probed and the same answer comes back.
	probed := insights.Locate(files, &schema.Manifest{Database: &schema.Database{
		Migrations: &schema.Migrations{Dir: "web/packages/db/migrations"},
	}})
	applied, err = probed.Applied(ctx, db.conn)
	require.NoError(t, err)
	require.Len(t, probed.Pending(applied), 1)

	// And the whole rehearsal applies only the pending file, so the CREATE
	// TABLE production ran months ago is never replayed.
	r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, set,
		&insights.SQLApplier{}, insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)
	require.Len(t, r.Pending, 1)
	for _, m := range r.Missing {
		require.NotContains(t, m, "no ledger table was found")
	}
	var exists bool
	require.NoError(t, db.conn.QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'orders' "+
			"AND column_name = 'ledger_col')").Scan(&exists))
	require.True(t, exists)
}

func TestApplied_ANamedLedgerThatIsMissingIsReportedNotGuessed(t *testing.T) {
	db, done := requireDatabase(t, "insightsnoledger")
	defer done()
	ctx := context.Background()

	set := insights.Declared(fstest.MapFS{
		"m/0001_a.sql": file("SELECT 1;"),
		"m/0002_b.sql": file("SELECT 2;"),
	}, &schema.Migrations{Dir: "m", Table: "app.history"})
	_, err := set.Applied(ctx, db.conn)
	require.Error(t, err, "a table the manifest named and the branch lacks is a wrong manifest")
	require.Contains(t, err.Error(), "database.migrations.table")

	// Unnamed and absent, the answer is nil and the rehearsal says so in the
	// report rather than failing: a fresh project has no ledger yet.
	set.Ledger = ""
	applied, err := set.Applied(ctx, db.conn)
	require.NoError(t, err)
	require.Nil(t, applied)
	r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, set,
		&insights.SQLApplier{}, insights.LargeTableRows)
	require.NoError(t, err)
	require.Contains(t, strings.Join(r.Missing, " "), "no ledger table was found")
	require.Len(t, r.Pending, 2)
}

// A file that carries its own BEGIN and COMMIT is applied as one transaction,
// which is what its author meant, rather than committing halfway through the
// applier's own transaction.
func TestRehearse_AppliesAFileThatCarriesItsOwnTransaction(t *testing.T) {
	db, done := requireDatabase(t, "insightsowntx")
	defer done()
	ctx := context.Background()

	r := rehearse(t, db, map[string]string{
		"0001_own_tx.sql": `
/* A comment before the transaction, as this repository's files have. */
BEGIN;

ALTER TABLE orders ADD COLUMN own_tx_a text;
ALTER TABLE orders ADD COLUMN own_tx_b text;

COMMIT;
`,
	})
	require.False(t, r.Failed, r.Error)
	require.Len(t, r.Statements, 2, "BEGIN and COMMIT are the applier's to run, not statements to time")
	for _, st := range r.Statements {
		require.NotEqual(t, "BEGIN", st.SQL)
		require.NotEqual(t, "COMMIT", st.SQL)
	}
	var n int
	require.NoError(t, db.conn.QueryRow(ctx,
		"SELECT count(*) FROM information_schema.columns WHERE table_name = 'orders' "+
			"AND column_name IN ('own_tx_a', 'own_tx_b')").Scan(&n))
	require.Equal(t, 2, n)
}

func TestRun_HonoursEveryCheckTheManifestTurnedOff(t *testing.T) {
	db, done := requireDatabase(t, "insightsrunoff")
	defer done()
	ctx := context.Background()

	set := insights.Discover(migrationsFS(map[string]string{
		"001_add.sql": "ALTER TABLE orders ADD COLUMN off_col text;",
	}))
	target := &insights.Target{
		Conn: db.conn, Watch: db.watch, URL: db.url, Set: set,
		Applier: &insights.SQLApplier{},
	}

	full, err := insights.Run(ctx, insights.Options{
		Config: insights.Config{
			Enabled: true, MigrationRehearsal: false, QueryRegression: false, PlanDiff: false,
			RegressionFactor: 2, RegressionMinMS: 10, LargeTableRows: 1000,
		},
		Branch: db.conn, Limit: 5, Rehearsal: target,
	})
	require.NoError(t, err)
	require.Nil(t, full.Rehearsal, "migration_rehearsal: false must not run the migrations")
	require.Empty(t, full.PlanFindings)
	require.Len(t, full.Off, 3)

	// And it really did not run them: a check turned off has to leave the
	// database alone, not run and discard the answer.
	var count int
	require.NoError(t, db.conn.QueryRow(ctx,
		"SELECT count(*) FROM information_schema.columns "+
			"WHERE table_name = 'orders' AND column_name = 'off_col'").Scan(&count))
	require.Zero(t, count)
}

// A run compared against a baseline that did not keep everything says how many
// statements it left out of the comparison, in the list a person reads for
// what was not measured. Left unsaid, "no new statements" read as a comparison
// that had looked at all of them.
func TestRun_SaysWhatABaselineThatWasCutCouldNotSettle(t *testing.T) {
	db, done := requireDatabase(t, "insightsruncaveat")
	defer done()
	ctx := context.Background()

	var got any
	_ = db.conn.QueryRow(ctx, "SELECT count(*) FROM orders caveat WHERE caveat.user_id = $1", 1).Scan(&got)

	// A file from an older build: the statements it showed and nothing else.
	// Its one statement cost more than anything a test database runs.
	older := &insights.Baseline{Report: insights.Report{Queries: []insights.Query{
		{ID: 1, Text: "SELECT 1", Calls: 1, TotalMs: 1e12, MeanMs: 1e12},
	}}}
	config := insights.Config{Enabled: true, QueryRegression: true, RegressionFactor: 2, RegressionMinMS: 10}

	full, err := insights.Run(ctx, insights.Options{Config: config, Branch: db.conn, Limit: 5, Baseline: older})
	require.NoError(t, err)
	if len(full.Stats.Queries) == 0 {
		t.Skip("skipped: this server records no statements, so there is nothing to compare")
	}
	require.NotNil(t, full.Regression)
	require.Empty(t, full.Regression.NewQueries, "nothing here cost more than the baseline's cheapest kept statement")
	var said string
	for _, note := range full.Missing {
		if strings.Contains(note, "could not be compared") {
			said = note
		}
	}
	require.NotEmpty(t, said, "the run left statements out of the comparison and has to say so: %v", full.Missing)
	require.Contains(t, said, "Save a new baseline")

	// Against a baseline that kept everything there is nothing to add.
	whole := insights.BaselineOf(full)
	full, err = insights.Run(ctx, insights.Options{Config: config, Branch: db.conn, Limit: 5, Baseline: &whole})
	require.NoError(t, err)
	for _, note := range full.Missing {
		require.NotContains(t, note, "could not be compared")
		require.NotContains(t, note, "may have run before")
	}
}

func TestRun_RehearsalOnPlanDiffOffStillRunsTheMigrations(t *testing.T) {
	db, done := requireDatabase(t, "insightsrunplanoff")
	defer done()
	ctx := context.Background()

	set := insights.Discover(migrationsFS(map[string]string{
		"001_drop.sql": "DROP INDEX orders_user_id_idx;",
	}))
	full, err := insights.Run(ctx, insights.Options{
		Config: insights.Config{
			Enabled: true, MigrationRehearsal: true, QueryRegression: true, PlanDiff: false,
			RegressionFactor: 2, RegressionMinMS: 10, LargeTableRows: 1000,
		},
		Branch: db.conn, Limit: 5,
		Rehearsal: &insights.Target{
			Conn: db.conn, Watch: db.watch, URL: db.url, Set: set,
			Applier: &insights.SQLApplier{},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, full.Rehearsal)
	require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
	require.Empty(t, full.PlanFindings, "plan_diff: false turns off exactly that check")
	require.Equal(t, []string{"the plan diff, because insights.plan_diff is false"}, full.Off)
}

func TestRun_EndToEndFindsTheMigrationThatCostsThePlan(t *testing.T) {
	db, done := requireDatabase(t, "insightsrunall")
	defer done()
	ctx := context.Background()

	if _, err := db.conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"); err != nil {
		t.Skipf("skipped: pg_stat_statements is not available here: %v", err)
	}
	if _, err := db.conn.Exec(ctx, "SELECT pg_stat_statements_reset()"); err != nil {
		t.Skipf("skipped: pg_stat_statements is present but not tracking: %v", err)
	}
	// The workload. The statements the plan diff explains are the ones the
	// application actually ran, which is why they come from
	// pg_stat_statements rather than from a list somebody maintains.
	for i := 0; i < 20; i++ {
		var id int64
		_ = db.conn.QueryRow(ctx,
			"SELECT id FROM orders WHERE user_id = $1 LIMIT 1", i+1).Scan(&id)
	}
	stats, err := insights.Collect(ctx, db.conn, 20)
	require.NoError(t, err)
	if len(stats.Queries) == 0 {
		t.Skip("skipped: this server records no statements, so there is nothing to explain")
	}

	set := insights.Discover(migrationsFS(map[string]string{
		"001_tidy.sql": "DROP INDEX orders_user_id_idx;",
	}))
	// large_table_rows is the manifest's, and the fixture is smaller than the
	// default million, so the manifest sets it. That is the honest way to run
	// this: with the default, a sequential scan on a 50,000 row table is
	// correctly not a finding, and a test that quietly changed the threshold
	// in code would prove the plan diff works and not that the manifest
	// reaches it.
	full, err := insights.Run(ctx, insights.Options{
		Config: insights.Configure(&schema.Insights{LargeTableRows: 1000}),
		Branch: db.conn, Limit: 20,
		Rehearsal: &insights.Target{
			Conn: db.conn, Watch: db.watch, URL: db.url, Set: set,
			Applier: &insights.SQLApplier{},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, full.Rehearsal)
	require.False(t, full.Rehearsal.Failed, full.Rehearsal.Error)
	require.False(t, full.Clean())

	// A migration that reads as tidying up an unused index, and the query the
	// application runs twenty times a page now reads the whole table.
	require.NotEmpty(t, full.PlanFindings)
	require.Equal(t, insights.PlanNewSeqScan, full.PlanFindings[0].Kind)
	out := full.Explain()
	require.Contains(t, out, "read end to end")
	require.Contains(t, out, "orders_user_id_idx")
	fmt.Println(out)
}

func TestRun_SaysTheMigrationsWereNotRehearsedWhenTheyCouldNotBe(t *testing.T) {
	db, done := requireDatabase(t, "insightsnotarget")
	defer done()

	// No rehearsal branch. The failure this guards against is a report that
	// looks exactly like a rehearsal that found nothing wrong.
	full, err := insights.Run(context.Background(), insights.Options{
		Config: insights.Configure(nil), Branch: db.conn, Limit: 5,
	})
	require.NoError(t, err)
	require.Nil(t, full.Rehearsal)
	require.Contains(t, strings.Join(full.Missing, " "), "not rehearsed")
}

func TestRun_SaysTheCallersReasonForNotRehearsing(t *testing.T) {
	db, done := requireDatabase(t, "insightsreason")
	defer done()

	// "The migrations were not rehearsed" is only useful with the because.
	// The orchestrator knows which of several reasons it was, so the reason
	// travels down rather than being guessed at here.
	const reason = "the golden this environment came from is no longer verified"
	full, err := insights.Run(context.Background(), insights.Options{
		Config: insights.Configure(nil), Branch: db.conn, Limit: 5,
		NoRehearsalReason: reason,
	})
	require.NoError(t, err)
	require.Nil(t, full.Rehearsal)
	require.Contains(t, full.Missing, reason)
	require.Contains(t, full.Explain(), reason)
}

func TestRehearse_TimesEachStatementFromTheServerWhenTheApplierCannot(t *testing.T) {
	db, done := requireDatabase(t, "insightsddlcapture")
	defer done()

	// The case every tool whose migrations are not SQL falls into: something
	// else ran the DDL and we did not see it go past. The server did, and the
	// event trigger pair is how a Rails or Django migration still gets a
	// duration per statement.
	//
	// The second statement is told to sleep for a second, and that second is
	// the only number here the machine does not get a vote on. What breaks
	// silently in this path is not the size of a duration but where it lands:
	// one statement's cost charged to its neighbour, one total copied onto
	// every row, or a running total that grows down the list. Each of those
	// moves the planted second somewhere it does not belong, and each of them
	// survives a test that only compares two real statements to each other.
	// That comparison is what used to be here, and it failed in CI on a pull
	// request that changed no engine code at all: a contended runner spent
	// 84ms adding a nullable column and 33ms building an index over 50,000
	// rows, inverting an ordering that was never the claim.
	//
	// Both of the sleeping statement's neighbours are catalogue only, and
	// that is deliberate. The assertions below put a ceiling over whatever
	// sits beside the sleep, and a ceiling is only honest over work that has
	// a bound. Adding a nullable column writes a catalogue row and touches no
	// data: over forty five runs on a loaded workstation the two of them
	// stayed between 0.2ms and 21.2ms. Building an index over 50,000 rows is
	// real work with no bound at all, and across those same runs it ranged
	// from 28.9ms to 454.9ms, which is most of the way through a ceiling
	// anybody would have chosen from the tens of milliseconds it takes on an
	// idle machine. So it goes last, where nothing needs a ceiling over it.
	const plantedSleepMS = 1000.0
	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url,
		insights.MigrationSet{Tool: insights.ToolRails},
		&opaqueApplier{url: db.url, sql: []string{
			"ALTER TABLE orders ADD COLUMN currency text",
			// A statement whose duration is a fact rather than a measurement.
			// The server cannot finish it sooner than the sleep however busy
			// the machine is, so a floor under it is crossed only by the
			// timing being wrong.
			"CREATE MATERIALIZED VIEW slow_orders AS " +
				"SELECT n FROM (SELECT 1 AS n, pg_sleep(1)) s",
			"ALTER TABLE orders ADD COLUMN region text",
			"CREATE INDEX orders_status_idx ON orders (status)",
		}},
		insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)

	require.Len(t, r.Statements, 4,
		"the applier reported nothing, so every statement here came from the server")
	require.Contains(t, r.Statements[0].SQL, "ADD COLUMN currency")
	require.Contains(t, r.Statements[1].SQL, "MATERIALIZED VIEW")
	require.Contains(t, r.Statements[2].SQL, "ADD COLUMN region")
	require.Contains(t, r.Statements[3].SQL, "CREATE INDEX")

	for i, s := range r.Statements {
		require.Greaterf(t, s.MS, 0.0,
			"statement %d took no time at all, which is what a duration read from the "+
				"transaction's clock rather than the wall clock looks like", i+1)
	}

	// Timed separately means separate numbers. Two clock deltas measured to
	// the microsecond do not land on the same value by chance, so a repeat is
	// one number copied across rows rather than two statements that agreed.
	// Which two collided is the first thing a reader of the failure needs, so
	// it is named rather than left to a pairwise assertion.
	seen := map[float64]int{}
	for i, s := range r.Statements {
		if first, ok := seen[s.MS]; ok {
			require.Failf(t, "two statements report the same duration",
				"statements %d and %d both report %.3fms, which is one number copied "+
					"across rows rather than two measurements", first+1, i+1, s.MS)
		}
		seen[s.MS] = i
	}

	// The planted second landed on the statement that slept and on neither
	// neighbour. Contention only ever makes a duration longer, so a slow
	// machine cannot push the sleeping statement under its floor.
	//
	// The two catalogue only statements beside it are bounded by what the
	// sleeping statement itself was reported to take, not by a fixed number.
	// That was a 500ms ceiling, more than twenty times the worst either had
	// been seen to take locally, and a pull request that changed no engine
	// code went red on it in CI: statement 3 reported 643.614ms on a runner
	// whose one Postgres was shared with every other package's tests. A busy
	// machine stretches the sleeping statement as well, so a neighbour now has
	// to be reported as taking as long as a statement that slept for a full
	// second before this says the sleep was charged to it. A running total
	// still fails here, at statement 3, and the sleep charged to statement 1
	// on top of its own time still fails at statement 1.
	//
	// THE CASE THIS NO LONGER CATCHES, stated so nobody has to rediscover it.
	// A sleep SPLIT between its own row and a neighbour, without counting any
	// of it twice, passes every assertion in this test when the sleeping row
	// keeps enough to stay over its floor. A sleep of 1500ms reported as 950ms
	// on its own row and 550ms on the next one is that shape: the floor holds,
	// no two rows agree, 550 is under 950, and the rows still add up to the
	// run. The fixed ceiling caught it; nothing here does. It was measured as a
	// surviving break when this bound replaced the ceiling, and no timing path
	// in capture.go is known to produce it.
	require.Greater(t, r.Statements[1].MS, plantedSleepMS*0.9,
		"the statement that slept for a second is not reported as taking about a second")
	for _, i := range []int{0, 2} {
		require.Lessf(t, r.Statements[i].MS, r.Statements[1].MS,
			"statement %d only adds a nullable column, and it is reported as taking at least "+
				"as long as the statement that slept for a second, which is that statement's "+
				"time charged to the wrong row", i+1)
	}

	// The index build carries no ceiling, only what holds whatever the
	// machine is doing: it ran, it was timed on its own, and it fits inside
	// the window. That last one is the whole list's, and it is the only
	// assertion here that catches a duration inflated without being copied.
	// Each statement is a slice of the one window the applier ran in, so a
	// running total, or the total repeated on every row, adds up to more than
	// the window it happened in. The slack is for the two clocks involved,
	// since the window is measured here and each statement by the server.
	var sum float64
	for _, s := range r.Statements {
		sum += s.MS
	}
	require.Less(t, sum, r.TotalMS+50,
		"the statements add up to more than the whole run took, so at least one of them "+
			"is carrying another statement's time")
}

func TestRehearse_ReportsARewriteEvenWhenTheApplierSawNothing(t *testing.T) {
	db, done := requireDatabase(t, "insightsddlrewrite")
	defer done()

	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url,
		insights.MigrationSet{Tool: insights.ToolDjango},
		&opaqueApplier{url: db.url, sql: []string{
			"ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint",
		}},
		insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)
	require.Contains(t, r.Rewrote(), "orders",
		"a Django migration rewriting a table is exactly what this has to catch")
}

// opaqueApplier runs SQL and reports nothing about it, which is what an
// applier that shells out to somebody else's migration tool can honestly say.
type opaqueApplier struct {
	url secrets.Value
	sql []string
}

func (*opaqueApplier) Name() string { return "opaque" }

func (a *opaqueApplier) Apply(
	ctx context.Context, _ secrets.Value, _ []insights.Migration,
) ([]insights.StatementTiming, error) {
	conn, err := pgx.Connect(ctx, a.url.Reveal())
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	for _, s := range a.sql {
		if _, err := conn.Exec(ctx, s); err != nil {
			return nil, err
		}
	}
	return nil, nil
}
