// Package phasetime records where the time went during a command.
//
// af up, af test and af ci each do several things: start a database, build an
// image, run a test suite. A person waiting for a finished command wants to
// know which step took the time, not just that the whole command was slow.
// This package keeps a list of named phases, which may overlap in time, and
// renders them as a compact fixed width text table with no timestamps and no
// ANSI codes so the output is byte stable for the same input and can be
// compared in snapshot tests.
//
// Every instant comes from the Clock passed to New. Tests advance a fake
// clock instead of sleeping, so a phase that claims two seconds takes exactly
// two seconds in the test and no wall time at all.
//
// The recorder is safe for concurrent use: two phases may overlap. The emit
// callback is invoked without the recorder lock held, so emit may call Timings
// or Elapsed back without deadlocking.
package phasetime

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

// Timing is one finished phase.
type Timing struct {
	Phase   string  `json:"phase"`            // e.g. "database", "build", "start"
	Start   float64 `json:"start"`            // seconds from the recorder's creation to the phase starting
	Seconds float64 `json:"seconds"`          // how long the phase took
	Failed  bool    `json:"failed,omitempty"` // fn returned an error
	Detail  string  `json:"detail,omitempty"` // optional short note such as "3 built, 2 cached"
}

// Event is what the recorder reports as phases begin and end.
type Event struct {
	Kind    string // "started" or "finished"
	Phase   string
	Start   float64
	Seconds float64 // zero for "started"
	Failed  bool
	Detail  string
}

// Recorder keeps the finished phases of one command and reports each phase as
// it begins and ends.
type Recorder struct {
	clk     clock.Clock
	emit    func(Event)
	mu      sync.Mutex
	created time.Time
	timings []Timing
}

// New returns a recorder. emit may be nil. emit is called synchronously from
// the goroutine that starts or finishes the phase, never while the recorder's
// own lock is held, so emit may call back into the recorder.
func New(clk clock.Clock, emit func(Event)) *Recorder {
	return &Recorder{
		clk:     clk,
		emit:    emit,
		created: clk.Now(),
	}
}

// Run runs fn as phase name: emits started, runs fn, records the Timing,
// emits finished. Returns fn's error unchanged. If fn panics the phase is
// recorded as Failed and the panic is re-raised. Safe for concurrent use; two
// phases may overlap.
func (r *Recorder) Run(name string, fn func() error) error {
	return r.RunDetail(name, func() (string, error) { return "", fn() })
}

// RunDetail is like Run but fn also returns a Detail string that is stored on
// the timing, even when err is not nil.
func (r *Recorder) RunDetail(name string, fn func() (string, error)) error {
	// One look at the clock. With two, a machine that stood still in between moved
	// the start, and with it the end, later than they were.
	start := r.clk.Now()
	startSec := start.Sub(r.created).Seconds()

	if r.emit != nil {
		r.emit(Event{Kind: "started", Phase: name, Start: startSec})
	}

	var (
		detail     string
		err        error
		panicked   bool
		panicValue any
	)
	func() {
		defer func() {
			if v := recover(); v != nil {
				panicked = true
				panicValue = v
			}
		}()
		detail, err = fn()
	}()

	end := r.clk.Now()
	took := end.Sub(start).Seconds()
	failed := panicked || err != nil

	r.mu.Lock()
	r.timings = append(r.timings, Timing{
		Phase:   name,
		Start:   startSec,
		Seconds: took,
		Failed:  failed,
		Detail:  detail,
	})
	r.mu.Unlock()

	if r.emit != nil {
		r.emit(Event{
			Kind:    "finished",
			Phase:   name,
			Start:   startSec,
			Seconds: took,
			Failed:  failed,
			Detail:  detail,
		})
	}

	if panicked {
		panic(panicValue)
	}
	return err
}

// Timings returns a copy of the finished phases ordered by Start ascending,
// ties broken by Phase name ascending.
func (r *Recorder) Timings() []Timing {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Timing, len(r.timings))
	copy(out, r.timings)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		return out[i].Phase < out[j].Phase
	})
	return out
}

// Add appends already-finished timings, for example those measured by another
// recorder. offset is added to each Start so they sit on this recorder's
// timeline; each added timing is NOT emitted as an event.
func (r *Recorder) Add(offset float64, ts []Timing) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range ts {
		t.Start += offset
		r.timings = append(r.timings, t)
	}
}

// Elapsed is seconds since New.
func (r *Recorder) Elapsed() float64 {
	return r.clk.Since(r.created).Seconds()
}

