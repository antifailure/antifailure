package invariant

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// These tests drive the watch with scripted answers and a fake clock. One round
// is one second, so a time in an assertion is the number of a round.

func broke(ids ...string) Result {
	r := Result{Name: "x", Columns: []string{"id"}}
	for _, id := range ids {
		r.Rows = append(r.Rows, []string{id})
	}
	r.Held = len(ids) == 0
	return r
}

// watched runs one round for each answer and returns what the watch learned.
func watched(t *testing.T, loaded func(round int) bool, answers ...Result) (Watched, *fakeClock, int) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	clk := newFakeClock()
	round, calls := 0, 0
	clk.onSleep = func() {
		if round++; round == len(answers) {
			cancel()
		}
	}
	o := WatchOptions{Every: time.Second}
	if loaded != nil {
		o.Loaded = func() bool { return loaded(round) }
	}
	l := newWatchLoop([]schema.Invariant{{Name: "x"}}, nil, o, clk,
		func(context.Context, schema.Invariant, time.Duration) Result { calls++; return answers[round] }, nil)
	l.run(ctx)
	return l.result(), clk, calls
}

func start() time.Time { return newFakeClock().now }

func TestWatch_ARowBrokenForThreeAsksIsOneBreakWithBothTimes(t *testing.T) {
	w, _, _ := watched(t, nil, broke(), broke("7"), broke("7"), broke("7"), broke())
	s := w.Rule("x")
	require.Equal(t, 5, s.Asks)
	require.Equal(t, 1, s.LastingCount)
	require.Empty(t, s.Open)
	b := s.Lasting[0]
	require.Equal(t, 3, b.Asks)
	require.Equal(t, start().Add(time.Second), b.Began)
	require.Equal(t, start().Add(4*time.Second), b.HeldAgain)
	require.False(t, b.FromStart)
}

// The false flag this design exists to avoid: a correct application is caught
// between two writes at every ask, by a different order each time.
func TestWatch_ADifferentRowAtEveryAskIsNotOneLongBreak(t *testing.T) {
	w, _, _ := watched(t, nil, broke("1"), broke("2"), broke("3"), broke())
	s := w.Rule("x")
	require.Zero(t, s.LastingCount)
	require.Equal(t, 3, s.MomentCount)
	require.Nil(t, Combine(held(), start(), s, false).Healed)
}

// The value can move while the row stays broken.
func TestWatch_ARowWhoseOtherColumnsChangeIsStillTheSameRow(t *testing.T) {
	at := func(balance string) Result {
		return Result{Name: "x", Columns: []string{"id", "balance"}, Rows: [][]string{{"7", balance}}}
	}
	w, _, _ := watched(t, nil, at("-5"), at("-7"), at("-9"), broke())
	require.Equal(t, 1, w.Rule("x").LastingCount)
	require.Equal(t, []string{"7", "-9"}, w.Rule("x").Lasting[0].Row)
}

func TestWatch_ARowMissingFromAPartialAnswerHasNotHealed(t *testing.T) {
	part := broke("1")
	part.More = true
	w, _, _ := watched(t, nil, broke("7"), part, broke("7"))
	s := w.Rule("x")
	require.Zero(t, s.LastingCount+s.MomentCount-1, "only row 1 closed, at the complete answer")
	require.Equal(t, "7", s.Open[0].Row[0])
	require.Equal(t, 2, s.Open[0].Asks)
}

func TestWatch_FiveMomentsNeverPushOutTheBreakThatLasted(t *testing.T) {
	w, _, _ := watched(t, nil, broke("7"), broke("7"), broke("7"),
		broke("a"), broke("b"), broke("c"), broke("d"), broke("e"), broke("f"), broke())
	s := w.Rule("x")
	require.Len(t, s.Lasting, 1)
	require.Len(t, s.Moments, DefaultMaxRows)
	require.Equal(t, 6, s.MomentCount)
}

