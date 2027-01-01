package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/report"
)

type measuredCopy struct {
	*fakeCopy
	sample env.PageSample
}

func (c measuredCopy) CheckPages(context.Context, env.PageCheck) (env.PageSample, error) {
	return c.sample, nil
}

func pageResult(t *testing.T, s env.PageSample) report.Run {
	f := measuredCopy{newFakeCopy(), s}
	out := &checked{}
	out.Run.Workflows = []report.Workflow{{Name: "orders", Verdict: "pass"}}
	checkPages(t.Context(), f, f.m, out, env.PageCheck{})
	return out.Run
}
func TestTrafficLimit(t *testing.T) {
	run := pageResult(t, env.PageSample{Skipped: "no safe read-only page was available"})
	require.Equal(t, "ready", run.Conclude(defaultGate()).Answer)
}
func TestTrafficHelp(t *testing.T) {
	c := newCICommand(&Env{})
	require.Contains(t, c.Flags().Lookup("load-during-agents").Usage, "full load")
	require.Contains(t, c.Long, "short test always")
}
func TestTrafficHidden(t *testing.T) {
	const marker = "Zx9Qw3Lp7Rt2Mv8Nb5Kc4"
	s := env.PageSample{LeftOut: 1, Builds: env.LoadCompareResult{Candidate: &load.Result{Sent: 1}, RefusedCandidate: []load.Route{{Method: "GET", Path: "/reset/" + marker}}}}
	for _, why := range []string{"", "no safe read-only page was available"} {
		s.Skipped = why
		run := pageResult(t, s)
		b, err := json.Marshal(run)
		require.NoError(t, err)
		require.False(t, strings.Contains(string(b)+run.Comment(), marker))
		require.NotContains(t, run.Comment(), "named them safe")
		require.Contains(t, run.Comment(), "Pages left out: 1")
		require.Equal(t, "ready", run.Conclude(defaultGate()).Answer)
	}
}
func TestTrafficSummary(t *testing.T) {
	r := &load.Result{Sent: 6, Routes: []load.RouteResult{{Route: "GET /orders", Sent: 6, Latency: load.Percentiles([]float64{10, 10, 10, 100, 100, 100})}}}
	s := env.PageSample{Builds: env.LoadCompareResult{Candidate: r, Baseline: r}}
	for _, v := range []float64{10, 10, 10, 100, 100, 100} {
		x := &load.Result{Routes: []load.RouteResult{{Route: "GET /orders", Latency: load.Latency{P95Ms: v}}}}
		s.Builds.BaselineRounds = append(s.Builds.BaselineRounds, x)
		s.Builds.CandidateRounds = append(s.Builds.CandidateRounds, x)
	}
	body := pageResult(t, s).LoadSection()
	require.NotContains(t, body, "95 percent")
	require.Contains(t, body, "middle 10ms before, 10ms after")
	require.Contains(t, body, "slowest 100ms before, 100ms after")
}
func TestTrafficBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "200")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		time.Sleep(45 * time.Millisecond)
		_, _ = w.Write([]byte("short"))
	}))
	defer srv.Close()
	shape, _ := load.ShapeFromSafeRoutes([]string{"GET /orders"})
	result, why := load.SamplePage(t.Context(), srv.URL, shape.Routes[0], nil, 0)
	require.Empty(t, why)
	require.Equal(t, 2, result.Routes[0].Errors)
	require.Zero(t, result.Overall)
	require.Zero(t, result.Routes[0].Latency)
}