// Table renders timings as a compact fixed width text table with columns:
// phase, start, seconds, a percentage of total wall time and, when phases
// overlap in time, a final line "overlap saved Ns" where N is (sum of all
// phase seconds) minus (wall time from the earliest start to the latest end),
// only printed when N >= 0.05. Sub phases (see IsSubPhase) are printed in
// start order under their full "parent/name" but are not counted in N, since
// they already sit inside their parent's seconds. Columns are right aligned for numbers with one
// decimal place. Failed phases get the suffix " (failed)" on the name. A
// detail, when present, follows the numbers in parentheses. Output must be
// byte stable for the same input (no timestamps, no ANSI). Returns "" for no
// timings.
func Table(ts []Timing) string {
	if len(ts) == 0 {
		return ""
	}

	order := make([]Timing, len(ts))
	copy(order, ts)
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Start != order[j].Start {
			return order[i].Start < order[j].Start
		}
		return order[i].Phase < order[j].Phase
	})

	wall := Wall(order)
	names := make([]string, len(order))
	maxName := 0
	for i, t := range order {
		name := t.Phase
		if t.Failed {
			name += " (failed)"
		}
		names[i] = name
		if len(name) > maxName {
			maxName = len(name)
		}
	}

	var b strings.Builder
	for i, t := range order {
		percent := 0.0
		if wall > 0 {
			percent = t.Seconds / wall * 100
		}
		detail := ""
		if t.Detail != "" {
			detail = " (" + t.Detail + ")"
		}
		fmt.Fprintf(&b, "%-*s  %6.1f  %6.1f  %5.1f%s\n", maxName, names[i], t.Start, t.Seconds, percent, detail)
	}

	// A sub phase sits inside its parent, so its seconds are already in the
	// parent's and must not be counted again as overlap.
	saved := 0.0
	for _, t := range order {
		if IsSubPhase(t.Phase) {
			continue
		}
		saved += t.Seconds
	}
	saved -= wall
	if saved >= 0.05 {
		fmt.Fprintf(&b, "overlap saved %.1fs\n", saved)
	}

	return b.String()
}

// IsSubPhase reports whether a phase name is a stage inside a parent phase. By
// convention a name containing a slash is a sub phase of the part before the
// first slash: "database/create" is a stage of "database". Top level readers
// such as af ci's event batch and slowest phase summary leave sub phases out.
func IsSubPhase(name string) bool {
	return strings.Contains(name, "/")
}

// stageScope is what WithStages puts on a context: the recorder that keeps the
// stages and the parent phase they belong to.
type stageScope struct {
	rec    *Recorder
	parent string
}

// stageKey is the context key for a stageScope. It is unexported so that only
// WithStages can set it.
type stageKey struct{}

// WithStages returns a context whose Stage calls record sub phases named
// parent + "/" + name on r. A nil recorder returns ctx unchanged, so a caller
// that has no recorder pays nothing and Stage runs its function directly.
func WithStages(ctx context.Context, r *Recorder, parent string) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, stageKey{}, stageScope{rec: r, parent: parent})
}

// Stage runs fn as a sub phase of the parent that ctx was given by WithStages,
// recording it as parent + "/" + name. The error from fn is returned unchanged
// and a failure marks the stage Failed. Without a recorder on ctx, Stage only
// calls fn. Safe for concurrent use, as the recorder is.
func Stage(ctx context.Context, name string, fn func() error) error {
	return StageDetail(ctx, name, func() (string, error) { return "", fn() })
}

// StageDetail is Stage for a function that also returns a short Detail, such
// as a row count, which is stored on the timing.
func StageDetail(ctx context.Context, name string, fn func() (string, error)) error {
	sc, ok := ctx.Value(stageKey{}).(stageScope)
	if !ok {
		_, err := fn()
		return err
	}
	return sc.rec.RunDetail(sc.parent+"/"+name, fn)
}

// Wall returns seconds from the earliest Start to the latest Start+Seconds, 0
// for none.
func Wall(ts []Timing) float64 {
	if len(ts) == 0 {
		return 0
	}
	minStart := ts[0].Start
	maxEnd := ts[0].Start + ts[0].Seconds
	for _, t := range ts[1:] {
		if t.Start < minStart {
			minStart = t.Start
		}
		if end := t.Start + t.Seconds; end > maxEnd {
			maxEnd = end
		}
	}
	return maxEnd - minStart
}