// Under load a statement starts with a short limit. One that needs longer is
// asked less often until a tenth of the time is enough, and is not skipped.
func TestWatch_UnderLoadASlowStatementIsAskedLessOftenAndNotSkipped(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	clk := newFakeClock()
	needs := 600 * time.Millisecond
	var busy time.Duration
	answers := 0
	l := newWatchLoop([]schema.Invariant{{Name: "x"}}, nil, WatchOptions{Loaded: func() bool { return true }}, clk,
		func(_ context.Context, _ schema.Invariant, limit time.Duration) Result {
			took := min(limit, needs)
			busy += took
			clk.now = clk.now.Add(took)
			if limit < needs {
				return Result{Err: aferrors.Coded(aferrors.AFAGT010, "invariant", "x", "timeout", limit.String())}
			}
			if answers++; answers == 10 {
				cancel()
			}
			return broke()
		}, nil)
	l.run(ctx)
	require.Equal(t, 10, answers)
	require.Less(t, float64(busy)/float64(clk.now.Sub(start())), 0.115)
	require.Empty(t, l.result().Rule("x").Unwatched)
}

func TestWatch_UnderLoadItAsksOnceASecond(t *testing.T) {
	var limit time.Duration
	l := newWatchLoop([]schema.Invariant{{Name: "x"}}, nil, WatchOptions{Loaded: func() bool { return true }}, newFakeClock(),
		func(_ context.Context, _ schema.Invariant, d time.Duration) Result { limit = d; return broke() }, nil)
	require.Equal(t, loadEvery, l.round(t.Context()))
	require.Equal(t, loadTimeout, limit)
	l.loaded = func() bool { return false }
	require.Equal(t, DefaultWatchEvery, l.round(t.Context()))
	require.Equal(t, DefaultWatchTimeout, limit)
}

// What can be claimed about a rule that must never be broken.
func TestWatch_SaysWhenARuleWasNotAskedAllTheTime(t *testing.T) {
	const quoted = "Key (email)=(ada@example.test) is broken"
	gone := Result{Name: "x", Err: &pgconn.PgError{Code: "57P01", Message: quoted}}
	slow := Result{Name: "x", Err: aferrors.Coded(aferrors.AFAGT010, "invariant", "x", "timeout", "2s")}
	many := func(n int, r Result) []Result {
		out := make([]Result, n)
		for i := range out {
			out[i] = r
		}
		return out
	}
	told := func(answers ...[]Result) string {
		w, _, _ := watched(t, nil, slices.Concat(answers...)...)
		s := w.Rule("x")
		require.NotContains(t, s.Unwatched, "ada@example.test", "a reason of ours never quotes the database")
		return s.Unwatched
	}
	ok := many(1, broke())
	require.Empty(t, told(ok, many(9, gone), ok), "ten seconds without an answer is the limit")
	require.Contains(t, told(ok, many(11, gone), ok, ok), "gave no answer for 1")
	require.Contains(t, told(many(11, gone), ok, ok), "gave no answer for 1", "the start counts as well")
	require.Contains(t, told(ok, many(12, gone)), "gave no answer for 1", "and so does the end")
	require.Contains(t, told(many(3, gone)), "never answered")
	require.Contains(t, told(many(3, slow)), "too slow to answer")
	require.Empty(t, told(ok, many(20, slow), ok), "slow is told by how often it was asked")
	require.NotEmpty(t, Watched{}.Rule("x").Unwatched, "a rule nobody watched")

	l := newWatchLoop([]schema.Invariant{{Name: "x"}}, nil, WatchOptions{}, newFakeClock(), nil, nil)
	l.began, l.ended = start(), start().Add(time.Second)
	require.Empty(t, l.result().Rule("x").Unwatched, "workflows shorter than one ask are not a rule nobody watched")
	l.ended = start().Add(11 * time.Second)
	require.NotEmpty(t, l.result().Rule("x").Unwatched)
}

