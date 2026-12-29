package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

func TestAfTest_OlderProblemsDoNotUseUpTheWarningLimit(t *testing.T) {
	ui := &uiinspect.Report{Verdict: "fail"}
	for i := range maxInterfaceWarnings + 1 {
		ui.Findings = append(ui.Findings, uiinspect.Finding{
			Kind: "dead_control", URL: fmt.Sprintf("/page%d", i), Severity: "defect",
			Before: &uiinspect.Answer{Before: uiinspect.BeforeSeen},
			Detail: "No response.", Reproduction: []string{"Press Pay"}, Fix: "Connect Pay.",
		})
	}
	ui.Findings = append(ui.Findings, uiinspect.Finding{Kind: "low_contrast", Severity: "advice", URL: "/cart"})
	fs := uiinspect.Findings(ui, nil, report.Configure(nil))
	out := &checked{Test: &env.TestReport{UI: ui, UIFindings: fs}, Run: report.Run{InterfaceInspected: true, Findings: fs}}
	var b bytes.Buffer
	e := checkEnv(t, &b)
	require.NoError(t, finishTest(e, nil, out))
	above, below, ok := strings.Cut(b.String(), "Older problems")
	require.True(t, ok, b.String())
	require.Contains(t, above, "Low contrast on /cart")
	require.NotContains(t, above, "Dead control")
	require.NotContains(t, above, "smaller finding")
	require.Equal(t, maxInterfaceWarnings+1, strings.Count(below, "Dead control"))
	require.Equal(t, maxInterfaceWarnings+1, strings.Count(below, "Press Pay"))
	require.Equal(t, maxInterfaceWarnings+1, strings.Count(below, "Connect Pay."))
	require.Contains(t, below, "Nothing failed, with 1 warning.")

	b.Reset()
	e.Out.Format = FormatJSON
	require.NoError(t, finishTest(e, nil, out))
	var doc testDocument
	require.NoError(t, json.Unmarshal(b.Bytes(), &doc))
	require.Len(t, doc.Findings, maxInterfaceWarnings+1)
	for i, f := range doc.Findings {
		require.True(t, f.Older)
		require.Equal(t, fs[i].Where, f.Where)
		require.Contains(t, f.Detail, "Press Pay")
		require.Equal(t, "Connect Pay.", f.Fix)
	}
	require.NotNil(t, doc.UI)
	require.Len(t, doc.UI.Findings, len(fs))
}

func TestOlderProblemsReachBothCommandsAndKeepTheExitCode(t *testing.T) {
	old := report.Finding{Rule: "ui.dead_control", Title: "Pay did nothing", Level: report.LevelWarn, Older: true, FromPage: true}
	fresh := report.Finding{Rule: "ui.blank_page", Title: "Empty cart", Level: report.LevelFail, FromPage: true}
	for _, fs := range [][]report.Finding{{old}, {old, fresh}, {fresh, old}} {
		forTest, forCI := newFakeCopy("app/main.go"), newFakeCopy("app/main.go")
		forTest.inspected, forCI.inspected = fs, fs
		printed, out, err := afTest(t, t.Context(), forTest, CheckOptions{})
		ci, ciErr := afCI(t, t.Context(), forCI)
		want := exitOf(nil)
		if len(fs) > 1 {
			want = exitOf(gateError(fresh))
			require.Error(t, err)
			require.Error(t, ciErr)
			require.Equal(t, report.MayMergeNo, out.Run.Answer().MayMerge)
			require.Equal(t, report.MayMergeNo, ci.Run.Answer().MayMerge)
		}
		require.Equal(t, want, exitOf(ciErr))
		require.Equal(t, want, exitOf(err))
		require.Contains(t, printed, "Pay did nothing")
		for name, body := range runOutputs(t, ci.Run) {
			require.Contains(t, body, "Pay did nothing", name)
			if name == "report JSON" || name == "terminal, "+string(FormatJSON) {
				var back report.Run
				require.NoError(t, json.Unmarshal([]byte(body), &back))
				require.Contains(t, back.Markdown(), "**Older problems**", name)
			} else {
				require.Contains(t, body, "**Older problems**", name)
			}
		}
	}
}

func TestOlderProblemSurvivesAStoppedTask(t *testing.T) {
	var b bytes.Buffer
	e := checkEnv(t, &b)
	e.Out.Format = FormatJSON
	out := &checked{TestErr: context.Canceled, clean: cleanerFor(e), Run: report.Run{InterfaceInspected: true, Findings: []report.Finding{
		{Rule: "ui.dead_control", Level: report.LevelWarn, Older: true, Title: "Pay did nothing"},
	}}}
	err := finishTest(e, nil, out)
	require.Error(t, err)
	require.Equal(t, exitOf(context.Canceled), exitOf(err))
	require.True(t, json.Valid(b.Bytes()))
	require.Contains(t, b.String(), "Pay did nothing")
	require.Contains(t, b.String(), context.Canceled.Error())
}
