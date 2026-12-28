// Package servicehealth follows the services of an environment and says which
// ones crashed while it was in use.
//
// A worker can die and an API can log a panic while every page still answers,
// so nothing else in a run looks at either. This package only reads. It judges
// what the runtime says about how a service ended and what the service wrote.
package servicehealth

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The rules, which are also the names in a report.
const (
	RulePrefix      = "service."
	RuleCrashed     = RulePrefix + "crashed"
	RuleOutOfMemory = RulePrefix + "out_of_memory"
	RuleStopped     = RulePrefix + "stopped"
	RuleLogged      = RulePrefix + "logged_crash"
	// RuleNotChecked is a service nobody could look at.
	RuleNotChecked = RulePrefix + "not_checked"
)

const (
	// lookLimit bounds one look at all services together. Each log gets an equal
	// share of what is left of it, so a loud service cannot use up the time of the
	// ones after it.
	lookLimit = time.Minute
	// logLimit bounds one read of one log. A service that writes more than
	// this between two looks is read on from there at the next.
	logLimit = 256 << 20
	// tailLines is how much of a log is kept to find out why a service ended,
	// and shownLines how much of that an end is shown with.
	tailLines  = 40
	shownLines = 5
	// lineLimit is how much of one line is kept, after redaction.
	lineLimit = 2000
	// eventLimit is how many different logged crashes of one service are kept. Each is
	// counted however often it happens, so a crash loop is one.
	eventLimit = 200
	// near is how close to an end a logged crash has to be to be its cause.
	near = 2 * time.Second
)

var errEnough = errors.New("enough of this log was read")

// Part is a part of a run, by what the base environment gets of it.
type Part int

const (
	// Repeated is driven through on the base in the same way.
	Repeated Part = iota
	// Loaded is Repeated, with load running here and not on the base.
	Loaded
	// Alone is not driven through on the base at all.
	Alone
)

// Event is one way a service ended, or one crash it logged.
type Event struct {
	Service, Kind, Rule string
	ExitCode, Restarts  int
	// Count is how often it happened. A logged crash that ended the service is
	// counted by the end, so it can be left with none.
	Count int
	// Lines are the reason for an end and the last lines before it, or the line
	// that is the crash.
	Lines []string
	// Signature is what the base branch has to have too for this to be old.
	Signature string
	// After is how long the service had been running, the first time.
	After time.Duration
	Part  Part
	// Withheld is why Lines were taken away, when they were.
	Withheld string
	// Unexplained is an end whose log could not be read. It is compared with the
	// base by its rule and exit code, because its reason is not known.
	Unexplained bool
}

// Reading is what became of the services.
type Reading struct {
	Events []Event
	// Unread is each thing nobody could look at.
	Unread []Unread
	// Watched is the time from the first look to the last one that worked.
	Watched time.Duration
	// Services are the ones that were there.
	Services map[string]bool
	// DroveLess is why a base was not put through what the change was, when it
	// was not. The caller knows it, not the watcher.
	DroveLess string
	// Settings is why a base would have run with other settings than it did, or
	// nothing. It got those of the change, so a crash there can come from them. The
	// caller knows this one too.
	Settings string
	// Published are the services that ran the image of the change on the base as well.
	Published []string
}

// Unread is one thing nobody could look at, and why.
type Unread struct {
	Service, What, Why string
	// InPart is a log that was read, but not all of it.
	InPart bool
	// Foreign says that Why is the message of a runtime, and not in our words.
	Foreign bool
}

// Watcher follows the services of one environment. It is not safe for use by
// two goroutines.
type Watcher struct {
	src    provider.ServiceWatcher
	envID  string
	now    func() time.Time
	clean  func(string) string
	begun  time.Time
	limit  int
	within time.Duration
	// ours is whether this look ends by within, and not by the run's own time.
	ours bool
	// reads is how many logs are still to be read in this look.
	reads  int
	tracks map[string]*track
	unread map[unreadKey]bool
	// most is how many copies of each service have run at once.
	most    map[string]int
	running map[string]int
	seen    Reading
	index   map[eventKey]int
	kinds   map[string]int
}

type unreadKey struct {
	service string
	inPart  bool
}

type eventKey struct {
	service, rule, signature string
	part                     Part
}