func TestShortRates(t *testing.T) {
	side := func(n, bad int) *load.Result {
		return &load.Result{Sent: n, ErrorRate: float64(bad) / float64(n), Routes: []load.RouteResult{{Route: "GET /docs", Sent: n, Errors: bad}}}
	}
	for _, tc := range []struct {
		before, after, sent int
		fail                bool
	}{
		{1, 26, 26, true}, {1, 2, 26, false}, {0, 1, 10, false}, {0, 2, 40, true}, {0, 2, 41, false}, {7, 14, 26, false}, {7, 15, 26, true}, {-1, 26, 26, false},
	} {
		s := env.PageSample{Builds: env.LoadCompareResult{Candidate: side(tc.sent, tc.after)}}
		if tc.before >= 0 {
			s.Builds.Baseline = side(14, tc.before)
		}
		run := pageResult(t, s)
		require.Equal(t, tc.fail, loadFinding(run.Load, defaultGate()) != nil, "before %d/14 after %d/%d", tc.before, tc.after, tc.sent)
	}
}

func TestShortRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/docs/", http.StatusMovedPermanently)
	}))
	defer srv.Close()
	shape, _ := load.ShapeFromSafeRoutes([]string{"GET /docs"})
	x, why := load.SamplePage(t.Context(), srv.URL, shape.Routes[0], nil, 0)
	require.Nil(t, x)
	require.Equal(t, "the page sent us elsewhere", why)
}
func TestMatchedTraffic(t *testing.T) {
	for _, mode := range []string{"balanced", "same", "one in ten", "expired", "base expired", "calibration", "limited", "base limited", "later", "early", "first", "five", "six"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var counts [2]atomic.Int32
			site := func(i int) *httptest.Server {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					// The clock of Windows moves in steps, and an answer inside one step
					// took no time at all. A sleep ends only after the clock has moved.
					time.Sleep(time.Millisecond)
					n := counts[i].Add(1)
					switch {
					case mode == "same", mode == "one in ten" && i == 1 && n%10 == 0:
						w.WriteHeader(500)
						return
					case mode == "expired" && n > 12:
						w.WriteHeader(401)
						return
					case mode == "base expired" && i == 0 && n > 12:
						w.WriteHeader(403)
						return
					}
					if mode == "limited" && n > 20 || mode == "first" && i == 1 || mode == "base limited" && i == 0 || mode == "later" && i == 1 && n > 12 {
						w.WriteHeader(429)
						return
					}
					if mode == "early" && i == 0 && n > 8 || mode == "five" && n > 18 || mode == "six" && n > 20 {
						// An answer sent now could still arrive before the end does, and the
						// pair would count. So none is sent.
						cancel()
						<-r.Context().Done()
						return
					}
					if i == 1 && ((mode == "calibration" || mode == "early") && n <= 2 || mode == "five" || mode == "six") {
						w.WriteHeader(500)
					}
				}))
				t.Cleanup(srv.Close)
				return srv
			}
			base, now := site(0), site(1)
			shape, _ := load.ShapeFromSafeRoutes([]string{"GET /orders"})
			sampler := env.PageSampler{Candidate: now.URL, Shape: shape}
			var sample env.PageSample

			sampler.Compare(ctx, base.URL, &sample)
			run := pageResult(t, sample)
			found := loadFinding(run.Load, defaultGate()) != nil
			require.Equal(t, mode == "six" || mode == "one in ten", found)
			switch mode {
			case "one in ten":
				require.Equal(t, 2, run.Load.Routes[0].Errors)
			case "expired", "base expired":
				require.Contains(t, run.Comment(), "the page refused access")
			case "five":
				require.Contains(t, run.Comment(), "not measured, the time ran out")
				require.Equal(t, 10, run.Load.Sent)
				require.Equal(t, 10, run.Load.Routes[0].Errors)
			case "early":
				require.Nil(t, run.Load)
				require.Contains(t, run.Comment(), "time ran out")
			case "limited", "first", "base limited", "later":
				require.Contains(t, run.Comment(), "rate limit")
				require.Equal(t, counts[0].Load(), counts[1].Load())
				require.LessOrEqual(t, counts[1].Load(), int32(22))
				if mode == "limited" {
					require.Empty(t, run.Load.Routes[0].NotMeasured)
					require.Positive(t, run.Load.Routes[0].BeforeMs)
					require.Equal(t, 12, run.Load.Sent)
				}
			case "balanced", "calibration":
				require.Equal(t, counts[0].Load(), counts[1].Load())
				require.Contains(t, run.Comment(), "56 requests")
				require.Equal(t, 20, run.Load.Routes[0].BeforeSent)
				require.Equal(t, int(counts[0].Load()+counts[1].Load()), run.Load.TotalSent)
				require.Zero(t, run.Load.Routes[0].Errors)
			}
		})
	}
}

