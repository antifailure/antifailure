package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A base of 100 ms against this branch at some other p95, over eight rounds.
func TestJudgeLoadForAgent_SaysWhetherARouteGotSlower(t *testing.T) {
	t.Parallel()
	side := func(ms float64) *load.Result {
		l := load.Latency{P50Ms: ms / 2, P95Ms: ms, P99Ms: ms, MaxMs: ms}
		return &load.Result{
			Sent: 400, Rate: 40, TargetRate: 40, Overall: l,
			Routes: []load.RouteResult{{Route: "GET /orders", Sent: 400, Latency: l}},
		}
	}
	limit := &schema.LoadComparison{Thresholds: &schema.LoadComparisonThresholds{P95Increase: 0.5}}
	for name, tc := range map[string]struct {
		p95      float64
		cfg      *schema.LoadComparison
		verdict  string
		tooClose bool
	}{
		"slower":    {300, limit, report.VerdictFail, false},
		"the same":  {101, limit, report.VerdictPass, false},
		"too close": {150, limit, report.VerdictUnverified, true},
		"no limit":  {300, &schema.LoadComparison{}, report.VerdictUnverified, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res := &env.LoadCompareResult{Rounds: 8, Baseline: side(100), Candidate: side(tc.p95)}
			for i := range 8 {
				// The same two values on each side, in the opposite order, so that
				// the noise does not move the average.
				res.BaselineRounds = append(res.BaselineRounds, side(100+float64(i%2)))
				res.CandidateRounds = append(res.CandidateRounds, side(tc.p95*(1+float64((i+1)%2)/100)))
			}
			got, err := judgeLoadForAgent(res, tc.cfg)
			require.NoError(t, err)
			require.Equal(t, tc.verdict, got.Verdict)
			require.Len(t, got.Routes, 1)
			require.Equal(t, "GET /orders", got.Routes[0].Route)
			require.True(t, got.Routes[0].OnBase && got.Routes[0].OnThis)
			require.InDelta(t, tc.p95/100-1, *got.Routes[0].Change, 0.01)
			require.NotNil(t, got.Routes[0].ChangeLow, "the margin of error is part of the answer")
			require.LessOrEqual(t, *got.Routes[0].ChangeLow, *got.Routes[0].Change)
			if tc.cfg.Thresholds == nil {
				require.Empty(t, got.Limits)
				return
			}
			require.Equal(t, "GET /orders", got.Limits[len(got.Limits)-1].Route)
			require.Equal(t, tc.tooClose, got.Limits[len(got.Limits)-1].TooClose)
			require.Equal(t, 0.5, got.Limits[0].Limit)
		})
	}
}
