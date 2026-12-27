package mcp

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/pgcrash"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// A failed cast makes Postgres quote the value, and the statement is written by
// whoever opened the pull request. No tool may repeat that message.
func TestInvariantErrors_NeverReachTheAgent(t *testing.T) {
	t.Parallel()
	const quoted = `invalid input syntax for type integer: "dana.okafor@customer.example"`
	doc := func(v any) string {
		body, err := json.Marshal(v)
		require.NoError(t, err)
		return string(body)
	}

	asked := callInvariants(t, oneDeclared(), []env.InvariantResult{{Name: "ids", Error: quoted}}, true, nil)
	require.NotContains(t, doc(asked), "okafor", "check_data_invariants")
	require.Contains(t, asked.Results[0].Error, "af invariants", "it still says that there is no answer, and where to read why")

	run := chaosRun()
	run.Report.Faults[0].Invariants = []report.ChaosInvariant{{Name: "ids", BeforeError: quoted, AfterError: quoted}}
	require.NotContains(t, doc(describeChaos(run, false, false)), "okafor", "inject_declared_faults, the faults")
	require.NotContains(t, doc(chaosFindings([]report.Finding{{
		Rule: pgcrash.RuleInvariantUnevaluated, Detail: "invariant ids was not asked: " + quoted}})), "okafor",
		"inject_declared_faults, the findings")

	require.NotContains(t, doc(unevaluatedFinding(report.Run{
		Checks: []report.Check{{Name: "test", Verdict: report.VerdictBlocked, Detail: quoted}},
	}, report.Policy{Unevaluated: report.LevelFail})), "okafor", "run_browser_workflows")
}

func TestFaultFindingKeepsSides(t *testing.T) {
	f := report.Finding{Rule: pgcrash.RuleInvariantUnevaluated, Level: report.LevelWarn, Detail: "private", Invariant: &pgcrash.InvariantOutcome{Name: "no-orphans", BeforeUnasked: true}}
	in := []report.Finding{f}
	for _, detail := range []string{chaosFindings(in)[0].Detail, changeFindings(report.Run{Findings: in}).Items[0].Detail} {
		require.Contains(t, detail, "no-orphans")
		require.Contains(t, detail, "before the fault not asked")
		require.Contains(t, detail, "after the recovery violated")
		require.NotContains(t, detail, "private")
	}
}
