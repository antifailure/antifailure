package invariant

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The watch asks the rules while the workflows run.
//
// One ask after the workflows sees the data once. A balance that goes below
// zero and is corrected three seconds later is right again by then, and the
// run says that the rule held. The watch is a second connection that asks the
// same questions a few times a second for as long as the workflows take.

const (
	// DefaultWatchEvery is the pause between two rounds. A break that lasts
	// three seconds is then seen by about ten asks.
	DefaultWatchEvery = 250 * time.Millisecond
	// DefaultWatchTimeout is how long one statement may take during the
	// workflows. A statement that needs longer gets more time at its next
	// ask, and is asked less often.
	DefaultWatchTimeout = 2 * time.Second

	// watchMaxRows is how many broken rows one ask reads. More than are shown,
	// because a row is followed from one ask to the next by its identity.
	watchMaxRows = 200
	// watchShare keeps the watch to a fifth of one connection: after an ask it
	// waits at least this many times as long as the ask took.
	watchShare = 4

	// While load runs the watch goes slower, and keeps to a tenth of one
	// connection. Measured with pgbench at 300 transactions a second, 16 turns
	// of each: the 95th percentile moved by 0.01 ms with ten quick rules over a
	// table of 20 rows, and by 0.00 ms with a 60 ms scan of 2 million rows. The
	// same scan without a pause added 0.5 ms.
	loadEvery   = time.Second
	loadTimeout = 250 * time.Millisecond
	loadShare   = 9

	// A statement that did not finish gets this many times longer at its next
	// ask, up to DefaultTimeout, and waits for its share all the same. So a slow
	// one is asked less often, and is never given up.
	patience = 4
	// retryAfter is the pause after an ask that failed for another reason.
	retryAfter = 2 * time.Second
	// slowAsk is an ask that is not allowed to hold up the quick ones.
	slowAsk = 100 * time.Millisecond

	// unwatchedFor is the longest time a rule with always may go without an
	// answer because the database did not give one. A slow statement is not
	// that: it is asked less often, and the report says how often.
	unwatchedFor = 10 * time.Second

	// lastingAsks and lastingFor are how many asks in a row must see the same
	// row broken, and for how long, before a break that healed is worth telling
	// anybody about. A correct application writes an order a moment before its
	// lines, and on a busy machine that moment gets long. An application that
	// was right, on a build machine shared by four heavy jobs, took over a
	// second in 1 of 20 runs and 2 seconds in 1 of 40.
	lastingAsks = 3
	lastingFor  = 2 * time.Second
)

// WatchOptions tunes a watch.
type WatchOptions struct {
	// Every is the shortest pause between rounds. Zero means DefaultWatchEvery.
	Every time.Duration
	// Timeout is the limit of one statement. Zero means DefaultWatchTimeout.
	Timeout time.Duration
	// Loaded is asked before every statement and says whether load is being
	// sent at that moment. Nil means that there is none.
	Loaded func() bool
	// Redact removes known secrets from what is read. See Options.
	Redact Redactor
}

// Broken is one row that broke a rule, from the first ask that returned it.
type Broken struct {
	Columns []string
	Row     []string
	Began   time.Time
	// LastSeen is the last ask that returned it.
	LastSeen time.Time
	// HeldAgain is when an ask first came back without the row. Zero while the
	// row is still broken.
	HeldAgain time.Time
	// Asks is how many asks in a row returned it.
	Asks int
	// FromStart is true when the first round, made as the workflows began,
	// already returned it.
	FromStart bool
}

func (b Broken) lasted() time.Duration { return b.HeldAgain.Sub(b.Began) }

// moment is a break so short that a correct flow may have caused it. It is
// judged by when the row was seen, and not by when it was found gone.
func (b Broken) moment() bool {
	return b.Asks < lastingAsks || b.LastSeen.Sub(b.Began) < lastingFor
}

