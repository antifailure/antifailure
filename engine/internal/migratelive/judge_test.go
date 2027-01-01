package migratelive

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

var zero = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func at(sec float64) time.Time { return zero.Add(time.Duration(sec * float64(time.Second))) }

// run is a migration from second 5 to second 10, with the traffic of one page around it.
type run struct{ Measured }

func newRun(closed ...insights.Wait) *run {
	return &run{Measured{
		Pages: []string{"/orders"}, From: at(5), To: at(10), Limit: 2 * time.Second,
		Locks: insights.Watched{Waits: append([]insights.Wait{}, closed...), Widest: 60 * time.Millisecond},
	}}
}

// table is a lock from one second to another.
func table(name string, stops insights.Stops, from, to float64) insights.Wait {
	ms := (to - from) * 1000
	return insights.Wait{Table: name, Stops: stops, MS: ms, HeldMS: ms}.Seen(at(from), at(to))
}

// ask sends a request each 300 milliseconds. took and status say what comes back.
func (r *run) ask(from, to float64, took func(sent float64) float64, status int) *run {
	for s := from; s < to; s += 0.3 {
		r.Answers = append(r.Answers, Answer{Page: "/orders", Sent: at(s), Done: at(s + took(s)), Status: status})
	}
	return r
}

func quick(float64) float64 { return 0.02 }

// until is a page that waits for a table to be opened again.
func until(from, to float64) func(float64) float64 {
	return func(sent float64) float64 {
		if sent >= from && sent < to {
			return to - sent + 0.02
		}
		return 0.02
	}
}

func (r *run) result() Result {
	out := Judge(r.Measured)
	out.Decide()
	return out
}

func TestAPageThatWaitsForAClosedTableFails(t *testing.T) {
	r := newRun(table("orders", insights.StopsAll, 6, 9)).ask(0, 15, until(6, 9), 200).result()
	require.Equal(t, Failed, r.Status, r.Answer)
	require.Len(t, r.Stalled, 1)
	require.InDelta(t, 2990, r.Stalled[0].HeldMS, 300)
	require.Equal(t, []string{"orders"}, r.Stalled[0].While)
	require.InDelta(t, 20, r.Stalled[0].UsualMS, 1)
	require.Contains(t, r.Answer, "/orders stood still for 2.7 seconds while orders was closed.")
	require.Contains(t, r.Answer, "The limit is 2.0 seconds.")
	require.LessOrEqual(t, r.Stalled[0].Held, r.Stalled[0].Asked)
}

func TestAShortWaitPassesAndIsTold(t *testing.T) {
	r := newRun(table("orders", insights.StopsAll, 6, 7)).ask(0, 15, until(6, 7), 200).result()
	require.Equal(t, Passed, r.Status, r.Answer)
	require.Len(t, r.Stalled, 1)
	require.Contains(t, r.Answer, "under the limit of 2.0 seconds")

	r = newRun(table("orders", insights.StopsAll, 6, 6.1)).ask(0, 15, quick, 200).result()
	require.Equal(t, Passed, r.Status, r.Answer)
	require.Equal(t, "1 page still answered while the migration ran.", r.Answer)
	require.Empty(t, r.Tables)
}

func TestATableThatIsClosedTooLongFailsWithoutAPageThatNeedsIt(t *testing.T) {
	for _, stops := range []insights.Stops{insights.StopsAll, insights.StopsWrites} {
		r := newRun(table("orders", stops, 6, 9)).ask(0, 15, quick, 200).result()
		require.Equal(t, Failed, r.Status, r.Answer)
		require.Empty(t, r.Stalled)
		require.Len(t, r.Kept, 1)
		require.Contains(t, r.Answer, "orders for at least 3.0s")
	}
}

