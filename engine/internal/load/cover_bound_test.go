package load_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/load"
)

// runStepping drives Run on a fake clock that moves forward by step each time
// the run parks on its pacing wait. Unlike runOnFakeClock, which jumps an hour
// and so ends any run at its first wait, this lets the clock move at the rate
// the bounds are written in: a grace of thirty seconds means something only
// when the clock actually crosses it.
func runStepping(t *testing.T, opts load.Options, step time.Duration) (*load.Result, time.Duration) {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC))
	opts.Clock = clk
	start := clk.Now()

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
			return o.res, clk.Now().Sub(start)
		case err := <-parked:
			stop()
			require.NoError(t, err)
			clk.Advance(step)
		}
	}
}

// manyRoutes is a shape of n distinct routes, each one a different path.
func manyRoutes(n int) []load.Route {
	routes := make([]load.Route, 0, n)
	for i := 0; i < n; i++ {
		routes = append(routes, load.Route{Method: "GET", Path: fmt.Sprintf("/p%d", i), Weight: 1})
	}
	return routes
}

// A shape far larger than the run can cover ends within the deadline plus the
// grace, and names the routes it did not reach. At one request a second the
// grace allows about forty covering requests, so most of the 500 are unsent.
func TestCover_LargeShapeEndsWithinDeadlinePlusGrace(t *testing.T) {
	t.Parallel()
	const step = 10 * time.Millisecond
	server := okServer(t)
	routes := manyRoutes(500)

	res, elapsed := runStepping(t, load.Options{
		BaseURL: server.URL, Shape: load.Shape{Source: "safe_routes", RequestsPerSecond: 1, Routes: routes},
		Scale: 1, Duration: 10 * time.Second, Concurrency: 4, Seed: 9, Cover: true,
	}, step)

	// The clock can move between the run working out its last wait and starting it,
	// and that wait then ends one step late. The step is small, so that a run which
	// really waits a whole interval past the grace is still caught.
	require.LessOrEqual(t, elapsed, 10*time.Second+30*time.Second+step, "the run must stop at the deadline plus the grace")
	// Pacing still holds while the grace runs: about one request a second for
	// the forty seconds the bound allows, never a burst of two hundred.
	require.LessOrEqual(t, res.Sent, 80, "the grace is paced, not a burst")
	require.Less(t, len(res.Exercised), len(routes), "a run this short cannot send 500 routes")
	require.NotEmpty(t, res.Unsent)
	require.Equal(t, len(routes)-len(res.Exercised), len(res.Unsent),
		"every route not sent is named in Unsent, and no route is named twice")
}

// The covering requests are capped as well as the time. With requests fast
// enough that the grace would allow all 500 routes, the cap still leaves the
// rest unsent, so the cap is the bound that decides.
func TestCover_CoveringRequestsAreCapped(t *testing.T) {
	t.Parallel()
	server := okServer(t)
	routes := manyRoutes(500)

	res, elapsed := runStepping(t, load.Options{
		BaseURL: server.URL, Shape: load.Shape{Source: "safe_routes", RequestsPerSecond: 20, Routes: routes},
		Scale: 1, Duration: 2 * time.Second, Concurrency: 4, Seed: 9, Cover: true,
	}, 10*time.Millisecond)

	// Without the cap, 500 covering requests at 20 a second take 25 seconds of
	// clock, which is inside the grace. The run would send every route.
	require.Less(t, elapsed, 2*time.Second+30*time.Second)
	require.NotEmpty(t, res.Unsent, "the cap must leave routes unsent")
	require.GreaterOrEqual(t, len(res.Exercised), 200, "the cap allows at least two hundred covering requests")
	require.Equal(t, len(routes)-len(res.Exercised), len(res.Unsent))
}

// A route that always fails was still sent. It counts as covered and does not
// extend the run, so the run stops as soon as the last route has gone.
func TestCover_AFailingRouteCountsAsSent(t *testing.T) {
	t.Parallel()
	// A server that is already closed refuses every connection: each request is
	// sent, and each one fails.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := dead.URL
	dead.Close()

	res, _ := runStepping(t, load.Options{
		BaseURL: url, Shape: load.Shape{Source: "safe_routes", RequestsPerSecond: 1, Routes: fiveRoutes()},
		Scale: 1, Duration: 3 * time.Second, Concurrency: 4, Seed: 9, Cover: true,
	}, time.Second)

	require.Equal(t, 5, res.Sent, "each route was sent once and the run stopped after the last one")
	require.Empty(t, res.Unsent, "a failed request still covers its route")
	require.NotEmpty(t, res.Errors, "the failures are recorded")
}

// A shape whose routes are not fixed by the manifest is not covered at all: an
// access log has no end to its routes, so "every route" would never finish. The
// run samples as it does without coverage.
func TestCover_IgnoredForAShapeThatIsNotFixedByTheManifest(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"access_log", "otlp", ""} {
		t.Run(source, func(t *testing.T) {
			t.Parallel()
			server := okServer(t)
			res := runOnFakeClock(t, load.Options{
				BaseURL: server.URL, Shape: load.Shape{Source: source, RequestsPerSecond: 0.1, Routes: fiveRoutes()},
				Scale: 1, Duration: 3 * time.Second, Concurrency: 4, Seed: 9, Cover: true,
			})
			require.Equal(t, 1, res.Sent, "without coverage the run is the one request the deadline allows")
			require.Empty(t, res.Unsent, "nothing was asked to be covered, so nothing is unsent")
		})
	}
}
