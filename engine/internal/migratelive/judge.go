package migratelive

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

const (
	// chance is up to when a request is as slow by chance. A lower limit comes first: see
	// noticeable.
	chance = 250 * time.Millisecond
	// enough is how many answers it takes before and after to call something usual.
	enough = 3
)

// Status is the answer of a run.
type Status string

const (
	Passed   Status = "passed"
	Failed   Status = "failed"
	NoResult Status = "no_result"
	// Nothing is a change that brings no migration.
	Nothing Status = "nothing_to_measure"
)

// Page is one page and what happened to it.
type Page struct {
	Path string `json:"path"`
	// Status is what it answers: before the migration, or wrongly afterwards.
	Status int `json:"status,omitempty"`
	// UsualMS is the middle of its times before the migration, and SlowestMS the slowest
	// answer from then on.
	UsualMS   float64 `json:"usual_ms,omitempty"`
	SlowestMS float64 `json:"slowest_ms,omitempty"`
	// HeldMS is how much longer than usual somebody waited, most of it while a table was
	// closed. Held is how many requests did. AtLeast says that this one was given up.
	HeldMS  float64 `json:"held_ms,omitempty"`
	Held    int     `json:"held,omitempty"`
	AtLeast bool    `json:"at_least,omitempty"`
	// Asked is how many requests were sent, and While the tables that were closed then.
	Asked int      `json:"asked,omitempty"`
	While []string `json:"while,omitempty"`
	// Why says what went wrong, or why nobody can tell.
	Why string `json:"why,omitempty"`
}

// Table is a table that others had to wait for.
type Table struct {
	Table string  `json:"table"`
	Stops string  `json:"stops"`
	MS    float64 `json:"ms"`
	// HeldMS is without the time in which the migration waited for its own turn.
	HeldMS float64 `json:"held_ms"`
	Title  string  `json:"title"`
	Detail string  `json:"detail,omitempty"`
	Fix    string  `json:"fix,omitempty"`
	// TooLong says that the migration closed it for longer than the limit.
	TooLong bool `json:"too_long,omitempty"`
}

// Measured is everything a run saw.
type Measured struct {
	Pages   []string
	Answers []Answer
	// From and To are when the migration began and ended.
	From, To time.Time
	// Locks is what the migration closed, and Before what was closed without it.
	Locks, Before insights.Watched
	// Limit is from how long on a wait fails.
	Limit time.Duration
	// Stopped says that the migration did not get to its end.
	Stopped bool
}

// Result is the answer of a run.
type Result struct {
	Status Status `json:"status"`
	// Answer is the first line and the last one.
	Answer string `json:"answer"`
	// Reasons are why there is no result, or what else could not be told.
	Reasons []string `json:"reasons,omitempty"`
	// Migration is what stopped the migration, when it was the migration's fault.
	Migration string `json:"migration_error,omitempty"`

	Failed  []Page `json:"failed,omitempty"`
	Stalled []Page `json:"stalled,omitempty"`
	// Slower are pages that took longer without a closed table, and not too long. One can
	// also be in Stalled.
	Slower  []Page  `json:"slower,omitempty"`
	Kept    []Page  `json:"still_answered,omitempty"`
	Unknown []Page  `json:"not_known,omitempty"`
	Tables  []Table `json:"tables,omitempty"`

	LimitMS     float64 `json:"limit_ms,omitempty"`
	MigrationMS float64 `json:"migration_ms,omitempty"`
	Requests    int     `json:"requests,omitempty"`
	// Release is the version that ran, Copy the database copy, and Applied the files that
	// were applied.
	Release string   `json:"release,omitempty"`
	Copy    string   `json:"copy,omitempty"`
	Applied []string `json:"applied,omitempty"`
	// Removed says that a page fails for good, and that the migration drops or renames a
	// table or a column.
	Removed bool `json:"removed,omitempty"`
}

// closed is a time in which others had to wait for a table.
type closed struct {
	table string
	// reads says that nobody could read it either.
	reads    bool
	from, to time.Time
}

func (c closed) length() time.Duration { return c.to.Sub(c.from) }

func (c closed) String() string { return c.table + " was closed" + forChanges(!c.reads) }

func forChanges(only bool) string {
	if only {
		return " for changes"
	}
	return ""
}

// noticeable is from when on a delay is told as one.
func (m Measured) noticeable() time.Duration { return min(chance, m.Limit) }