// track is what is already known about one copy of a service.
type track struct {
	service  string
	alive    bool
	ended    time.Time
	restarts int
	read     provider.LogPosition
	tail     []string
	lines    *redact.Lines
	scan     scanner
	// recent are the crashes it logged a moment ago, which an end may explain.
	recent []logged
	// last is the event of its last end, or -1.
	last int
	// killed is an end from outside. It counts only if the service stays away.
	killed *Event
	// unflagged is that end for as long as the runtime has not blamed memory. Docker
	// can say so up to a second after it says that the service has ended.
	unflagged *Event
}

type logged struct {
	at    time.Time
	event int
	line  string
}

// Watch prepares a watcher. Nothing is read before the first Look. Every line is
// cleaned by clean before it is cut and before any of it is kept.
func Watch(src provider.ServiceWatcher, envID string, now func() time.Time, clean func(string) string) *Watcher {
	return &Watcher{
		src: src, envID: envID, now: now, clean: clean, limit: logLimit, within: lookLimit,
		tracks: map[string]*track{}, unread: map[unreadKey]bool{}, most: map[string]int{},
		running: map[string]int{}, index: map[eventKey]int{}, kinds: map[string]int{},
	}
}

// Reading is everything seen so far. A service that was killed from outside and
// has as many copies running as before was replaced, and is left out.
func (w *Watcher) Reading() Reading {
	out := w.seen
	out.Events = append([]Event(nil), w.seen.Events...)
	out.Unread = append([]Unread(nil), w.seen.Unread...)
	out.Services = map[string]bool{}
	away := map[string]int{}
	for service, most := range w.most {
		away[service] = most - w.running[service]
		out.Services[service] = true
	}
	for _, id := range sortedKeys(w.tracks) {
		if t := w.tracks[id]; t.killed != nil && !t.alive && away[t.service] > 0 {
			away[t.service]--
			out.Events = append(out.Events, *t.killed)
		}
	}
	return out
}

// Look reads what happened since the last look, in the part of the run that has
// just gone by.
//
// The first look marks the start. What a service wrote and how often it was
// started again while the environment came up is not judged, but a service that
// has already ended is.
func (w *Watcher) Look(ctx context.Context, part Part) {
	// Whose time it is that ends this look is decided here, for every log in it. Both
	// can run out at the same moment, and a share of what is left can be short because
	// the run is, so a context that has ended cannot tell. At a tie it is the run's.
	end := time.Now().Add(w.within)
	until, limited := ctx.Deadline()
	w.ours = !limited || until.After(end)
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	at := w.now()
	instances, err := w.src.ServiceInstances(ctx, w.envID)
	if err != nil {
		w.failed(ctx, "", "Nobody could see whether a service crashed", err)
		return
	}
	first := w.begun.IsZero()
	if first {
		w.begun = at
	}
	listed := map[string]bool{}
	w.running = map[string]int{}
	w.reads = len(instances)
	for _, in := range instances {
		listed[in.ID] = true
		if in.Running {
			w.running[in.Service]++
		}
		if first {
			// One that has ended by now was meant to run as well.
			w.most[in.Service]++
		}
		w.follow(ctx, in, first, part)
	}
	for service, n := range w.running {
		w.most[service] = max(w.most[service], n)
	}
	for id, t := range w.tracks {
		if !listed[id] && t.alive {
			t.alive = false
			w.missed(t.service, "A copy of the "+t.service+" service was removed or replaced, so nobody knows how it ended",
				"it was running at one look and gone at the next")
		}
	}
	w.seen.Watched = at.Sub(w.begun)
}

