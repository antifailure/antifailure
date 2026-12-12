package load_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/load"
)

// fiveRoutes is a shape of five distinct routes. At a tenth of a request a
// second and a three second run, a random sample sends about one request, so a
// route missing from the result is what coverage exists to prevent.
func fiveRoutes() []load.Route {
	return []load.Route{
		{Method: "GET", Path: "/r1", Weight: 1},
		{Method: "GET", Path: "/r2", Weight: 1},
		{Method: "GET", Path: "/r3", Weight: 1},
		{Method: "GET", Path: "/r4", Weight: 1},
		{Method: "GET", Path: "/r5", Weight: 1},
	}
}

func okServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(server.Close)
	return server
}

// runOnFakeClock drives Run on a fake clock.
//
// Each time the run parks on its pacing wait, the fake clock is advanced by an
// hour, which releases the wait and moves the clock past the deadline. So the
// test controls exactly when the loop may continue: the deadline no longer
// decides how many requests go out, and what is left is the coverage rule.
// There are no sleeps; the only waiting is for the run to reach its wait.
func runOnFakeClock(t *testing.T, opts load.Options) *load.Result {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC))
	opts.Clock = clk

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type outcome struct {
		res *load.Result
		err error
	}
	finished := make(chan outcome, 1)
	go func() {
		res, err := load.Run(ctx, opts)
		finished <- outcome{res, err}
	}()

	for {
		waitCtx, stop := context.WithCancel(ctx)
		parked := make(chan error, 1)
		go func() { parked <- clk.BlockUntil(waitCtx, 1) }()

		select {
		case o := <-finished:
			stop()
			<-parked
			require.NoError(t, o.err)
			return o.res
		case err := <-parked:
			stop()
			require.NoError(t, err)
			clk.Advance(time.Hour)
		}
	}
}

func routesByName(res *load.Result) map[string]int {
	out := map[string]int{}
	for _, r := range res.Routes {
		out[r.Route] = r.Sent
	}
	return out
}

func TestCover_SendsEveryRouteOfAFiveRouteShape(t *testing.T) {
	t.Parallel()
	server := okServer(t)
	shape := load.Shape{Source: "safe_routes", RequestsPerSecond: 1, Routes: fiveRoutes()}

	res, _ := runStepping(t, load.Options{
		BaseURL: server.URL, Shape: shape, Scale: 1,
		Duration: 3 * time.Second, Concurrency: 4, Seed: 9, Cover: true,
	}, time.Second)

	counts := routesByName(res)
	for _, r := range fiveRoutes() {
		require.GreaterOrEqual(t, counts[r.String()], 1, "%s was never sent", r.String())
	}
	require.GreaterOrEqual(t, res.Sent, 5)
	// The deadline is three seconds and the pacing is ten seconds a request, so
	// nothing here was sent by the random picker: each request is coverage, and
	// the run ends the moment the last route has gone rather than at the
	// deadline. That is the extension the rule allows, and no more.
	require.Equal(t, 5, res.Sent, "the run must stop after the last uncovered route")

	want := []string{"GET /r1", "GET /r2", "GET /r3", "GET /r4", "GET /r5"}
	require.Equal(t, want, res.Exercised, "every route sent is listed, sorted")
	require.Empty(t, res.Unsent)
}

func TestCover_DuplicateEntriesAreOneRouteToCover(t *testing.T) {
	t.Parallel()
	server := okServer(t)
	routes := append(fiveRoutes(), load.Route{Method: "GET", Path: "/r1", Weight: 2})
	res, _ := runStepping(t, load.Options{
		BaseURL: server.URL, Shape: load.Shape{Source: "safe_routes", RequestsPerSecond: 1, Routes: routes},
		Scale: 1, Duration: 3 * time.Second, Concurrency: 4, Seed: 9, Cover: true,
	}, time.Second)
	require.Equal(t, 5, res.Sent, "two entries for one method and path are one coverage request")
}

func TestCover_OffLeavesTheRunAsItWas(t *testing.T) {
	t.Parallel()
	server := okServer(t)
	res := runOnFakeClock(t, load.Options{
		BaseURL: server.URL, Shape: load.Shape{RequestsPerSecond: 0.1, Routes: fiveRoutes()},
		Scale: 1, Duration: 3 * time.Second, Concurrency: 4, Seed: 9,
	})
	// Without coverage the loop checks the deadline and nothing else, so the one
	// request sent before the clock passed it is the whole run. Nothing is
	// extended for routes that were never asked for.
	require.Equal(t, 1, res.Sent)
	require.Empty(t, res.Unsent, "coverage was not requested, so nothing can be unsent")
	require.Len(t, res.Exercised, 1)
}

func TestCover_CancelledBeforeCoverageReportsWhatWasNotSent(t *testing.T) {
	t.Parallel()
	server := okServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res, err := load.Run(ctx, load.Options{
		BaseURL: server.URL, Shape: load.Shape{Source: "safe_routes", RequestsPerSecond: 0.1, Routes: fiveRoutes()},
		Scale: 1, Duration: time.Hour, Concurrency: 4, Seed: 9, Cover: true, Clock: clock.New(),
	})
	require.Error(t, err)
	require.NotNil(t, res)
	require.Empty(t, res.Exercised, "nothing was sent before the cancel")
	require.Equal(t, []string{"GET /r1", "GET /r2", "GET /r3", "GET /r4", "GET /r5"}, res.Unsent,
		"a route the run never reached is named, so the report can say which")
}

func TestMerge_CoverageIsTheUnionOfWhatWasSent(t *testing.T) {
	t.Parallel()
	server := okServer(t)
	routes := []load.Route{{Method: "GET", Path: "/a", Weight: 1}, {Method: "GET", Path: "/b", Weight: 1}}

	// A cancelled run sends nothing and names both routes as unsent. A run that
	// finishes covers both. Merged, nothing is unsent, because a route no part
	// reached is the only kind that is unsent overall.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	none, _ := load.Run(cancelled, load.Options{BaseURL: server.URL,
		Shape: load.Shape{Source: "safe_routes", RequestsPerSecond: 50, Routes: routes}, Duration: time.Hour,
		Seed: 1, Clock: clock.New(), Cover: true})
	full, err := load.Run(context.Background(), load.Options{BaseURL: server.URL,
		Shape: load.Shape{Source: "safe_routes", RequestsPerSecond: 50, Routes: routes}, Duration: 50 * time.Millisecond,
		Seed: 1, Clock: clock.New(), Cover: true})
	require.NoError(t, err)

	merged, err := load.Merge(none, full)
	require.NoError(t, err)
	require.Equal(t, []string{"GET /a", "GET /b"}, merged.Exercised)
	require.Empty(t, merged.Unsent)
}
