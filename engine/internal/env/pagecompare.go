package env

import (
	"context"
	"net/http"
	"net/http/httptrace"
	"runtime"
	"slices"
	"sync/atomic"
	"time"

	"github.com/antifailure/antifailure/engine/internal/load"
)

// PageCheck reads only the sessions of workflows that already ran.
type PageCheck struct {
	URL       string
	Visits    *PageVisits
	Workflows []WorkflowResult
}

type PageSample struct {
	Control, Builds LoadCompareResult
	Skipped         string
	LeftOut         int
	TotalSent       int
	Missing         map[string]string
}

func (o *Orchestrator) CheckPages(ctx context.Context, in PageCheck) (out PageSample, err error) {
	v := in.Visits
	if v == nil || runtime.GOOS == "windows" && v.pages == nil {
		out.Skipped = "this system cannot capture workflow sessions"
		return out, nil
	}
	shape, current, prior, total := v.shape(in.URL, in.Workflows)
	shape, _ = shape.Safe(o.SafeRoutes())
	forms := slices.Clone(v.signIn)
	for _, p := range o.opts.Manifest.Personas {
		if p.SignInPath != "" {
			forms = append(forms, p.SignInPath)
		}
	}
	shape.Routes = slices.DeleteFunc(shape.Routes, func(r load.Route) bool { return accountPath(r.Path, forms) })
	shape.Routes = shape.Routes[:min(len(shape.Routes), 4)]
	out.LeftOut = total - len(shape.Routes)
	if len(shape.Routes) == 0 || in.URL == "" {
		out.Skipped = "no safe read-only page was available"
		return out, nil
	}
	sample := PageSampler{Candidate: in.URL, Shape: shape, headers: current, baseHeaders: prior, pause: 100 * time.Millisecond}
	sample.Compare(ctx, v.base, &out)
	return out, nil
}

// PageSampler sends one fixed set of pages in every round.
type PageSampler struct {
	Candidate            string
	Shape                load.Shape
	headers, baseHeaders map[string]http.Header
	pause                time.Duration
}

func poolPages(a, b *load.Result) *load.Result {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	// Both are live samples, never decoded reports.
	merged, err := load.Merge(a, b)
	if err != nil {
		panic(err)
	}
	return merged
}

// Six complete pairs are needed for either rate or time comparisons.
const MinimumPairs = 6

func addRound(rounds *[]*load.Result, index int, r *load.Result) {
	if len(*rounds) == index {
		*rounds = append(*rounds, r)
	} else {
		(*rounds)[index] = poolPages((*rounds)[index], r)
	}
}

// Compare gives both copies the same page sequence. Alternating which
// goes first balances drift. Commit a reading only after both bursts end.
func (s PageSampler) Compare(ctx context.Context, base string, out *PageSample) {
	// Count writes on both copies, including tuning and unfinished rounds.
	var sent atomic.Int64
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			sent.Add(1)
		}
	}})
	defer func() { out.TotalSent = int(sent.Load()) }()
	out.Missing = map[string]string{}
	const tuning = 4
	order := compareOrder(tuning + 10)
	for _, r := range s.Shape.Routes {
		name := r.String()
		for round := 0; round < len(order)/2; round++ {
			var before, after *load.Result
			var why string
			for _, side := range order[2*round : 2*round+2] {
				if ctx.Err() != nil {
					why = "the time ran out"
					break
				}
				var stop string
				if side == sideCandidate {
					after, stop = load.SamplePage(ctx, s.Candidate, r, s.headers[name], s.pause)
				} else if base != "" {
					before, stop = load.SamplePage(ctx, base, r, s.baseHeaders[name], s.pause)
				}
				if stop != "" {
					why = stop
				}
			}
			if why != "" {
				out.Missing[name] = why
				break
			}
			if base == "" {
				out.Builds.Candidate = poolPages(out.Builds.Candidate, after)
				if round == MinimumPairs-1 {
					break
				}
				continue
			}
			if round < tuning {
				rounds := &out.Control.BaselineRounds
				if round%2 != 0 {
					rounds = &out.Control.CandidateRounds
				}
				addRound(rounds, round/2*2, before)
				addRound(rounds, round/2*2+1, after)
				continue
			}
			k := round - tuning
			addRound(&out.Builds.BaselineRounds, k, before)
			addRound(&out.Builds.CandidateRounds, k, after)
			out.Builds.Baseline = poolPages(out.Builds.Baseline, before)
			out.Builds.Candidate = poolPages(out.Builds.Candidate, after)
		}
	}
	for _, r := range s.Shape.Routes {
		if why := out.Missing[r.String()]; why != "" {
			if out.Builds.Candidate == nil {
				out.Skipped = why
				return
			}
			if !slices.Contains(out.Builds.Candidate.Exercised, r.String()) {
				out.Builds.Candidate.Routes = append(out.Builds.Candidate.Routes, load.RouteResult{Route: r.String()})
			}
		}
	}
}
