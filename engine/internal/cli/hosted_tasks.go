package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/workload"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The Tasks form already sends a comma-separated selection. A single scope
// selector fits older dispatch files without adding a required workflow input.
func hostedTasks(opts *workload.Options, e *Env, target checkTarget, m *schema.Manifest, branch string) {
	p := opts.Plan
	switch {
	case len(p.Select) == 0:
		p.Scope = "app"
	case len(p.Select) == 1 && strings.HasPrefix(p.Select[0], "scope:"):
		p.Scope = strings.TrimPrefix(p.Select[0], "scope:")
		p.Select = nil
	}
	args := CheckOptions{Branch: branch, Scope: p.Scope, Only: p.Select, Attempts: p.Attempts, Concurrency: p.Concurrency}
	start := opts.BringUp
	opts.BringUp = func(ctx context.Context) (bool, string, error) {
		if args.Scope == "" && len(args.Only) == 0 {
			return false, "", fmt.Errorf("provide a scope after scope:")
		}
		plan, err := scopePlan(m, args)
		if err != nil {
			return false, "", err
		}
		if opts.Teardown || m.ChecksOnly() || (len(plan.Only) > 0 && !plan.App && m.Database == nil) {
			return false, "", nil
		}
		return start(ctx)
	}
	opts.Check = func(ctx context.Context) (*env.TestReport, *workload.CheckSummary, error) {
		out, err := testCopy(ctx, e, target, m, opts.Root, args)
		if err != nil {
			return nil, nil, err
		}
		rep := out.Test
		if rep == nil {
			rep = &env.TestReport{}
		}
		rep, out = redactedTest(e, rep, out)
		rep.Results = sharedPlatformResults(m, rep.Results)
		run := out.Run.ForSharing()
		for _, c := range run.Checks {
			rep.Checks = append(rep.Checks, env.CheckResult{Name: c.Name, Verdict: c.Verdict})
		}
		summary := taskSummary(run)
		summary.URL = run.URL
		summary.Attempts, summary.Concurrency = args.Attempts, args.Concurrency
		summary.TimeoutSeconds = opts.Timeout.Seconds()
		if out.Test != nil {
			summary.AgentRunID = out.Test.AgentRunID
		}
		return rep, summary, couldNotCheck(out)
	}
}

func taskSummary(run report.Run) *workload.CheckSummary {
	verdict := decisionVerdict(run)
	// The hosted vocabulary has no warning. Never turn a missing observation
	// into a pass just because the project also reported a warning.
	if verdict == report.VerdictWarn {
		withoutWarnings := run
		withoutWarnings.Findings = nil
		verdict = withoutWarnings.Verdict()
	}
	if verdict == report.VerdictPass && (len(run.Unfinished) > 0 || len(run.Workflows) < run.Declared) {
		verdict = report.VerdictBlocked
	}
	s := &workload.CheckSummary{Scope: run.Scope, Verdict: verdict}
	s.Detail = fmt.Sprintf("Scope: %s. Tasks: %d. Checks: %d. Data rules: %d. Decisions: %d.", run.Scope, len(run.Workflows), len(run.Checks), len(run.Invariants), len(run.Decisions))
	if verdict != report.VerdictPass {
		for _, c := range run.Checks {
			if c.Verdict != report.VerdictPass && len(s.Detail)+len(c.Name)+len(c.Verdict) < 1750 {
				s.Detail += " " + c.Name + ": " + c.Verdict + "."
			}
		}
	}
	// Keep the wire event small even when a journey has thousands of steps.
	remaining := 16 << 10
	for _, d := range run.Decisions {
		remaining -= len(d.Action) + len(d.Why) + 32
		if remaining < 0 {
			break
		}
		s.Decisions = append(s.Decisions, d)
		line := " " + d.Action + " because " + d.Why + "."
		if len(s.Detail)+len(line) <= 1800 {
			s.Detail += line
		}
	}
	s.Omitted = len(run.Decisions) - len(s.Decisions)
	return s
}
