package uiinspect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

// An error that names what a refused host provides has no answer. The error beside it
// is the application's own, and stays what it was.
func TestAFindingAHostCausedIsNotJudgedAndTheOthersStand(t *testing.T) {
	r := &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{
		{Kind: "uncaught_error", Severity: "defect", URL: "/checkout", Control: "Stripe is not defined", Detail: "Stripe is not defined.",
			Measured: map[string]any{"without": "ads.example.test, js.example.test"}},
		{Kind: "uncaught_error", Severity: "defect", URL: "/checkout", Control: "total is not defined", Detail: "total is not defined."},
		{Kind: "dead_control", Severity: "defect", URL: "/checkout", Control: "Pay", Detail: "Nothing happens."},
	}}
	policy := report.Policy{UI: report.LevelFail}
	r.Unruled = []string{"js.example.test"}
	found := uiinspect.Findings(r, nil, policy)
	require.Len(t, found, 3)
	require.True(t, found[0].NotChecked)
	require.Equal(t, report.LevelWarn, found[0].Level)
	require.Contains(t, found[0].Detail, "no egress rule mentions js.example.test,")
	require.NotContains(t, found[0].Detail, "ads.example.test")
	for _, f := range found[1:] {
		require.False(t, f.NotChecked, f.Detail)
		require.Equal(t, report.LevelFail, f.Level, f.Detail)
	}

	// Nobody can call this ready.
	run := report.Run{InterfaceInspected: true, Declared: 1, Workflows: []report.Workflow{{Name: "w", Verdict: "pass"}}, Findings: found[:1]}
	require.Contains(t, run.Markdown(), "Could not tell if this is ready to merge")

	// Blocked by name, the page has to work without it.
	r.Unruled = nil
	for _, f := range uiinspect.Findings(r, nil, policy) {
		require.False(t, f.NotChecked)
		require.Equal(t, report.LevelFail, f.Level, f.Detail)
	}
}
