package cli

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/workload"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestPageSwitch(t *testing.T) {
	for _, tc := range []struct {
		yaml               string
		automatic, enabled bool
	}{
		{"", true, true}, {"load: {unsafe_routes: [GET /private]}", true, true},
		{"load: {enabled: false}", false, false}, {"load: {enabled: true}", false, true},
	} {
		m, err := manifest.Parse([]byte("version: 1\nname: shop\nservices: [{name: web, port: 3000}]\n"+tc.yaml), "antifailure.yaml", "")
		require.NoError(t, err)
		require.Equal(t, tc.automatic, strings.Contains(manifest.Explain(m, 120), "Short traffic test"))
		for _, p := range []checkPlan{everything(m, false), planOf(t, m, nil, "app/main.go")} {
			require.Equal(t, tc.automatic, p.AutomaticLoad, tc.yaml)
			require.Equal(t, tc.enabled, p.Load, tc.yaml)
		}
	}
}

func TestPageTimeLeft(t *testing.T) {
	// A slow machine has fewer seconds left. The most there can be is 89, since a part of a second does not count.
	says := regexp.MustCompile(`Pages not measured, because (too little time was left \([0-8]?[0-9] seconds, 90 needed\))`)
	for _, command := range []string{"ci", "test"} {
		ctx, cancel := context.WithTimeout(t.Context(), 89*time.Second+900*time.Millisecond)
		defer cancel()
		f := newFakeCopy("app/main.go")
		var out *checked
		var err error
		if command == "ci" {
			out, err = afCI(t, ctx, f)
		} else {
			_, out, err = afTest(t, ctx, f, CheckOptions{})
		}
		require.NoError(t, err)
		said := says.FindStringSubmatch(out.Run.Comment())
		require.NotNil(t, said, out.Run.Comment())
		require.Nil(t, out.Run.Load)
		require.Contains(t, out.Plan.Skipped, skippedPart{Check: "traffic", Why: said[1]})
	}
}

func TestPageNoise(t *testing.T) {
	pair := func(a, b float64) workload.RoundP95 {
		return workload.RoundP95{Base: map[string]float64{"page": a}, Candidate: map[string]float64{"page": b}}
	}
	control := []workload.RoundP95{pair(30, 31), pair(30, 32)}
	rounds := make([]workload.RoundP95, 6)
	for i := range rounds {
		rounds[i] = pair(20, 40)
	}
	require.True(t, clearDelay("page", control, rounds, 0, .9))
	require.False(t, clearDelay("page", control, rounds, 0, .1))
	require.False(t, clearDelay("page", control, rounds, 1.1, .9))
	control[0] = pair(45, 30)
	require.False(t, clearDelay("page", control, rounds, 0, .9))
	control[0] = pair(30, 31)
	rounds[3] = pair(20, 22)
	require.False(t, clearDelay("page", control, rounds, 0, .9))
}

type pageCopy struct{ *fakeCopy }

func (f pageCopy) CheckPages(ctx context.Context, in env.PageCheck) (env.PageSample, error) {
	f.did("traffic")
	deadline, bounded := ctx.Deadline()
	if !bounded || time.Until(deadline) > 45*time.Second || len(in.Workflows) == 0 || in.URL == "" {
		return env.PageSample{Skipped: "missing inputs or time limit"}, nil
	}
	return env.PageSample{Builds: env.LoadCompareResult{Candidate: &load.Result{Sent: 2, Routes: []load.RouteResult{{Route: "GET /orders", Sent: 2, Latency: load.Latency{P95Ms: 47}}}}}}, nil
}

func TestPageOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	for _, command := range []string{"af test", "af ci"} {
		f := pageCopy{newFakeCopy("migrations/0002.sql")}
		f.m.Chaos = &schema.Chaos{Enabled: true}
		var printed bytes.Buffer
		e := checkEnv(t, &printed)
		var out *checked
		if command == "af ci" {
			out = runChangeCheck(ctx, e, f, f.m, checkOptions{command: command, plan: everything(f.m, false), throwaway: true, oneAtATime: true})
		} else {
			var err error
			out, err = testCopy(ctx, e, f, f.m, e.WorkDir, CheckOptions{})
			require.NoError(t, err)
			require.NoError(t, finishTest(e, f.m, out))
			require.Contains(t, printed.String(), "47ms, not compared")
			require.NotNil(t, documentOf(out.Test, out, out.clean).Load)
		}
		require.Contains(t, out.Run.Comment(), "47ms, not compared")
		require.Subset(t, f.calls, []string{"migrations", "interface", "traffic", "faults"})
		require.Less(t, slices.Index(f.calls, "migrations"), slices.Index(f.calls, "traffic"))
		require.Less(t, slices.Index(f.calls, "interface"), slices.Index(f.calls, "traffic"))
		require.Less(t, slices.Index(f.calls, "faults"), slices.Index(f.calls, "traffic"))
	}
}

func TestSparsePagePairs(t *testing.T) {
	rounds := make([]workload.RoundP95, 10)
	for i := range rounds {
		rounds[i] = workload.RoundP95{Base: map[string]float64{"/home": 20}, Candidate: map[string]float64{"/home": 20}}
		if i < 6 {
			rounds[i].Base["/orders"] = 20
			rounds[i].Candidate["/orders"] = 100
		}
	}
	control := []workload.RoundP95{{Base: rounds[0].Base, Candidate: rounds[0].Base}, {Base: rounds[1].Base, Candidate: rounds[1].Base}}
	require.True(t, clearDelay("/orders", control, rounds, 0, 1))
	delete(rounds[5].Candidate, "/orders")
	require.False(t, clearDelay("/orders", control, rounds, 0, 1))
}

type faultyCopy struct {
	pageCopy
	err     error
	skipped string
}

func (f faultyCopy) RunChaos(context.Context, report.Policy) (*env.ChaosRun, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &env.ChaosRun{Report: report.Chaos{Skipped: f.skipped}}, nil
}

// The base copy never sees a fault. Its pages are healthy and these are not.
func TestPagesAreNotMeasuredOnACopyThatFaultsHit(t *testing.T) {
	for name, err := range map[string]error{"injected": nil, "stopped halfway": errors.New("the fault did not finish")} {
		t.Run(name, func(t *testing.T) {
			f := faultyCopy{pageCopy{newFakeCopy("app/main.go")}, err, ""}
			f.m.Chaos = &schema.Chaos{Enabled: true}
			var printed bytes.Buffer
			out := runChangeCheck(t.Context(), checkEnv(t, &printed), f, f.m, checkOptions{command: "af ci", plan: everything(f.m, false), throwaway: true, oneAtATime: true})
			require.NotContains(t, f.calls, "traffic")
			require.Nil(t, out.Run.Load)
			require.Contains(t, out.Run.Comment(), "Pages not measured, because this run includes faults, which only hit the new copy.")
		})
	}
}

func TestPagesAreMeasuredWhenNoFaultWasInjected(t *testing.T) {
	f := faultyCopy{pageCopy{newFakeCopy("app/main.go")}, nil, "no faults are declared"}
	f.m.Chaos = &schema.Chaos{Enabled: true}
	var printed bytes.Buffer
	out := runChangeCheck(t.Context(), checkEnv(t, &printed), f, f.m, checkOptions{command: "af ci", plan: everything(f.m, false), throwaway: true, oneAtATime: true})
	require.Contains(t, f.calls, "traffic")
	require.NotContains(t, out.Run.Comment(), "Pages not measured")
}
