package env

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The questions about wrong answers come after those of every service, only where one was
// taken, and only while there is time.
func TestWrongAnswersAreAskedAboutLast(t *testing.T) {
	env, _, _ := twoApps(t)
	for _, app := range []string{"site", "api"} {
		dir := filepath.Join(env.o.opts.Root, app, "app")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(env.o.opts.Root, app, "package.json"), []byte(`{"dependencies":{"next":"16.0.0"}}`), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "page.tsx"), []byte("export default function P() { return null }\n"), 0o600))
	}
	run := func(ctx context.Context, before uiinspect.Before) (order []string, found []report.Finding, left time.Duration) {
		_, found, err := env.o.inspectApps(ctx, func(_ context.Context, service string, _ []coverage.Route, _ int) (*uiinspect.Report, error) {
			rep := &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{{Kind: "lost_input", Severity: "defect", URL: "/"}}}
			rep.Taken = []uiinspect.Finding{{Kind: uiinspect.NoLongerRefused, Severity: "defect", URL: "/new", Detail: "taken now."}}
			return rep, nil
		}, func(_ context.Context, service string, _ []coverage.Route, rep *uiinspect.Report, blocking []int) {
			order = append(order, "finding of "+service)
			for _, i := range blocking {
				rep.Findings[i].Before = &uiinspect.Answer{Before: uiinspect.BeforeSeen}
			}
		}, func(ctx context.Context, service string, _ []coverage.Route, rep *uiinspect.Report, taken []int) {
			order = append(order, "wrong answer in "+service)
			end, ok := ctx.Deadline()
			require.True(t, ok)
			left = time.Until(end)
			rep.WasRefused(taken[0], uiinspect.Answer{Before: before, Why: "it refused it"})
		})
		require.NoError(t, err)
		return order, found, left
	}
	order, found, left := run(context.Background(), uiinspect.BeforeNotSeen)
	require.Equal(t, []string{"finding of ", "finding of api", "wrong answer in ", "wrong answer in api"}, order)
	require.InDelta(t, refusedMost.Seconds(), left.Seconds(), 5)
	require.Len(t, found, 4)
	require.Equal(t, "Wrong answer no longer refused on /new in api", found[3].Title)
	require.Equal(t, report.LevelFail, found[3].Level)

	_, found, _ = run(context.Background(), uiinspect.BeforeUnknown)
	require.Len(t, found, 2, "no answer is not said")

	short, done := context.WithTimeout(context.Background(), refusedLeast-time.Second)
	defer done()
	order, _, _ = run(short, uiinspect.BeforeNotSeen)
	require.Equal(t, []string{"finding of ", "finding of api"}, order, "too little time is left")
	some, done := context.WithTimeout(context.Background(), 8*time.Minute)
	defer done()
	_, _, left = run(some, uiinspect.BeforeNotSeen)
	require.InDelta(t, (4 * time.Minute).Seconds(), left.Seconds(), 5, "the rest of the run keeps half")
}

// The version before the change that cannot be compared or did not start costs the report
// no word.
func TestAVersionThatCannotBeAskedIsNotMentioned(t *testing.T) {
	env, _, _ := twoApps(t)
	for _, was := range []*targetBranch{
		{of: env.o, begun: true, notCompared: "the database changed"},
		{of: env.o, begun: true, failed: "it did not start"},
		{of: env.o, begun: true},
		// Not started yet, and there is no history to start it from.
		{of: env.o},
	} {
		rep := &uiinspect.Report{Verdict: "pass", Taken: []uiinspect.Finding{{Kind: uiinspect.NoLongerRefused, Severity: "defect", Ask: []byte(`{}`)}}}
		was.askRefused(context.Background(), "", nil, rep, []int{0})
		require.Equal(t, &uiinspect.Report{Verdict: "pass", Taken: rep.Taken}, rep)
		require.False(t, was.aside.IsZero())
		require.Nil(t, was.env)
	}
}

