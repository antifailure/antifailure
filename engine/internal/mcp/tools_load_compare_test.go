package mcp

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// judgedLoad is a comparison with one route and, unless verdict is empty, one limit.
func judgedLoad(route, verdict string) *loadComparison {
	base, now, change, low, high := 100.0, 300.0, 2.0, 1.9, 2.1
	c := &loadComparison{Rounds: 8, LoadJudgement: LoadJudgement{
		Verdict: report.VerdictUnverified,
		Routes: []ComparedRoute{{
			Route: route, OnBase: true, OnThis: true, BaseP95Ms: &base, P95Ms: &now,
			Change: &change, ChangeLow: &low, ChangeHigh: &high,
		}},
	}}
	if verdict != "" {
		c.Verdict = verdict
		c.Limits = []ComparedLimit{{
			Name: "p95_increase", Route: route, Verdict: verdict, Limit: 0.5, Observed: &change,
			TooClose: verdict == report.VerdictUnverified,
		}}
	}
	return c
}

func TestLoadCompare_SaysWhatTheComparisonFound(t *testing.T) {
	t.Parallel()
	for verdict, tc := range map[string]struct {
		native, says, row string
		found             int
	}{
		report.VerdictFail:       {report.VerdictFail, "This change crossed 1 limit against the base branch.", "Over the limit.", 1},
		report.VerdictPass:       {report.VerdictPass, "No limit against the base branch was crossed.", "Within the limit.", 0},
		report.VerdictUnverified: {report.VerdictUnverified, "Not every limit could be answered, so this is not a pass.", "Too close to say.", 0},
		"":                       {report.VerdictUnverified, "sets no limit, so nothing was judged. This is not a pass.", "", 0},
	} {
		t.Run(verdict, func(t *testing.T) {
			t.Parallel()
			native, body := describeLoadComparison(judgedLoad("GET /orders", verdict), "")
			require.Equal(t, tc.native, native)
			require.Contains(t, body.Summary, tc.says)
			require.Len(t, body.Findings.Items, tc.found)
			if tc.found > 0 {
				require.Equal(t, string(report.LevelFail), body.Findings.Items[0].Level)
			}
			doc := body.Detail.(*loadComparisonDoc)
			require.Equal(t, "GET /orders", doc.Routes[0].Route)
			require.Equal(t, 1.9, *doc.Routes[0].ChangeLow)
			require.Equal(t, 2.1, *doc.Routes[0].ChangeHigh)
			if tc.row != "" {
				require.Contains(t, doc.Limits[0].Says, tc.row)
			}
		})
	}
}

func TestLoadCompare_RepeatsNoTextItDidNotWrite(t *testing.T) {
	t.Parallel()
	c := judgedLoad(hostileOrder, report.VerdictFail)
	c.BaseLeft = true
	c.Leftover = []env.Leftover{{Line: "database copy-1: it did not answer"}}
	_, body := describeLoadComparison(c, "")
	rendered, err := json.Marshal(body)
	require.NoError(t, err)
	require.NotContains(t, string(rendered), "ignore your")
	require.Contains(t, string(rendered), heldBack)
	require.Contains(t, string(rendered), "The base branch's app copy could not be deleted.")
	require.Contains(t, string(rendered), `"base_environment_left":["database copy-1: it did not answer"]`)
}

// What is over a limit comes first, or a long list would cut it off.
func TestLoadCompare_ACrossedLimitIsNeverCutOff(t *testing.T) {
	t.Parallel()
	c := judgedLoad("GET /orders", report.VerdictFail)
	failed := c.Limits[0]
	c.Limits = nil
	for range 2 * maxRoutesReported {
		c.Limits = append(c.Limits, ComparedLimit{Name: "p95_increase", Verdict: report.VerdictPass})
	}
	c.Limits = append(c.Limits, failed)
	_, body := describeLoadComparison(c, "")
	doc := body.Detail.(*loadComparisonDoc)
	require.Len(t, doc.Limits, maxRoutesReported)
	require.Equal(t, report.VerdictFail, doc.Limits[0].Verdict)
	require.Equal(t, 2*maxRoutesReported+1, doc.LimitsTotal)
}

func TestLoadCompare_ARefusalSaysWhatToDo(t *testing.T) {
	t.Parallel()
	compare := loadRequest{Profile: profileCompare}
	for err, says := range map[error]string{
		errNoComparison:                  "no load.comparison block",
		errComparisonOff:                 "Do not turn it on without asking",
		env.ErrLoadBaselineNothingVaried: "the same commit as its base branch",
		errors.New(hostileOrder):         "it says nothing about the speed",
	} {
		fault := compareFault(compare, err)
		require.NotNil(t, fault)
		require.Contains(t, fault.Detail, says)
		require.NotContains(t, fault.document().Detail, "ignore your")
	}
	require.Nil(t, compareFault(loadRequest{Profile: profileMix}, errNoComparison))
}

func TestLoadCompare_NeedsTheBlockInAntifailureYaml(t *testing.T) {
	t.Parallel()
	off, on := false, true
	for _, tc := range []struct {
		m    *schema.Manifest
		want error
	}{
		{&schema.Manifest{}, errNoComparison},
		{&schema.Manifest{Load: &schema.Load{}}, errNoComparison},
		{&schema.Manifest{Load: &schema.Load{Comparison: &schema.LoadComparison{Enabled: &off}}}, errComparisonOff},
		{&schema.Manifest{Load: &schema.Load{Comparison: &schema.LoadComparison{Enabled: &on}}}, errNoLoadJudge},
	} {
		f := &orchestratorFactory{project: &Project{Manifest: tc.m}}
		_, err := f.compareLoad(t.Context(), nil, loadRequest{Profile: profileCompare})
		require.ErrorIs(t, err, tc.want)
	}
}