func TestCombine_AlwaysIsNeverCalledHeldWhenItWasNotWatched(t *testing.T) {
	seen := Seen{Name: "x", Unwatched: "it got no answer while the workflows ran"}
	r := Combine(held(), start(), seen, true)
	require.False(t, r.Held)
	require.False(t, r.Violated(), "nothing was shown to be broken either")
	require.ErrorContains(t, r.Err, "it is not known if it always did")
	require.Equal(t, held(), Combine(held(), start(), seen, false), "an ordinary rule is asked at the end, and that is its answer")

	seen.Moments, seen.MomentCount = []Broken{seenRow("7", 3, 4, 1)}, 1
	require.True(t, Combine(held(), start(), seen, true).Violated(), "a break that was seen outranks a gap")
}

// The first ask can come long after the workflows began, and then it cannot
// say what was so when they did.
func TestWatch_OnlyTheFirstRoundCanSayAlreadyBrokenAtTheStart(t *testing.T) {
	w, _, _ := watched(t, nil, broke("7"))
	require.True(t, w.Rule("x").Open[0].FromStart)
	w, _, _ = watched(t, nil, Result{Name: "x", Err: pgErr("57P01")}, broke("7"), broke("7"))
	require.False(t, w.Rule("x").Open[0].FromStart)
}

// A statement that needs longer than its time is given more, and is asked less
// often for it. It is never given up.
func TestWatch_ASlowStatementGetsMoreTimeAndIsAskedLessOften(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	clk := newFakeClock()
	needs := 5 * time.Second
	var limits []time.Duration
	var answered []time.Time
	quick := 0
	l := newWatchLoop([]schema.Invariant{{Name: "slow"}, {Name: "quick"}}, nil, WatchOptions{}, clk,
		func(_ context.Context, inv schema.Invariant, limit time.Duration) Result {
			if inv.Name == "quick" {
				quick++
				return broke()
			}
			limits = append(limits, limit)
			clk.now = clk.now.Add(min(limit, needs))
			if limit < needs {
				return Result{Err: aferrors.Coded(aferrors.AFAGT010, "invariant", "slow", "timeout", limit.String())}
			}
			answered = append(answered, clk.now)
			if len(answered) == 3 {
				cancel()
			}
			return broke()
		}, nil)
	l.run(ctx)
	require.Equal(t, []time.Duration{2 * time.Second, 8 * time.Second, 8 * time.Second, 8 * time.Second}, limits)
	require.GreaterOrEqual(t, answered[1].Sub(answered[0]), 4*needs, "it waits four times as long as it took")
	require.Greater(t, quick, 60, "and it does not hold up the quick one while it waits")
	s := l.result().Rule("slow")
	require.True(t, s.Slow)
	require.Empty(t, s.Unwatched, "slow is not unwatched")
	require.Equal(t, 2, s.Asks, "the third was stopped")
}

func TestWatch_ADroppedConnectionIsNotABreakAndNeverEndsTheAsking(t *testing.T) {
	gone := Result{Name: "x", Err: pgErr("57P01")}
	w, _, calls := watched(t, nil, broke("7"), gone, gone, gone, gone, broke("7"), broke("7"), broke())
	require.Equal(t, 6, calls, "after a failure it waits two seconds")
	require.Equal(t, 1, w.Rule("x").LastingCount)
	require.NoError(t, w.Unreachable, "it was reached at least once")

	w, _, _ = watched(t, nil, gone, gone)
	require.ErrorContains(t, w.Unreachable, "57P01")
}

// Many quick statements are together kept to a fifth of the time as well.
func TestWatch_ManyQuickStatementsAreFollowedByALongerPause(t *testing.T) {
	clk := newFakeClock()
	l := newWatchLoop(make([]schema.Invariant, 10), nil, WatchOptions{}, clk,
		func(context.Context, schema.Invariant, time.Duration) Result {
			clk.now = clk.now.Add(90 * time.Millisecond)
			return broke()
		}, nil)
	require.Equal(t, 3600*time.Millisecond, l.round(t.Context()))
}

