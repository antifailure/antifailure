package workload

import (
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The steps from two measured builds to a judged comparison. 'af load compare'
// and the agent tool both take them from here, so they cannot answer the same
// measurement differently.

// LoadSides turns the two sides of an HTTP comparison into comparable results.
// opts describes this build. The base side takes its own branch and no
// environment id.
func LoadSides(res *env.LoadCompareResult, opts ProjectLoadOptions) (baseline, candidate *Result) {
	candidate = ProjectLoad(res.Candidate, opts)
	opts.EnvID, opts.Branch = "", res.BaselineBranch
	return ProjectLoad(res.Baseline, opts), candidate
}

// JudgeSides compares two sides and holds the difference to the limits.
//
// Round against round wherever there are rounds to pair. The pooled comparison is
// kept only for the run wide measures and for a single pass, whose notes say what
// it cannot see.
func JudgeSides(
	baseline, candidate *Result, rounds []RoundP95, notes []string, limits ComparisonThresholds,
) (*Comparison, []ComparisonVerdict, error) {
	comparison, err := Compare(baseline, candidate)
	if err != nil {
		return nil, nil, err
	}
	if len(rounds) >= 2 {
		ResolveByRounds(comparison, rounds)
	}
	comparison.Notes = append(comparison.Notes, notes...)
	return comparison, Judge(comparison, limits), nil
}

// LoadRounds pairs the two sides' rounds, round k with round k, as each route's
// p95 in that round. A route a round did not send, or sent only failures to,
// is absent from that round rather than recorded as zero, because a zero
// would enter the log ratio as an infinitely fast round.
func LoadRounds(res *env.LoadCompareResult) []RoundP95 {
	n := len(res.BaselineRounds)
	if len(res.CandidateRounds) < n {
		n = len(res.CandidateRounds)
	}
	perRoute := func(r *load.Result) map[string]float64 {
		out := map[string]float64{}
		if r == nil {
			return out
		}
		for _, rr := range r.Routes {
			if rr.Latency.P95Ms > 0 {
				out[rr.Route] = rr.Latency.P95Ms
			}
		}
		return out
	}
	out := make([]RoundP95, 0, n)
	for k := 0; k < n; k++ {
		out = append(out, RoundP95{
			Base: perRoute(res.BaselineRounds[k]), Candidate: perRoute(res.CandidateRounds[k]),
		})
	}
	return out
}

// ThresholdsOf carries the manifest's declared base branch limits into
// the shape the judge evaluates. An absent thresholds block is no declared
// limit rather than a zero limit.
func ThresholdsOf(cfg *schema.LoadComparison) ComparisonThresholds {
	if cfg == nil || cfg.Thresholds == nil {
		return ComparisonThresholds{}
	}
	return ComparisonThresholds{
		P95Increase:       cfg.Thresholds.P95Increase,
		ThroughputDrop:    cfg.Thresholds.ThroughputDrop,
		ErrorRateIncrease: cfg.Thresholds.ErrorRateIncrease,
	}
}
