package cli

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// One query can seek by primary key. The other has to read every row
// because the column is converted before the comparison.
func TestTrafficAgainstPostgres(t *testing.T) {
	first, second, _, clean := requireGateDatabase(t, "test_page_speed", 300000)
	defer clean()
	pool := make(chan *pgx.Conn, 2)
	pool <- first
	pool <- second
	app := func(predicate string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := <-pool
			defer func() { pool <- c }()
			var cents int
			if err := c.QueryRow(r.Context(), "select total_cents from orders where "+predicate).Scan(&cents); err != nil || cents != 101 {
				w.WriteHeader(500)
				return
			}
			_, _ = w.Write([]byte("orders"))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	before := app("id=1")
	same := app("id=1")
	slow := app("md5(id::text)=md5('1')")
	measure := func(after *httptest.Server) *report.Load {
		sampler := env.PageSampler{Candidate: after.URL, Shape: load.Shape{Source: "pages", Routes: []load.Route{{Method: "GET", Path: "/orders", Weight: 1}}}}
		var sample env.PageSample
		sampler.Compare(t.Context(), before.URL, &sample)
		var run report.Run
		result := loadReport(sample.Builds.Candidate, nil, 0, .01, &run)
		comparePages(result, sample, 0)
		if after == slow {
			for _, pair := range []*env.LoadCompareResult{&sample.Control, &sample.Builds} {
				rounds, _ := goodPageRounds(pair)
				t.Logf("p95 in ms, pair by pair: %+v", rounds)
			}
		}
		require.Len(t, result.Routes, 1)
		require.Positive(t, result.Routes[0].BeforeMs, "a skipped comparison proves nothing")
		return result
	}
	for i := range 20 {
		result := measure(same)
		require.Nil(t, loadFinding(result, defaultGate()))
		t.Logf("equal %d: %.3fms to %.3fms, no finding", i+1, result.Routes[0].BeforeMs, result.Routes[0].MiddleMs)
	}
	// Other work on the machine can make the times too uneven to judge. Then the
	// report has to say so, and the page has to be found when it is asked again.
	result := measure(slow)
	run := report.Run{Load: result}
	t.Log(run.LoadSection())
	for i := 0; i < 2 && !result.Routes[0].Slower; i++ {
		require.Contains(t, run.Comment(), "These readings cannot tell if it got slower.")
		result = measure(slow)
		run = report.Run{Load: result}
		t.Log(run.LoadSection())
	}
	require.NotNil(t, loadFinding(result, defaultGate()))
	require.Contains(t, run.Comment(), "GET /orders")
	require.Contains(t, run.Comment(), "ms before, ")
	require.Contains(t, run.Comment(), "ms after. Slower.")
	require.Contains(t, run.Comment(), "two requests at the same time")
}
