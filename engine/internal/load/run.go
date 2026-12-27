package load

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// Options configure a run.
type Options struct {
	// BaseURL is where the environment is.
	BaseURL string
	// Shape is the traffic mix.
	Shape Shape
	// Scale multiplies production's rate. One reproduces it; a tenth is what
	// a pull request check usually wants.
	Scale float64
	// Duration is how long to send for.
	Duration time.Duration
	// Concurrency bounds requests in flight. It is a ceiling rather than a
	// target: the rate decides how many are sent, and this stops a slow
	// application from queueing an unbounded number of them.
	Concurrency int
	// Seed makes two runs send the same sequence.
	Seed int64
	// Clock is the time source.
	Clock clock.Clock
	// Progress receives a line every second, and may be nil.
	Progress func(Progress)
	// Baselines says where the per route p95 comparisons came from, when they
	// did not come from the shape itself. It is carried into the result and
	// printed, because a threshold that fires has to be able to say what it
	// fired against, and a baseline recorded on another day is a different
	// claim from one measured in the same file the traffic came from.
	Baselines string
	// Cover sends every distinct route of the shape at least once before the
	// random picker takes over. A smoke sets it: a sample of five requests over
	// ten seconds can miss a declared route entirely, and a route that was never
	// sent is one the smoke silently failed to check. Each covering request goes
	// out at the normal pacing, and a run that is past its duration keeps going
	// only until the last uncovered route has been sent.
	Cover bool
}

// Progress is how far along a run is.
type Progress struct {
	Elapsed  time.Duration
	Sent     int
	Errors   int
	P95Ms    float64
	Inflight int
}

// Result is what a run measured.
type Result struct {
	// Clients limits simultaneous requests.
	Clients int `json:"-"`

	// Source says where the traffic mix came from, so a reader can tell
	// production's shape from the default. Shape.Source has claimed since it
	// was written that it exists "so a report can say whether it is real
	// traffic or a guess", and until this field nothing carried it out of the
	// run: the comment described an intention rather than a behaviour.
	Source string `json:"source,omitempty"`
	// TargetRate is the arrival rate the run aimed for, which is the shape's
	// rate times the scale. Rate below is what was achieved, and the gap
	// between the two is the first thing worth looking at.
	TargetRate float64 `json:"target_rate,omitempty"`
	// Sent is how many requests completed, successfully or not.
	Sent int `json:"sent"`
	// Duration is how long the run took.
	Duration time.Duration `json:"-"`
	// Rate is the achieved requests per second, which is not the target when
	// the application could not keep up. Reporting the target instead is how
	// a load test says everything was fine while the queue grew.
	Rate float64 `json:"rate"`
	// Routes are the per route measurements.
	Routes []RouteResult `json:"routes"`
	// Errors counts responses that were not a success, by reason.
	Errors map[string]int `json:"errors,omitempty"`
	// ErrorRate is the share of requests that failed.
	ErrorRate float64 `json:"error_rate"`
	// Overall is every request together.
	Overall Latency `json:"overall"`
	// Baselines says where the per route p95 comparisons came from, empty when
	// they came from the shape itself.
	Baselines string `json:"baselines,omitempty"`
	// Exercised lists the distinct routes that were sent, sorted. A reader of a
	// report needs this to tell a run that checked every declared route from one
	// that checked the root and called it a smoke.
	Exercised []string `json:"exercised,omitempty"`
	// Unsent lists the shape's routes that a covering run did not send, which
	// happens only when the run was cancelled before it reached them. Empty when
	// coverage was not requested.
	Unsent []string `json:"unsent,omitempty"`

	// raw is every latency this run measured, per route, kept so that two
	// runs can be combined into one distribution by Merge. Unexported and so
	// never in a document: a result read back from JSON carries percentiles
	// and nothing else, and Merge refuses one rather than averaging
	// percentiles, which is not a percentile of anything.
	raw *rawSamples
}

// rawSamples is what finish had in hand before it reduced it to percentiles.
type rawSamples struct {
	byRoute  map[string][]float64
	all      []float64
	baseline map[string]float64
}

// RouteResult is one route's measurement.
type RouteResult struct {
	Route   string  `json:"route"`
	Sent    int     `json:"sent"`
	Errors  int     `json:"errors"`
	Latency Latency `json:"latency"`
	// BaselineP95Ms is what production serves it in, when known.
	BaselineP95Ms float64 `json:"baseline_p95_ms,omitempty"`
	// P95Increase is how much slower this environment is, as a ratio. Zero
	// when there is no baseline to compare against, which is said rather than
	// reported as no change.
	P95Increase float64 `json:"p95_increase,omitempty"`
	// HasBaseline distinguishes no change from nothing to compare with.
	HasBaseline bool `json:"has_baseline"`
}