func (m Measured) over(d float64) bool { return d >= ms(m.Limit) }

// Rename gives pages the names that may be printed.
func (m *Measured) Rename(names map[string]string) {
	for i, p := range m.Pages {
		m.Pages[i] = shown(names, p)
	}
	for i := range m.Answers {
		m.Answers[i].Page = shown(names, m.Answers[i].Page)
	}
}

// Judge turns what was seen into pages and tables. Decide then gives the answer.
func Judge(m Measured) Result {
	r := Result{LimitMS: ms(m.Limit), MigrationMS: ms(m.To.Sub(m.From)), Requests: len(m.Answers)}
	doubt := func(format string, args ...any) { r.Reasons = append(r.Reasons, fmt.Sprintf(format, args...)) }

	var closures []closed
	longest, seen := 0.0, false
	for _, w := range m.Locks.Waits {
		t := Table{Table: w.Table, Stops: string(w.Stops), MS: w.MS, HeldMS: w.HeldMS}
		early := slices.ContainsFunc(m.Before.Waits, func(b insights.Wait) bool {
			return b.Table == w.Table && b.Stops != insights.StopsRows && b.MS > 0
		})
		if w.Stops != insights.StopsRows && !early {
			from, to := w.Between()
			closures = append(closures, closed{w.Table, w.Stops == insights.StopsAll, from, to})
			if w.AllMS > 0 {
				closures = append(closures, closed{w.Table, true, w.UnreadFrom, w.UnreadTo})
			}
			longest, seen = max(longest, w.MS), true
		}
		if w.MS < ms(m.noticeable()) {
			continue // the page times show it if somebody noticed all the same
		}
		t.Title, t.Detail, t.Fix = w.Title(), w.Detail(), w.Fix
		changes := forChanges(w.Stops == insights.StopsWrites)
		switch {
		case !m.over(w.MS):
		case w.Stops == insights.StopsRows:
			doubt("Rows of %s were locked for %s, and nobody can tell if a page of this run changes them.", w.Table, Long(w.MS))
		case early:
			doubt("%s was closed%s for %s. It was also closed before the migration began, so the migration may not be the cause.", w.Table, changes, Long(w.MS))
		case !m.over(w.HeldMS):
			doubt("The migration waited for %s of the %s in which %s was closed%s. What it waited for was not part of it.",
				Long(w.QueuedMS), Long(w.MS), w.Table, changes)
		default:
			r.Status, t.TooLong = Failed, true
		}
		r.Tables = append(r.Tables, t)
	}
	for _, w := range m.Locks.Others {
		if w.Stops == insights.StopsRows {
			continue
		}
		if longest, seen = max(longest, w.MS), true; m.over(w.MS) {
			doubt("%s was closed%s for %s, and nobody can tell if the migration did it or the application.",
				w.Table, forChanges(w.Stops == insights.StopsWrites), Long(w.MS))
		}
	}

	switch widest := ms(m.Locks.Widest); {
	case m.Locks.Waits == nil:
		doubt("The locks of the database could not be read, so nobody knows which tables were closed.")
	case m.Locks.CutOff:
		doubt("The connection that looks at the locks broke, so a table could have been closed unseen.")
	case !seen && m.over(widest):
		doubt("Up to %s lay between two looks at the locks. A table could have been closed for longer than the limit and nobody saw it.", Long(widest))
	case seen && r.Status != Failed && !m.over(longest) && m.over(longest+2*widest):
		// Both ends of a lock can lie in a time without a look.
		doubt("The longest time in which a table was seen closed is %s, and up to %s lay between two looks at the locks. It could have been longer than the limit.",
			Long(longest), Long(widest))
	}

	for _, path := range m.Pages {
		m.page(&r, path, closures)
	}
	slices.SortStableFunc(r.Stalled, func(a, b Page) int { return cmp.Compare(b.HeldMS, a.HeldMS) })
	return r
}

