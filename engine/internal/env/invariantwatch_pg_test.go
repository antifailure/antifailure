package env

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// These drive Test itself against a real Postgres. Only Docker and the browser
// runner are stand-ins, and the application is the function each test gives:
// it writes to the database while the stand-in runner is running.

const watchedShop = `
CREATE TABLE accounts (id bigint PRIMARY KEY, balance int NOT NULL);
INSERT INTO accounts VALUES (1, 50), (7, 10);
CREATE TABLE orders (id bigserial PRIMARY KEY, status text NOT NULL);
CREATE TABLE lines (order_id bigint NOT NULL);
INSERT INTO orders (status) VALUES ('refunded'), ('paid');
INSERT INTO lines VALUES (1), (2);
`

var (
	ruleNoDebt = schema.Invariant{Name: "no-debt", SQL: "SELECT id, balance FROM accounts WHERE balance < 0"}
	ruleLines  = schema.Invariant{Name: "orders-have-lines", SQL: "SELECT id FROM orders o WHERE NOT EXISTS (SELECT 1 FROM lines l WHERE l.order_id = o.id)"}
	mustRefund = schema.Invariant{Name: "an-order-was-refunded", SQL: "SELECT id FROM orders WHERE status = 'refunded'", MustHappen: true}
)

func watchedDatabase(t *testing.T) string {
	t.Helper()
	base := os.Getenv("AF_TEST_DATABASE_URL")
	if base == "" {
		base = "postgres://postgres:test@127.0.0.1:15432/antifailure"
	}
	admin, err := pgx.Connect(t.Context(), base)
	if err != nil {
		if os.Getenv("AF_REQUIRE_DATABASE") != "" {
			t.Fatalf("AF_REQUIRE_DATABASE is set and there is no usable Postgres: %v", err)
		}
		t.Skip("no test Postgres")
	}
	name := fmt.Sprintf("af_watch_%d", time.Now().UnixNano())
	_, err = admin.Exec(t.Context(), "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	cfg := admin.Config().Copy()
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s", cfg.User, cfg.Password, cfg.Host, cfg.Port, name)
}

// watchedRun runs Test with app as what the application does meanwhile. The
// runner takes as long as app does, and a second more.
func watchedRun(t *testing.T, opts TestOptions, app func(sql func(string)), invs ...schema.Invariant) (*TestReport, error) {
	t.Helper()
	return watchedRunThen(t, "", opts, app, invs...)
}

// watchedRunThen is watchedRun with shell that the runner executes at the end.
func watchedRunThen(t *testing.T, then string, opts TestOptions, app func(sql func(string)), invs ...schema.Invariant) (*TestReport, error) {
	t.Helper()
	watchAsks.Store(0)
	url := watchedDatabase(t)
	chaosInvExec(t, url, watchedShop)
	dir := t.TempDir()
	started, finished := filepath.Join(dir, "started"), filepath.Join(dir, "finished")
	o, runner := standInRun(t, false,
		fmt.Sprintf("touch %s; while [ ! -e %s ]; do sleep 0.05; done; %s", started, finished, then),
		&schema.Manifest{Name: "shop", Workflows: []schema.Workflow{{Name: "checkout"}}, Invariants: invs})
	o.opts.Redactor.Register(madeUpSecret)
	o.connectInvariants = func(ctx context.Context) (invariant.Conn, func(), error) {
		if refuseNext.CompareAndSwap(true, false) {
			return nil, nil, fmt.Errorf("%w", io.ErrUnexpectedEOF)
		}
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			return nil, nil, err
		}
		return c, func() { _ = c.Close(context.Background()) }, nil
	}
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		var failed error
		defer func() {
			_ = os.WriteFile(finished, nil, 0o600)
			done <- failed
		}()
		for i := 0; ; i++ {
			if _, err := os.Stat(started); err == nil {
				break
			}
			if i > 600 {
				failed = fmt.Errorf("the runner never started")
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		app(func(sql string) {
			if _, err := conn.Exec(context.Background(), sql); err != nil && failed == nil {
				failed = err
			}
		})
		time.Sleep(time.Second)
	}()
	opts.RunnerPath, opts.InterfaceLater = runner, true
	r, runErr := o.Test(t.Context(), opts)
	require.NoError(t, <-done, "the stand-in application did not do its part")

	// Whatever happened, the watch is over and its connection is closed.
	var left int
	require.Eventually(t, func() bool {
		return conn.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND pid <> pg_backend_pid()`).Scan(&left) == nil && left == 0
	}, 5*time.Second, 50*time.Millisecond)
	_ = conn.Close(context.Background())
	return r, runErr
}

// madeUpSecret is known to the redactor of every run here.
const madeUpSecret = "made-up-secret-0123456789"

// watchAsks counts the statements the watch is about to send. A test that needs the
// watch to look waits for this and not for a clock, so that a slow machine
// changes how long the test takes and not what it finds.
var watchAsks atomic.Int64

// refuseWatch is asked before each ask of the watch and refuses the connection
// that ask opens. Nothing calls it before the asks after the workflows.
var refuseNext atomic.Bool

func refuseWatch() bool { refuseNext.Store(true); return false }

func countAsks() bool { watchAsks.Add(1); return false }

func waitForAsks(more int64) {
	for until, i := watchAsks.Load()+more, 0; watchAsks.Load() < until && i < 6000; i++ {
		time.Sleep(10 * time.Millisecond)
	}
}

func debtForThreeSeconds(sql func(string)) {
	sql("UPDATE accounts SET balance = -20 WHERE id = 7")
	time.Sleep(3 * time.Second)
	if watchAsks.Load() > 0 {
		waitForAsks(5)
	}
	sql("UPDATE accounts SET balance = 10 WHERE id = 7")
}

func TestWatchedRun_ABalanceBelowZeroForThreeSecondsIsAWarning(t *testing.T) {
	r, err := watchedRun(t, TestOptions{LoadRunning: countAsks}, debtForThreeSeconds, ruleNoDebt)
	require.NoError(t, err)
	require.True(t, r.Invariants[0].Held)
	require.NotNil(t, r.Invariants[0].Healed)
	require.Equal(t, [][]string{{"7", "-20"}}, r.Invariants[0].Healed.Evidence)
	require.Len(t, r.InvariantFindings, 1)
	require.Equal(t, RuleInvariantHealed, r.InvariantFindings[0].Rule)
	require.False(t, r.AnyFailed())
	require.Empty(t, r.Notes)
}

func TestWatchedRun_AlwaysFailsForABreakThatHealed(t *testing.T) {
	always := ruleNoDebt
	always.Always = true
	r, err := watchedRun(t, TestOptions{LoadRunning: countAsks}, debtForThreeSeconds, always)
	require.NoError(t, err)
	require.True(t, r.AnyFailed())
	require.True(t, r.Invariants[0].Violated())
	require.Equal(t, [][]string{{"7", "-20"}}, r.Invariants[0].Rows)
	require.Contains(t, r.Invariants[0].Note, "holds now")
	require.Empty(t, r.InvariantFindings, "one break is not reported twice")
}

// The application is correct: every order gets its lines in a second
// transaction. No order is without lines for long, and at any moment one may be.
func TestWatchedRun_AnOrderWrittenBeforeItsLinesIsNoFinding(t *testing.T) {
	// The application takes a step before every ask, so that each ask falls
	// between the order and its lines, and each time it is another order.
	var mu sync.Mutex
	var write func(string)
	steps := 0
	step := func() bool {
		mu.Lock()
		defer mu.Unlock()
		if write != nil {
			write("INSERT INTO lines SELECT id FROM orders o WHERE NOT EXISTS (SELECT 1 FROM lines l WHERE l.order_id = o.id)")
			write("INSERT INTO orders (status) VALUES ('paid')")
			steps++
		}
		return false
	}
	r, err := watchedRun(t, TestOptions{LoadRunning: step}, func(sql func(string)) {
		mu.Lock()
		write = sql
		mu.Unlock()
		time.Sleep(5 * time.Second)
		mu.Lock()
		write = nil
		sql("INSERT INTO lines SELECT id FROM orders o WHERE NOT EXISTS (SELECT 1 FROM lines l WHERE l.order_id = o.id)")
		mu.Unlock()
	}, ruleLines)
	require.NoError(t, err)
	require.Greater(t, steps, 2, "the watch hardly asked, so this proves nothing")
	require.False(t, r.AnyFailed())
	require.Empty(t, r.InvariantFindings)
	require.True(t, r.Invariants[0].Held)
}

func TestWatchedRun_MustHappenIsToldApartFromWhatWasThereBefore(t *testing.T) {
	r, err := watchedRun(t, TestOptions{}, func(func(string)) {}, mustRefund)
	require.NoError(t, err)
	require.True(t, r.MustHappen[0].Never())
	require.EqualValues(t, 1, r.MustHappen[0].WasThere)
	require.Len(t, r.InvariantFindings, 1)
	require.False(t, r.AnyFailed())
	require.Empty(t, r.Invariants, "it is not a rule that holds or does not")

	r, err = watchedRun(t, TestOptions{}, func(sql func(string)) {
		sql("UPDATE orders SET status = 'refunded' WHERE id = 2")
	}, mustRefund)
	require.NoError(t, err)
	require.True(t, r.MustHappen[0].Happened)
	require.Empty(t, r.InvariantFindings)
}

// Load for the whole run. The rule is still watched, only less often.
func TestWatchedRun_AlwaysIsWatchedWhileLoadRuns(t *testing.T) {
	always := ruleNoDebt
	always.Always = true
	loaded := func() bool { watchAsks.Add(1); return true }
	r, err := watchedRun(t, TestOptions{LoadRunning: loaded}, debtForThreeSeconds, always)
	require.NoError(t, err)
	require.True(t, r.Invariants[0].Violated())
	require.Empty(t, r.Notes)

	r, err = watchedRun(t, TestOptions{LoadRunning: loaded}, func(func(string)) { waitForAsks(3) }, always)
	require.NoError(t, err)
	require.True(t, r.Invariants[0].Held, "%+v", r.Invariants[0])
}

// Held at the end is not the answer to always. Each way of not looking.
func TestWatchedRun_AlwaysIsNotHeldWhenNobodyCouldWatchIt(t *testing.T) {
	always := ruleNoDebt
	always.Always = true
	unknown := func(r *TestReport, err error, why string) {
		t.Helper()
		require.NoError(t, err)
		require.False(t, r.Invariants[0].Held)
		require.False(t, r.Invariants[0].Violated())
		require.Contains(t, r.Invariants[0].Error, "it is not known if it always did")
		require.Contains(t, r.Invariants[0].Error, why)
		require.Equal(t, 1, r.InvariantsBlocked())
		require.NotEmpty(t, r.Notes)
	}

	// It never connects, and the ask after the workflows does.
	r, err := watchedRun(t, TestOptions{LoadRunning: refuseWatch}, func(func(string)) { time.Sleep(time.Second) }, always)
	unknown(r, err, "never answered")

	// It is slow, load runs, and the workflows are over before the first answer.
	slow := always
	slow.SQL = "SELECT a.id FROM accounts a, (SELECT pg_sleep(20)) s WHERE a.balance < 0"
	r, err = watchedRun(t, TestOptions{LoadRunning: func() bool { return true }}, func(func(string)) { time.Sleep(3 * time.Second) }, slow)
	unknown(r, err, "too slow")
}

// A rule with a timeout is allowed to be false for a while, so finding it false
// during the workflows is no news.
func TestWatchedRun_ARuleWithATimeoutIsAskedOnlyAtTheEnd(t *testing.T) {
	eventual := ruleNoDebt
	eventual.Timeout = "5s"
	r, err := watchedRun(t, TestOptions{}, debtForThreeSeconds, eventual)
	require.NoError(t, err)
	require.Nil(t, r.Invariants[0].Healed)
	require.Empty(t, r.InvariantFindings)
	require.Equal(t, 1, r.Invariants[0].Attempts)
}

// The runner can fail, and then nobody asks for what the watch saw. It has to
// end all the same; watchedRunThen checks that its connection is gone.
func TestWatchedRun_ARunnerThatFailsStillEndsTheWatch(t *testing.T) {
	_, err := watchedRunThen(t, "exit 3", TestOptions{LoadRunning: countAsks}, func(func(string)) { waitForAsks(2) }, ruleNoDebt)
	require.Error(t, err)
	require.NotZero(t, watchAsks.Load())
}

// af ci asks before it starts the load, and hands the answer over.
func TestWatchedRun_WhatWasAskedEarlierIsWhatTheRunIsComparedWith(t *testing.T) {
	early := &InvariantsBefore{expected: invariant.ExpectAnyRow([]schema.Invariant{mustRefund})}
	r, err := watchedRun(t, TestOptions{Before: early}, func(func(string)) {}, mustRefund)
	require.NoError(t, err)
	require.True(t, r.MustHappen[0].Happened, "nothing was there before, says the earlier answer, so the old row is new")
}

// Slow and healthy. A load that runs all the time and a statement over the
// short limit are not a reason to turn the project red.
func TestWatchedRun_ASlowAlwaysUnderLoadIsAskedLessOftenAndHolds(t *testing.T) {
	slow := ruleNoDebt
	slow.Always = true
	slow.SQL = "SELECT a.id FROM accounts a, (SELECT pg_sleep(0.4)) s WHERE a.balance < 0"
	r, err := watchedRun(t, TestOptions{LoadRunning: func() bool { return true }}, func(func(string)) { time.Sleep(12 * time.Second) }, slow)
	require.NoError(t, err)
	require.True(t, r.Invariants[0].Held, "%+v", r.Invariants[0])
	require.Positive(t, r.Invariants[0].Asked)
	require.Contains(t, strings.Join(r.Notes, " "), "the database was slow to answer no-debt")
}

// The database is broken for a moment, and nobody gives up on the rule.
func TestWatchedRun_AfterThreeFailuresItIsStillAsked(t *testing.T) {
	always := ruleNoDebt
	always.Always = true
	r, err := watchedRun(t, TestOptions{LoadRunning: countAsks}, func(sql func(string)) {
		waitForAsks(3)
		sql("ALTER TABLE accounts RENAME TO away")
		waitForAsks(3)
		sql("ALTER TABLE away RENAME TO accounts")
		sql("UPDATE accounts SET balance = -20 WHERE id = 7")
		waitForAsks(4)
		sql("UPDATE accounts SET balance = 10 WHERE id = 7")
	}, always)
	require.NoError(t, err)
	require.True(t, r.Invariants[0].Violated(), "the break after the failures was not seen: %+v", r.Invariants[0])
}

// A secret, a line break and a mention, in a cell and in an error, through a
// real run. The secret is nowhere, the cell is only in the local result, and
// what goes out says neither.
func TestWatchedRun_WhatTheDatabaseSaysIsCleanAndStaysHere(t *testing.T) {
	always := schema.Invariant{Name: "notes", Always: true, SQL: `SELECT note AS "a column" FROM notes WHERE note <> 'fine'`}
	bad := schema.Invariant{Name: "casts", Always: true, SQL: "SELECT note::int FROM notes"}
	must := schema.Invariant{Name: "must", MustHappen: true, SQL: "SELECT note::int FROM notes"}
	// Read after the workflows, which is a way in of its own.
	left := schema.Invariant{Name: "left", SQL: "SELECT status FROM orders WHERE status LIKE 'made%'"}
	r, err := watchedRun(t, TestOptions{LoadRunning: countAsks}, func(sql func(string)) {
		sql("CREATE TABLE notes (note text)")
		sql("INSERT INTO notes VALUES (E'row-word\\n@team " + madeUpSecret + "')")
		time.Sleep(3 * time.Second)
		waitForAsks(4)
		sql("UPDATE notes SET note = 'fine'")
		sql("INSERT INTO orders (status) VALUES ('made " + madeUpSecret + "')")
	}, always, bad, must, left)
	require.NoError(t, err)

	require.Equal(t, [][]string{{"row-word @team [redacted]"}}, r.Invariants[0].Rows)
	require.Contains(t, r.Invariants[1].WatchError+r.Invariants[1].Error+r.MustHappen[0].Error, "invalid input syntax")
	require.Equal(t, [][]string{{"made [redacted]"}}, r.Invariants[2].Rows)
	local, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(local), madeUpSecret)

	out, err := json.Marshal([]any{SharedInvariants(r.Invariants), SharedMustHappen(r.MustHappen), r.InvariantFindings, r.Notes})
	require.NoError(t, err)
	for _, word := range []string{madeUpSecret, "@team", "row-word", "a column", "invalid input syntax"} {
		require.NotContains(t, string(out), word)
	}
}
