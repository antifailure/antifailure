package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// duringAgentsNote is what the report says when the load phase ran beside the
// agents. It is in the notes rather than only in the load section, because the
// database insights read differently for it: they include the queries the load
// run made, which a reader would otherwise have to guess at.
const duringAgentsNote = "load ran at the same time as the agents, so its latency was measured while the agents were driving the environment, and the agents ran while it was under load. The database insights include the queries the load run made."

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

// applyLoad writes a load outcome into the run and prints its warning. It is
// the one place the load phase reaches af ci's report and output, so both
// paths share it.
func applyLoad(e *Env, run *report.Run, out loadOutcome) {
	if out.warn != "" {
		e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), out.warn)
	}
	run.Notes = append(run.Notes, out.notes...)
	if out.report != nil {
		run.Load = out.report
	}
}

// applyConcurrentLoad applies the outcome of a load phase that ran beside the
// agents. It marks the load section so the reader is told when the figures were
// taken, and it adds the note that says what the overlap means for the latency
// and for the database insights.
func applyConcurrentLoad(e *Env, run *report.Run, out loadOutcome) {
	applyLoad(e, run, out)
	if out.report != nil {
		out.report.DuringAgents = true
	}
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
				out = loadOutcome{
					notes: []string{fmt.Sprintf("the load run did not complete: the load run panicked: %v", v)},
					warn:  fmt.Sprintf("the load run panicked: %v", v),
				}
			}
			done <- out
		}()
		out = fn()
	}()
	return func() loadOutcome { return <-done }
}
