package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runnerpath"
)

// An agent that reads only the summary has to learn that the checks of this af did
// not run, and which command puts it right.
func TestAnOldRunnerIsTheFirstThingAnAgentReads(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		notes []string
		says  bool
	}{
		{"an old runner", []string{"another note", runnerpath.OldNote + ". It is old."}, true},
		{"the runner of this af", []string{"another note"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newToolHarness(t)
			_, tasks, fault := runWorkflows(context.Background(), h.project, h.engine, fakeDrive(&env.TestReport{
				Passed: 1, Results: []env.WorkflowResult{workflowResult("browse", report.VerdictPass, "")}, Notes: c.notes,
			}), h.newRun(t, "run_browser_workflows"), nil, 2, "", false)
			require.Nil(t, fault)
			_, goals, fault := runExploration(context.Background(), h.engine,
				func(context.Context, env.ExploreOptions) (*explore.Report, []string, error) {
					return &explore.Report{Notes: c.notes, Explorations: []explore.Exploration{
						exploration("find-refunds", report.VerdictPass, true)}}, []string{"find-refunds"}, nil
				}, h.newRun(t, "explore_for_friction"), env.ExploreOptions{})
			require.Nil(t, fault)
			for _, summary := range []string{tasks.Summary, goals.Summary} {
				if c.says {
					require.Regexp(t, "^The browser checks ran with the copy .*'af runner install'", summary)
				} else {
					require.NotContains(t, summary, "af runner install")
				}
			}
		})
	}
}