// page puts one page where it belongs.
func (m Measured) page(r *Result, path string, closures []closed) {
	var before, rest, after []Answer
	for _, a := range m.Answers {
		switch {
		case a.Page != path:
		case a.Done.Before(m.From):
			before = append(before, a)
		default:
			rest = append(rest, a)
			if a.Sent.After(m.To) {
				after = append(after, a)
			}
		}
	}
	for _, all := range [][]Answer{before, rest, after} {
		slices.SortFunc(all, func(a, b Answer) int { return a.Sent.Compare(b.Sent) })
	}
	p := Page{Path: path, Asked: len(before) + len(rest)}
	unknown := func(p Page, format string, args ...any) {
		p.Why = fmt.Sprintf(format, args...)
		r.Unknown = append(r.Unknown, p)
	}
	// Something happened, and nobody can say that it was the migration or that it was not.
	open := func(p Page, format string, args ...any) {
		unknown(p, format, args...)
		r.Reasons = append(r.Reasons, p.Path+": "+r.Unknown[len(r.Unknown)-1].Why+".")
	}

	// What it was like without the migration.
	if len(before) < enough {
		unknown(p, "it answered only %d times before the migration", len(before))
		return
	}
	p.Status = before[0].Status
	for _, a := range before {
		if a.Status != p.Status || a.Status/100 != 2 {
			unknown(p, "it already failed before the migration: %s", said(a))
			return
		}
	}
	// The usual time and not the slowest one. One slow answer would excuse every later wait.
	p.UsualMS = usual(before)
	seldom := 0.0
	for _, a := range before {
		seldom = max(seldom, ms(a.took())-p.UsualMS)
	}

	var reading []closed // a page that only reads does not wait for the others
	for _, c := range closures {
		if c.reads {
			reading = append(reading, c)
		}
	}
	noticeable := ms(m.noticeable())
	var wrong []Answer
	stray, blamed := 0.0, 0
	for _, a := range rest {
		took, during := ms(a.took()), ms(overlap(a, reading))
		extra := took - p.UsualMS
		p.SlowestMS = max(p.SlowestMS, took)
		switch {
		case extra < noticeable:
		case during*2 < extra:
			stray = max(stray, extra)
		default:
			// All of it counts. After the closed table comes the queue behind it.
			p.Held++
			if extra > p.HeldMS {
				p.HeldMS, p.AtLeast = extra, a.Late
			}
			p.While = whileClosed(p.While, a, reading, noticeable)
		}
		if a.Status != p.Status {
			wrong = append(wrong, a)
			if a.Status != 429 && during >= noticeable {
				blamed++
			}
		}
	}

	// What it is like for good. The first answers can still stand in the queue.
	tail := after[min(len(after)/2, max(0, len(after)-enough)):]
	known := len(after) >= enough
	fails := func(a Answer) bool { return a.Status != p.Status }
	bad := only(tail, fails)
	stays := known && (most(bad, tail) || len(only(after[len(after)-enough:], fails)) == enough)
	// One is enough. It can be the error that a page shows while a table is closed.
	other := only(rest, func(a Answer) bool { return !fails(a) && another(a, before) })
	slower := 0.0
	if known {
		slower = usual(tail)
	}

	limited := slices.ContainsFunc(wrong, func(a Answer) bool { return a.Status == 429 })
	onlyLate := !slices.ContainsFunc(wrong, func(a Answer) bool { return !a.Late })
	switch {
	case stays && !limited && !slices.ContainsFunc(bad, func(a Answer) bool { return a.Status == 0 }):
		if n := len(only(after, fails)); n < len(after) {
			p.Why = fmt.Sprintf("it answered %d before the migration, and %d of %d requests failed after it: %s", p.Status, n, len(after), said(bad[0]))
		} else {
			p.Why = fmt.Sprintf("it answered %d before the migration, and still answers %d after it", p.Status, bad[0].Status)
		}
		p.Status = bad[0].Status
		r.Failed, r.Removed = append(r.Failed, p), r.Removed || m.Locks.Removes
	case len(wrong) > 0 && blamed == len(wrong) && !onlyLate:
		var names []string
		for _, a := range wrong {
			names = whileClosed(names, a, reading, noticeable)
		}
		p.Status = wrong[0].Status
		p.Why = fmt.Sprintf("%s failed while %s closed: %s", count(len(wrong), "request"), were(names), said(wrong[0]))
		r.Failed = append(r.Failed, p)
	case m.over(p.HeldMS), len(wrong) > 0 && blamed == len(wrong):
		r.Stalled = append(r.Stalled, p) // proven, whatever else happened
	case limited:
		open(p, "it answered 429, because the application limits how often somebody may ask")
	case stays:
		open(p, "it stopped answering, and did not come back after the migration")
	case len(wrong) > 0:
		open(p, "%s failed, and no closed table explains it: %s", count(len(wrong), "request"), said(wrong[0]))
	case m.over(stray):
		open(p, "one answer took %s longer than usual, and no closed table explains it", Long(stray))
	case len(other) > 0:
		open(p, "it still answered %d, but %d of %d times with another content than before: %s and not %s. That can be an error page",
			p.Status, len(other), len(rest), content(other[0]), content(before[0]))
	case m.over(p.UsualMS):
		unknown(p, "it already took %s before the migration", Long(p.UsualMS))
	case !m.Stopped && !known:
		open(p, "it answered only %d times after the migration", len(after))
	default:
		switch {
		case slower-p.UsualMS >= noticeable:
			p.Why = fmt.Sprintf("it takes %s since the migration, and usually took %s before", Long(slower), Long(p.UsualMS))
		case stray > seldom:
			p.Why = fmt.Sprintf("one answer took %s longer than usual, and no closed table explains it", Long(stray))
		}
		if p.HeldMS > 0 {
			r.Stalled = append(r.Stalled, p)
		}
		if p.Why != "" {
			r.Slower = append(r.Slower, p)
		}
		if p.HeldMS > 0 || p.Why != "" {
			return
		}
		if c := unasked(rest, closures, m.noticeable()); c != nil {
			unknown(p, "nobody asked for it while %s", c)
			return
		}
		r.Kept = append(r.Kept, p)
	}
}

