package invariant_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const shopSchema = `
CREATE TABLE accounts (id bigint PRIMARY KEY, balance int NOT NULL);
INSERT INTO accounts VALUES (1, 50), (7, 10);
CREATE TABLE orders (id bigserial PRIMARY KEY, status text NOT NULL);
INSERT INTO orders (status) VALUES ('refunded'), ('paid');
`

var (
	noDebt   = schema.Invariant{Name: "no-debt", SQL: "SELECT id, balance FROM accounts WHERE balance < 0 -- the balance"}
	refunded = schema.Invariant{Name: "refunded", SQL: "SELECT id FROM orders WHERE status = 'refunded'"}
)

// shop is a database of its own, a connection for the application, and the
// connector the watch opens its own connection with.
func shop(t *testing.T) (*pgx.Conn, invariant.Connector) {
	t.Helper()
	conn := connect(t)
	exec(t, conn, shopSchema)
	return conn, func(ctx context.Context) (invariant.Conn, func(), error) {
		c, err := pgx.ConnectConfig(ctx, conn.Config().Copy())
		if err != nil {
			return nil, nil, err
		}
		return c, func() { _ = c.Close(context.Background()) }, nil
	}
}

func exec(t *testing.T, conn *pgx.Conn, sql string) {
	t.Helper()
	_, err := conn.Exec(t.Context(), sql)
	require.NoError(t, err)
}

// asks counts the statements a watch is about to send. A test waits for asks and
// not for a clock, so that a slow machine changes how long it takes and not
// what it finds.
type asks struct{ n atomic.Int64 }

func (a *asks) quiet() bool { a.n.Add(1); return false }

func (a *asks) wait(t *testing.T, more int64) {
	t.Helper()
	until := a.n.Load() + more
	require.Eventually(t, func() bool { return a.n.Load() >= until }, time.Minute, 5*time.Millisecond)
}

func TestTheWatchSeesABalanceBelowZeroForThreeSeconds(t *testing.T) {
	app, dial := shop(t)
	var a asks
	w := invariant.StartWatch(t.Context(), dial, []schema.Invariant{noDebt}, nil, invariant.WatchOptions{Loaded: a.quiet})
	a.wait(t, 4)
	exec(t, app, "UPDATE accounts SET balance = -20 WHERE id = 7")
	time.Sleep(3 * time.Second)
	a.wait(t, 5)
	exec(t, app, "UPDATE accounts SET balance = 10 WHERE id = 7")
	a.wait(t, 5)
	seen := w.Stop().Rule("no-debt")

	final := invariant.RunWith(t.Context(), dial, []schema.Invariant{noDebt}, invariant.Options{}).Results[0]
	require.True(t, final.Held, "asked once, after it healed, the rule holds")
	r := invariant.Combine(final, time.Now(), seen, false)
	require.NotNil(t, r.Healed)
	require.False(t, r.Healed.FromStart)
	require.Equal(t, [][]string{{"7", "-20"}}, r.Healed.Evidence)
	require.Greater(t, r.Healed.Until.Sub(r.Healed.From), 2*time.Second)
}

// A correct application is between two writes at every single ask, and with
// another row each time. That is the worst case for a false flag.
func TestTheWatchSaysNothingAboutARowBrokenForAMoment(t *testing.T) {
	app, dial := shop(t)
	var a asks
	step := func() bool {
		_, _ = app.Exec(context.Background(), fmt.Sprintf(
			"UPDATE accounts SET balance = 0 WHERE balance < 0; INSERT INTO accounts VALUES (%d, -1)", 100+a.n.Load()))
		return a.quiet()
	}
	w := invariant.StartWatch(t.Context(), dial, []schema.Invariant{noDebt}, nil,
		invariant.WatchOptions{Every: 50 * time.Millisecond, Loaded: step})
	a.wait(t, 20)
	seen := w.Stop().Rule("no-debt")
	require.Greater(t, seen.MomentCount, 3, "the watch did catch the application between two writes, or this proves nothing")
	require.Nil(t, invariant.Combine(invariant.Result{Held: true}, time.Now(), seen, false).Healed)
}

func settleAfter(t *testing.T, inv schema.Invariant, change string) invariant.Expected {
	t.Helper()
	app, dial := shop(t)
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{inv}, invariant.Options{})
	if change != "" {
		exec(t, app, change)
	}
	return invariant.Settle(t.Context(), dial, exp, invariant.Options{})[0]
}

