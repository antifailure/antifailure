package cli

import (
	"context"
	"fmt"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// interfaceCPUs is how many processors a run needs before the interface is
// inspected beside the rest. That is a third environment, after the candidate
// and the base twin, and this is the check that can least afford a slow
// machine: it reports a page that stays blank and a message gone too soon.
const interfaceCPUs = 16

// interfaceInspector is the orchestrator, as an interface so that the orderings
// below have tests that need no daemon.
type interfaceInspector interface {
	InterfaceTwin(ctx context.Context, opts env.InterfaceTwinOptions) (*env.InterfaceTwin, error)
	InspectInterface(ctx context.Context, opts env.TestOptions) (*uiinspect.Report, []report.Finding, error)
}

// earlyInterface is an inspection begun while the candidate is being driven. A
// nil one is a run that inspects in the candidate's environment at the end.
type earlyInterface struct {
	cancel context.CancelFunc
	done   chan struct{}
	twin   *env.InterfaceTwin
	err    error
}

func startInterface(
	ctx context.Context, o interfaceInspector, opts env.InterfaceTwinOptions, record func(func() error) error,
) *earlyInterface {
	ctx, cancel := context.WithCancel(ctx)
	i := &earlyInterface{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(i.done)
		defer func() {
			// In a goroutine a panic would end the process with three
			// environments up.
			if v := recover(); v != nil {
				i.err = fmt.Errorf("the screen check crashed: %v", v)
			}
		}()
		_ = record(func() error {
			i.twin, i.err = o.InterfaceTwin(ctx, opts)
			return i.err
		})
	}()
	return i
}

// wait returns when the inspection is over and its environment is gone.
func (i *earlyInterface) wait() {
	if i != nil {
		<-i.done
	}
}

// stop ends an inspection nobody will read and returns once its environment is
// gone. After a finished one it does nothing.
func (i *earlyInterface) stop() {
	if i != nil {
		i.cancel()
		<-i.done
	}
}

// interfaceResult is an inspection, wherever it was made.
type interfaceResult struct {
	report    *uiinspect.Report
	findings  []report.Finding
	err       error
	notes     []string
	decisions []local.Decision
	// leftover is what that environment did not remove. The run answers for it
	// under the cleanup policy, as it does for its own.
	leftover []env.Leftover
	// unread is why the second environment's network log is missing.
	unread error
}

// result hands over the early inspection. When its environment never came up
// the interface has not been looked at, so it is looked at here, in the
// candidate's environment, as it is on a smaller machine.
func (i *earlyInterface) result(ctx context.Context, o interfaceInspector, runner string) interfaceResult {
	inPlace := func(notes ...string) interfaceResult {
		rep, findings, err := o.InspectInterface(ctx, env.TestOptions{RunnerPath: runner})
		return interfaceResult{report: rep, findings: findings, err: err, notes: notes, leftover: rep.Remains()}
	}
	if i == nil {
		return inPlace()
	}
	i.wait()
	var notes []string
	var leftover []env.Leftover
	if i.twin != nil && len(i.twin.Leftover) > 0 {
		leftover = i.twin.Leftover
		notes = append(notes, "the app copy used to check the screens was not fully removed. "+
			"run this where it ran: "+i.twin.Finish)
	}
	if i.err != nil {
		r := inPlace(append(notes,
			"the screens were checked after the other checks, because they could not have an app copy of their own: "+
				i.err.Error())...)
		r.leftover = append(leftover, r.leftover...)
		return r
	}
	if i.twin == nil {
		return interfaceResult{}
	}
	return interfaceResult{
		report: i.twin.Report, findings: i.twin.Findings, err: i.twin.Err, notes: notes,
		leftover: append(leftover, i.twin.Report.Remains()...), decisions: i.twin.Decisions, unread: i.twin.DecisionsErr,
	}
}

// addLeftover puts another environment's leftovers in the run's own cleanup.
// What a provider answered is in them, so they are redacted like the rest.
func addLeftover(e *Env, run *report.Run, leftover []env.Leftover) {
	addLeftoverOf(e, run, "interface environment", leftover)
}

func addLeftoverOf(e *Env, run *report.Run, kind string, leftover []env.Leftover) {
	if len(leftover) == 0 {
		return
	}
	if run.Cleanup == nil {
		run.Cleanup = &report.Cleanup{}
	}
	for _, left := range leftover {
		run.Cleanup.Pending = append(run.Cleanup.Pending, e.Redactor.String(left.Line))
		run.Cleanup.Kinds = append(run.Cleanup.Kinds, kind)
		if left.Unproven {
			run.Cleanup.Unproven++
		}
	}
}

// apply writes the inspection into the run and returns what it found. The page's
// own words were redacted where they were read, by InspectInterface.
func (r interfaceResult) apply(e *Env, run *report.Run, ui *schema.UI) []report.Finding {
	for _, n := range r.notes {
		run.Notes = append(run.Notes, e.Redactor.String(n))
	}
	if r.err != nil {
		run.Notes = append(run.Notes, uiinspect.NotInspected(r.report)+e.Redactor.String(r.err.Error()))
	}
	// With several web services one can fail and the others still have an answer.
	if r.report != nil {
		if r.report.VisitorOnly {
			run.VisitorsOnly()
		}
		run.InterfaceInspected = r.report.Verdict == "pass" || r.report.Verdict == "fail"
		for _, s := range uiinspect.Summaries(r.report, ui) {
			run.Notes = append(run.Notes, report.AsText(e.Redactor.String(s)))
		}
		for _, s := range uiinspect.StillLoading(r.report) {
			run.Notes = append(run.Notes, report.AsText(e.Redactor.String(s)))
		}
		for _, u := range uiinspect.Unfinished(r.report) {
			run.Unfinished = append(run.Unfinished, report.Unfinished{Check: e.Redactor.String(u)})
		}
		for _, u := range uiinspect.NotAsked(r.report) {
			u.Reason = e.Redactor.String(u.Reason)
			run.Unfinished = append(run.Unfinished, u)
		}
		// A note of its own, because a long note loses its end in the comment.
		for _, n := range r.report.NotOpened {
			run.Notes = append(run.Notes, e.Redactor.String(n))
		}
	}
	return r.findings
}
