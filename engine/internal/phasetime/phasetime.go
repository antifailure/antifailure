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
	start := r.clk.Now()
	startSec := r.clk.Since(r.created).Seconds()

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
// only printed when N >= 0.05. Columns are right aligned for numbers with one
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

	saved := 0.0
	for _, t := range order {
		saved += t.Seconds
	}
	saved -= wall
	if saved >= 0.05 {
		fmt.Fprintf(&b, "overlap saved %.1fs\n", saved)
	}

	return b.String()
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
