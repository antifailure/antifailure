package cli

import (
	"context"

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
	twin *env.BaselineTwin
}

func (h *heldBaseline) BaselineTwin(ctx context.Context, opts env.BaselineTwinOptions) (*env.BaselineTwin, error) {
	twin, err := h.changeReader.BaselineTwin(ctx, opts)
	if err == nil {
		h.twin = twin
	}
	return twin, err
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
		base = &reading
	}
	findings, notes := servicehealth.Findings(seen, base, gate)
	if gate.ServiceCrash != report.LevelIgnore {
		notes = append(notes, "Nothing watched the services for crashes after the security checks, because the interface "+
			"inspection and the declared faults stop services on purpose.")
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
			return "workflow " + w.Name + " did not finish on the base branch"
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