// What was wrong before is never the migration's fault, and a run that cannot tell has not passed.
func TestTroubleFromBeforeIsNotBlamedOnTheMigration(t *testing.T) {
	slow := func(float64) float64 { return 2.5 }
	for name, c := range map[string]struct {
		run *run
		why string
	}{
		"slow before": {newRun(table("orders", insights.StopsAll, 6, 6.5)).ask(0, 15, slow, 200), "it already took 2.5 seconds before"},
		"errors before": {newRun().ask(0, 1, quick, 500).ask(1, 5, quick, 200).ask(5, 15, quick, 500),
			"it already failed before the migration: it answered 500"},
		"errors before, table closed": {newRun(table("orders", insights.StopsAll, 6, 6.5)).ask(0, 15, quick, 500), "it already failed"},
		"no answers before":           {newRun().ask(5.1, 15, quick, 200), "answered only 0 times before"},
	} {
		t.Run(name, func(t *testing.T) {
			r := c.run.result()
			require.Equal(t, NoResult, r.Status, r.Answer)
			require.Empty(t, r.Failed)
			require.Empty(t, r.Stalled)
			require.Contains(t, r.Unknown[0].Why, c.why)
		})
	}

	// The same table was closed before the migration began, so another part of the
	// application closes it now and then.
	r := newRun(table("orders", insights.StopsAll, 6, 9)).ask(0, 15, until(6, 9), 200)
	r.Before.Waits = []insights.Wait{table("orders", insights.StopsAll, 2, 2.4)}
	got := r.result()
	require.Equal(t, NoResult, got.Status, got.Answer)
	require.Contains(t, got.Reasons[0], "also closed before the migration began")
}

func TestErrorsAfterTheMigration(t *testing.T) {
	r := newRun().ask(0, 7, quick, 200).ask(7, 15, quick, 500).result()
	require.Equal(t, Failed, r.Status)
	require.Contains(t, r.Answer, "it answered 200 before the migration, and still answers 500 after it")

	// Signed out by the migration is an error for whoever was looking at the page.
	r = newRun().ask(0, 7, quick, 200).ask(7, 15, quick, 302).result()
	require.Equal(t, Failed, r.Status)

	// Errors while it was closed, with a time limit of the application.
	r = newRun(table("orders", insights.StopsAll, 6, 7.5)).ask(0, 6, quick, 200).
		ask(6, 7, func(float64) float64 { return 0.4 }, 500).ask(7.5, 15, quick, 200).result()
	require.Equal(t, Failed, r.Status, r.Answer)
	require.Contains(t, r.Answer, "failed while orders was closed: it answered 500")

	for name, run := range map[string]*run{
		"one error without a closed table": newRun().ask(0, 7, quick, 200).ask(7, 7.1, quick, 500).ask(7.3, 15, quick, 200),
		"a limit of the application":       newRun().ask(0, 7, quick, 200).ask(7, 15, quick, 429),
		"it stopped answering":             newRun().ask(0, 7, quick, 200).ask(7, 15, quick, 0),
		"slow without a closed table":      newRun().ask(0, 7, quick, 200).ask(7, 7.1, func(float64) float64 { return 2.6 }, 200).ask(10.1, 15, quick, 200),
		"no answers after":                 newRun().ask(0, 10, quick, 200),
	} {
		t.Run(name, func(t *testing.T) {
			r := run.result()
			require.Equal(t, NoResult, r.Status, r.Answer)
			require.Len(t, r.Unknown, 1)
			require.Equal(t, "/orders: "+r.Unknown[0].Why+".", r.Answer)
			require.NotEmpty(t, r.Unknown[0].Why)
		})
	}
}

func TestARequestThatWasGivenUpIsAtLeastThatLong(t *testing.T) {
	r := newRun(table("orders", insights.StopsAll, 5, 40))
	r.To = at(40)
	r.ask(0, 5, quick, 200)
	r.Answers = append(r.Answers, Answer{Page: "/orders", Sent: at(5.2), Done: at(35.2), Late: true})
	r.ask(40.1, 45, quick, 200)
	got := r.result()
	require.Equal(t, Failed, got.Status)
	require.Contains(t, got.Answer, "stood still for at least 30.0 seconds")
}

func TestAPageNobodyAskedForWhileATableWasClosedIsNotKnown(t *testing.T) {
	r := newRun(table("orders", insights.StopsAll, 6, 7.5)).ask(0, 6, quick, 200).ask(7.5, 15, quick, 200).result()
	require.Equal(t, NoResult, r.Status, r.Answer)
	require.Empty(t, r.Kept)
	require.Contains(t, r.Unknown[0].Why, "nobody asked for it while orders was closed")
}