func TestWatch_ARuleWithATimeoutIsLeftForTheEnd(t *testing.T) {
	l := newWatchLoop([]schema.Invariant{{Name: "later", Timeout: "30s"}, {Name: "x"}}, nil, WatchOptions{},
		newFakeClock(), nil, nil)
	require.Len(t, l.rules, 1)
	require.Equal(t, "x", l.rules[0].inv.Name)
}

// Stop has to end a statement that is in flight, and what that statement came
// back with is about the stop.
func TestWatch_StopEndsAStatementInFlightAndRecordsNothingFromIt(t *testing.T) {
	asking := make(chan struct{})
	closed := 0
	l := newWatchLoop([]schema.Invariant{{Name: "x"}}, nil, WatchOptions{}, realClock{},
		func(ctx context.Context, _ schema.Invariant, _ time.Duration) Result {
			close(asking)
			<-ctx.Done()
			return Result{Name: "x", Rows: [][]string{{"7"}}}
		}, nil)
	w := startWatch(t.Context(), l, func() { closed++ })
	<-asking
	got := w.Stop()
	require.Zero(t, got.Rule("x").Asks)
	require.Empty(t, got.Rule("x").Open)
	require.Equal(t, got, w.Stop(), "a second stop answers the same")
	require.Equal(t, 1, closed)
}

func TestWatch_AnExpectedThingIsAskedUntilItIsMetAndThenNoMore(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	clk := newFakeClock()
	clk.onSleep = func() {
		if len(clk.slept) == 4 {
			cancel()
		}
	}
	calls := 0
	l := newWatchLoop(nil, ExpectAnyRow([]schema.Invariant{{Name: "refunded"}}), WatchOptions{Every: time.Second}, clk, nil,
		func(_ context.Context, e *Expected, _ time.Duration) { calls++; e.Met = calls == 2 })
	l.run(ctx)
	got := l.result().Expected[0]
	require.Equal(t, 2, calls)
	require.True(t, got.Met)
	require.Equal(t, start().Add(time.Second), got.At)
}

func TestWatch_AnExpectedThingThatCannotBeAskedIsLeftForTheEndWithoutAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	clk := newFakeClock()
	clk.onSleep = func() {
		if len(clk.slept) == 5 {
			cancel()
		}
	}
	calls := 0
	l := newWatchLoop(nil, ExpectAnyRow([]schema.Invariant{{Name: "refunded"}}), WatchOptions{Every: time.Second}, clk, nil,
		func(_ context.Context, e *Expected, _ time.Duration) { calls++; e.Err = errors.New("no such table") })
	l.run(ctx)
	require.Equal(t, 3, calls, "it is tried again, two seconds later each time")
	require.NoError(t, l.result().Expected[0].Err)
}

// The bounds of a moment, each on its own. The planted three seconds are far
// over both, and what a stalled machine did to a correct flow is under.
func TestBroken_AMomentIsFewAsksOrAShortTime(t *testing.T) {
	seen := func(asks int, span time.Duration) bool {
		return Broken{Asks: asks, Began: start(), LastSeen: start().Add(span)}.moment()
	}
	require.True(t, seen(2, time.Minute), "nothing is known between two asks far apart")
	require.True(t, seen(9, lastingFor-time.Millisecond))
	require.False(t, seen(3, lastingFor))
}

// What the ask after the workflows and the watch say together.

func seenRow(id string, from, until, asks int) Broken {
	b := Broken{Columns: []string{"id"}, Row: []string{id}, Began: start().Add(time.Duration(from) * time.Second), Asks: asks}
	b.LastSeen = b.Began.Add(time.Duration(asks-1) * time.Second)
	if until > 0 {
		b.HeldAgain = start().Add(time.Duration(until) * time.Second)
	}
	return b
}

