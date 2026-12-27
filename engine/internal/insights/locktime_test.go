package insights_test

// The time a lock is reported for is never more than the time it was held.
//
// Every sighting used to add a whole interval, so three looks at a lock of
// little more than half a second read "at least 750ms", and a lock of 1.9
// seconds went over a limit of two and failed the check. These tests hold real
// locks and choose themselves when the sampler looks. Each compares with a
// clock of its own, so a slow machine makes both numbers larger.

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// between is how long each test lets a lock stand between two looks.
const between = 200 * time.Millisecond

// clocks is what the server's clock and this one may differ by over a test.
const clocks = 5.0

func inMS(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// lockOrders opens a transaction of its own on orders, in a mode that others
// can hold beside it, and returns the function that ends it.
func lockOrders(t *testing.T, ctx context.Context, db testDB) func() {
	t.Helper()
	conn, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, "LOCK TABLE orders IN ROW EXCLUSIVE MODE")
	require.NoError(t, err)
	return func() {
		require.NoError(t, tx.Commit(ctx))
		require.NoError(t, conn.Close(ctx))
	}
}

// lateLooks holds every look back before it is sent, by as long as the test says.
type lateLooks struct {
	by atomic.Int64
	// refused is until when no look is sent at all.
	refused time.Time
}

func (l *lateLooks) TraceQueryStart(
	ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData,
) context.Context {
	if strings.Contains(q.SQL, "pg_locks") {
		time.Sleep(time.Duration(l.by.Load()))
		if time.Now().Before(l.refused) {
			never, cancel := context.WithCancel(ctx)
			cancel()
			return never
		}
	}
	return ctx
}

func (*lateLooks) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func watchLate(t *testing.T, ctx context.Context, db testDB) (*pgx.Conn, *lateLooks) {
	t.Helper()
	late := &lateLooks{}
	cfg, err := pgx.ParseConfig(db.url.Reveal())
	require.NoError(t, err)
	cfg.Tracer = late
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	return conn, late
}

func TestLockTime_IsTheTimeBetweenTheLooksThatSawIt(t *testing.T) {
	db, done := requireDatabase(t, "locktimelooks")
	defer done()
	ctx := context.Background()
	looks := insights.NewLooks(db.watch)

	require.True(t, looks.Look(ctx), "nothing is locked yet")
	time.Sleep(between)
	from := time.Now()
	release := lockOrders(t, ctx, db)
	require.True(t, looks.Look(ctx))
	require.Zero(t, holdOn(t, looks.Held(), "orders").HeldMS,
		"one look says that the lock is there and not for how long")
	time.Sleep(between)
	require.True(t, looks.Look(ctx))
	time.Sleep(between)
	require.True(t, looks.Look(ctx))
	release()
	most := inMS(time.Since(from))
	time.Sleep(between)
	require.True(t, looks.Look(ctx), "and nothing is locked any more")

	held := holdOn(t, looks.Held(), "orders").HeldMS
	require.LessOrEqual(t, held, most+clocks, "longer than it was held")
	require.GreaterOrEqual(t, held, inMS(2*between)-clocks, "both times between the looks count")
}

func TestLockTime_TwoTransactionsOneAfterTheOtherProveNothingBetweenThem(t *testing.T) {
	db, done := requireDatabase(t, "locktimeafter")
	defer done()
	ctx := context.Background()
	looks := insights.NewLooks(db.watch)

	release := lockOrders(t, ctx, db)
	require.True(t, looks.Look(ctx))
	release()
	time.Sleep(between)
	release = lockOrders(t, ctx, db)
	require.True(t, looks.Look(ctx))
	release()

	hold := holdOn(t, looks.Held(), "orders")
	require.Zero(t, hold.HeldMS, "the table was free between the two looks")
	require.Equal(t, "RowExclusiveLock", hold.Mode)
}

func TestLockTime_TwoTransactionsTogetherHoldATableOnce(t *testing.T) {
	db, done := requireDatabase(t, "locktimetogether")
	defer done()
	ctx := context.Background()
	looks := insights.NewLooks(db.watch)

	from := time.Now()
	first, second := lockOrders(t, ctx, db), lockOrders(t, ctx, db)
	require.True(t, looks.Look(ctx))
	time.Sleep(between)
	require.True(t, looks.Look(ctx))
	first()
	time.Sleep(between)
	require.True(t, looks.Look(ctx))
	second()

	held := holdOn(t, looks.Held(), "orders").HeldMS
	require.LessOrEqual(t, held, inMS(time.Since(from))+clocks, "the time they shared counted twice")
	require.GreaterOrEqual(t, held, inMS(2*between)-clocks, "one of them had it all the time")
}