func TestWhatTheLooksMissedIsNotAPass(t *testing.T) {
	for name, change := range map[string]func(*Measured){
		"the locks could not be read": func(m *Measured) { m.Locks.Waits = nil },
		"the looks ended":             func(m *Measured) { m.Locks.CutOff = true },
		"nobody looked for long":      func(m *Measured) { m.Locks.Widest = 2100 * time.Millisecond },
		"rows were locked for long":   func(m *Measured) { m.Locks.Waits = []insights.Wait{table("orders", insights.StopsRows, 6, 9)} },
		"the migration only waited for its turn": func(m *Measured) {
			w := table("orders", insights.StopsAll, 6, 9)
			w.HeldMS, w.QueuedMS = 10, 2990
			m.Locks.Waits = []insights.Wait{w}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRun().ask(0, 15, quick, 200)
			change(&r.Measured)
			got := r.result()
			require.Equal(t, NoResult, got.Status, got.Answer)
			require.Equal(t, got.Reasons[0], got.Answer)
		})
	}
	// It is a pass when a lock that nobody saw would still have been short enough.
	r := newRun().ask(0, 15, quick, 200)
	r.Locks.Widest = 1200 * time.Millisecond
	require.Equal(t, Passed, r.result().Status)
}

// A visitor feels one wait, whatever its parts are.
func TestTheWholeWaitOfOneVisitorCounts(t *testing.T) {
	for name, c := range map[string]struct {
		run  *run
		want Status
	}{
		"the queue behind the table": {newRun(table("orders", insights.StopsAll, 6, 7.7)).ask(0, 6, quick, 200).
			ask(6, 7.7, func(s float64) float64 { return 7.7 - s + 1.1 }, 200).ask(7.7, 15, quick, 200), Failed},
		"two tables, one after the other": {newRun(table("orders", insights.StopsAll, 6, 7.3), table("items", insights.StopsAll, 7.3, 8.6)).
			ask(0, 15, until(6, 8.6), 200), Failed},
		"one slow answer before": {newRun(table("orders", insights.StopsAll, 6, 7.6), table("items", insights.StopsAll, 7.6, 9.2)).
			ask(0, 0.1, func(float64) float64 { return 1.9 }, 200).ask(0.3, 15, until(6, 9.2), 200), Failed},
		"one answer before was over the limit": {newRun(table("orders", insights.StopsAll, 6, 7.6), table("items", insights.StopsAll, 7.6, 9.2)).
			ask(0, 0.1, func(float64) float64 { return 2.4 }, 200).ask(0.3, 15, until(6, 9.2), 200), Failed},
		"most of it has another cause": {newRun(table("orders", insights.StopsAll, 6, 6.5)).ask(0, 6, quick, 200).
			ask(6, 6.1, func(float64) float64 { return 2.6 }, 200).ask(6.3, 15, quick, 200), NoResult},
	} {
		t.Run(name, func(t *testing.T) {
			r := c.run.result()
			require.Equal(t, c.want, r.Status, r.Answer)
			require.Contains(t, r.Answer, "/orders")
		})
	}
}

func TestALowLimitComesFirst(t *testing.T) {
	low := func(r *run) Result { r.Limit = 180 * time.Millisecond; return r.result() }
	r := low(newRun(table("orders", insights.StopsAll, 6, 6.2)).ask(0, 15, quick, 200))
	require.Equal(t, Failed, r.Status, r.Answer)
	require.Contains(t, r.Answer, "orders for at least 200ms")
	r = low(newRun(table("a", insights.StopsAll, 5.95, 6.08), table("b", insights.StopsAll, 6.08, 6.21)).ask(0, 15, until(5.95, 6.21), 200))
	require.Equal(t, Failed, r.Status, r.Answer)
	require.Contains(t, r.Answer, "/orders stood still for ")
	require.Equal(t, Passed, low(newRun().ask(0, 15, quick, 200)).Status)

	// So low that every lock is too close to it. Without a lock that says nothing.
	low = func(r *run) Result { r.Limit = 100 * time.Millisecond; return r.result() }
	r = low(newRun().ask(0, 15, quick, 200))
	require.Equal(t, Passed, r.Status, r.Answer)
	r = low(newRun(table("orders", insights.StopsAll, 6, 6)).ask(0, 15, quick, 200))
	require.Equal(t, NoResult, r.Status, r.Answer)
	// Unless a lock over the limit had room between two looks.
	blind := newRun().ask(0, 15, quick, 200)
	blind.Locks.Widest = 120 * time.Millisecond
	r = low(blind)
	require.Equal(t, NoResult, r.Status, r.Answer)
	require.Contains(t, r.Answer, "nobody saw it")
}

// The looks at the locks see less than the truth, so a closed table can have been over the
// limit when it was seen just under it.
func TestATableJustUnderTheLimitIsNotAPass(t *testing.T) {
	r := newRun(table("orders", insights.StopsAll, 6, 7.93)).ask(0, 15, quick, 200).result()
	require.Equal(t, NoResult, r.Status, r.Answer)
	require.Contains(t, r.Answer, "It could have been longer than the limit")
}