func (w *Watcher) follow(ctx context.Context, in provider.ServiceInstance, first bool, part Part) {
	t, known := w.tracks[in.ID]
	if !known {
		t = &track{service: in.Service, lines: redact.NewLines(w.clean), last: -1}
		w.tracks[in.ID] = t
	}
	t.alive = in.Running
	if in.Running {
		t.killed = nil
	}
	again := in.Restarts - t.restarts
	ended := in.Ended != nil && !in.Ended.At.Equal(t.ended)
	t.restarts = in.Restarts
	if in.Ended != nil {
		t.ended = in.Ended.At
	}
	if first && in.Running {
		ended = false
	}

	if again > 0 && !ended && !first && t.last >= 0 {
		// The end was seen between it and the restart, and is counted once.
		w.seen.Events[t.last].Restarts += again
	}
	restarted := (ended || again > 0) && in.Running && !first
	if restarted {
		w.reads++
	}
	told := w.read(ctx, in, t, restarted || !in.Running, first, part)
	if ended {
		w.end(in, t, again, told, part)
	} else if e := t.unflagged; e != nil && !in.Running && in.Ended != nil && in.Ended.OutOfMemory {
		// Told again as what it was, in the part of the run that it ended in.
		t.killed = nil
		w.end(in, t, e.Restarts, !e.Unexplained, e.Part)
	}
	if restarted {
		t.scan, t.lines, t.tail = scanner{}, redact.NewLines(w.clean), nil
		w.read(ctx, in, t, false, first, part)
	}
}

// read goes on in the log from where the last look stopped. It answers false when
// the run it was asked for is one the runtime no longer has, and when the last
// lines of a run that ended were not reached: the reason is among those.
func (w *Watcher) read(
	ctx context.Context, in provider.ServiceInstance, t *track, ended, first bool, part Part,
) bool {
	share := w.within
	if until, ok := ctx.Deadline(); ok {
		share = time.Until(until) / time.Duration(max(1, w.reads))
	}
	w.reads--
	ctx, cancel := context.WithTimeout(ctx, share)
	defer cancel()
	size := 0
	var err error
	t.read, err = w.src.ServiceLog(ctx, w.envID, in, ended, t.read, func(at time.Time, raw string) error {
		size += len(raw)
		// Whether it is a crash is asked of the line as it was written. Only the
		// redacted text is kept, so a key that never ends hides no crash.
		text, lastWasKey := t.lines.Next(raw)
		text = cut(text, lineLimit)
		if lastWasKey && len(t.tail) > 0 {
			t.tail[len(t.tail)-1] = redact.KeyMarker
		}
		t.keep(text)
		if found, ok := t.scan.next(redact.Plain(raw), text); ok && !first {
			w.logged(in, t, found, at, part)
		}
		if size > w.limit {
			return errEnough
		}
		return nil
	})
	if first {
		t.scan = scanner{}
	}
	switch {
	case errors.Is(err, provider.ErrRunGone):
		return false
	case errors.Is(err, errEnough):
		w.missedPart(in.Service, "Not all of the log of the "+in.Service+" service was searched for crashes",
			fmt.Sprintf("it wrote more than %d MB between two looks", w.limit>>20))
		return !ended
	case err != nil && size > 0 && w.ours && errors.Is(ctx.Err(), context.DeadlineExceeded):
		w.missedPart(in.Service, "Not all of the log of the "+in.Service+" service was searched for crashes",
			fmt.Sprintf("one look at all services may take %s, and the time for this log ran out", w.within))
		return !ended
	case err != nil:
		w.failed(ctx, in.Service, "The log of the "+in.Service+" service could not be read, so nobody knows whether "+
			"it logged a crash", err)
		return false
	}
	return true
}

func (t *track) keep(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if n := len(t.tail); n > 0 && text == redact.KeyMarker && t.tail[n-1] == redact.KeyMarker {
		// A key is many lines, and one marker says it.
		return
	}
	t.tail = append(t.tail, text)
	if len(t.tail) > tailLines {
		t.tail = t.tail[1:]
	}
}

func (w *Watcher) logged(in provider.ServiceInstance, t *track, line string, at time.Time, part Part) {
	i := w.add(Event{
		Service: in.Service, Kind: in.Kind, Rule: RuleLogged, Lines: []string{line}, Signature: signature(line), Part: part,
	})
	if i < 0 {
		return
	}
	for len(t.recent) > 0 && (t.recent[0].at.Before(at.Add(-near)) || len(t.recent) >= shownLines) {
		t.recent = t.recent[1:]
	}
	t.recent = append(t.recent, logged{at: at, event: i, line: line})
}