// When nothing may be compared, a problem of the page says so and a wrong answer that was
// taken says nothing: the report is the one of a run that took none.
func TestAWrongAnswerIsSilentWhenNothingIsCompared(t *testing.T) {
	const why = "the change touches the manifest, antifailure.yaml"
	env, _, _ := twoApps(t)
	run := func(problem, took bool) (*uiinspect.Report, []report.Finding) {
		was := &targetBranch{of: env.o, begun: true, notCompared: why}
		rep, found, err := env.o.inspectApps(context.Background(), func(context.Context, string, []coverage.Route, int) (*uiinspect.Report, error) {
			rep := &uiinspect.Report{Verdict: "pass", Detail: "0 defects and 0 warnings"}
			if problem {
				rep.Verdict, rep.Findings = "fail", []uiinspect.Finding{{Kind: "dead_control", Severity: "defect", URL: "/", Ask: []byte(`{}`)}}
			}
			if took {
				rep.Taken = []uiinspect.Finding{{Kind: uiinspect.NoLongerRefused, Severity: "defect", URL: "/new", Ask: []byte(`{}`)}}
			}
			return rep, nil
		}, was.ask, was.askRefused)
		require.NoError(t, err)
		require.Equal(t, took, len(rep.Taken) > 0)
		rep.Taken = nil
		return rep, found
	}

	rep, found := run(false, true)
	require.Empty(t, found)
	require.Empty(t, uiinspect.NotAsked(rep), "nothing is left open")
	require.Equal(t, "pass", rep.Verdict)

	without, foundWithout := run(true, false)
	require.Len(t, foundWithout, 1)
	require.True(t, foundWithout[0].NotChecked)
	require.Len(t, uiinspect.NotAsked(without), 1)
	with, foundWith := run(true, true)
	require.Equal(t, foundWithout, foundWith)
	require.Equal(t, without, with)
}

func TestOnlyAChangeOnTheServerHasWrongAnswersTyped(t *testing.T) {
	const api = "http://api.test"
	jobs, _ := inspectChange(t, nil, "api/app/api/people/route.ts")
	require.True(t, jobs[api].UI.WrongAnswers)
	require.Empty(t, jobs[api].UI.Refusals)
	jobs, _ = inspectChange(t, nil, "api/app/only-api/page.tsx")
	require.NotNil(t, jobs[api].UI)
	require.False(t, jobs[api].UI.WrongAnswers)
}

// A host the old version asks for because a wrong answer was sent to it is no news of it.
func TestWrongAnswersNameNoHostOfTheOldVersion(t *testing.T) {
	now := time.Now()
	calls := []local.Decision{{Host: "before.test", At: now.Add(-time.Second)}, {Host: "after.test", At: now}}
	require.Equal(t, calls, (&targetBranch{}).untilAside(calls))
	require.Equal(t, calls[:1], (&targetBranch{aside: now}).untilAside(calls))
}

// refusingRT is a runtime that can say which hosts were asked for.
type refusingRT struct {
	*fakeRT
	sidecarObserver
	calls []local.Decision
}

func (r refusingRT) Decisions(context.Context, string, int) ([]local.Decision, error) {
	return r.calls, nil
}

type refusingRTProvider struct{ rt refusingRT }

func (refusingRTProvider) Name() string { return "acmert" }

func (p refusingRTProvider) Open(context.Context, extension.RuntimeConfig) (provider.Runtime, error) {
	return p.rt, nil
}

func TestTheReportKeepsTheHostsAskedForBeforeTheWrongAnswers(t *testing.T) {
	now := time.Now()
	reg := &extension.Registry{}
	reg.AddRuntimeProvider(refusingRTProvider{refusingRT{fakeRT: &fakeRT{name: "acmert"}, calls: []local.Decision{
		{Host: "before.acme.com", At: now.Add(-time.Second)}, {Host: "after.acme.com", At: now.Add(time.Second)},
	}}})
	hosts := func(aside time.Time) []string {
		o, rep := registeredOrchestrator(t, reg), &uiinspect.Report{}
		(&targetBranch{of: o, env: o, remove: func() {}, last: rep, aside: aside}).close(context.Background())
		return rep.RefusedBefore
	}
	require.Equal(t, []string{"after.acme.com", "before.acme.com"}, hosts(time.Time{}))
	require.Equal(t, []string{"before.acme.com"}, hosts(now))
}
