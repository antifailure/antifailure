package cli

import (
	"context"
	"errors"
	"time"

	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// historyWait is how long a finished run waits to be told what is new in it.
// The report is worth more on time than with this in it.
const historyWait = 15 * time.Second

// checkHistory is the orchestrator, as an interface so that a control plane
// that is slow, old or gone has a test that needs none.
type checkHistory interface {
	Hide(text string) string
	ReportChecksStarted(ctx context.Context, commit, base string) env.CheckRun
	CompareChecks(ctx context.Context, run env.CheckRun, h report.History) (*report.Comparison, error)
	ReportChecks(ctx context.Context, run env.CheckRun, h report.History) error
}

// baseBranch is the branch a pull request would merge into, when the CI system
// says. Without it the control plane uses the repository's default branch.
func baseBranch(e *Env) string {
	if job := codehost.Read(e.Getenv); job.Base != "" && !job.BaseAssumed {
		return job.Base
	}
	// What codehost does not read: Buildkite, and GitLab's variable without the
	// one that says this is GitLab.
	for _, name := range []string{"CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "BUILDKITE_PULL_REQUEST_BASE_BRANCH"} {
		if branch := e.Getenv(name); branch != "" {
			return branch
		}
	}
	return ""
}

// recordHistory puts into the report which problems are new, and tells the
// control plane what every check said. It runs last, on the assembled run, and
// nothing it cannot do changes a verdict.
//
// stopped is why the run was cut short, read before the teardown took time. What
// is asked here has its own time, because such a run is recorded too.
func recordHistory(
	ctx context.Context, e *Env, o checkHistory, started env.CheckRun, stopped error, run *report.Run,
	inspected *uiinspect.Report, m *schema.Manifest, gate report.Policy,
) {
	// Before anything is taken from it, so that what is sent, what is kept and
	// what is written are the same words. By the orchestrator, which also knows the
	// values that are too short for the redactor.
	*run = run.Redacted(o.Hide)
	opts := report.HistoryOptions{Policy: gate}
	opts.Interface, opts.InterfaceLooked = uiinspect.History(inspected, m.UI, gate)
	if m.Load != nil && m.Load.Thresholds != nil {
		opts.P95Increase, opts.ErrorRate = m.Load.Thresholds.P95Increase, m.Load.Thresholds.ErrorRate
	}
	h := run.History(opts)
	if stopped != nil {
		h.Complete, h.Reason = false, "the run was cancelled"
		if errors.Is(stopped, context.DeadlineExceeded) {
			h.Reason = "the run ran out of time"
		}
	}
	asking, cancel := context.WithTimeout(context.WithoutCancel(ctx), historyWait)
	defer cancel()
	compared, err := o.CompareChecks(asking, started, h)
	if err != nil {
		e.Out.Printf("  %s the report does not say what is new: %s\n",
			e.Out.S(StyleWarn, SymbolWarn), e.Redactor.String(err.Error()))
	}
	run.Compare(h, compared)
	if err := o.ReportChecks(asking, started, h); err != nil {
		e.Out.Printf("  %s this run is not in the history of its checks: %s\n",
			e.Out.S(StyleWarn, SymbolWarn), e.Redactor.String(err.Error()))
	}
}