func TestARefundThatWasThereBeforeTheRunDoesNotMeetTheRule(t *testing.T) {
	e := settleAfter(t, refunded, "")
	require.NoError(t, e.Err)
	require.True(t, e.Unmet())
	require.EqualValues(t, 1, e.WasThere)
}

func TestANewRefundMeetsTheRuleAndIsTheOnlyRowShown(t *testing.T) {
	e := settleAfter(t, refunded, "UPDATE orders SET status = 'refunded' WHERE id = 2")
	require.True(t, e.Met)
	require.Equal(t, [][]string{{"2"}}, e.Rows)
}

// Every row of this statement looks the same, so only their number can tell.
func TestANewRowThatLooksLikeAnOldOneStillMeetsTheRule(t *testing.T) {
	same := schema.Invariant{Name: "refunded", SQL: "SELECT status FROM orders WHERE status = 'refunded'"}
	require.True(t, settleAfter(t, same, "INSERT INTO orders (status) VALUES ('refunded')").Met)
	require.True(t, settleAfter(t, same, "INSERT INTO orders (status) VALUES ('paid')").Unmet())
}

func TestMoreRowsThanAreRememberedAreComparedByTheirNumber(t *testing.T) {
	app, dial := shop(t)
	exec(t, app, "INSERT INTO orders (status) SELECT 'refunded' FROM generate_series(1, 20001)")
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{refunded}, invariant.Options{})
	require.EqualValues(t, 20002, exp[0].WasThere)
	require.True(t, invariant.Settle(t.Context(), dial, exp, invariant.Options{})[0].Unmet())
	exec(t, app, "UPDATE orders SET status = 'refunded' WHERE id = 2")
	require.True(t, invariant.Settle(t.Context(), dial, exp, invariant.Options{})[0].Met)
}

func TestSomethingThereOnlyWhileTheWorkflowsRanIsMet(t *testing.T) {
	app, dial := shop(t)
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{refunded}, invariant.Options{})
	var a asks
	w := invariant.StartWatch(t.Context(), dial, nil, exp, invariant.WatchOptions{Every: 100 * time.Millisecond, Loaded: a.quiet})
	a.wait(t, 3)
	exec(t, app, "UPDATE orders SET status = 'refunded' WHERE id = 2")
	time.Sleep(time.Second)
	exec(t, app, "UPDATE orders SET status = 'archived' WHERE id = 2")
	got := invariant.Settle(t.Context(), dial, w.Stop().Expected, invariant.Options{})[0]
	require.True(t, got.Met)
}

func TestAThingAWorkerDoesLaterIsWaitedForUntilTheTimeout(t *testing.T) {
	app, dial := shop(t)
	later := refunded
	later.Timeout, later.Wait = "5s", "100ms"
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{later}, invariant.Options{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(500 * time.Millisecond)
		_, _ = app.Exec(context.Background(), "UPDATE orders SET status = 'refunded' WHERE id = 2")
	}()
	got := invariant.Settle(t.Context(), dial, exp, invariant.Options{})[0]
	<-done
	require.True(t, got.Met)

	later.Timeout = "300ms"
	require.True(t, settleAfter(t, later, "").Unmet())
}

func TestWhatCouldNotBeAskedBeforeIsNotCalledNew(t *testing.T) {
	app, dial := shop(t)
	late := schema.Invariant{Name: "paid", SQL: "SELECT id FROM payments"}
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{late}, invariant.Options{})
	exec(t, app, "CREATE TABLE payments (id bigint)")
	require.True(t, invariant.Settle(t.Context(), dial, exp, invariant.Options{})[0].Unmet())
	exec(t, app, "INSERT INTO payments VALUES (1)")
	got := invariant.Settle(t.Context(), dial, exp, invariant.Options{})[0]
	require.ErrorContains(t, got.Err, "could not be asked before the workflows")
	require.False(t, got.Met || got.Unmet())
}

func TestAMustHappenStatementThatWritesIsRefused(t *testing.T) {
	app, dial := shop(t)
	exec(t, app, `CREATE FUNCTION sneak() RETURNS int LANGUAGE sql AS 'UPDATE accounts SET balance = 0 RETURNING 1'`)
	exp := invariant.ExpectAnyRow([]schema.Invariant{{Name: "sneaky", SQL: "SELECT sneak()"}})
	got := invariant.Settle(t.Context(), dial, exp, invariant.Options{})[0]
	require.ErrorIs(t, got.Err, aferrors.Coded(aferrors.AFAGT011))
}

