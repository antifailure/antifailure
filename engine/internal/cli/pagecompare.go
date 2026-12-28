package cli

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/workload"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func skipPages(out *checked, why string) {
	out.Plan.Skipped = append(out.Plan.Skipped, skippedPart{Check: "traffic", Why: why})
	out.Run.Notes = append(out.Run.Notes, "Pages not measured, because "+why+".")
}

func checkPages(ctx context.Context, o copyTarget, m *schema.Manifest, out *checked, in env.PageCheck) {
	const budget = 45 * time.Second
	end, bounded := ctx.Deadline()
	left := time.Until(end)
	if ctx.Err() != nil || bounded && left < 2*budget {
		skipPages(out, fmt.Sprintf("too little time was left (%d seconds, %d needed)", max(0, int(left.Seconds())), int(2*budget.Seconds())))
		return
	}
	limited, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	sample, err := o.CheckPages(limited, in)
	if sample.Skipped != "" {
		why := sample.Skipped
		if sample.TotalSent > 0 {
			why += fmt.Sprintf(". Requests sent: %d", sample.TotalSent)
		}
		if sample.LeftOut > 0 {
			why += fmt.Sprintf(". Pages left out: %d", sample.LeftOut)
		}
		skipPages(out, why)
		return
	}
	candidate := sample.Builds.Candidate
	if err != nil || candidate == nil || candidate.Sent == 0 {
		skipPages(out, "no complete readings were available")
		return
	}
	out.Run.Load = loadReport(candidate, nil, 0, 0, &out.Run)
	out.Run.Load.LeftOut = sample.LeftOut
	limits := workload.ThresholdsOf(loadComparisonConfig(m))
	comparePages(out.Run.Load, sample, limits.P95Increase)
	// Two failures rule out a single mishap. Require at least five extra
	// failures per hundred requests, or the project's higher limit.
	for _, r := range out.Run.Load.Routes {
		if r.NotMeasured != "" || r.BeforeSent == 0 || r.Errors < 2 {
			continue
		}
		rise := float64(r.Errors*r.BeforeSent-r.BeforeErrors*r.Sent) / float64(r.Sent*r.BeforeSent)
		if rise >= math.Max(.05, limits.ErrorRateIncrease) {
			out.Run.Load.Regressed = append(out.Run.Load.Regressed, "error rate on "+r.Route)
		}
	}
}

// Judge only successful pairs. A burst of fast error pages can otherwise
// make the working version look slower.
func comparePages(l *report.Load, sample env.PageSample, limit float64) {
	pair := &sample.Builds
	l.TotalSent = sample.TotalSent

	before := map[string]load.RouteResult{}
	if pair.Baseline == nil {
		for i, row := range l.Routes {
			l.Routes[i].NotMeasured = sample.Missing[row.Route]
		}
		return
	}
	for _, b := range pair.Baseline.Routes {
		before[b.Route] = b
	}
	for i := range l.Routes {
		row := &l.Routes[i]
		b := before[row.Route]
		row.BeforeErrors, row.BeforeSent = b.Errors, b.Sent
		row.NotMeasured = sample.Missing[row.Route]
		if row.BeforeSent >= env.MinimumPairs*load.PageClients {
			row.Stopped, row.NotMeasured = row.NotMeasured, ""
		}
		if row.NotMeasured == "" {
			row.BeforeMs, row.BeforeSlowestMs = b.Latency.P50Ms, b.Latency.MaxMs
		}
	}
	rounds, failed := goodPageRounds(pair)
	control, _ := goodPageRounds(&sample.Control)
	// Every page with times is unjudged until the comparison below judges it, so
	// no way out of this function can leave the report silent about one.
	for i := range l.Routes {
		row := &l.Routes[i]
		row.Unjudged = row.NotMeasured == "" && row.BeforeSent > 0
	}
	base, candidate := workload.LoadSides(pair, workload.ProjectLoadOptions{})
	comparison, _, err := workload.JudgeSides(base, candidate, rounds, nil, workload.ComparisonThresholds{})
	if err != nil {
		return
	}
	for i := range l.Routes {
		row := &l.Routes[i]
		if row.NotMeasured != "" || row.BeforeSent == 0 {
			continue
		}
		for _, r := range comparison.Routes {
			if r.Route != row.Route {
				continue
			}
			row.FailedPairs = failed[row.Route]
			if r.Resolution.Rounds < env.MinimumPairs || r.Resolution.ChangeLow == nil {
				continue
			}

			slower := clearDelay(row.Route, control, rounds, limit, *r.Resolution.ChangeLow)
			row.Unjudged = !slower && (pairsOf(row.Route, control) < 2 || mostlySlower(row.Route, rounds, limit))
			if slower {
				row.Slower = true
				row.PairedBeforeP95Ms, row.PairedAfterP95Ms = *r.P95Baseline, *r.P95Candidate
				l.Regressed = append(l.Regressed, row.Route)
			}
		}
	}
}