// usual is the middle of the times.
func usual(all []Answer) float64 {
	times := make([]float64, len(all))
	for i, a := range all {
		times[i] = ms(a.took())
	}
	slices.Sort(times)
	return times[len(times)/2]
}

func only(all []Answer, is func(Answer) bool) (out []Answer) {
	for _, a := range all {
		if is(a) {
			out = append(out, a)
		}
	}
	return out
}

func most(some, all []Answer) bool { return 2*len(some) > len(all) }

// another reports whether an answer is of a type that did not come before, or less than half
// or more than twice as long as any that did.
func another(a Answer, before []Answer) bool {
	small, big, known := before[0].Size, before[0].Size, false
	for _, b := range before {
		small, big, known = min(small, b.Size), max(big, b.Size), known || b.Type == a.Type
	}
	return !known || a.Size*2 < small || a.Size > big*2
}

// content is what an answer was like, without anything that stood in it.
func content(a Answer) string {
	kind := "no type"
	if slices.Contains([]string{"text/html", "text/plain", "application/json"}, a.Type) {
		kind = a.Type
	} else if a.Type != "" {
		kind = "another type"
	}
	return fmt.Sprintf("%d bytes of %s", a.Size, kind)
}

// whileClosed adds the tables that were closed for a part of the answer's time worth a word.
func whileClosed(names []string, a Answer, closures []closed, noticeable float64) []string {
	for _, c := range closures {
		same := slices.DeleteFunc(slices.Clone(closures), func(o closed) bool { return o.table != c.table })
		if !slices.Contains(names, c.table) && ms(overlap(a, same)) >= noticeable {
			names = append(names, c.table)
		}
	}
	return names
}

// unasked is a closed table without a request for the page early enough to notice.
func unasked(answers []Answer, closures []closed, noticeable time.Duration) *closed {
	for _, c := range closures {
		if c.length() >= noticeable && !slices.ContainsFunc(answers, func(a Answer) bool {
			return !a.Sent.Before(c.from) && c.to.Sub(a.Sent) >= noticeable
		}) {
			return &c
		}
	}
	return nil
}

// overlap is how much of an answer's time some table was closed.
func overlap(a Answer, closures []closed) time.Duration {
	all := slices.Clone(closures)
	slices.SortFunc(all, func(a, b closed) int { return a.from.Compare(b.from) })
	var sum time.Duration
	at := a.Sent
	for _, c := range all {
		from, to := c.from, c.to
		if from.Before(at) {
			from = at
		}
		if to.After(a.Done) {
			to = a.Done
		}
		if to.After(from) {
			sum += to.Sub(from)
			at = to
		}
	}
	return sum
}

// Decide gives the answer. A proven fault comes before anything that is not known, and
// only a run without either has passed.
func (r *Result) Decide() {
	r.decide()
	if len(r.Slower) > 0 && r.Migration == "" {
		r.Answer += " " + r.Slower[0].Path + ": " + r.Slower[0].Why + "."
		if n := len(r.Slower) - 1; n > 0 {
			r.Answer += fmt.Sprintf(" %s took longer too.", count(n, "more page"))
		}
	}
}