// Latency is a distribution.
//
// Percentiles rather than an average, because an average hides the tail and
// the tail is what a user notices. A p50 that halves while the p99 doubles is
// a regression that an average reports as an improvement.
type Latency struct {
	P50Ms float64 `json:"p50_ms"`
	P90Ms float64 `json:"p90_ms"`
	P95Ms float64 `json:"p95_ms"`
	P99Ms float64 `json:"p99_ms"`
	MaxMs float64 `json:"max_ms"`
}

// Bounds on coverage. A smoke that has to send every route of a shape is
// allowed to run past its deadline to do it, but only so far: a shape with
// hundreds of routes would otherwise hold the whole check open for as long as
// it took to visit each one at the pacing rate.
const (
	// coverGrace is how far past the deadline a covering run may keep sending.
	coverGrace = 30 * time.Second
	// maxCoverRoutes caps the covering requests a single run sends. Routes past
	// the cap are not sent, and Result.Unsent names them.
	maxCoverRoutes = 200
)

// fixedRouteSource says whether the shape's route list is the whole of what
// production sends, so covering every route means something. An access log or
// an OTLP trace has an open-ended set of routes, and "every route" has no end
// there, so coverage does not apply to it.
func fixedRouteSource(source string) bool {
	return source == "safe_routes" || source == "default"
}

// Run sends the shape at the environment and measures what came back.
func Run(ctx context.Context, opts Options) (*Result, error) {
	// Coverage only applies to a shape whose route count the manifest fixes.
	// For any other source it is as if it had not been asked for, and the run
	// samples as it always did.
	opts.Cover = opts.Cover && fixedRouteSource(opts.Shape.Source)
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}
	if opts.Scale <= 0 {
		opts.Scale = 1
	}
	if opts.Duration <= 0 {
		opts.Duration = 30 * time.Second
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = 20
	}

	picker, err := NewPicker(opts.Shape.Routes, opts.Seed)
	if err != nil {
		return nil, err
	}
	rate := opts.Shape.RequestsPerSecond * opts.Scale

	client := loadClient(opts.Concurrency)

	// A finished run does not keep its sockets. Both transports here are
	// private to the run, so every keep alive connection the run opened stays
	// open after the last request, with its readLoop and writeLoop goroutines
	// still parked on it. In production that is a run holding file descriptors
	// it no longer uses. In the tests it is why this package goes red at
	// random: `goleak.VerifyTestMain` in goleak_test.go sees those two
	// goroutines per connection and cannot know they are idle.
	//
	// The transport now comes from airgap.Transport, which clones the standard
	// library's default and therefore does carry a 90 second IdleConnTimeout
	// where the hand built transport this replaced carried none. That shortens
	// the window rather than closing it, and 90 seconds is long after a run has
	// returned, so the explicit close below stays.
	//
	// WHAT IS PROVEN AND WHAT IS NOT. Proven: the CI failure is
	// nondeterministic rather than caused by the commit it appeared on. The
	// engine tree is byte identical between d03b6c20, which was green, and
	// 2f046c9d, which failed here, and the only difference between those two
	// commits is two .tsx files under www. Also proven: a run that has
	// returned was holding idle sockets open, because these transports set no
	// IdleConnTimeout, and that is worth fixing whatever it does to the test.
	// NOT proven: that this is the cause of that failure. I could not
	// reproduce it locally in 36 runs, 15 with the fix, 15 with the fix
	// removed and 6 more under -race with it removed, and all 36 passed. So
	// this is a correct change with an unproven relationship to the red run.
	// If load goes red on goleak again, this comment is the place to start,
	// and the next step is a reproduction rather than another guess.
	defer client.CloseIdleConnections()

	m := &meter{samples: map[string][]float64{}, errors: map[string]int{}, counts: map[string]int{}, errsBy: map[string]int{}}
	sem := make(chan struct{}, opts.Concurrency)
	var wg sync.WaitGroup

	started := opts.Clock.Now()
	deadline := started.Add(opts.Duration)
	reportAt := started.Add(time.Second)

	// The routes still owed their one covering request, in shape order. They
	// are taken before the picker is asked anything, so a covered route can never
	// be skipped by the random draw.
	var uncovered []Route
	if opts.Cover {
		uncovered = distinctRoutes(opts.Shape.Routes)
	}

	// The loop ends at the deadline, unless a route is still owed a request:
	// then it runs on until that request has gone, and no further. Two bounds
	// stop the extension even when routes are still owed. The grace runs out
	// coverGrace after the deadline, and the covering requests run out at
	// maxCoverRoutes. A route neither bound let through is left in Unsent.
	hardStop := deadline.Add(coverGrace)
	coversSent := 0
	for {
		now := opts.Clock.Now()
		if len(uncovered) > 0 && coversSent >= maxCoverRoutes {
			uncovered = nil
		}
		if len(uncovered) > 0 {
			if !now.Before(hardStop) {
				break
			}
		} else if !now.Before(deadline) {
			break
		}

		select {
		case <-ctx.Done():
			wg.Wait()
			return finish(m, opts, started), ctx.Err()
		default:
		}

		var route Route
		if len(uncovered) > 0 {
			route, uncovered = uncovered[0], uncovered[1:]
			coversSent++
		} else {
			route = picker.Next()
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(r Route) {
			defer wg.Done()
			defer func() { <-sem }()
			send(ctx, client, opts.BaseURL, r, m, opts.Clock, opts.Shape.Source == "safe_routes" || opts.Shape.Source == "default")
		}(route)

		if opts.Progress != nil && !opts.Clock.Now().Before(reportAt) {
			reportAt = opts.Clock.Now().Add(time.Second)
			snapshot := m.snapshot()
			opts.Progress(Progress{
				Elapsed:  opts.Clock.Since(started).Round(time.Second),
				Sent:     snapshot.Sent,
				Errors:   int(snapshot.ErrorRate * float64(snapshot.Sent)),
				P95Ms:    snapshot.Overall.P95Ms,
				Inflight: len(sem),
			})
		}

		wait := picker.Interval(rate)
		// A run still owed coverage wakes no later than its grace. Waiting the
		// full interval past it would let the run end a whole pacing interval
		// beyond the bound the grace promises.
		if len(uncovered) > 0 {
			if left := hardStop.Sub(opts.Clock.Now()); wait > left {
				wait = left
			}
		}
		if wait > 0 {
			select {
			case <-ctx.Done():
			case <-opts.Clock.After(wait):
			}
		}
	}
	wg.Wait()
	return finish(m, opts, started), nil
}

