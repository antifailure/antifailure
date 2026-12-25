package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// One run, asked by af test and by af ci, at each level of the two policies.
// The workload runner is the third reader; its test is in internal/workload.
func TestInvariantPolicies_AfTestAndAfCIGiveTheSameAnswer(t *testing.T) {
	run := func(p *schema.Policy) (*env.TestReport, report.Run) {
		rep := &env.TestReport{
			Passed: 1, Results: []env.WorkflowResult{{Workflow: "a"}},
			Invariants: []env.InvariantResult{{Name: "no-debt", Held: true, Healed: &env.HealedBreak{Rows: 1}}},
			MustHappen: []env.MustHappenResult{{Name: "refunded"}},
		}
		rep.InvariantFindings = env.InvariantFindings(rep, report.Configure(p))
		return rep, report.Run{
			Workflows: []report.Workflow{{Name: "a", Verdict: report.VerdictPass}}, Declared: 1,
			Invariants: reportInvariants(rep.Invariants), Findings: rep.InvariantFindings,
		}
	}

	rep, ci := run(nil)
	require.NoError(t, testVerdict(rep, nil, false), "a warning passes")
	require.NoError(t, ciExit(ci))

	for name, p := range map[string]*schema.Policy{
		"no-debt":  {InvariantHealed: schema.PolicyFail},
		"refunded": {MustHappen: schema.PolicyFail},
	} {
		rep, ci := run(p)
		for _, err := range []error{testVerdict(rep, nil, false), ciExit(ci)} {
			require.Equal(t, aferrors.Coded(aferrors.AFAGT012).ExitCode(), exitCodeOfSilent(t, err), name)
		}
	}
}

// A rule with always that nobody could watch is unevaluated, and by default
// that fails both.
func TestInvariantPolicies_AnUnwatchedAlwaysFailsAsUnevaluated(t *testing.T) {
	inv := []env.InvariantResult{{Name: "no-debt", Error: "holds now, and could not be watched all the time"}}
	_, failure := unevaluatedVerdict(&schema.Manifest{}, inv, nil, time.Time{})
	require.Equal(t, aferrors.Coded(aferrors.AFAGT007).ExitCode(), exitCodeOfSilent(t, failure))
	f := unevaluatedFinding(report.Run{Invariants: reportInvariants(inv)}, report.Configure(nil))
	require.Equal(t, report.LevelFail, f.Level)
}