// add counts an event, and keeps it when it is the first of its kind. It answers
// where it is, or -1 when there are too many kinds to keep.
func (w *Watcher) add(e Event) int {
	k := eventKey{e.Service, e.Rule, e.Signature, e.Part}
	if i, ok := w.index[k]; ok {
		w.seen.Events[i].Count++
		w.seen.Events[i].Restarts += e.Restarts
		return i
	}
	// Only what an application writes can be different without end.
	if e.Rule == RuleLogged && w.kinds[e.Service] >= eventLimit {
		w.missed(e.Service, "Not every crash of the "+e.Service+" service is listed",
			fmt.Sprintf("it had more than %d different ones", eventLimit))
		return -1
	}
	if e.Rule == RuleLogged {
		w.kinds[e.Service]++
	}
	e.Count = 1
	w.seen.Events = append(w.seen.Events, e)
	w.index[k] = len(w.seen.Events) - 1
	return w.index[k]
}

// end records how one run of a service ended, when that is worth telling.
func (w *Watcher) end(in provider.ServiceInstance, t *track, again int, told bool, part Part) {
	t.last, t.unflagged = -1, nil
	e := Event{
		Service: in.Service, Kind: in.Kind, ExitCode: in.Ended.ExitCode, Restarts: again, Count: 1,
		After: in.Ended.At.Sub(in.Ended.StartedAt), Part: part, Unexplained: !told,
	}
	why := reason(t.tail)
	switch code := in.Ended.ExitCode; {
	case in.Ended.OutOfMemory:
		e.Rule, why = RuleOutOfMemory, ""
	case code == 137 || code == 143:
		t.unflagged = &e
		// Something outside the service stopped it. That is nothing if it comes
		// back, and a service that is not there if it does not.
		if in.Kind != "cron" {
			e.Rule, e.Signature = RuleStopped, fmt.Sprintf("stopped %d", code)
			e.Lines = lastOf(t.tail, shownLines)
			t.killed = &e
		}
		return
	case code != 0:
		e.Rule = RuleCrashed
	case in.Kind == "cron":
		return
	default:
		e.Rule, why = RuleStopped, ""
	}
	if e.Rule != RuleStopped {
		for _, l := range t.recent {
			if l.at.Before(in.Ended.At.Add(-near)) || l.at.After(in.Ended.At.Add(near)) {
				continue
			}
			// The end tells it. The event stays, because the base may have to be
			// compared with a change that logs the same and lives.
			w.seen.Events[l.event].Count--
			if e.Rule == RuleCrashed {
				why = l.line
			}
		}
	}
	t.recent = nil
	if why != "" {
		e.Lines = append(e.Lines, why)
	}
	for _, l := range lastOf(t.tail, shownLines) {
		if l != why {
			e.Lines = append(e.Lines, l)
		}
	}
	e.Signature = fmt.Sprintf("%s %d %s", e.Rule, e.ExitCode, signature(why))
	if e.Unexplained {
		e.Signature = fmt.Sprintf("%s %d, reason not read", e.Rule, e.ExitCode)
	}
	t.last = w.add(e)
}

func lastOf(lines []string, n int) []string {
	return append([]string(nil), lines[max(0, len(lines)-n):]...)
}

func (w *Watcher) missed(service, what, why string) {
	w.note(Unread{Service: service, What: what, Why: why})
}

// failed is missed for an error. One that came because the time was over, the run's
// or ours, says so in words that quote nobody.
func (w *Watcher) failed(ctx context.Context, service, what string, err error) {
	if end := ctx.Err(); w.ours && errors.Is(end, context.DeadlineExceeded) {
		w.missed(service, what, fmt.Sprintf("one look at all services may take %s, and that time ran out", w.within))
		return
	} else if end != nil {
		w.missed(service, what, "the run ended while it was asked ("+end.Error()+")")
		return
	}
	w.note(Unread{Service: service, What: what, Why: err.Error(), Foreign: true})
}

func (w *Watcher) missedPart(service, what, why string) {
	w.note(Unread{Service: service, What: what, Why: why, InPart: true})
}

// note says each kind once for a service, so that a log read in part does not
// hide one that could not be read at all.
func (w *Watcher) note(u Unread) {
	k := unreadKey{u.Service, u.InPart}
	if !w.unread[k] {
		w.unread[k] = true
		u.Why = w.clean(u.Why)
		w.seen.Unread = append(w.seen.Unread, u)
	}
}

func sortedKeys(m map[string]*track) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
