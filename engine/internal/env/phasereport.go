package env

import (
	"context"
	"sync"

	"github.com/antifailure/antifailure/engine/internal/phasetime"
)

// queuedEmitter is a phase sink whose destination is not known yet when the
// phases begin. af test starts timing its first phases before the reporting
// session exists, because the session is opened part way through the run. The
// events from those early phases are held here and then delivered in the order
// they happened once the session is open, so the dashboard shows the whole run
// and not only the part that came after the session opened.
//
// The lock is held while the destination runs. That keeps the held events and
// the live ones in order when a phase starts on another goroutine during the
// flush, and the destination never calls back into the emitter, so the lock
// cannot be re-entered.
type queuedEmitter struct {
	mu     sync.Mutex
	open   bool
	target func(phasetime.Event)
	held   []phasetime.Event
}

// emit is the function handed to phasetime.New. Before open it holds the
// event; after open it passes the event straight through.
func (q *queuedEmitter) emit(e phasetime.Event) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.open {
		q.held = append(q.held, e)
		return
	}
	if q.target != nil {
		q.target(e)
	}
}

// setTarget opens the emitter onto target and flushes what was held, in order.
// A nil target is valid and drops the held events and every later one; that is
// how a run whose reporting session could not be opened carries on without
// reporting. Calling it again replaces the destination but never re-sends a
// held event, because the held list is cleared on the first call.
func (q *queuedEmitter) setTarget(target func(phasetime.Event)) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.open {
		q.open = true
		if target != nil {
			for _, e := range q.held {
				target(e)
			}
		}
		q.held = nil
	}
	q.target = target
}

// ReportPhases writes the phases of a command that ran without a reporting
// session of its own onto the event stream, as phase.started and
// phase.finished pairs in order. af ci runs phases that belong to no single
// orchestrator command, such as the masking check, the database insights and
// the security read. Holding one session open for the whole of af ci would
// keep the database and the bus busy through every slow step, so these are
// reported together once the run has finished instead.
//
// Nothing is opened when there is nothing to report, and a session that cannot
// be opened drops the events without failing the command, like every other
// reporting path.
func (o *Orchestrator) ReportPhases(ctx context.Context, command string, ts []phasetime.Timing) {
	if len(ts) == 0 {
		return
	}
	rs := o.openReporting(ctx)
	if rs == nil {
		return
	}
	defer closeSession(rs)
	emit := o.phaseEmitter(rs, command)
	for _, t := range ts {
		emit(phasetime.Event{Kind: "started", Phase: t.Phase, Start: t.Start})
		emit(phasetime.Event{
			Kind:    "finished",
			Phase:   t.Phase,
			Start:   t.Start,
			Seconds: t.Seconds,
			Failed:  t.Failed,
			Detail:  t.Detail,
		})
	}
}
