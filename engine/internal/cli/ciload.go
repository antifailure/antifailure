package cli

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// duringAgentsNote is what the report says when the load phase ran beside the
// agents. It is in the notes rather than only in the load section, because the
// database insights read differently for it: they include the queries the load
// run made, which a reader would otherwise have to guess at.
const duringAgentsNote = "load ran at the same time as the agents, so its latency was measured while the agents were driving the environment, and the agents ran while it was under load. The database insights include the queries the load run made."

// noResultCause is the cause a load phase reports when it ends and hands back
// neither a report nor a reason. Reaching it is itself a defect, and it still
// blocks: an absent load section reads as a load that passed.
const noResultCause = "the load run produced no result"

// loadOutcome is everything the load phase hands back to af ci. The phase
// never writes the run itself: the caller applies the outcome, so the run is
// only ever touched from the goroutine that owns af ci's report.
type loadOutcome struct {
	report *report.Load
	notes  []string
	warn   string
}

// loadDuringAgents says whether the load phase runs beside the agents. The flag
// and the manifest key each turn it on. It only means something when load runs
// at all, which shouldRunLoad decides, so it is checked alongside that.
func loadDuringAgents(m *schema.Manifest, flag bool) bool {
	return flag || (m != nil && m.Load != nil && m.Load.DuringAgents)
}

// runLoad is the load phase as a value. It sends the traffic and returns what
// the report should say. It does not print, does not record a phase and does
// not touch af ci's run, so the sequential path can apply its outcome where
// the phase always was, and the concurrent path can run it beside the agents.
// The thresholds arrive by value for the same reason: the goroutine reads
// nothing that af ci is also writing.
func runLoad(ctx context.Context, o *env.Orchestrator, p95Increase, errorRate float64) loadOutcome {
	res, refused, err := o.Load(ctx, env.LoadOptions{
		// DefaultDuration rather than Duration, so the manifest's own
		// load.duration still decides. The hardcoded 30s used to sit in the
		// slot that overrides it.
		DefaultDuration: 30 * time.Second, DefaultScale: 1,
	})
	return outcomeFromLoad(ctx, res, refused, err, p95Increase, errorRate)
}

// outcomeFromLoad turns what the load run returned into the outcome af ci
// applies. Every way the run can end without a complete result becomes an
// incomplete load report, so the verdict blocks instead of passing on an
// absent section.
//
// How the load phase can end, and what each one produces:
//
//	| # | ends as                                               | run.Load                                  |
//	|---|-------------------------------------------------------|-------------------------------------------|
//	| a | the load function panics (startLoad recovers it)      | incomplete, cause "the load run panicked" |
//	| b | o.Load returns an error                               | incomplete, partial figures kept          |
//	| c | the context is cancelled or its deadline passes       | incomplete, cause is the context error    |
//	|   | before the load finishes (err may be nil with it)     |                                           |
//	| d | the result is nil with no error                       | incomplete, cause noResultCause           |
//	| d | the outcome carries no report at all                  | incomplete, from warn or noResultCause    |
//	|   | (applyLoad and applyConcurrentLoad fill it in)        |                                           |
//	| e | nothing joins the goroutine (an early return or a     | joined by pendingLoad.join, on every path |
//	|   | panic in the agents)                                  | out of the workflows                      |
//	| f | load disabled, so load never starts                   | nil: the load was not asked for           |
//	| g | the load completes with a result and nil error        | complete figures                          |
//
// Rows a through e each have a test in ciload_test.go.
func outcomeFromLoad(
	ctx context.Context, res *load.Result, refused []load.Route, err error, p95Increase, errorRate float64,
) loadOutcome {
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil && res == nil {
		err = errors.New(noResultCause)
	}
	if err != nil {
		// The header with nothing under it is how this read before: a load run
		// that failed outright produced the section and no finding, and
		// silence is read as success.
		return loadOutcome{
			report: incompleteLoadReport(res, refused, err),
			notes:  []string{"the load run did not complete: " + err.Error()},
			warn:   err.Error(),
		}
	}
	var local report.Run
	rep := loadReport(res, refused, p95Increase, errorRate, &local)
	return loadOutcome{report: rep, notes: local.Notes}
}

// loadReportFor is the report for an outcome that arrived without one. The
// warning is the reason when there is one; otherwise the load produced nothing
// and the report says so.
func loadReportFor(out loadOutcome) *report.Load {
	cause := out.warn
	if cause == "" {
		cause = noResultCause
	}
	return incompleteLoadReport(nil, nil, errors.New(cause))
}

// applyLoad writes a load outcome into the run and prints its warning. It is
// the one place the load phase reaches af ci's report and output, so both
// paths share it. It is only called when load was asked for, so run.Load is
// always set once it has been called.
func applyLoad(e *Env, run *report.Run, out loadOutcome) {
	if out.warn != "" {
		e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), out.warn)
	}
	run.Notes = append(run.Notes, out.notes...)
	if out.report == nil {
		out.report = loadReportFor(out)
	}
	run.Load = out.report
}

// applyConcurrentLoad applies the outcome of a load phase that ran beside the
// agents. It marks the load section so the reader is told when the figures were
// taken, and it adds the note that says what the overlap means for the latency
// and for the database insights.
func applyConcurrentLoad(e *Env, run *report.Run, out loadOutcome) {
	applyLoad(e, run, out)
	run.Load.DuringAgents = true
	run.Notes = append(run.Notes, duringAgentsNote)
}

// startLoad runs fn in its own goroutine and returns wait, which blocks until
// fn has finished and returns what it produced. wait must be called exactly
// once, and it is what makes the load's effects land after the agents have
// returned rather than whenever the load happens to finish.
//
// A panic in fn becomes an outcome that says so, instead of taking the whole
// process down in a goroutine nobody is watching. The load is not cancelled
// when the agents fail, and the agents are not cancelled when the load fails:
// both share the caller's context, so only a timeout or an interrupt ends both.
func startLoad(fn func() loadOutcome) (wait func() loadOutcome) {
	done := make(chan loadOutcome, 1)
	go func() {
		var out loadOutcome
		defer func() {
			if v := recover(); v != nil {
				cause := fmt.Sprintf("the load run panicked: %v", v)
				out = loadOutcome{
					report: incompleteLoadReport(nil, nil, errors.New(cause)),
					notes:  []string{"the load run did not complete: " + cause},
					warn:   cause,
				}
			}
			done <- out
		}()
		out = fn()
	}()
	return func() loadOutcome { return <-done }
}

// pendingLoad is a concurrent load phase that has been started and not yet
// joined. The zero value has nothing pending, so the serial path and every
// path that returns before load starts can hold one and join it for free.
type pendingLoad struct {
	wait func() loadOutcome
	// sending is true from start until the load has finished, which can be
	// long before join. The invariants are asked less often while it is.
	sending atomic.Bool
}

// start begins the load phase beside the agents.
func (p *pendingLoad) start(fn func() loadOutcome) {
	p.sending.Store(true)
	p.wait = startLoad(func() loadOutcome {
		defer p.sending.Store(false)
		return fn()
	})
}

// join waits for the load phase and applies its outcome to the run. It runs
// once: a second call finds nothing pending. af ci calls it after the agents,
// and also before the report is written and on any early exit, so the load is
// never left running past the run it belongs to and its figures are never
// missing from a report that was written.
func (p *pendingLoad) join(e *Env, run *report.Run) {
	if p.wait == nil {
		return
	}
	wait := p.wait
	p.wait = nil
	applyConcurrentLoad(e, run, wait())
}
