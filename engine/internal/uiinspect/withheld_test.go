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
	require.Contains(t, found[0].Detail, "no rule for outside calls mentions js.example.test,")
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

// "Somebody else did not answer" is right when the environment refused the call. With
// the log unread nobody knows, so it is neither the application's fault nor cleared.
func TestAServerErrorIsNotJudgedWhileTheLogOfRefusedCallsIsUnread(t *testing.T) {
	judge := func(unread bool, kind string, status int) report.Finding {
		got := uiinspect.Findings(&uiinspect.Report{Verdict: "fail", RefusedUnread: unread, Findings: []uiinspect.Finding{
			{Kind: kind, Severity: "defect", URL: "/plan", Detail: "It failed.", Measured: map[string]any{"status": float64(status)}},
		}}, nil, report.Policy{UI: report.LevelFail})
		require.Len(t, got, 1)
		return got[0]
	}
	for _, status := range []int{502, 503, 504} {
		f := judge(true, "server_error", status)
		require.True(t, f.NotChecked, status)
		require.Equal(t, report.LevelWarn, f.Level, status)
		require.Contains(t, f.Detail, "could not be read")
	}
	run := report.Run{InterfaceInspected: true, Declared: 1, Workflows: []report.Workflow{{Name: "w", Verdict: "pass"}},
		Findings: []report.Finding{judge(true, "server_error", 502)}}
	require.Contains(t, run.Markdown(), "Could not tell if this is ready to merge")

	for name, f := range map[string]report.Finding{
		"the log was read":            judge(false, "server_error", 502),
		"the application fell over":   judge(true, "server_error", 500),
		"it is another kind of fault": judge(true, "dead_control", 502),
	} {
		require.False(t, f.NotChecked, name)
		require.Equal(t, report.LevelFail, f.Level, name)
	}
}