// The migration stands still before its COMMIT until the sampler has looked, and
// has its locks all that time. That is not what it would do in production.
func TestLockTime_TheWaitForTheLookBeforeCommitIsNotTheMigrations(t *testing.T) {
	db, done := requireDatabase(t, "locktimecommit")
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	watch, late := watchLate(t, ctx, db)
	defer func() { _ = watch.Close(context.Background()) }()

	from := time.Now()
	release := lockOrders(t, ctx, db)
	looks := insights.WatchOnce(ctx, watch)
	time.Sleep(between)
	late.by.Store(int64(3 * between))
	asked := inMS(time.Since(from))
	looks.BeforeCommit(ctx)
	waited := inMS(time.Since(from)) - asked
	release()

	held := holdOn(t, looks.Finish(), "orders").HeldMS
	require.GreaterOrEqual(t, waited, inMS(3*between), "the look was not late, so this shows nothing")
	require.LessOrEqual(t, held, asked+clocks, "the wait for the look was counted")
	require.Positive(t, held, "the look before COMMIT ends a time that counts")
}

func TestLockTime_ALateLookLosesNothing(t *testing.T) {
	db, done := requireDatabase(t, "locktimelate")
	defer done()
	ctx := context.Background()
	watch, late := watchLate(t, ctx, db)
	defer func() { _ = watch.Close(context.Background()) }()
	looks := insights.NewLooks(watch)

	from := time.Now()
	release := lockOrders(t, ctx, db)
	require.True(t, looks.Look(ctx))
	late.by.Store(int64(3 * between))
	require.True(t, looks.Look(ctx))
	release()

	held := holdOn(t, looks.Held(), "orders").HeldMS
	require.LessOrEqual(t, held, inMS(time.Since(from))+clocks)
	require.GreaterOrEqual(t, held, inMS(3*between)-clocks, "the time the look was late is lost")
}

// A look can be refused, by a migration that locks what it reads. The lock on
// orders was there all the same.
func TestLockTime_ARefusedLookLosesNothing(t *testing.T) {
	db, done := requireDatabase(t, "locktimerefused")
	defer done()
	ctx := context.Background()
	_, err := db.watch.Exec(ctx, "SET lock_timeout = '200ms'")
	require.NoError(t, err)
	looks := insights.NewLooks(db.watch)

	from := time.Now()
	release := lockOrders(t, ctx, db)
	require.True(t, looks.Look(ctx))
	catalogue, err := db.conn.Begin(ctx)
	require.NoError(t, err)
	_, err = catalogue.Exec(ctx, "LOCK TABLE pg_catalog.pg_authid IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	require.False(t, looks.Look(ctx), "the look was not refused, so this shows nothing")
	require.NoError(t, catalogue.Rollback(ctx))
	require.True(t, looks.Look(ctx))
	release()

	held := holdOn(t, looks.Held(), "orders").HeldMS
	require.LessOrEqual(t, held, inMS(time.Since(from))+clocks)
	require.GreaterOrEqual(t, held, inMS(between)-clocks, "the time of the refused look is lost")
}

// A look that comes late leaves more of a lock unseen, and the report says so.
func TestLockTime_LooksThatComeFarApartAreSaid(t *testing.T) {
	db, done := requireDatabase(t, "locktimeapart")
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	watch, late := watchLate(t, ctx, db)
	defer func() { _ = watch.Close(context.Background()) }()
	late.by.Store(int64(3 * between))

	r, err := insights.Rehearse(ctx, db.conn, watch, db.url, insights.Discover(migrationsFS(
		map[string]string{"001_slow.sql": "LOCK TABLE orders IN SHARE MODE;\nSELECT pg_sleep(1.5);\n"})),
		&insights.SQLApplier{}, insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)
	require.Contains(t, strings.Join(r.Missing, "\n"), "pg_locks was not read for up to ")
}

// Nobody looks before the first look that is answered either.
func TestLockTime_LooksRefusedAtTheStartAreSaid(t *testing.T) {
	db, done := requireDatabase(t, "locktimefirst")
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	watch, late := watchLate(t, ctx, db)
	defer func() { _ = watch.Close(context.Background()) }()
	late.refused = time.Now().Add(5 * between)

	r, err := insights.Rehearse(ctx, db.conn, watch, db.url, insights.Discover(migrationsFS(
		map[string]string{"001_slow.sql": "LOCK TABLE orders IN SHARE MODE;\nSELECT pg_sleep(1.5);\n"})),
		&insights.SQLApplier{}, insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)
	require.Contains(t, strings.Join(r.Missing, "\n"), "pg_locks was not read for up to ")
}

// endsSessions is a project's own migrate command that ends the other sessions of
// the database while it holds a lock, as some migrations do.
type endsSessions struct {
	watcher uint32
	seen    time.Duration
	after   time.Duration
}

func (*endsSessions) Name() string { return "container" }

func (e *endsSessions) Apply(
	ctx context.Context, url secrets.Value, _ []insights.Migration,
) ([]insights.StatementTiming, error) {
	conn, err := pgx.Connect(ctx, url.Reveal())
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, "LOCK TABLE orders IN ACCESS EXCLUSIVE MODE"); err != nil {
		return nil, err
	}
	time.Sleep(e.seen)
	if _, err := tx.Exec(ctx, "SELECT pg_terminate_backend($1)", e.watcher); err != nil {
		return nil, err
	}
	time.Sleep(e.after)
	return nil, tx.Commit(ctx)
}

