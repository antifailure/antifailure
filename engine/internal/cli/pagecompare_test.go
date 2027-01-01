package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestDefaultWebTraffic(t *testing.T) {
	m := planManifest()
	m.Load = nil
	assert.True(t, everything(m, false).Load)
	assert.True(t, planOf(t, m, nil, "app/main.go").Load)
}

func TestTrafficNumbers(t *testing.T) {
	r := failingRun()
	r.Routes = []load.RouteResult{{Route: "GET /orders", Sent: 500, Errors: 500, Latency: load.Latency{P95Ms: 137}}}
	var run report.Run
	body := reportOf(run, loadReport(r, nil, 0, .02, &run))
	assert.NotContains(t, body, "Slower than production")
	assert.Contains(t, body, "Too many requests failed.")
	assert.Contains(t, body, "137ms")
	assert.Contains(t, body, "not compared")
}