// One answer is enough, also one from the time when the table was closed.
func TestAnotherContentIsNotAPass(t *testing.T) {
	was := func(a *Answer) { a.Size, a.Type = 3400, "text/html" }
	for name, c := range map[string]struct {
		now  func(*Answer)
		want Status
	}{
		"an error page":     {func(a *Answer) { a.Size = 29 }, NoResult},
		"an error as JSON":  {func(a *Answer) { a.Size, a.Type = 3300, "application/json" }, NoResult},
		"a long stack":      {func(a *Answer) { a.Size = 90000 }, NoResult},
		"nothing":           {func(a *Answer) { a.Size, a.Type = 0, "" }, NoResult},
		"one order is gone": {func(a *Answer) { a.Size = 3100 }, Passed},
		"only for a moment": {func(a *Answer) {
			if a.Sent.Before(at(8)) {
				a.Size = 29
			}
		}, NoResult},
		"some of them": {func(a *Answer) {
			if a.Sent.UnixMilli()/300%5 < 2 {
				a.Size = 29
			}
		}, NoResult},
		"slow as well": {func(a *Answer) { a.Size, a.Done = 29, a.Done.Add(time.Second) }, NoResult},
	} {
		t.Run(name, func(t *testing.T) {
			run := newRun().ask(0, 15, quick, 200)
			for i := range run.Answers {
				a := &run.Answers[i]
				if was(a); a.Sent.After(at(7)) {
					c.now(a)
				}
			}
			r := run.result()
			require.Equal(t, c.want, r.Status, r.Answer)
			if c.want == NoResult {
				require.Contains(t, r.Answer, "with another content than before")
			}
		})
	}
	// The table is closed for less than the limit, and the page gives up on it at once.
	run := newRun(table("orders", insights.StopsAll, 6, 7.5)).ask(0, 15, quick, 200)
	for i := range run.Answers {
		a := &run.Answers[i]
		if was(a); a.Sent.After(at(6)) && a.Sent.Before(at(7.5)) {
			a.Size, a.Done = 29, a.Sent.Add(250*time.Millisecond)
		}
	}
	r := run.result()
	require.Equal(t, NoResult, r.Status, r.Answer)
	require.Contains(t, r.Answer, "29 bytes of text/html and not 3400 bytes of text/html")
}

func TestTheHeadlineNamesTheTableOfTheMigration(t *testing.T) {
	r := newRun(table("sessions", insights.StopsAll, 5, 9.9), table("orders", insights.StopsAll, 6, 8.5)).ask(0, 15, quick, 200)
	r.Before.Waits = []insights.Wait{table("sessions", insights.StopsAll, 1, 1.4)}
	got := r.result()
	require.Equal(t, Failed, got.Status, got.Answer)
	require.Contains(t, got.Answer, "orders for at least 2.5s")
	require.NotContains(t, got.Answer, "sessions")
}

func TestATableOfWhichNobodyKnowsWhoClosedIt(t *testing.T) {
	r := newRun().ask(0, 15, quick, 200)
	r.Locks.Others = []insights.Wait{table("jobs", insights.StopsAll, 6, 9)}
	got := r.result()
	require.Equal(t, NoResult, got.Status, got.Answer)
	require.Contains(t, got.Answer, "jobs was closed for 3.0 seconds, and nobody can tell if the migration did it or the application")
	require.Empty(t, got.Tables)
	r.Locks.Others = []insights.Wait{table("jobs", insights.StopsAll, 6, 7)}
	require.Equal(t, Passed, r.result().Status)
}