// distinctRoutes returns each route once, in the order the shape lists them.
// Two entries that name the same method and path are one route to the
// application, so they are one coverage request, not two.
func distinctRoutes(routes []Route) []Route {
	seen := map[string]bool{}
	var out []Route
	for _, r := range routes {
		if seen[r.String()] {
			continue
		}
		seen[r.String()] = true
		out = append(out, r)
	}
	return out
}

func send(
	ctx context.Context, client *http.Client, baseURL string,
	route Route, m *meter, c clock.Clock, smoke bool,
) {
	status, elapsed, err := sendOnce(ctx, client, baseURL, route, c)
	reason := ""
	switch {
	case err != nil:
		reason = classify(err)
	case status >= 500 || (smoke && status >= 400):
		// A mix read from production contains the routes production serves,
		// and some of those answer 404 for most of their traffic. Counting a
		// 404 here would report the shape's own contents as a failure. A
		// scenario or synthetic smoke is judged differently: a declared path
		// that gets a 404 is broken rather than observed production traffic.
		reason = strconv.Itoa(status)
	}
	m.record(route.String(), elapsed, reason)
}

func loadClient(concurrency int) *http.Client {
	transport := airgap.Transport(airgap.SiteLoadTest)
	transport.MaxIdleConnsPerHost = concurrency
	// Compression off, so the numbers measure the application rather than the
	// transport's ability to compress its output.
	transport.DisableCompression = true
	return &http.Client{
		Timeout: 30 * time.Second,
		// A response cannot authorize traffic outside the selected safe route.
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     transport,
	}
}