// A failed request on either copy removes that page from this timing
// pair. The request still counts in the error rate.
func goodPageRounds(pair *env.LoadCompareResult) ([]workload.RoundP95, map[string]int) {
	rounds := workload.LoadRounds(pair)
	failed := map[string]int{}
	for i, p := range rounds {
		seen := map[string]bool{}
		for _, side := range []*load.Result{pair.BaselineRounds[i], pair.CandidateRounds[i]} {
			if side == nil {
				continue
			}
			for _, r := range side.Routes {
				if r.Errors > 0 && !seen[r.Route] {
					seen[r.Route] = true
					failed[r.Route]++
					delete(p.Base, r.Route)
					delete(p.Candidate, r.Route)
				}
			}
		}
	}
	return rounds, failed
}

func pairsOf(route string, rounds []workload.RoundP95) int {
	n := 0
	for _, p := range rounds {
		if p.Base[route] > 0 && p.Candidate[route] > 0 {
			n++
		}
	}
	return n
}

// A difference under ten milliseconds or a quarter of the time before is not
// worth a word, whatever the project's own limit.
const leastDelay = 10.0

func leastRise(limit float64) float64 { return math.Max(limit, .25) }

// mostlySlower reports a page that was slower in at least half of the pairs. When
// clearDelay does not call it slower, the report has to say that it is not sure.
func mostlySlower(route string, rounds []workload.RoundP95, limit float64) bool {
	n := 0
	for _, p := range rounds {
		a, b := p.Base[route], p.Candidate[route]
		if a > 0 && b > 0 && b-a > math.Max(leastDelay, a*leastRise(limit)) {
			n++
		}
	}
	return 2*n >= pairsOf(route, rounds)
}

// farApart reports that the fastest reading after the change took more than
// twice as long as the slowest one before it.
func farApart(route string, rounds []workload.RoundP95) bool {
	slowest, fastest := 0.0, math.Inf(1)
	for _, p := range rounds {
		if a, b := p.Base[route], p.Candidate[route]; a > 0 && b > 0 {
			slowest, fastest = math.Max(slowest, a), math.Min(fastest, b)
		}
	}
	return fastest > 2*slowest
}

// Demand a practical difference in every pair and a confidence interval
// above the relative limit. Double the largest same-build swing to allow
// for noise the short control sample missed.
//
// The first pair of each copy holds its first, cold read. For a slow page that
// extra time can be larger than the whole delay, so the page would hide itself:
// it is not counted when the readings are far apart. The second pair always is,
// because a copy that is still settling is slow in every pair as well.
func clearDelay(route string, control, rounds []workload.RoundP95, limit, lower float64) bool {
	noise := leastDelay
	apart := farApart(route, rounds)
	for i, p := range control {
		a, b := p.Base[route], p.Candidate[route]
		if apart && i < 2 || a <= 0 || b <= 0 {
			continue
		}
		noise = math.Max(noise, 2*math.Abs(a-b))
	}
	limit = leastRise(limit)
	if pairsOf(route, control) < 2 || lower <= limit {
		return false
	}
	for _, p := range rounds {
		a, b := p.Base[route], p.Candidate[route]
		if a <= 0 || b <= 0 {
			continue
		}
		if b-a <= math.Max(noise, a*limit) {
			return false
		}
	}
	return pairsOf(route, rounds) >= env.MinimumPairs
}