func TestLockTime_AWatcherThatIsCutOffIsSaid(t *testing.T) {
	db, done := requireDatabase(t, "locktimecut")
	defer done()
	command := &endsSessions{watcher: db.watch.PgConn().PID(), seen: 2 * between, after: 5 * between}
	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url,
		insights.Discover(migrationsFS(map[string]string{"001_x.sql": "SELECT 1;"})),
		command, insights.LargeTableRows)
	require.NoError(t, err)
	require.False(t, r.Failed, r.Error)

	hold := holdOn(t, r.Locks, "orders")
	require.Less(t, hold.HeldMS, inMS(command.seen+command.after),
		"the watcher was not cut off, so this shows nothing")
	require.Contains(t, strings.Join(r.Missing, "\n"), "pg_locks was not read for up to ",
		"%.0fms and not a word about the time after that", hold.HeldMS)
}

// waitFor waits until somebody waits for a lock on orders.
func waitFor(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waits bool
		err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_locks WHERE NOT granted AND "+
			"locktype = 'relation' AND relation = 'orders'::regclass)").Scan(&waits)
		return err == nil && waits
	}, 30*time.Second, 5*time.Millisecond, "nobody waited for the lock")
}

func TestLockTime_ATransactionThatOnlyWaitsDoesNotHold(t *testing.T) {
	db, done := requireDatabase(t, "locktimewaits")
	defer done()
	ctx := context.Background()
	looks := insights.NewLooks(db.watch)

	release := lockOrders(t, ctx, db)
	conn, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	got := make(chan error, 1)
	go func() {
		_, err := tx.Exec(ctx, "LOCK TABLE orders IN ACCESS EXCLUSIVE MODE")
		got <- err
	}()
	waitFor(t, ctx, db.conn)
	require.True(t, looks.Look(ctx))
	time.Sleep(between)
	release()
	require.NoError(t, <-got)
	require.True(t, looks.Look(ctx))
	require.NoError(t, tx.Commit(ctx))

	hold := holdOn(t, looks.Held(), "orders")
	require.True(t, hold.Blocking)
	require.Zero(t, hold.HeldMS, "the time it waited was counted as time it held the table")
}

// The same transaction can hold one lock on a table and wait for a stronger one.
func TestLockTime_AHolderThatWaitsForMoreStillHolds(t *testing.T) {
	db, done := requireDatabase(t, "locktimeboth")
	defer done()
	ctx := context.Background()

	// The session in its way is left out, so only the one that does both counts.
	other, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	defer func() { _ = other.Close(ctx) }()
	way, err := other.Begin(ctx)
	require.NoError(t, err)
	_, err = way.Exec(ctx, "LOCK TABLE orders IN ROW EXCLUSIVE MODE")
	require.NoError(t, err)
	looks := insights.NewLooks(db.watch, int32(other.PgConn().PID()))

	conn, err := pgx.Connect(ctx, db.url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, "LOCK TABLE orders IN ROW EXCLUSIVE MODE")
	require.NoError(t, err)
	got := make(chan error, 1)
	go func() {
		_, err := tx.Exec(ctx, "LOCK TABLE orders IN ACCESS EXCLUSIVE MODE")
		got <- err
	}()
	waitFor(t, ctx, db.conn)
	require.True(t, looks.Look(ctx))
	time.Sleep(between)
	require.True(t, looks.Look(ctx))
	require.NoError(t, way.Commit(ctx))
	require.NoError(t, <-got)
	require.NoError(t, tx.Commit(ctx))

	require.GreaterOrEqual(t, holdOn(t, looks.Held(), "orders").HeldMS, inMS(between)-clocks)
}