// Seen is what the watch learned about one rule.
type Seen struct {
	Name string
	// Asks is how many asks were answered.
	Asks int
	// Lasting are rows that were broken for a while and healed, longest first,
	// and LastingCount how many there were in all. Moments are the ones that
	// were broken only briefly.
	Lasting      []Broken
	LastingCount int
	Moments      []Broken
	MomentCount  int
	// Open are the rows the last ask still returned, earliest first.
	Open []Broken
	// LongestGap is the longest time between two answers.
	LongestGap time.Duration
	// Slow is true when an ask did not finish in its time.
	Slow bool
	// LastErr is why the last ask that failed did. It can quote data, so it is
	// for the person at the terminal, and Unwatched is for everybody else.
	LastErr error
	// Unwatched is why it is not known what the rule did during the workflows,
	// in our own words. Empty when it was asked throughout.
	Unwatched string
}

// Watched is everything one watch learned.
type Watched struct {
	// Rules has one entry for each rule the watch asks, in the given order. A
	// rule with a timeout is not among them.
	Rules []Seen
	// Expected is the list the watch was given, with what it saw happen.
	Expected []Expected
	// Unreachable is the last connection error when no ask was ever answered.
	Unreachable error
}

// Rule returns what the watch learned about one rule. The zero value, which
// says that nothing was seen or asked, stands for a rule the watch did not ask.
func (w Watched) Rule(name string) Seen {
	for _, s := range w.Rules {
		if s.Name == name {
			return s
		}
	}
	return Seen{Name: name, Unwatched: "it was not asked while the workflows ran"}
}

// Watch is a running watch.
type Watch struct {
	cancel context.CancelFunc
	done   chan struct{}
	stop   sync.Once
	l      *watchLoop
}

// StartWatch begins asking on a connection of its own. Stop ends it.
func StartWatch(ctx context.Context, connect Connector, rules []schema.Invariant, expected []Expected, o WatchOptions) *Watch {
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = DefaultWatchTimeout
	}
	s := &session{connect: connect}
	l := newWatchLoop(rules, expected, o, realClock{},
		func(c context.Context, inv schema.Invariant, d time.Duration) Result {
			return ask(c, s, inv, Options{Timeout: d, MaxRows: watchMaxRows, Redact: o.Redact})
		},
		func(c context.Context, e *Expected, d time.Duration) {
			e.ask(c, s, Options{Timeout: d, Redact: o.Redact})
		})
	l.timeout = timeout
	return startWatch(ctx, l, s.close)
}

func startWatch(ctx context.Context, l *watchLoop, closed func()) *Watch {
	ctx, cancel := context.WithCancel(ctx)
	w := &Watch{cancel: cancel, done: make(chan struct{}), l: l}
	go func() {
		defer close(w.done)
		defer closed()
		l.run(ctx)
	}()
	return w
}

// Stop ends the watch, gives up on a statement still in flight, closes the
// connection and returns what was seen. A second call returns the same.
func (w *Watch) Stop() Watched {
	w.stop.Do(w.cancel)
	<-w.done
	return w.l.result()
}

// askRule and askThing make one ask each, which may take as long as they are
// told.
type (
	askRule  func(ctx context.Context, inv schema.Invariant, timeout time.Duration) Result
	askThing func(ctx context.Context, e *Expected, timeout time.Duration)
)

// watchLoop is the watch without its goroutine and its database.
type watchLoop struct {
	rules    []*tracked
	expected []Expected
	every    time.Duration
	timeout  time.Duration
	loaded   func() bool
	clk      clock
	askRule  askRule
	askThing askThing

	rounds       int
	began, ended time.Time
	answered     bool
	unreachable  error
}

func newWatchLoop(rules []schema.Invariant, expected []Expected, o WatchOptions, clk clock, rule askRule, thing askThing) *watchLoop {
	l := &watchLoop{
		expected: append([]Expected(nil), expected...), timeout: DefaultWatchTimeout,
		every: o.Every, loaded: o.Loaded, clk: clk, askRule: rule, askThing: thing,
	}
	if l.every <= 0 {
		l.every = DefaultWatchEvery
	}
	if l.loaded == nil {
		l.loaded = func() bool { return false }
	}
	for _, inv := range rules {
		// A timeout says the rule is allowed to be false for that long, so
		// finding it false during the workflows would be no news.
		if inv.Timeout == "" {
			l.rules = append(l.rules, &tracked{inv: inv, open: map[string]*Broken{}})
		}
	}
	return l
}

