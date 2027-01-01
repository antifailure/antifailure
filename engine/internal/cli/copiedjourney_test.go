package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func orderCopy() *fakeCopy {
	f := newFakeCopy()
	f.services.Services = map[string]bool{"web": true}
	f.rehearsal = &insights.Full{Blocked: []string{insights.NoMigrations}, Missing: []string{insights.NoMigrations}}
	f.results = []env.WorkflowResult{passing("order-submit")}
	f.m.Runtime = &schema.Runtime{Provider: schema.RuntimeLocal}
	f.m.Egress = &schema.Egress{Default: schema.ModeBlock}
	f.m.Database = &schema.Database{Provider: schema.DBDocker}
	f.m.Invariants = nil
	f.m.Workflows = []schema.Workflow{{Name: "order-submit", Surface: schema.SurfaceWeb}}
	f.m.Checks = []schema.Check{
		{Name: "order-bank", Service: "web", Args: []string{"--af-journey-v1"}},
		{Name: "order-count", Service: "web", Args: []string{"--af-follow-outbox", "--af-journey-v1"}},
		{Name: "order-delivery", Service: "web", Args: []string{"--af-follow-notification", "--af-journey-v1"}},
	}
	return f
}

func TestCopiedJourneySelection(t *testing.T) {
	opts := CheckOptions{Scope: "feature:order"}
	m := orderCopy().m
	p, err := decisionPlan(m, opts)
	require.NoError(t, err)
	name, err := selectedAdapter(m, p)
	require.NoError(t, err)
	require.Equal(t, "order-bank", name)
	for label, change := range map[string]func(*schema.Manifest){
		"second adapter":    func(m *schema.Manifest) { m.Checks[1].Args = m.Checks[0].Args },
		"ordinary command":  func(m *schema.Manifest) { m.Checks[1].Args = nil },
		"missing delivery":  func(m *schema.Manifest) { m.Checks[2].Name = "other" },
		"different service": func(m *schema.Manifest) { m.Checks[2].Service = "other" },
		"delivery first":    func(m *schema.Manifest) { slices.Reverse(m.Checks) },
		"platform":          func(m *schema.Manifest) { m.Workflows[0].Surface = schema.SurfaceAndroid },
		"no database":       func(m *schema.Manifest) { m.Database = nil },
	} {
		t.Run(label, func(t *testing.T) {
			m := orderCopy().m
			change(m)
			p, err := decisionPlan(m, opts)
			require.NoError(t, err)
			_, err = selectedAdapter(m, p)
			require.Error(t, err)
		})
	}
}

type journeyTarget struct {
	*fakeCopy
	events  []string
	plan    check.Plan
	blocked bool
	failed  bool
}

func (j *journeyTarget) Test(ctx context.Context, opts env.TestOptions) (*env.TestReport, error) {
	r, err := j.fakeCopy.Test(ctx, opts)
	r.PathEvents, r.ObservedBrowser = j.events, j.events
	return r, err
}

func (j *journeyTarget) RunPlannedChecks(ctx context.Context, names []string, p check.Plan) ([]check.Result, error) {
	j.plan = p
	p.Path.Matched = true
	observe := p.Observe
	p.Observe = nil
	results, err := j.fakeCopy.RunPlannedChecks(ctx, names, p)
	for i := 1; i < len(results); i++ {
		results[i].DirectOutbox = true
		results[i].Timeline = []check.Step{{Action: "inspect-worker", Why: "checked"}}
	}
	if j.failed {
		results[0].Verdict = check.VerdictFail
		results[2].Timeline = []check.Step{
			{Action: "inspect-worker", Why: "checked. Direct PostgreSQL notification=pending"},
			{Action: "deliver", Why: "checked. Direct PostgreSQL notification=matched"},
		}
	}
	if j.blocked {
		results[2].Verdict = check.VerdictBlocked
	}
	if observe != nil {
		for _, result := range results {
			observe(result)
		}
	}
	return results, err
}

