package cli

import (
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/mcp"
	"github.com/antifailure/antifailure/engine/internal/workload"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// judgeLoadForAgent judges a comparison for run_load_test through the functions
// that af load compare uses.
func judgeLoadForAgent(res *env.LoadCompareResult, cfg *schema.LoadComparison) (mcp.LoadJudgement, error) {
	baseline, candidate := workload.LoadSides(res, workload.ProjectLoadOptions{Command: "af load run"})
	comparison, judged, err := workload.JudgeSides(
		baseline, candidate, workload.LoadRounds(res), res.Notes, workload.ThresholdsOf(cfg))
	if err != nil {
		return mcp.LoadJudgement{}, err
	}
	out := mcp.LoadJudgement{Verdict: workload.ComparisonOutcome(judged)}
	for _, r := range comparison.Routes {
		out.Routes = append(out.Routes, mcp.ComparedRoute{
			Route: r.Route, OnBase: r.InBaseline, OnThis: r.InCandidate,
			BaseP95Ms: r.P95Baseline, P95Ms: r.P95Candidate, Change: r.P95Ratio,
			ChangeLow: r.Resolution.ChangeLow, ChangeHigh: r.Resolution.ChangeHigh,
		})
	}
	for _, v := range judged {
		out.Limits = append(out.Limits, mcp.ComparedLimit{
			Name: v.Name, Route: v.Scope, Verdict: v.Value,
			Limit: v.Threshold, Observed: v.Observed, TooClose: v.Unresolvable,
		})
	}
	return out, nil
}