// sendOnce performs one request and reports what came back.
//
// Shared with the scenario executor, which needs the status code rather than
// the mix's judgement of it.
func sendOnce(
	ctx context.Context, client *http.Client, baseURL string,
	route Route, c clock.Clock,
) (status int, elapsedMs float64, err error) {
	url := strings.TrimSuffix(baseURL, "/") + route.Path
	req, err := http.NewRequestWithContext(ctx, route.Method, url, nil)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %w", errMalformedRequest, err)
	}
	// Marked, so an application that wants to behave differently under
	// generated load can, and so an access log can tell the two apart.

	req.Header.Set("X-Antifailure-Load", "1")

	at := c.Now()
	resp, err := client.Do(req)
	elapsedMs = float64(c.Since(at).Microseconds()) / 1000
	if err != nil {
		return 0, elapsedMs, err
	}
	// Drained, or the connection cannot be reused and the run measures
	// connection setup rather than the application.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	return resp.StatusCode, elapsedMs, nil
}

// errMalformedRequest marks a request that could not be built at all, which is
// a fault in the shape rather than in the environment answering it.
var errMalformedRequest = errors.New("malformed request")

// classify turns a transport error into a short reason.
func classify(err error) string {
	if errors.Is(err, errMalformedRequest) {
		return "malformed request"
	}
	text := err.Error()
	switch {
	case strings.Contains(text, "context deadline exceeded"), strings.Contains(text, "Timeout"):
		return "timeout"
	case strings.Contains(text, "connection refused"):
		return "connection refused"
	case strings.Contains(text, "connection reset"):
		return "connection reset"
	case strings.Contains(text, "no such host"):
		return "name not resolved"
	default:
		return "request failed"
	}
}

// meter collects samples.
type meter struct {
	mu      sync.Mutex
	samples map[string][]float64
	counts  map[string]int
	errsBy  map[string]int
	errors  map[string]int
	all     []float64
	sent    int
	failed  int
}

func (m *meter) record(route string, ms float64, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent++
	m.counts[route]++
	if ms > 0 {
		m.samples[route] = append(m.samples[route], ms)
		m.all = append(m.all, ms)
	}
	if reason != "" {
		m.failed++
		m.errors[reason]++
		m.errsBy[route]++
	}
}

func (m *meter) snapshot() Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	res := Result{Sent: m.sent, Overall: Percentiles(m.all)}
	if m.sent > 0 {
		res.ErrorRate = float64(m.failed) / float64(m.sent)
	}
	return res
}

func finish(m *meter, opts Options, started time.Time) *Result {
	m.mu.Lock()
	defer m.mu.Unlock()

	elapsed := opts.Clock.Since(started)
	res := &Result{
		Source:     opts.Shape.Source,
		Clients:    opts.Concurrency,
		Baselines:  opts.Baselines,
		TargetRate: opts.Shape.RequestsPerSecond * opts.Scale,
		Sent:       m.sent, Duration: elapsed,
		Overall: Percentiles(m.all),
		Errors:  map[string]int{},
	}
	for route := range m.counts {
		res.Exercised = append(res.Exercised, route)
	}
	sort.Strings(res.Exercised)
	if opts.Cover {
		for _, r := range distinctRoutes(opts.Shape.Routes) {
			if m.counts[r.String()] == 0 {
				res.Unsent = append(res.Unsent, r.String())
			}
		}
	}
	for k, v := range m.errors {
		res.Errors[k] = v
	}
	if elapsed > 0 {
		// The achieved rate, not the target. Reporting the target is how a
		// load test says everything was fine while the queue grew.
		res.Rate = float64(m.sent) / elapsed.Seconds()
	}
	if m.sent > 0 {
		res.ErrorRate = float64(m.failed) / float64(m.sent)
	}

	baselines := map[string]float64{}
	for _, r := range opts.Shape.Routes {
		baselines[r.String()] = r.P95Ms
	}
	raw := &rawSamples{byRoute: map[string][]float64{}, baseline: baselines,
		all: append([]float64(nil), m.all...)}
	for route, v := range m.samples {
		raw.byRoute[route] = append([]float64(nil), v...)
	}
	res.raw = raw
	res.Routes = routeResults(raw, m.counts, m.errsBy)
	return res
}

// routeResults builds the per route table from raw samples. One function for
// a single run and for a merged one, so that the two cannot round, sort or
// compute a ratio differently and produce two tables that disagree about the
// same numbers.
func routeResults(raw *rawSamples, counts, errsBy map[string]int) []RouteResult {
	var out []RouteResult
	for route, count := range counts {
		rr := RouteResult{
			Route: route, Sent: count, Errors: errsBy[route],
			Latency: Percentiles(raw.byRoute[route]),
		}
		if base := raw.baseline[route]; base > 0 {
			rr.BaselineP95Ms = base
			rr.HasBaseline = true
			// A ratio rather than a difference, because a route that takes
			// two milliseconds and now takes four is a doubling worth seeing
			// and four milliseconds of absolute change is not.
			rr.P95Increase = rr.Latency.P95Ms/base - 1
		}
		out = append(out, rr)
	}
	sort.Slice(out, func(i, j int) bool {
		// Worst regression first, because that is the line somebody is
		// looking for and scrolling to find it is the same as not showing it.
		if out[i].P95Increase != out[j].P95Increase {
			return out[i].P95Increase > out[j].P95Increase
		}
		return out[i].Route < out[j].Route
	})
	return out
}

