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
	"github.com/antifailure/antifailure/engine/internal/redact"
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
	w := invariant.StartWatch(t.Context(), dial, []schema.Invariant{noDebt}, nil, invariant.WatchOptions{Redact: redact.New(), Loaded: a.quiet})
	a.wait(t, 4)
	exec(t, app, "UPDATE accounts SET balance = -20 WHERE id = 7")
	time.Sleep(3 * time.Second)
	a.wait(t, 5)
	exec(t, app, "UPDATE accounts SET balance = 10 WHERE id = 7")
	a.wait(t, 5)
	seen := w.Stop().Rule("no-debt")

	final := invariant.RunWith(t.Context(), dial, []schema.Invariant{noDebt}, invariant.Options{Redact: redact.New()}).Results[0]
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
		invariant.WatchOptions{Redact: redact.New(), Every: 50 * time.Millisecond, Loaded: step})
	a.wait(t, 20)
	seen := w.Stop().Rule("no-debt")
	require.Greater(t, seen.MomentCount, 3, "the watch did catch the application between two writes, or this proves nothing")
	require.Nil(t, invariant.Combine(invariant.Result{Held: true}, time.Now(), seen, false).Healed)
}

func settleAfter(t *testing.T, inv schema.Invariant, change string) invariant.Expected {
	t.Helper()
	app, dial := shop(t)
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{inv}, invariant.Options{Redact: redact.New()})
	if change != "" {
		exec(t, app, change)
	}
	return invariant.Settle(t.Context(), dial, exp, invariant.Options{Redact: redact.New()})[0]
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
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{refunded}, invariant.Options{Redact: redact.New()})
	require.EqualValues(t, 20002, exp[0].WasThere)
	require.True(t, invariant.Settle(t.Context(), dial, exp, invariant.Options{Redact: redact.New()})[0].Unmet())
	exec(t, app, "UPDATE orders SET status = 'refunded' WHERE id = 2")
	require.True(t, invariant.Settle(t.Context(), dial, exp, invariant.Options{Redact: redact.New()})[0].Met)
}

func TestSomethingThereOnlyWhileTheWorkflowsRanIsMet(t *testing.T) {
	app, dial := shop(t)
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{refunded}, invariant.Options{Redact: redact.New()})
	var a asks
	w := invariant.StartWatch(t.Context(), dial, nil, exp, invariant.WatchOptions{Redact: redact.New(), Every: 100 * time.Millisecond, Loaded: a.quiet})
	a.wait(t, 3)
	exec(t, app, "UPDATE orders SET status = 'refunded' WHERE id = 2")
	time.Sleep(time.Second)
	exec(t, app, "UPDATE orders SET status = 'archived' WHERE id = 2")
	got := invariant.Settle(t.Context(), dial, w.Stop().Expected, invariant.Options{Redact: redact.New()})[0]
	require.True(t, got.Met)
}

func TestAThingAWorkerDoesLaterIsWaitedForUntilTheTimeout(t *testing.T) {
	app, dial := shop(t)
	later := refunded
	later.Timeout, later.Wait = "5s", "100ms"
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{later}, invariant.Options{Redact: redact.New()})
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(500 * time.Millisecond)
		_, _ = app.Exec(context.Background(), "UPDATE orders SET status = 'refunded' WHERE id = 2")
	}()
	got := invariant.Settle(t.Context(), dial, exp, invariant.Options{Redact: redact.New()})[0]
	<-done
	require.True(t, got.Met)

	later.Timeout = "300ms"
	require.True(t, settleAfter(t, later, "").Unmet())
}

func TestWhatCouldNotBeAskedBeforeIsNotCalledNew(t *testing.T) {
	app, dial := shop(t)
	late := schema.Invariant{Name: "paid", SQL: "SELECT id FROM payments"}
	exp := invariant.Expect(t.Context(), dial, []schema.Invariant{late}, invariant.Options{Redact: redact.New()})
	exec(t, app, "CREATE TABLE payments (id bigint)")
	require.True(t, invariant.Settle(t.Context(), dial, exp, invariant.Options{Redact: redact.New()})[0].Unmet())
	exec(t, app, "INSERT INTO payments VALUES (1)")
	got := invariant.Settle(t.Context(), dial, exp, invariant.Options{Redact: redact.New()})[0]
	require.ErrorContains(t, got.Err, "could not be asked before the workflows")
	require.False(t, got.Met || got.Unmet())
}

func TestAMustHappenStatementThatWritesIsRefused(t *testing.T) {
	app, dial := shop(t)
	exec(t, app, `CREATE FUNCTION sneak() RETURNS int LANGUAGE sql AS 'UPDATE accounts SET balance = 0 RETURNING 1'`)
	exp := invariant.ExpectAnyRow([]schema.Invariant{{Name: "sneaky", SQL: "SELECT sneak()"}})
	got := invariant.Settle(t.Context(), dial, exp, invariant.Options{Redact: redact.New()})[0]
	require.ErrorIs(t, got.Err, aferrors.Coded(aferrors.AFAGT011))
}

