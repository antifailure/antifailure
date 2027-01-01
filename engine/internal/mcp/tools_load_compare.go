package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The compare profile of run_load_test. The measurement and the verdict are the ones
// of 'af load compare'. Only the words are its own, because the ones made for a
// terminal quote routes and branch names.

var (
	errNoComparison  = errors.New("antifailure.yaml has no load.comparison block")
	errComparisonOff = errors.New("load.comparison.enabled is false")
	errNoLoadJudge   = errors.New("this server was started without a way to judge a comparison")
)

// ComparedRoute is one route on both sides. A nil number was not measured.
type ComparedRoute struct {
	Route                         string
	OnBase, OnThis                bool
	BaseP95Ms, P95Ms              *float64
	Change, ChangeLow, ChangeHigh *float64
}

// ComparedLimit is one limit of load.comparison.thresholds and what it says.
// Route is empty for a limit on the whole run.
type ComparedLimit struct {
	Name, Route, Verdict string
	Limit                float64
	Observed             *float64
	// TooClose says that both sides were measured and the noise was larger than
	// what the limit asks about.
	TooClose bool
}

// LoadJudgement is a comparison after the project's limits were applied to it.
type LoadJudgement struct {
	Verdict string
	Routes  []ComparedRoute
	Limits  []ComparedLimit
}

// JudgeLoad applies the limits to a measured comparison. The command hands it in,
// because the judge is part of the workload runner, which only the command line
// reaches. tools/paritycheck holds that.
type JudgeLoad func(res *env.LoadCompareResult, cfg *schema.LoadComparison) (LoadJudgement, error)

// loadComparison is a judged comparison and how it was measured.
type loadComparison struct {
	LoadJudgement
	Rounds int
	// BaseLeft says that the base environment could not be deleted.
	BaseLeft bool
	Leftover []env.Leftover
}

func (f *orchestratorFactory) compareLoad(
	ctx context.Context, o *env.Orchestrator, req loadRequest,
) (*loadComparison, error) {
	m := f.project.Manifest
	if m == nil || m.Load == nil || m.Load.Comparison == nil {
		return nil, errNoComparison
	}
	cfg := m.Load.Comparison
	if cfg.Enabled != nil && !*cfg.Enabled {
		return nil, errComparisonOff
	}
	if f.cfg.JudgeLoad == nil {
		return nil, errNoLoadJudge
	}
	res, err := o.LoadCompare(ctx, env.LoadCompareOptions{
		Baseline: cfg.Baseline, BaseRef: cfg.BaseRef,
		Duration: req.Duration, Scale: req.Scale, Seed: req.Seed,
	})
	if err != nil {
		return nil, err
	}
	judged, err := f.cfg.JudgeLoad(res, cfg)
	if err != nil {
		return nil, err
	}
	return &loadComparison{LoadJudgement: judged, Rounds: res.Rounds, BaseLeft: !res.BaselineTornDown, Leftover: res.Leftover}, nil
}

// compareFault explains why a comparison did not happen, when it was asked for.
func compareFault(req loadRequest, err error) *Fault {
	if req.Profile != profileCompare {
		return nil
	}
	switch {
	case errors.Is(err, errNoComparison):
		return faultf(FaultInvalidArgument, "antifailure.yaml has no load.comparison block, so nothing says "+
			"which version to compare with. Ask the person before you add one with enabled: true.")
	case errors.Is(err, errComparisonOff):
		return faultf(FaultInvalidArgument, "antifailure.yaml turns this comparison off with "+
			"load.comparison.enabled: false. Do not turn it on without asking the person.")
	case errors.Is(err, env.ErrLoadBaselineNothingVaried):
		return faultf(FaultInvalidArgument, "This branch is the same commit as its base branch, so there is nothing "+
			"to compare. A change counts only when it is committed.")
	}
	return &Fault{
		Code: FaultSafetyUnavailable,
		Detail: "The comparison did not finish, so it says nothing about the speed of this " +
			"change. Run 'af load compare' in a terminal to read why. The base branch's " +
			"app copy may still be there: inspect_environments lists it.",
		Retryable: true,
		wrapped:   err,
	}
}

type loadComparisonDoc struct {
	Profile     string               `json:"profile"`
	Rounds      int                  `json:"rounds_per_side"`
	Routes      []comparedRouteDoc   `json:"routes"`
	RoutesTotal int                  `json:"routes_total"`
	Limits      []comparisonLimitDoc `json:"limits"`
	LimitsTotal int                  `json:"limits_total"`
	Notes       []string             `json:"notes"`
	BaseLeft    []string             `json:"base_environment_left,omitempty"`
}

// comparedRouteDoc is one route on both sides. A number is absent when that side
// did not measure it, and that is not zero.
type comparedRouteDoc struct {
	Route      string   `json:"route"`
	OnBase     bool     `json:"on_base_branch"`
	OnThis     bool     `json:"on_this_branch"`
	BaseP95Ms  *float64 `json:"base_p95_ms,omitempty"`
	P95Ms      *float64 `json:"p95_ms,omitempty"`
	Change     *float64 `json:"p95_change,omitempty"`
	ChangeLow  *float64 `json:"p95_change_low,omitempty"`
	ChangeHigh *float64 `json:"p95_change_high,omitempty"`
}