func TestAPageThatTookLongerIsInTheFirstLine(t *testing.T) {
	r := newRun().ask(0, 7, quick, 200).ask(7, 15, func(float64) float64 { return 1.9 }, 200).result()
	require.Equal(t, Passed, r.Status, r.Answer)
	require.Empty(t, r.Kept)
	require.Contains(t, r.Answer, "/orders: it takes 1.9 seconds since the migration, and usually took 20 milliseconds before.")

	// Also when something else is the answer.
	both := newRun().ask(0, 7, quick, 200).ask(7, 15, func(float64) float64 { return 1.9 }, 200)
	both.Locks.CutOff = true
	r = both.result()
	require.Equal(t, NoResult, r.Status, r.Answer)
	require.Contains(t, r.Answer, "/orders: it takes 1.9 seconds")

	r = newRun().ask(0, 6, quick, 200).ask(6, 6.1, func(float64) float64 { return 1.5 }, 200).ask(6.3, 15, quick, 200).result()
	require.Equal(t, Passed, r.Status, r.Answer)
	require.Contains(t, r.Answer, "/orders: one answer took 1.5 seconds longer than usual, and no closed table explains it.")

	// It does that without the migration too.
	r = newRun().ask(0, 0.1, func(float64) float64 { return 1.5 }, 200).ask(0.3, 6, quick, 200).
		ask(6, 6.1, func(float64) float64 { return 1.5 }, 200).ask(6.3, 15, quick, 200).result()
	require.Equal(t, "1 page still answered while the migration ran.", r.Answer)
}

// Visitors can read a table that is only closed for changes.
func TestALockThatStopsOnlyWritesIsNotBlamedForAPageThatReads(t *testing.T) {
	failed := func(name string) *run {
		return newRun(table(name, insights.StopsWrites, 6, 7)).ask(0, 6, quick, 200).
			ask(6, 6.1, func(float64) float64 { return 0.6 }, 500).ask(6.3, 15, quick, 200)
	}
	r := failed("orders").result()
	require.Equal(t, NoResult, r.Status, r.Answer)
	require.Empty(t, r.Failed)
	require.Contains(t, r.Answer, "1 request failed, and no closed table explains it")

	slow := newRun(table("orders", insights.StopsWrites, 6, 7)).ask(0, 6, quick, 200).
		ask(6, 6.1, func(float64) float64 { return 1.1 }, 200).ask(6.3, 15, quick, 200).result()
	require.Empty(t, slow.Stalled)
	require.NotContains(t, slow.Answer, "while orders was closed.")

	// The last part of such a lock can stop the readers too.
	w := table("orders", insights.StopsWrites, 5.5, 7.2)
	w.AllMS, w.UnreadFrom, w.UnreadTo = 700, at(6.5), at(7.2)
	r = newRun(w).ask(0, 15, until(6.5, 7.2), 200).result()
	require.Equal(t, Passed, r.Status, r.Answer)
	require.Contains(t, r.Answer, "while orders was closed.")

	doubt := newRun(table("orders", insights.StopsWrites, 6, 9)).ask(0, 15, quick, 200)
	doubt.Before.Waits = []insights.Wait{table("orders", insights.StopsWrites, 1, 2)}
	require.Contains(t, doubt.result().Answer, "orders was closed for changes for 3.0 seconds")
}

func TestMostRequestsThatFailForGoodFail(t *testing.T) {
	every := func(good int) *run {
		r := newRun().ask(0, 7, quick, 200)
		for i, s := 0, 7.0; s < 15; i, s = i+1, s+0.3 {
			r.ask(s, s+0.1, quick, map[bool]int{true: 200, false: 500}[i%3 < good])
		}
		return r
	}
	r := every(1).result()
	require.Equal(t, Failed, r.Status, r.Answer)
	require.Contains(t, r.Answer, "requests failed after it: it answered 500")
	require.Equal(t, NoResult, every(2).result().Status, "one of three is not most of them")
	// It recovered.
	r = newRun().ask(0, 10, quick, 200).ask(10.2, 13, quick, 500).ask(13.2, 15, quick, 200).result()
	require.Equal(t, NoResult, r.Status, r.Answer)
}

func TestOnlyAMigrationThatTakesSomethingAwayGetsThatAdvice(t *testing.T) {
	for _, removes := range []bool{true, false} {
		r := newRun().ask(0, 7, quick, 200).ask(7, 15, quick, 500)
		r.Locks.Removes = removes
		require.Equal(t, removes, r.result().Removed)
	}
}

func TestAMigrationThatStopsIsTheAnswer(t *testing.T) {
	r := newRun(table("orders", insights.StopsAll, 6, 9)).ask(0, 10, until(6, 9), 200)
	r.Stopped = true
	got := Judge(r.Measured)
	got.Migration = "0002_a.sql statement 1 failed with SQLSTATE 23502."
	got.Decide()
	require.Equal(t, Failed, got.Status)
	require.Contains(t, got.Answer, "The migration did not finish: 0002_a.sql statement 1 failed with SQLSTATE 23502.")
	require.Contains(t, got.Answer, "Until then visitors had to wait.")
}