// A server whose OpenSSL runs in FIPS mode refuses md5. It is worked out only for a row
// that comes back, so a rule that held still held and a broken one could not be asked.
func TestAServerThatRefusesMD5StillShowsTheBrokenRow(t *testing.T) {
	app, dial := shop(t)
	exec(t, app, `CREATE FUNCTION public.md5(text) RETURNS text LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'could not compute MD5 hash: unsupported'; END $$;
		DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET search_path = public, pg_catalog', current_database()); END $$;
		UPDATE accounts SET balance = -5 WHERE id = 7`)
	other, done, err := dial(t.Context())
	require.NoError(t, err)
	defer done()
	_, err = other.(*pgx.Conn).Exec(t.Context(), "SELECT md5('a')")
	require.ErrorContains(t, err, "could not compute MD5", "this server does not refuse it, so the test proves nothing")

	r := invariant.RunWith(t.Context(), dial, []schema.Invariant{noDebt}, invariant.Options{Redact: redact.New()}).Results[0]
	require.NoError(t, r.Err)
	require.True(t, r.Violated())
	require.Equal(t, [][]string{{"7", "-5"}}, r.Rows)
}

// Two columns with a collation each, put together, have none that Postgres can choose.
func TestABrokenRowWhoseFirstValueHasNoCollationIsShown(t *testing.T) {
	app, dial := shop(t)
	exec(t, app, `CREATE TABLE names (a text COLLATE "C", b text COLLATE "POSIX"); INSERT INTO names VALUES ('x', 'y')`)
	r := invariant.RunWith(t.Context(), dial, []schema.Invariant{{Name: "names", SQL: "SELECT a || b FROM names"}},
		invariant.Options{Redact: redact.New()}).Results[0]
	require.NoError(t, r.Err)
	require.Equal(t, [][]string{{"xy"}}, r.Rows)
}

// Nothing further on cleans, redacts or cuts, so it has to be done here.
func TestWhatIsReadIsCleanedRedactedAndCut(t *testing.T) {
	app, dial := shop(t)
	exec(t, app, `CREATE TABLE notes (id text, note text);
		INSERT INTO notes VALUES (repeat('k', 300) || '1', E'a\nb\u202Ec made-up-secret ' || repeat('x', 1000000)), (repeat('k', 300) || '2', 'z')`)
	o := invariant.Options{Redact: knows(t, "made-up-secret")}
	r := invariant.RunWith(t.Context(), dial, []schema.Invariant{{
		Name: "notes", SQL: `SELECT id, note, note AS "made-up-secret", now() - now() AS note FROM notes ORDER BY 1`,
	}}, o).Results[0]
	require.NoError(t, r.Err)
	require.Equal(t, []string{"id", "note", "[redacted]", "note"}, r.Columns, "a name twice is fine")
	require.Len(t, r.Rows, 2)
	require.True(t, strings.HasPrefix(r.Rows[0][1], "a bc [redacted] xxx"), r.Rows[0][1][:40])
	require.Equal(t, 200, len([]rune(r.Rows[0][1])))
	require.True(t, strings.HasSuffix(r.Rows[0][1], "…"))
	require.Equal(t, "00:00:00", r.Rows[0][3])
}

func knows(t *testing.T, secrets ...string) *redact.Redactor {
	t.Helper()
	red := redact.New()
	for _, v := range secrets {
		require.True(t, red.Register(v))
	}
	return red
}

// Each way in which a secret in a cell is not the text that is registered.
func TestASecretInACellIsNeverShownInWholeOrInPart(t *testing.T) {
	_, dial := shop(t)
	const secret = "made-up-secret"
	long := "long-" + strings.Repeat("0123456789", 60)
	red := knows(t, secret, "two  spaces  inside", "line\nbreak-inside", long)
	read := func(expr string) string {
		r := invariant.RunWith(t.Context(), dial, []schema.Invariant{{Name: "x", SQL: "SELECT " + expr}}, invariant.Options{Redact: red}).Results[0]
		require.NoError(t, r.Err)
		return r.Rows[0][0]
	}
	// Over the cut, wherever that falls, with white space that cleaning takes
	// away in front of it.
	for _, before := range []int{400, 990, 1000, 1390, 1590, 1595, 1600, 1606, 1610} {
		require.NotContains(t, read(fmt.Sprintf("repeat(' ', %d) || '%s' || repeat('x', 9000)", before, secret)), "made", "%d", before)
		require.NotContains(t, read(fmt.Sprintf("repeat(' ', %d) || '%s' || repeat('x', 9000)", before, long)), "long-", "%d", before)
	}
	require.Equal(t, invariant.Withheld, read("'-----BEGIN PRIVATE KEY-----' || chr(10) || repeat('MIIEvQ', 2000)"), "a key whose end was not read")
	require.NotContains(t, read("'a two  spaces  inside b'"), "spaces")
	require.NotContains(t, read("'a line' || chr(10) || 'break-inside b'"), "break")
	require.NotContains(t, read("'a made-up-' || chr(8203) || 'secret b'"), "secret", "divided by a sign nobody sees")
	require.Equal(t, "plain words", read("'plain words'"))
}