type comparisonLimitDoc struct {
	Limit    string   `json:"limit"`
	Route    string   `json:"route,omitempty"`
	Value    float64  `json:"value"`
	Observed *float64 `json:"observed,omitempty"`
	Verdict  string   `json:"verdict"`
	Says     string   `json:"says"`
}

// comparedRoute is a route when it looks like one. antifailure.yaml or a record of
// production's traffic wrote it.
func comparedRoute(route string) string {
	if route == "" {
		return ""
	}
	if at := matching(routePattern, route); at != "" {
		return at
	}
	return heldBack
}

func limitSays(v ComparedLimit) string {
	switch {
	case v.Verdict == report.VerdictFail:
		return "Over the limit."
	case v.Verdict == report.VerdictPass:
		return "Within the limit."
	case v.TooClose:
		return "Too close to say. A longer duration_seconds makes the margin smaller."
	default:
		return "Not measured on both sides."
	}
}

func describeLoadComparison(c *loadComparison, hypothesis string) (string, *ResultBody) {
	doc := &loadComparisonDoc{
		Profile: profileCompare, Rounds: c.Rounds,
		Routes: []comparedRouteDoc{}, RoutesTotal: len(c.Routes),
		Limits: []comparisonLimitDoc{}, LimitsTotal: len(c.Limits),
		Notes: []string{
			"A change is a fraction: 0.5 is 50 percent slower than on the base branch. Low and high are the margin of error.",
			"Both sides start from the same safe database copy and get the same requests. " +
				"They take turns on one machine, so other work on it can still move a " +
				"number.",
		},
	}
	for _, r := range c.Routes {
		if len(doc.Routes) == maxRoutesReported {
			doc.Notes = append(doc.Notes, "Not every route is shown. Run 'af load compare' in a terminal to read them all.")
			break
		}
		doc.Routes = append(doc.Routes, comparedRouteDoc{
			Route: comparedRoute(r.Route), OnBase: r.OnBase, OnThis: r.OnThis,
			BaseP95Ms: r.BaseP95Ms, P95Ms: r.P95Ms, Change: r.Change,
			ChangeLow: r.ChangeLow, ChangeHigh: r.ChangeHigh,
		})
	}
	// What is over a limit comes first, so that a long list cannot cut it off.
	over := 0
	var rest []comparisonLimitDoc
	for _, v := range c.Limits {
		row := comparisonLimitDoc{
			Limit: v.Name, Route: comparedRoute(v.Route), Value: v.Limit,
			Observed: v.Observed, Verdict: knownVerdict(v.Verdict), Says: limitSays(v),
		}
		if v.Verdict == report.VerdictFail {
			over++
			doc.Limits = append(doc.Limits, row)
			continue
		}
		rest = append(rest, row)
	}
	doc.Limits = append(doc.Limits, rest...)
	if len(doc.Limits) > maxRoutesReported {
		doc.Limits = doc.Limits[:maxRoutesReported]
	}
	if c.BaseLeft {
		doc.Notes = append(doc.Notes, "The base branch's app copy could not be deleted. "+
			"inspect_environments lists it.")
		doc.BaseLeft = namedLeftover(c.Leftover)
	}

	native := knownVerdict(c.Verdict)
	body := &ResultBody{
		Detail: doc,
		Metrics: []Metric{
			{Name: "routes_compared", Value: float64(len(c.Routes)), Unit: "routes"},
			{Name: "limits_crossed", Value: float64(over), Unit: "limits", Threshold: new(float64), Breached: over > 0},
		},
		Evidence: []Evidence{{
			URI: "af://load/" + profileCompare, Kind: "command",
			Note: "Run af load compare -o json for the whole comparison.",
		}},
	}
	var findings []report.Finding
	var says string
	switch {
	case len(c.Limits) == 0:
		says = "Both sides were measured, but load.comparison.thresholds sets no limit, so nothing was judged. This is not a pass."
	case native == report.VerdictFail:
		says = fmt.Sprintf("This change crossed %d %s against the base branch.", over, plural(over, "limit", "limits"))
		// The same level as the command, which fails on every crossed limit.
		findings = []report.Finding{{
			Rule: ruleLoadRegression, Level: report.LevelFail, Count: over,
			Title: "This change is slower or less reliable under load than the base branch.",
			Fix:   "Read the limits in the detail, and fix what made those routes slower.",
		}}
	case native == report.VerdictPass:
		says = "No limit against the base branch was crossed."
	default:
		says = "Not every limit could be answered, so this is not a pass."
	}
	body.Findings = boundFindings(findings)
	if hypothesis != "" {
		says += fmt.Sprintf(" What you said you expected, which nothing checked: %q.", neutralize(hypothesis, 500))
	}
	body.Summary = strings.TrimSpace(says)
	return native, body
}