func (r *Result) decide() {
	limit := Long(r.LimitMS)
	pages := len(r.Kept) + len(r.Stalled) + len(r.Slower)
	long := 0
	for _, p := range r.Stalled {
		if p.HeldMS >= r.LimitMS {
			long++
		}
	}
	switch {
	case r.Migration != "":
		r.Status = Failed
		r.Answer = "The migration did not finish: " + strings.TrimSuffix(r.Migration, ".") + "."
		if long > 0 {
			r.Answer += " Until then visitors had to wait. " + r.worst()
		}
		return
	case len(r.Failed) > 0:
		p := r.Failed[0]
		r.Status = Failed
		r.Answer = "Visitors get errors. " + p.Path + ": " + p.Why + "."
		if n := len(r.Failed) - 1; n > 0 {
			r.Answer += fmt.Sprintf(" The same goes for %s.", count(n, "more page"))
		}
		if long > 0 {
			r.Answer += " " + r.worst()
		}
		return
	case long > 0:
		r.Status = Failed
		r.Answer = "Visitors have to wait. " + r.worst() + " The limit is " + limit + "."
		return
	case r.Status == Failed:
		// No page that was asked needs the table, or it only could not be written to.
		r.Answer = r.closedLongest() + " The limit is " + limit + "."
		if pages > 0 {
			r.Answer += " The pages in this run did not have to wait that long, but others may."
		}
		return
	case r.Status == Nothing:
		return
	}
	if pages == 0 && len(r.Reasons) == 0 {
		r.Reasons = append(r.Reasons, "No page could be judged.")
	}
	if len(r.Reasons) > 0 {
		r.Status = NoResult
		r.Answer = r.Reasons[0]
		if n := len(r.Reasons) - 1; n > 0 {
			r.Answer += fmt.Sprintf(" There %s below.", map[bool]string{true: "is one more reason", false: fmt.Sprintf("are %d more reasons", n)}[n == 1])
		}
		return
	}
	r.Status = Passed
	r.Answer = "No page stood still for too long while the migration ran."
	if len(r.Kept) > 0 {
		r.Answer = count(len(r.Kept), "page") + " still answered while the migration ran."
	}
	if len(r.Stalled) > 0 {
		r.Answer += " " + r.worst() + " That is under the limit of " + limit + "."
	}
	if n := len(r.Unknown); n > 0 {
		r.Answer += fmt.Sprintf(" %s could not be judged.", count(n, "more page"))
	}
}

// worst is the sentence about the page that was held up the longest.
func (r *Result) worst() string {
	p := r.Stalled[0]
	least := ""
	if p.AtLeast {
		least = "at least "
	}
	out := fmt.Sprintf("%s stood still for %s%s", p.Path, least, Long(p.HeldMS))
	if len(p.While) > 0 {
		out += " while " + were(p.While) + " closed"
	}
	if n := len(r.Stalled) - 1; n > 0 {
		out += fmt.Sprintf(", and %s waited too", count(n, "more page"))
	}
	return out + "."
}

// closedLongest is the sentence about the table that the migration closed for too long.
func (r *Result) closedLongest() string {
	all := slices.DeleteFunc(slices.Clone(r.Tables), func(t Table) bool { return !t.TooLong })
	return slices.MaxFunc(all, func(a, b Table) int { return cmp.Compare(a.HeldMS, b.HeldMS) }).Title
}

func were(names []string) string {
	return list(names) + " " + map[bool]string{true: "was", false: "were"}[len(names) == 1]
}

func said(a Answer) string {
	switch {
	case a.Late:
		return "no answer within " + Long(ms(GiveUp))
	case a.Status == 0:
		return "the connection was closed without an answer"
	}
	return fmt.Sprintf("it answered %d", a.Status)
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func list(names []string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// Long is a time as a person says it.
func Long(ms float64) string {
	switch {
	case ms > 0 && ms < 1:
		return "less than 1 millisecond"
	case ms < 1000:
		return fmt.Sprintf("%.0f milliseconds", ms)
	case ms < 60000:
		return fmt.Sprintf("%.1f seconds", ms/1000)
	}
	return fmt.Sprintf("%d minutes and %d seconds", int(ms)/60000, int(ms)%60000/1000)
}