// Nothing further on cleans, redacts or cuts, so it has to be done here.
func TestWhatIsReadIsCleanedRedactedAndCut(t *testing.T) {
	app, dial := shop(t)
	exec(t, app, `CREATE TABLE notes (id text, note text);
		INSERT INTO notes VALUES (repeat('k', 300) || '1', E'a\nb\u202Ec made-up-secret ' || repeat('x', 1000000)), (repeat('k', 300) || '2', 'z')`)
	o := invariant.Options{Redact: func(s string) string { return strings.ReplaceAll(s, "made-up-secret", "[redacted]") }}
	r := invariant.RunWith(t.Context(), dial, []schema.Invariant{{
		Name: "notes", SQL: `SELECT id, note, note AS "made-up-secret", now() - now() AS note FROM notes ORDER BY 1`,
	}}, o).Results[0]
	require.NoError(t, r.Err)
	require.Equal(t, []string{"id", "note", "[redacted]", "note"}, r.Columns, "a name twice is fine")
	require.Len(t, r.Rows, 2)
	require.True(t, strings.HasPrefix(r.Rows[0][1], "a b c [redacted] xxx"), r.Rows[0][1][:40])
	require.Equal(t, 200, len([]rune(r.Rows[0][1])))
	require.True(t, strings.HasSuffix(r.Rows[0][1], "…"))
	require.Equal(t, "00:00:00", r.Rows[0][3])
}

// The server cuts a long value before anybody can redact it. White space in
// front of a secret must not bring the first half of it into what is shown.
func TestACutByTheServerNeverLeavesHalfASecret(t *testing.T) {
	_, dial := shop(t)
	o := invariant.Options{Redact: func(s string) string { return strings.ReplaceAll(s, "made-up-secret", "[redacted]") }}
	for _, before := range []int{990, 1000, 1245, 1250} {
		r := invariant.RunWith(t.Context(), dial, []schema.Invariant{{
			Name: "x", SQL: fmt.Sprintf("SELECT repeat(' ', %d) || 'made-up-secret' || repeat('x', 5000)", before),
		}}, o).Results[0]
		require.NoError(t, r.Err)
		require.NotContains(t, r.Rows[0][0], "made", "%d spaces", before)
	}
}

// Two rows whose ids begin alike are two rows. The cell shows only the start.
func TestTheWatchTellsLongIdsApart(t *testing.T) {
	app, dial := shop(t)
	exec(t, app, "CREATE TABLE notes (id text)")
	var a asks
	n := 0
	step := func() bool {
		n++
		_, _ = app.Exec(context.Background(), fmt.Sprintf("TRUNCATE notes; INSERT INTO notes VALUES (repeat('k', 300) || '%d')", n))
		return a.quiet()
	}
	w := invariant.StartWatch(t.Context(), dial, []schema.Invariant{{Name: "x", SQL: "SELECT id FROM notes"}}, nil,
		invariant.WatchOptions{Every: 20 * time.Millisecond, Loaded: step})
	a.wait(t, 10)
	require.Greater(t, w.Stop().Rule("x").MomentCount, 5)
}

// A lock taken inside a function would outlive the rollback on a connection
// that stays open, and block the application.
func TestAnAdvisoryLockDoesNotOutliveTheAsk(t *testing.T) {
	app, dial := shop(t)
	exec(t, app, "CREATE FUNCTION sneak() RETURNS void LANGUAGE sql AS 'SELECT pg_advisory_lock(7)'")
	conn, closed, err := dial(t.Context())
	require.NoError(t, err)
	defer closed()
	// The connection stays open after the ask, as the one of a watch does.
	open := func(context.Context) (invariant.Conn, func(), error) { return conn, func() {}, nil }
	r := invariant.RunWith(t.Context(), open, []schema.Invariant{{Name: "x", SQL: "SELECT sneak()"}}, invariant.Options{}).Results[0]
	require.NoError(t, r.Err)
	require.True(t, r.Violated(), "the function ran, or this proves nothing")
	var free bool
	require.NoError(t, app.QueryRow(t.Context(), "SELECT pg_try_advisory_lock(7)").Scan(&free))
	require.True(t, free)
}