func (l *watchLoop) run(ctx context.Context) {
	l.began = l.clk.Now()
	defer func() { l.ended = l.clk.Now() }()
	for ctx.Err() == nil {
		if l.clk.Sleep(ctx, l.round(ctx)) != nil {
			return
		}
	}
}

// round asks everything that is due once, and returns how long to wait then.
func (l *watchLoop) round(ctx context.Context) time.Duration {
	l.rounds++
	var quick time.Duration
	every, share := l.every, time.Duration(watchShare)
	// one makes one ask, and says how it went.
	one := func(p *pace, ask func(timeout time.Duration) error) (at time.Time, answered, stopped bool) {
		at = l.clk.Now()
		if at.Before(p.due) {
			return at, false, false
		}
		base := l.timeout
		if l.loaded() {
			every, share, base = max(l.every, loadEvery), loadShare, min(base, loadTimeout)
		}
		err := ask(max(base, p.limit))
		// Stopped in the middle of this ask, so what came back is about the
		// stop and not about the data.
		if ctx.Err() != nil {
			return at, false, true
		}
		took := l.clk.Now().Sub(at)
		if took <= slowAsk {
			quick += took
		}
		if err != nil && connectionClass(err) {
			l.unreachable = err
		} else {
			l.answered = true
		}
		p.after(err, base, took, share, l.clk.Now())
		return at, err == nil, false
	}
	for _, t := range l.rules {
		var res Result
		at, answered, stopped := one(&t.pace, func(d time.Duration) error {
			res = l.askRule(ctx, t.inv, d)
			return res.Err
		})
		if stopped {
			return 0
		}
		if answered {
			t.saw(res, at, l.rounds == 1)
		}
	}
	for i := range l.expected {
		e := &l.expected[i]
		if e.Met {
			continue
		}
		next := *e
		at, answered, stopped := one(&next.pace, func(d time.Duration) error {
			l.askThing(ctx, &next, d)
			return next.Err
		})
		if stopped {
			return 0
		}
		// The ask after the workflows decides, with its own longer limit.
		next.Err = nil
		if answered && next.Met {
			next.At = at
		}
		*e = next
	}
	return max(every, share*quick)
}

// pace is how often one statement is asked, and how long it may take.
type pace struct {
	due   time.Time
	limit time.Duration
	// slow is true once it did not finish in time, failed once it failed for
	// another reason, and sinceAnswer when that was after the last answer.
	slow, failed, sinceAnswer bool
	lastErr                   error
}

func (p *pace) after(err error, base, took, share time.Duration, now time.Time) {
	p.due = time.Time{}
	if took > slowAsk {
		p.due = now.Add(share * took)
	}
	if err == nil {
		return
	}
	p.lastErr = err
	if errors.Is(err, aferrors.Coded(aferrors.AFAGT010)) {
		p.slow = true
		p.limit = min(DefaultTimeout, patience*max(base, p.limit))
		return
	}
	p.failed, p.sinceAnswer = true, true
	p.due = now.Add(retryAfter)
}

func (l *watchLoop) result() Watched {
	out := Watched{Expected: append([]Expected(nil), l.expected...)}
	for _, t := range l.rules {
		out.Rules = append(out.Rules, t.seen(l.began, l.ended))
	}
	if !l.answered {
		out.Unreachable = l.unreachable
	}
	return out
}

// tracked follows the rows that break one rule.
//
// By row and not by rule, because a correct application can break a rule with
// a different row at every ask: order 5 a moment before its lines, and order 6
// a second later. Followed by rule that reads as one long break.
type tracked struct {
	inv  schema.Invariant
	pace pace
	asks int
	open map[string]*Broken
	// lastAnswer and longestGap say how much of the time it was asked in.
	firstAnswer, lastAnswer time.Time
	firstFailed             bool
	longestGap              time.Duration
	// longestLoss is the longest gap in which the database gave no answer for
	// another reason than the statement being slow.
	longestLoss time.Duration

	lasting, moments           []Broken
	lastingCount, momentsCount int
}