func TestCopiedJourneyFreshChecks(t *testing.T) {
	opts := CheckOptions{Scope: "app", Attempts: 1}
	events := []string{"task " + pathID("order-submit") + " attempt 1", "done expectation-met"}
	m := orderCopy().m
	plan, err := decisionPlan(m, opts)
	require.NoError(t, err)
	plan.decisionRun = "full"
	saved := journeyFile{Format: copiedFormat, Check: pathID("order-bank"), Scope: pathID(opts.Scope),
		Path: check.CompletedPath{Actions: []string{"submit"}, Observations: []string{pathID("start"), pathID("end")}, Verdict: check.VerdictPass},
		Copy: &copyEvidence{Browser: events, Anchor: browserAnchor(&env.TestReport{Results: orderCopy().results, PathEvents: events, ObservedBrowser: events}), Attempts: 1, Setup: setupID(m)}}
	e := checkEnv(t, &bytes.Buffer{})
	target := &journeyTarget{fakeCopy: orderCopy(), events: events}
	selection, result, err := saved.runCopy(t.Context(), e, target, m, plan, opts)
	require.NoError(t, err)
	require.True(t, selection.Matched)
	require.Equal(t, report.VerdictPass, result.Verdict)
	require.True(t, target.didIt("up") && target.didIt("down") && target.checksFresh)
	require.Equal(t, events, target.seenTest.Decisions.Expected)
	require.Equal(t, []string{"order-submit", "order-bank", "order-count", "order-delivery"}, target.seenChecks)
	require.Equal(t, saved.Path, *target.plan.Path.Expected)
	require.Empty(t, target.plan.DecisionRun)
	require.Equal(t, "full", plan.decisionRun)
	saved.Copy.copyResult = result
	require.True(t, saved.validCopy(m, opts, "order-bank"))
	m.Checks = m.Checks[:2]
	require.False(t, saved.validCopy(m, opts, "order-bank"))
	m = orderCopy().m
	target = &journeyTarget{fakeCopy: orderCopy(), events: events}
	target.rehearsal = nil
	_, _, err = saved.runCopy(t.Context(), e, target, m, plan, opts)
	require.ErrorContains(t, err, "unverified")
	require.True(t, target.didIt("down"))
	target = &journeyTarget{fakeCopy: orderCopy(), events: events, blocked: true}
	_, _, err = saved.runCopy(t.Context(), e, target, m, plan, opts)
	require.ErrorContains(t, err, "unverified")
	require.True(t, target.didIt("down"))
	target = &journeyTarget{fakeCopy: orderCopy(), events: events[:1]}
	selection, _, err = saved.runCopy(t.Context(), e, target, m, plan, opts)
	require.NoError(t, err)
	require.NotEmpty(t, selection.Difference)
	require.Nil(t, target.seenChecks)
	require.True(t, target.didIt("down"))
}

func TestCopiedJourneyFailureReplay(t *testing.T) {
	var out bytes.Buffer
	e := checkEnv(t, &out)
	e.Out.Format = FormatJSON
	opts := CheckOptions{Scope: "app", Attempts: 1}
	m := orderCopy().m
	plan, err := decisionPlan(m, opts)
	require.NoError(t, err)
	events := []string{"task " + pathID("order-submit") + " attempt 1", "done expectation-met"}
	anchor := browserAnchor(&env.TestReport{Results: orderCopy().results, PathEvents: events, ObservedBrowser: events})
	saved := journeyFile{Format: copiedFormat, Check: pathID("order-bank"), Scope: pathID(opts.Scope),
		Path: check.CompletedPath{Actions: []string{"submit"}, Observations: []string{pathID("start"), pathID("end")}, Verdict: check.VerdictFail},
		Copy: &copyEvidence{Browser: events, Anchor: anchor, Attempts: 1, Setup: setupID(m)}}
	target := func() *journeyTarget { return &journeyTarget{fakeCopy: orderCopy(), events: events, failed: true} }
	_, saved.Copy.copyResult, err = saved.runCopy(t.Context(), e, target(), m, plan, opts)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "one")
	require.NoError(t, writeDecisionFile(file, saved))
	body, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NotContains(t, string(body), "order-bank")
	out.Reset()
	require.Error(t, replayCopiedJourney(t.Context(), e, target(), m, plan, opts, "order-bank", file))
	require.Contains(t, out.String(), "Path matches")
	require.Contains(t, out.String(), `"pathVerdict": "fail"`)
	t.Run("notification repair", func(t *testing.T) {
		saved.Copy.Notifications = []string{"pending", "wrong recipient"}
		file := filepath.Join(t.TempDir(), "repair")
		require.NoError(t, writeDecisionFile(file, saved))
		out.Reset()
		require.Error(t, replayCopiedJourney(t.Context(), e, target(), m, plan, opts, "order-bank", file))
		require.Contains(t, out.String(), "notification 2: expected wrong recipient, got matched")
		require.Contains(t, out.String(), "copied task, data or delivery evidence changed")
		earlier := target()
		earlier.events = events[:1]
		out.Reset()
		require.Error(t, replayCopiedJourney(t.Context(), e, earlier, m, plan, opts, "order-bank", file))
		require.NotContains(t, out.String(), "notification 2:")
		require.Nil(t, earlier.seenChecks)
		saved.Copy.Notifications = []string{"pending", "wrong recipient private text"}
		file = filepath.Join(t.TempDir(), "invalid")
		require.NoError(t, writeDecisionFile(file, saved))
		unused := target()
		out.Reset()
		err := replayCopiedJourney(t.Context(), e, unused, m, plan, opts, "order-bank", file)
		require.Error(t, err)
		require.NotContains(t, err.Error()+out.String(), "private text")
		require.False(t, unused.didIt("up"))
		require.False(t, saved.validCopy(m, opts, "order-bank"))
	})
	opts.Attempts = 2
	unused := target()
	require.Error(t, replayCopiedJourney(t.Context(), e, unused, m, plan, opts, "order-bank", file))
	require.False(t, unused.didIt("up"))
	opts.Attempts = 1
	m.Invariants = []schema.Invariant{{Name: "required", MustHappen: true}}
	_, _, err = saved.runCopy(t.Context(), e, target(), m, plan, opts)
	require.ErrorContains(t, err, "unverified")
}