// A caller who forgets the redactor learns how many and which columns.
func TestWithoutARedactorNoValueIsRead(t *testing.T) {
	_, dial := shop(t)
	r := invariant.RunWith(t.Context(), dial, []schema.Invariant{{Name: "x", SQL: "SELECT id, balance, now() AS at FROM accounts"}}, invariant.Options{}).Results[0]
	require.NoError(t, r.Err)
	require.Equal(t, []string{"id", "balance", "at"}, r.Columns)
	w := invariant.Withheld
	require.Equal(t, [][]string{{w, w, w}, {w, w, w}}, r.Rows)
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
		invariant.WatchOptions{Redact: redact.New(), Every: 20 * time.Millisecond, Loaded: step})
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
	r := invariant.RunWith(t.Context(), open, []schema.Invariant{{Name: "x", SQL: "SELECT sneak()"}}, invariant.Options{Redact: redact.New()}).Results[0]
	require.NoError(t, r.Err)
	require.True(t, r.Violated(), "the function ran, or this proves nothing")
	var free bool
	require.NoError(t, app.QueryRow(t.Context(), "SELECT pg_try_advisory_lock(7)").Scan(&free))
	require.True(t, free)
}

func TestRun_AByteaValueIsShownAsItsLength(t *testing.T) {
	_, dial := shop(t)
	inv := schema.Invariant{Name: "keys", SQL: "SELECT convert_to('correct-horse-battery-staple', 'UTF8') AS token, 7 AS id"}
	got := invariant.RunWith(t.Context(), dial, []schema.Invariant{inv}, invariant.Options{Redact: redact.New()}).Results[0]
	require.NoError(t, got.Err)
	require.Equal(t, [][]string{{"(28 bytes)", "7"}}, got.Rows)
}

func TestWriteEvidenceIncludesSecondColumn(t *testing.T) {
	var saved invariant.WriteEvidence
	for _, variant := range []string{"original", "before", "after", "unchanged"} {
		t.Run(variant, func(t *testing.T) {
			app, dial := shop(t)
			if variant == "before" {
				exec(t, app, "UPDATE orders SET status = 'ready' WHERE id = 2")
			}
			opts := invariant.Options{Redact: redact.New()}
			rule := schema.Invariant{Name: "order", SQL: "SELECT id, status FROM orders"}
			exp := invariant.Expect(t.Context(), dial, []schema.Invariant{rule}, opts)
			if variant == "after" {
				exec(t, app, "INSERT INTO orders (status) VALUES (repeat('x', 2000) || 'b')")
			} else {
				exec(t, app, "INSERT INTO orders (status) VALUES (repeat('x', 2000) || 'a')")
			}
			settled := invariant.Settle(t.Context(), dial, exp, opts)
			invariant.ObserveWrites(t.Context(), dial, settled, opts)
			result := settled[0]
			require.NoError(t, result.Err)
			require.True(t, result.Met)
			got := result.Evidence()
			switch variant {
			case "original":
				saved = got
			case "before":
				require.NotEqual(t, saved.Before, got.Before)
				require.NotEqual(t, saved.Observed, got.Observed)
			case "after":
				require.Equal(t, saved.Before, got.Before)
				require.NotEqual(t, saved.Observed, got.Observed)
			case "unchanged":
				require.Equal(t, saved, got)
			}
		})
	}
}

func TestWriteEvidenceAfterStagedDuplicates(t *testing.T) {
	app, dial := shop(t)
	opts := invariant.Options{Redact: redact.New()}
	rules := []schema.Invariant{{Name: "paid", SQL: "SELECT status FROM orders WHERE status='paid'"}}
	initial := invariant.Expect(t.Context(), dial, rules, opts)
	add := "INSERT INTO orders (status) VALUES ('paid')"
	exec(t, app, add)
	early := invariant.Settle(t.Context(), dial, initial, opts)
	require.True(t, early[0].Met)
	invariant.ObserveWrites(t.Context(), dial, early, opts)
	single := early[0].Evidence()
	exec(t, app, add)
	late := invariant.Settle(t.Context(), dial, initial, opts)
	invariant.ObserveWrites(t.Context(), dial, early, opts)
	invariant.ObserveWrites(t.Context(), dial, late, opts)
	require.NotEqual(t, single.Observed, early[0].Evidence().Observed)
	require.Equal(t, early[0].Evidence(), late[0].Evidence())
}