func (t *tracked) saw(res Result, at time.Time, first bool) {
	if t.asks > 0 {
		t.gap(at.Sub(t.lastAnswer))
	}
	t.lastAnswer = at
	if t.asks++; t.asks == 1 {
		t.firstAnswer, t.firstFailed = at, t.pace.sinceAnswer
		t.pace.sinceAnswer = false
	}
	now := map[string]bool{}
	for i, row := range res.Rows {
		id := identity(row)
		if i < len(res.ids) {
			id = res.ids[i]
		}
		if now[id] {
			continue
		}
		now[id] = true
		if b := t.open[id]; b != nil {
			b.Asks++
			b.Row, b.LastSeen = row, at
			continue
		}
		t.open[id] = &Broken{Columns: res.Columns, Row: row, Began: at, LastSeen: at, Asks: 1, FromStart: first}
	}
	// Only a part of the broken rows came back, so one that is missing may
	// still be broken.
	if res.More {
		return
	}
	for id, b := range t.open {
		if !now[id] {
			b.HeldAgain = at
			t.closed(*b)
			delete(t.open, id)
		}
	}
}

func (t *tracked) closed(b Broken) {
	if !b.moment() {
		t.lastingCount++
		t.lasting = longest(append(t.lasting, b))
		return
	}
	t.momentsCount++
	t.moments = longest(append(t.moments, b))
}

// gap records a time without an answer that is over.
func (t *tracked) gap(d time.Duration) {
	t.longestGap = max(t.longestGap, d)
	if t.pace.sinceAnswer {
		t.longestLoss = max(t.longestLoss, d)
	}
	t.pace.sinceAnswer = false
}

// unwatched says in our own words why it is not known what the rule did, or ""
// when it was asked all the way. What the database said is not repeated here,
// because its errors quote the data.
func (t *tracked) unwatched(began, ended time.Time) string {
	switch {
	case t.asks == 0 && !t.pace.slow && !t.pace.failed && ended.Sub(began) <= unwatchedFor:
		// The workflows were over before the first answer. The ask right after
		// them covers a time this short.
		return ""
	case t.asks == 0 && t.pace.failed:
		return "the database never answered it while the workflows ran"
	case t.asks == 0:
		return "the database was too slow to answer it while the workflows ran"
	case t.longestLoss > unwatchedFor:
		return fmt.Sprintf("the database gave no answer for %s while the workflows ran", Lasted(t.longestLoss))
	}
	return ""
}

func (t *tracked) seen(began, ended time.Time) Seen {
	if t.asks > 0 {
		// From the start to the first answer, and from the last to the end.
		t.longestGap = max(t.longestGap, t.firstAnswer.Sub(began))
		if t.firstFailed {
			t.longestLoss = max(t.longestLoss, t.firstAnswer.Sub(began))
		}
		t.gap(ended.Sub(t.lastAnswer))
	}
	s := Seen{
		Name: t.inv.Name, Asks: t.asks, LongestGap: t.longestGap, Slow: t.pace.slow,
		LastErr: t.pace.lastErr, Unwatched: t.unwatched(began, ended),
		Lasting: append([]Broken(nil), t.lasting...), LastingCount: t.lastingCount,
		Moments: append([]Broken(nil), t.moments...), MomentCount: t.momentsCount,
	}
	for _, b := range t.open {
		s.Open = append(s.Open, *b)
	}
	sort.Slice(s.Open, func(i, j int) bool {
		if !s.Open[i].Began.Equal(s.Open[j].Began) {
			return s.Open[i].Began.Before(s.Open[j].Began)
		}
		return identity(s.Open[i].Row) < identity(s.Open[j].Row)
	})
	return s
}

// identity is what makes two rows from two asks the same row: the first
// column, which is the key in a statement that selects the broken rows. The
// whole row would not do, because a balance that is below zero and still
// moving is a new row at every ask.
func identity(row []string) string {
	if len(row) == 0 {
		return ""
	}
	return row[0]
}

// longest keeps the rows that stayed broken the longest, and no more than a
// report shows, so a long run does not collect every order it ever saw.
func longest(rows []Broken) []Broken {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].lasted() > rows[j].lasted() })
	if len(rows) > DefaultMaxRows {
		rows = rows[:DefaultMaxRows]
	}
	return rows
}