func TestPagesAdvisory(t *testing.T) {
	for _, status := range []int{429, 403, 401} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		shape, _ := load.ShapeFromSafeRoutes([]string{"GET /orders"})
		var sample env.PageSample
		env.PageSampler{Candidate: srv.URL, Shape: shape}.Compare(t.Context(), srv.URL, &sample)
		srv.Close()
		run := pageResult(t, sample)
		t.Run(http.StatusText(status), func(t *testing.T) {
			if status == 403 || status == 401 {
				require.Contains(t, run.Comment(), "the page refused access")
				require.NotContains(t, run.Comment(), "login ended")
			}
			require.Equal(t, "pass", run.Verdict())
			require.Equal(t, "ready", run.Conclude(defaultGate()).Answer)
			require.Contains(t, run.Comment(), "Pages not measured, because")
			require.Contains(t, run.Comment(), "Requests sent: 4")
			require.Nil(t, run.Load)
		})
	}
}

func pageReading(ms float64) *load.Result {
	return &load.Result{Sent: 2, Clients: 2, Routes: []load.RouteResult{{Route: "GET /orders", Sent: 2, Latency: load.Latency{P50Ms: 10, P95Ms: ms, MaxMs: ms}}}}
}

func TestSlowPageWords(t *testing.T) {
	sample := env.PageSample{Builds: env.LoadCompareResult{Baseline: pageReading(30), Candidate: pageReading(120)}}
	for range 6 {
		sample.Builds.BaselineRounds = append(sample.Builds.BaselineRounds, pageReading(20))
		sample.Builds.CandidateRounds = append(sample.Builds.CandidateRounds, pageReading(100))
		sample.Control.BaselineRounds = append(sample.Control.BaselineRounds, pageReading(20))
		sample.Control.CandidateRounds = append(sample.Control.CandidateRounds, pageReading(20))
	}
	run := pageResult(t, sample)
	finding := loadFinding(run.Load, defaultGate())
	require.NotNil(t, finding)
	require.Contains(t, finding.Detail, "p95")
	require.Contains(t, finding.Detail, "20.00ms before and 100.00ms after")
	require.Contains(t, run.Comment(), "p95 20ms before, 100ms after")
	require.Contains(t, run.Comment(), "two requests at the same time")
}

func TestSlowWithErrors(t *testing.T) {
	for _, good := range []int{5, 6, 8} {
		sample := env.PageSample{Builds: env.LoadCompareResult{Baseline: pageReading(20), Candidate: pageReading(100)}}
		sample.Builds.Candidate.Sent = 20
		sample.Builds.Candidate.Routes[0].Sent = 20
		sample.Builds.Candidate.Routes[0].Errors = 10 - good
		for i := range 10 {
			after := pageReading(100)
			if i >= good {
				after = pageReading(1)
				after.Routes[0].Errors = 1
			}
			sample.Builds.BaselineRounds = append(sample.Builds.BaselineRounds, pageReading(20))
			sample.Builds.CandidateRounds = append(sample.Builds.CandidateRounds, after)
			sample.Control.BaselineRounds = append(sample.Control.BaselineRounds, pageReading(20))
			sample.Control.CandidateRounds = append(sample.Control.CandidateRounds, pageReading(20))
		}
		run := pageResult(t, sample)
		require.Equal(t, good >= 6, run.Load.Routes[0].Slower)
		require.Equal(t, good < 6, strings.Contains(run.Comment(), "These readings cannot tell if it got slower."))
		if good == 8 {
			require.Contains(t, run.Comment(), "2 pairs with failed requests")
		}
	}
}

