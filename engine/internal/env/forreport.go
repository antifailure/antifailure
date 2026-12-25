package env

import (
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// ForReport is a workflow's result in the shape the report and the verdict read. It is the
// one place that builds it: a copy written elsewhere left the cause out, and a coding agent
// was told that a run passed where af ci failed it.
func (r WorkflowResult) ForReport() report.Workflow {
	w := report.Workflow{
		Name: r.Workflow, Verdict: r.Outcome.Verdict, Cause: r.Outcome.Cause, Detail: r.Outcome.Detail,
		Steps: r.Outcome.Reproduction, Trace: r.Evidence.Trace, Visited: r.Visited,
	}
	if r.Requests != nil {
		w.Requests = make([]explore.Request, 0, len(r.Requests))
		for _, q := range r.Requests {
			w.Requests = append(w.Requests, explore.Request{Method: q.Method, Path: q.Path})
		}
	}
	return w
}