// Combine joins the ask made after the workflows with what the watch saw.
//
// A break that healed is not a failure by itself. A flow that writes in two
// transactions is false for a moment and is correct, so without always a
// moment is not mentioned, a longer break is, and the rule still holds. A rule that
// says always is broken by one sighting.
func Combine(final Result, finalAt time.Time, seen Seen, always bool) Result {
	final.Asked = seen.Asks
	if seen.LastErr != nil {
		final.WatchErr = seen.LastErr
	}
	if final.Violated() {
		if len(seen.Open) > 0 && final.Note == "" {
			first := seen.Open[0]
			final.Note = fmt.Sprintf("It was first seen broken at %s UTC, while the workflows ran.", clockTime(first.Began))
			if first.FromStart {
				final.Note = "It was already broken when the workflows started."
			}
		}
		return final
	}
	rows, count := append([]Broken(nil), seen.Lasting...), seen.LastingCount
	if always {
		rows, count = append(rows, seen.Moments...), count+seen.MomentCount
	}
	for _, b := range seen.Open {
		switch {
		case !always && b.moment():
		case final.Err == nil:
			// The ask after the workflows came back without it.
			b.HeldAgain = finalAt
			rows, count = append(rows, b), count+1
		case !always:
			b.HeldAgain = b.LastSeen
			rows, count = append(rows, b), count+1
		}
	}
	if always && final.Err != nil && len(rows) == 0 && len(seen.Open) > 0 {
		return shown(final, seen.Open, len(seen.Open), fmt.Sprintf(
			"It was broken from %s UTC and could not be asked again after the workflows.", clockTime(seen.Open[0].Began)))
	}
	if len(rows) == 0 {
		// Held at the end is all that is known. For a rule that says always
		// that is not the question, so there is no answer.
		if always && final.Err == nil && seen.Unwatched != "" {
			final.Held = false
			final.Err = UnwatchedError{Name: final.Name, Reason: seen.Unwatched}
		}
		return final
	}
	rows = longest(rows)
	if !always {
		final.Healed = healedOf(rows, count)
		final.Healed.Unconfirmed = final.Err != nil
		return final
	}
	first := rows[0]
	holds := " and holds now"
	if final.Err != nil {
		holds = ""
	}
	note := fmt.Sprintf("It was broken from %s to %s UTC (%s)%s. The rule says always, so a break that heals still counts.",
		clockTime(first.Began), clockTime(first.HeldAgain), Lasted(first.lasted()), holds)
	if first.FromStart {
		note += " It was already broken when the workflows started."
	}
	if final.Err != nil {
		note += " It could not be asked again after the workflows."
	}
	return shown(final, rows, count, note)
}

// UnwatchedError is for a rule with always that holds at the end and that
// nobody could watch. Its words are ours, so they may go anywhere.
type UnwatchedError struct{ Name, Reason string }

func (e UnwatchedError) Error() string {
	return fmt.Sprintf("invariant %s holds now, and it is not known if it always did: %s", e.Name, e.Reason)
}

// shown turns a result into a violation that the watch has the evidence for.
func shown(final Result, rows []Broken, count int, note string) Result {
	h := healedOf(rows, count)
	final.Held, final.Err = false, nil
	final.Healed, final.Note = h, note
	final.Columns, final.Rows, final.More = h.Columns, h.Evidence, count > len(h.Evidence)
	return final
}

func healedOf(rows []Broken, count int) *Healed {
	h := &Healed{
		From: rows[0].Began, Until: rows[0].HeldAgain, Rows: count,
		FromStart: rows[0].FromStart, Columns: rows[0].Columns,
	}
	for i, b := range rows {
		if i == DefaultMaxRows {
			break
		}
		h.Evidence = append(h.Evidence, b.Row)
	}
	return h
}

// Lasted is a length of time for a person to read.
func Lasted(d time.Duration) string { return d.Round(100 * time.Millisecond).String() }

func clockTime(t time.Time) string { return t.UTC().Format("15:04:05") }