func TestCombine_ABreakThatHealedIsKeptAndTheRuleStillHolds(t *testing.T) {
	seen := Seen{Lasting: []Broken{seenRow("7", 3, 6, 3)}, LastingCount: 1}
	r := Combine(held(), start().Add(9*time.Second), seen, false)
	require.True(t, r.Held)
	require.False(t, r.Violated())
	require.Equal(t, start().Add(3*time.Second), r.Healed.From)
	require.Equal(t, start().Add(6*time.Second), r.Healed.Until)
	require.Equal(t, [][]string{{"7"}}, r.Healed.Evidence)
	require.Empty(t, r.Rows, "a rule that holds carries no violating rows")
}

func TestCombine_AlwaysMakesAHealedBreakAViolationWithItsRows(t *testing.T) {
	seen := Seen{Moments: []Broken{seenRow("7", 3, 4, 1)}, MomentCount: 1}
	require.Equal(t, held(), Combine(held(), start(), seen, false), "one sighting says nothing without always")

	r := Combine(held(), start(), seen, true)
	require.True(t, r.Violated())
	require.Equal(t, [][]string{{"7"}}, r.Rows)
	require.Equal(t, []string{"id"}, r.Columns)
	require.Equal(t, "It was broken from 09:00:03 to 09:00:04 UTC (1s) and holds now. "+
		"The rule says always, so a break that heals still counts.", r.Note)
}

// The row was broken at the last ask of the watch and gone at the ask after
// the workflows, so that ask is when it healed.
func TestCombine_ARowStillBrokenWhenTheWatchEndedHealsAtTheFinalAsk(t *testing.T) {
	end := start().Add(9 * time.Second)
	r := Combine(held(), end, Seen{Open: []Broken{seenRow("7", 6, 0, 3)}}, false)
	require.Equal(t, end, r.Healed.Until)
	require.Nil(t, Combine(held(), end, Seen{Open: []Broken{seenRow("7", 8, 0, 1)}}, false).Healed)
	require.True(t, Combine(held(), end, Seen{Open: []Broken{seenRow("7", 8, 0, 1)}}, true).Violated())
}

func TestCombine_ARuleBrokenAtTheEndSaysWhenItWasFirstSeen(t *testing.T) {
	final := broke("7")
	r := Combine(final, start(), Seen{Open: []Broken{seenRow("7", 3, 0, 4)}}, false)
	require.True(t, r.Violated())
	require.Nil(t, r.Healed)
	require.Equal(t, "It was first seen broken at 09:00:03 UTC, while the workflows ran.", r.Note)

	early := seenRow("7", 0, 0, 4)
	early.FromStart = true
	require.Equal(t, "It was already broken when the workflows started.",
		Combine(final, start(), Seen{Open: []Broken{early}}, false).Note)
}

func TestCombine_AnErrorAtTheEndIsTheAnswerUnlessAlwaysWasShownBroken(t *testing.T) {
	final := Result{Name: "x", Err: errors.New("the database went away")}
	closed := Seen{Lasting: []Broken{seenRow("7", 3, 6, 3)}, LastingCount: 1}
	kept := Combine(final, start(), closed, false)
	require.Equal(t, final.Err, kept.Err, "the answer at the end is still missing")
	require.True(t, kept.Healed.Unconfirmed, "and the long break that was seen is kept")
	open := Combine(final, start(), Seen{Open: []Broken{seenRow("7", 3, 0, 4)}}, false)
	require.Equal(t, start().Add(6*time.Second), open.Healed.Until, "until it was last seen")
	require.Nil(t, Combine(final, start(), Seen{Moments: []Broken{seenRow("7", 3, 4, 1)}, MomentCount: 1}, false).Healed)
	require.Equal(t, final, Combine(final, start(), Seen{}, true))

	r := Combine(final, start(), closed, true)
	require.True(t, r.Violated())
	require.Contains(t, r.Note, "could not be asked again")
	require.NotContains(t, r.Note, "holds now")

	r = Combine(final, start(), Seen{Open: []Broken{seenRow("7", 3, 0, 1)}}, true)
	require.True(t, r.Violated())
	require.Equal(t, "It was broken from 09:00:03 UTC and could not be asked again after the workflows.", r.Note)
}
