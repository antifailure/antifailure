package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestMixedRequiredSetup(t *testing.T) {
	blocked := passed("mobile")
	blocked.Outcome.Verdict = "blocked"
	blocked.Outcome.Cause = "environment-incomplete"
	results := []env.WorkflowResult{passed("terminal"), blocked}
	for _, tc := range []struct {
		name       string
		expect     []string
		policy     schema.PolicyLevel
		incomplete bool
	}{
		{"required", []string{"Receipt"}, "", true},
		{"optional", nil, "", false},
		{"advisory", []string{"Receipt"}, "warn", false},
		{"ignored", []string{"Receipt"}, "ignore", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &schema.Manifest{Workflows: []schema.Workflow{{Name: "mobile", Expect: tc.expect}}, Policy: &schema.Policy{WorkflowsUnverified: tc.policy}}
			run := report.Run{Workflows: reportWorkflows(results)}
			tree := runTree{checkPlan{AutomaticLoad: true}, &run, m}
			next := tree.afterTasks(&env.TestReport{Passed: 1, Blocked: 1, Results: results}, false)
			require.Equal(t, report.VerdictBlocked, run.Verdict())
			if !tc.incomplete {
				require.NoError(t, ciExit(run))
				require.Empty(t, next.skipTraffic)
				return
			}
			require.NotEmpty(t, next.skipTraffic)
			var exit *silentError
			require.ErrorAs(t, ciExit(run), &exit)
			require.Equal(t, aferrors.ExitInterruptedClean, exit.ExitCode())
			run.Workflows[0].Verdict = report.VerdictFail
			require.ErrorAs(t, ciExit(run), &exit)
			require.Equal(t, aferrors.ExitTestFailure, exit.ExitCode())
		})
	}
}

func TestRequiredInventedReplyBesidePass(t *testing.T) {
	payment := passed("payment")
	payment.Outcome.Verdict = report.VerdictUnverified
	payment.Outcome.Cause = "synthesized-response"
	results := []env.WorkflowResult{passed("terminal"), payment}
	m := &schema.Manifest{Workflows: []schema.Workflow{{Name: "payment", Expect: []string{"Receipt"}}}}
	run := report.Run{Workflows: reportWorkflows(results)}
	tree := runTree{checkPlan{}, &run, m}
	tree.afterTasks(&env.TestReport{Passed: 1, Unverified: 1, Results: results}, false)
	require.Equal(t, report.VerdictBlocked, run.Verdict())
	var exit *silentError
	require.ErrorAs(t, ciExit(run), &exit)
	require.Equal(t, aferrors.ExitInterruptedClean, exit.ExitCode())
	m.Workflows[0].Expect = nil
	require.Zero(t, tree.blockedExpectations(results))
}