// ErrNoSamples is returned by Merge for a result that carries percentiles and
// no samples, which is every result that has been through a document.
var ErrNoSamples = errors.New(
	"this result carries percentiles and not the samples they were taken from, " +
		"and percentiles cannot be combined into a percentile")

// Merge combines several runs of the same shape into one result, as though the
// samples had all been taken in one run.
//
// It pools the SAMPLES and takes percentiles of the pool. It never averages
// percentiles: the mean of four p95s is not the p95 of anything, and it would
// hand the resolution gate a distribution that no run produced. Counts and
// errors add, the duration is the time actually spent sending, and the rate is
// what was sent over that time rather than any one run's rate.
//
// This exists for the base branch comparison, which sends each side in several
// short rounds interleaved with the other side's so that the order two
// environments are measured in cannot land on one side only. Each side's
// rounds are pooled back into one result here, and everything downstream,
// the difference, the resolution and the verdict, reads it exactly as it reads
// a single run.
func Merge(parts ...*Result) (*Result, error) {
	if len(parts) == 0 {
		return nil, errors.New("there are no runs to merge")
	}
	first := parts[0]
	out := &Result{
		Clients: first.Clients, Source: first.Source, Baselines: first.Baselines, TargetRate: first.TargetRate,
		Errors: map[string]int{},
	}
	raw := &rawSamples{byRoute: map[string][]float64{}, baseline: map[string]float64{}}
	counts, errsBy := map[string]int{}, map[string]int{}
	failed := 0.0
	for _, p := range parts {
		if p == nil {
			return nil, errors.New("one of the runs to merge is missing")
		}
		if p.raw == nil {
			return nil, ErrNoSamples
		}
		out.Sent += p.Sent
		out.Duration += p.Duration
		failed += p.ErrorRate * float64(p.Sent)
		for k, v := range p.Errors {
			out.Errors[k] += v
		}
		raw.all = append(raw.all, p.raw.all...)
		for route, v := range p.raw.byRoute {
			raw.byRoute[route] = append(raw.byRoute[route], v...)
		}
		for route, b := range p.raw.baseline {
			raw.baseline[route] = b
		}
		for _, r := range p.Routes {
			counts[r.Route] += r.Sent
			errsBy[r.Route] += r.Errors
		}
	}
	out.Overall = Percentiles(raw.all)
	if out.Duration > 0 {
		out.Rate = float64(out.Sent) / out.Duration.Seconds()
	}
	if out.Sent > 0 {
		out.ErrorRate = math.Round(failed) / float64(out.Sent)
	}
	out.raw = raw
	out.Routes = routeResults(raw, counts, errsBy)
	// A route is exercised if any part sent it, and unsent only if no part did.
	unsent := map[string]bool{}
	for _, p := range parts {
		for _, r := range p.Unsent {
			unsent[r] = true
		}
	}
	for route := range counts {
		out.Exercised = append(out.Exercised, route)
		delete(unsent, route)
	}
	sort.Strings(out.Exercised)
	for route := range unsent {
		out.Unsent = append(out.Unsent, route)
	}
	sort.Strings(out.Unsent)
	return out, nil
}