// Every calibration round failed, so nobody knows how much these times vary.
func TestTimesWithoutANormalAreNotJudged(t *testing.T) {
	sample := env.PageSample{Builds: env.LoadCompareResult{Baseline: pageReading(20), Candidate: pageReading(100)}}
	for i := range 10 {
		sample.Builds.BaselineRounds = append(sample.Builds.BaselineRounds, pageReading(20))
		sample.Builds.CandidateRounds = append(sample.Builds.CandidateRounds, pageReading(100))
		if i < 4 {
			failed := pageReading(20)
			failed.Routes[0].Errors = 1
			sample.Control.BaselineRounds = append(sample.Control.BaselineRounds, failed)
			sample.Control.CandidateRounds = append(sample.Control.CandidateRounds, failed)
		}
	}
	run := pageResult(t, sample)
	require.False(t, run.Load.Routes[0].Slower)
	require.Contains(t, run.Comment(), "These readings cannot tell if it got slower.")
}

// The first read of a slow page is a cold one. Its extra time was taken for the
// noise of the machine, so a page a hundred times slower was not called slower,
// and the report said nothing about it. A copy that is still settling after its
// database started again is slow in every pair too, and must not be blamed.
func TestAPageSlowerInHalfItsPairsIsNeverMetWithSilence(t *testing.T) {
	const unsure = "These readings cannot tell if it got slower."
	ten := func(ms float64, first ...float64) []float64 {
		for len(first) < 10 {
			first = append(first, ms)
		}
		return first
	}
	for name, tc := range map[string]struct {
		before         float64
		tuning         [4]float64 // of the copy with the change
		after          []float64
		slower, unsure bool
	}{
		"a cold first read does not hide it":      {before: 1, tuning: [4]float64{230, 106, 106, 106}, after: ten(106), slower: true},
		"the copy is still settling":              {before: 20, tuning: [4]float64{900, 300, 260, 210}, after: []float64{180, 160, 140, 130, 120, 110, 100, 90, 80, 70}, unsure: true},
		"slower, but inside the noise":            {before: 60, tuning: [4]float64{100, 100, 130, 100}, after: ten(100), unsure: true},
		"slower, but not in every pair":           {before: 20, tuning: [4]float64{100, 100, 100, 100}, after: ten(100, 21), unsure: true},
		"slower in half the pairs":                {before: 20, tuning: [4]float64{20, 20, 20, 20}, after: ten(200, 20, 20, 20, 20, 20), unsure: true},
		"slower in fewer than half":               {before: 20, tuning: [4]float64{20, 20, 20, 20}, after: ten(20, 200, 200, 200, 200)},
		"the same time":                           {before: 20, tuning: [4]float64{20, 20, 20, 20}, after: ten(20)},
		"three times a time that nobody can feel": {before: 1, tuning: [4]float64{3, 3, 3, 3}, after: ten(3)},
	} {
		t.Run(name, func(t *testing.T) {
			sample := env.PageSample{Builds: env.LoadCompareResult{Baseline: pageReading(tc.before), Candidate: pageReading(tc.after[9])}}
			for _, after := range tc.after {
				sample.Builds.BaselineRounds = append(sample.Builds.BaselineRounds, pageReading(tc.before))
				sample.Builds.CandidateRounds = append(sample.Builds.CandidateRounds, pageReading(after))
			}
			old := pageReading(tc.before)
			sample.Control.BaselineRounds = []*load.Result{old, pageReading(tc.tuning[0]), old, pageReading(tc.tuning[2])}
			sample.Control.CandidateRounds = []*load.Result{old, pageReading(tc.tuning[1]), old, pageReading(tc.tuning[3])}
			run := pageResult(t, sample)
			require.Equal(t, tc.slower, run.Load.Routes[0].Slower, run.Comment())
			require.Equal(t, tc.unsure, strings.Contains(run.Comment(), unsure), run.Comment())
		})
	}
}
