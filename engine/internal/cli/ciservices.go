package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
)

// serviceWatch follows the services of a copy. The orchestrator's is the real one.
type serviceWatch interface {
	Look(context.Context, servicehealth.Part)
	Reading() servicehealth.Reading
	Close()
}

// heldBaseline keeps the base twin the security phase asked for, so that the
// crashes of the base are compared without a second one being built.
type heldBaseline struct {
	changeReader
	// schema is that the change touches a migration or a schema file.
	schema bool
	twin   *env.BaselineTwin
	// tried is the twin even when it did not start or could not be driven.
	tried *env.BaselineTwin
	// asked is that somebody asked for it, and err why there is none.
	asked bool
	err   error
	// skipped is why it was left out, in our own words. err can quote a value of the
	// data, so it is for the person at the terminal and never for the report.
	skipped string
}

func (h *heldBaseline) BaselineTwin(ctx context.Context, opts env.BaselineTwinOptions) (*env.BaselineTwin, error) {
	opts.Schema = h.schema
	twin, err := h.changeReader.BaselineTwin(ctx, opts)
	h.asked, h.err, h.tried = true, err, twin
	if err == nil {
		h.twin = twin
	}
	return twin, err
}

// ask gets the base twin when no security family did. A second one is never made.
func (h *heldBaseline) ask(ctx context.Context, e *Env, run *report.Run, opts env.BaselineTwinOptions) {
	if h.asked {
		return
	}
	if twin, err := h.BaselineTwin(ctx, opts); err == nil {
		noteLeftUp(run, twin)
	} else if !errors.Is(err, env.ErrBaselineSameCommit) {
		sayNotMeasured(e, err)
	}
}

// sayNotMeasured prints why there is no base twin. The report never has this error,
// because a database quotes values in it.
func sayNotMeasured(e *Env, err error) {
	e.Out.Printf("  %s The version before this change could not be measured: %s\n",
		e.Out.S(StyleWarn, SymbolWarn), reasonCleaner(e)(err.Error()))
}

// skip leaves the base twin out when no security family asked for it.
func (h *heldBaseline) skip(why string) {
	if !h.asked {
		h.asked, h.skipped = true, why
	}
}

// failed is why the base twin could not be measured, or nil.
func (h *heldBaseline) failed() error {
	if errors.Is(h.err, env.ErrBaselineSameCommit) {
		return nil
	}
	return h.err
}

// timeFor is whether a run that took this many seconds so far has as many left. The
// base twin goes through the same, and the checks after it need their time.
func timeFor(ctx context.Context, took float64) bool {
	end, limited := ctx.Deadline()
	return !limited || time.Until(end).Seconds() > took
}

// sameImage says why no call of the base is a sign of age when these services ran one
// image on both sides, or nothing. The image can hold the change already, and the log
// does not say which service made a call.
func sameImage(services []string) string {
	if len(services) == 0 {
		return ""
	}
	return strings.Join(services, " and ") + " ran the same published image in both versions (if it is not made here, " +
		"set external: true under its build)"
}

// serviceFindings is what became of the services, compared with the base when
// there was one. The orchestrator has cleaned the lines, and they are redacted
// again here because the command knows values of its own.
func (h *heldBaseline) serviceFindings(
	e *Env, run *report.Run, seen servicehealth.Reading, gate report.Policy,
) []report.Finding {
	var base *servicehealth.Reading
	if h.twin != nil {
		reading := h.twin.Services
		reading.DroveLess = unfinishedOnBase(run.Workflows, h.twin.Workflows)
		reading.Settings, reading.Published = h.twin.Settings, h.twin.Published
		base = &reading
	}
	findings, notes := servicehealth.Findings(seen, base, gate)
	if gate.ServiceCrash != report.LevelIgnore {
		notes = append(notes, "Nothing watched the services for crashes after the security checks, because the interface "+
			"check and the faults you listed stop services on purpose.")
	}
	for i := range findings {
		f := &findings[i]
		f.Title, f.Detail, f.Quoted = e.Redactor.String(f.Title), e.Redactor.String(f.Detail), e.Redactor.String(f.Quoted)
	}
	for _, n := range notes {
		run.Notes = append(run.Notes, e.Redactor.String(n))
	}
	return findings
}

// unfinishedOnBase names a workflow that the base did not get through, or nothing.
// What the services do after the place where it stopped is not known there. A
// workflow that was only tried again went through the same steps.
func unfinishedOnBase(change []report.Workflow, base []env.WorkflowResult) string {
	through := map[string]int{}
	for _, w := range base {
		if v := w.Outcome.Verdict; driveOf(v, "").finished() || v == report.VerdictUnverified {
			through[w.Workflow]++
		}
	}
	for _, w := range change {
		if through[w.Name]--; through[w.Name] < 0 {
			return "task " + w.Name + " did not finish on the base branch"
		}
	}
	return ""
}

// partOfAgents is what the base twin gets of the part in which the workflows
// run. It runs the same ones, without the load that may run beside them here.
func partOfAgents(concurrentLoad bool) servicehealth.Part {
	if concurrentLoad {
		return servicehealth.Loaded
	}
	return servicehealth.Repeated
}