// Percentiles computes a distribution from samples.
//
// Exported so that a generator measuring something other than an HTTP request
// reports its latency the same way this one does. The alternative is a second
// implementation with a different rounding rule, and two percentiles in one
// report that disagree by a millisecond are two numbers nobody trusts.
func Percentiles(samples []float64) Latency {
	if len(samples) == 0 {
		return Latency{}
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	at := func(p float64) float64 {
		// The nearest rank method, which is what every other tool reports and
		// which needs no interpolation to explain.
		i := int(math.Ceil(p*float64(len(sorted)))) - 1
		if i < 0 {
			i = 0
		}
		if i >= len(sorted) {
			i = len(sorted) - 1
		}
		return sorted[i]
	}
	return Latency{
		P50Ms: at(0.50), P90Ms: at(0.90), P95Ms: at(0.95), P99Ms: at(0.99),
		MaxMs: sorted[len(sorted)-1],
	}
}

// Breach is a threshold that was exceeded.
type Breach struct {
	What     string  `json:"what"`
	Limit    float64 `json:"limit"`
	Measured float64 `json:"measured"`
	Detail   string  `json:"detail"`
}

// InertP95 reports a p95_increase threshold that was evaluated against
// nothing.
//
// Breaches skips every route with no baseline, which is right: comparing
// against nothing and calling the answer a regression is how a check becomes
// noise. But when NO route has one, the whole threshold was inert, and a run
// that reports green having compared nothing is a check everybody believes is
// running. The manifest refuses the combination that guarantees this, so what
// reaches here is the case the manifest cannot see: the default p95_increase
// under a source that carries no durations, or a trace export whose routes
// were all too thin to earn a baseline.
//
// A run that sent nothing is a different problem and says so elsewhere, so it
// is not reported as an inert threshold as well.
func (r *Result) InertP95(p95Increase float64) bool {
	if p95Increase <= 0 || len(r.Routes) == 0 {
		return false
	}
	for _, route := range r.Routes {
		if route.HasBaseline {
			return false
		}
	}
	return true
}

// Breaches reports which thresholds a result exceeded.
//
// A route with no baseline is never a breach. Comparing against nothing and
// calling the answer a regression is how a check becomes noise.
func (r *Result) Breaches(p95Increase, errorRate float64) []Breach {
	var out []Breach
	if errorRate > 0 && r.ErrorRate > errorRate {
		out = append(out, Breach{
			What: "error rate", Limit: errorRate, Measured: r.ErrorRate,
			Detail: fmt.Sprintf("%.1f percent of requests failed", r.ErrorRate*100),
		})
	}
	if p95Increase > 0 {
		for _, route := range r.Routes {
			if !route.HasBaseline || route.P95Increase <= p95Increase {
				continue
			}
			out = append(out, Breach{
				What: route.Route, Limit: p95Increase, Measured: route.P95Increase,
				Detail: fmt.Sprintf("%.0fms against a baseline of %.0fms, %.0f percent slower",
					route.Latency.P95Ms, route.BaselineP95Ms, route.P95Increase*100),
			})
		}
	}
	return out
}

// PageClients is also the number of requests per page in one paired sample.
const PageClients = 2

// SamplePage sends one burst. A refusal is a reason to stop, never
// a measurement of the page behind it.
func SamplePage(ctx context.Context, base string, route Route, headers http.Header, pause time.Duration) (*Result, string) {
	client := loadClient(PageClients)
	defer client.CloseIdleConnections()
	c := clock.New()
	started := c.Now()
	m := &meter{samples: map[string][]float64{}, errors: map[string]int{}, counts: map[string]int{}, errsBy: map[string]int{}}
	var stopped [PageClients]string
	var group sync.WaitGroup
	for i := range PageClients {
		group.Go(func() {
			status, ms, err := readPage(ctx, client, strings.TrimSuffix(base, "/")+route.Path, headers)
			reason := ""
			switch {
			case ctx.Err() != nil && err != nil:
				stopped[i] = "the time ran out"
			case status >= 300 && status < 400:
				stopped[i] = "the page sent us elsewhere"
			case status == 401 || status == 403:
				stopped[i] = "the page refused access"
			case status == 429:
				stopped[i] = "the app set a rate limit"
			case err != nil:
				reason = classify(err)
			case status >= 400:
				reason = strconv.Itoa(status)
			}
			if reason != "" {
				ms = 0
			}
			m.record(route.String(), ms, reason)
		})
	}
	group.Wait()
	for _, why := range stopped {
		if why != "" {
			return nil, why
		}
	}
	if pause > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
	return finish(m, Options{Clock: c, Shape: Shape{Source: "workflow pages"}, Concurrency: PageClients}, started), ""
}

// Only the short test replays a workflow session. Always use GET.
func readPage(ctx context.Context, client *http.Client, address string, h http.Header) (int, float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, 0, errMalformedRequest
	}
	if h != nil {
		req.Header = h.Clone()
	}
	req.Header.Set("X-Antifailure-Load", "1")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, float64(time.Since(start).Microseconds()) / 1000, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	err = errors.Join(err, resp.Body.Close())
	return resp.StatusCode, float64(time.Since(start).Microseconds()) / 1000, err
}
