package cli

import (
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// blockedVerdict is what a workflow that was blocked for a cause policy.unevaluated judges
// means for af test, by the finding af ci builds from the same results. What was already decided stands:
// it only adds a warning or a failure where there was none.
func blockedVerdict(m *schema.Manifest, results []env.WorkflowResult, warning string, failure error) (string, error) {
	f := report.BlockedWorkflowFinding(report.Run{Workflows: reportWorkflows(results)}, report.Configure(m.Policy))
	switch {
	case f == nil:
	case f.Level == report.LevelFail && failure == nil:
		failure = silent(gateError(*f))
	case f.Level == report.LevelWarn && warning == "":
		warning = f.Title + " policy.unevaluated is warn, so this is recorded and does not fail the command."
	}
	return warning, failure
}
