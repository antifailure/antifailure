package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Setup said "already done: 1 service running" about an environment where af
// status said that none was. The one running container was the network proxy,
// left by an af up that stopped before its first service. The workflows then
// failed because nothing was up.
func TestSetup_TheEnvironmentIsDoneOnlyWhenAfStatusSaysItRuns(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		running   []string
		statusErr error
		up        int
	}{
		"nothing runs":               {nil, nil, 1},
		"another service runs":       {[]string{"worker"}, nil, 1},
		"there is no answer":         {[]string{"web"}, errors.New("no daemon"), 1},
		"every service already runs": {[]string{"web"}, nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := setupTempDir(t)
			writeManifest(t, dir, startManifest)
			f := newFakeSetup(t, dir, FormatText)
			// The observation made before the first step says it is done.
			f.stages = setupStages(map[string]StageState{
				"a manifest": StageDone, "a golden": StageDone, "an environment": StageDone,
			})
			f.running, f.statusErr = c.running, c.statusErr
			require.NoError(t, runSetup(context.Background(), f.env, setupOptions{yes: true}, f.deps()))
			require.Equal(t, c.up, f.count("up"))
		})
	}
}

// The same answer in af start, from the same source.
func TestStart_AProxyIsNotAService(t *testing.T) {
	for name, c := range map[string]struct {
		services []provider.RunningService
		err      error
		state    StageState
		detail   string
	}{
		"only the proxy runs": {nil, nil, StagePending, "0 of 1 service running"},
		"the service stopped": {[]provider.RunningService{{Name: "web", State: "exited"}}, nil, StagePending, "0 of 1 service running"},
		"the service runs":    {[]provider.RunningService{{Name: "web", State: "running"}}, nil, StageDone, "1 service running"},
		"a cluster's word":    {[]provider.RunningService{{Name: "web", State: "Running"}}, nil, StageDone, "1 service running"},
		"no answer":           {nil, errors.New("no daemon"), StageUnchecked, "not checked"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeManifest(t, dir, startManifest)
			e, _ := startEnv(t, dir)
			branch, err := currentBranch(dir)
			require.NoError(t, err)
			id := env.LocalEnvID(dir, "fixture", branch)
			p := startProbeFor(t, t.TempDir())
			p.environments = func(context.Context, *Env) ([]environment, error) {
				return []environment{{ID: id, Resources: 3, Running: 1}}, nil
			}
			p.status = func(context.Context, *Env) (*env.Result, error) {
				return &env.Result{EnvID: id, Services: c.services}, c.err
			}
			s := stageNamed(t, firstRun(t.Context(), e, p), "an environment")
			require.Equal(t, c.state, s.state)
			require.Contains(t, s.detail, c.detail)
		})
	}
}

// The screen told a reader to settle "the item above" when no item was above:
// the step had failed, and its error is printed below the screen.
func TestSetup_TheLastLinePointsAtSomethingThatIsThere(t *testing.T) {
	t.Parallel()
	dir := setupTempDir(t)
	writeManifest(t, dir, startManifest)
	f := newFakeSetup(t, dir, FormatText)
	f.stages = setupStages(map[string]StageState{"a manifest": StageDone, "a golden": StageDone})
	deps := f.deps()
	deps.up = func(context.Context) (*upSummary, error) { return nil, errors.New("the image is missing") }
	require.Error(t, runSetup(context.Background(), f.env, setupOptions{yes: true}, deps))
	screen := f.outText()
	require.NotContains(t, screen, "the item above")
	require.Contains(t, screen, "Fix the error below")
}

// A service on a schedule has ended between two runs, and af up leaves out an
// optional one that cannot start. Neither is missing.
func TestServicesUp_AServiceThatNeedNotRunIsNotMissing(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{Services: []schema.Service{
		{Name: "web", Kind: schema.ServiceWeb}, {Name: "nightly", Kind: schema.ServiceCron}, {Name: "extra", Kind: schema.ServiceWeb, Optional: true},
	}}
	web := provider.RunningService{Name: "web", State: "running"}
	nightly := provider.RunningService{Name: "nightly", State: "exited"}
	for name, c := range map[string]struct {
		services []provider.RunningService
		detail   string
		up       bool
	}{
		"both are in order":            {[]provider.RunningService{web, nightly, {Name: "extra", State: provider.NotStarted}}, "e, 2 services running", true},
		"the optional one runs":        {[]provider.RunningService{web, nightly, {Name: "extra", State: "running"}}, "e, 3 services running", true},
		"the optional one stopped":     {[]provider.RunningService{web, nightly, {Name: "extra", State: "exited"}}, "e, 2 of 3 services running", false},
		"the schedule was never made":  {[]provider.RunningService{web, {Name: "extra", State: provider.NotStarted}}, "e, 1 of 2 services running", false},
		"only the web service stopped": {[]provider.RunningService{{Name: "web", State: "exited"}, nightly, {Name: "extra", State: provider.NotStarted}}, "e, 1 of 2 services running", false},
	} {
		detail, up := servicesUp(m, &env.Result{EnvID: "e", Services: c.services})
		require.Equal(t, c.detail, detail, name)
		require.Equal(t, c.up, up, name)
	}
}

// af up starts nothing for a Vercel cron, nor for a service whose place a datastore
// takes, so af status never lists them. A schedule with a command has a container.
func TestServicesUp_AServiceThatAfUpLeavesOutIsNotMissing(t *testing.T) {
	t.Parallel()
	web := schema.Service{Name: "web", Kind: schema.ServiceWeb}
	route := schema.Service{Name: "nightly", Kind: schema.ServiceCron, HealthPath: "/api/cron/nightly"}
	command := schema.Service{Name: "nightly", Kind: schema.ServiceCron, Command: "node report.js"}
	store := schema.Service{Name: "events", Kind: schema.ServiceWorker}
	events := []schema.Datastore{{Name: "events", Engine: "clickhouse", Stance: schema.StanceGolden}}
	for name, c := range map[string]struct {
		m      *schema.Manifest
		detail string
		up     bool
	}{
		"a scheduled route":         {&schema.Manifest{Services: []schema.Service{web, route}}, "e, 1 service running", true},
		"a schedule with a command": {&schema.Manifest{Services: []schema.Service{web, command}}, "e, 1 of 2 services running", false},
		"a datastore instead":       {&schema.Manifest{Services: []schema.Service{web, store}, Datastores: events}, "e, 1 service running", true},
		"no datastore for it":       {&schema.Manifest{Services: []schema.Service{web, store}}, "e, 1 of 2 services running", false},
	} {
		detail, up := servicesUp(c.m, &env.Result{EnvID: "e", Services: []provider.RunningService{{Name: "web", State: "running"}}})
		require.Equal(t, c.detail, detail, name)
		require.Equal(t, c.up, up, name)
	}
}

func TestDoctor_SaysWhenBuildsUseTheOldBuilder(t *testing.T) {
	t.Parallel()
	docker := map[string]string{"docker": "/usr/bin/docker"}
	got := checkDockerBuilder(t.Context(), nil, fakeProber{lookPath: docker, buildxErr: errors.New("unknown command")})
	require.Equal(t, CheckWarn, got.Status)
	require.Contains(t, got.Detail, "old builder")
	require.Contains(t, got.Remediation, "docker-buildx")
	require.Equal(t, CheckPass, checkDockerBuilder(t.Context(), nil, fakeProber{lookPath: docker}).Status)
	require.Equal(t, CheckSkip, checkDockerBuilder(t.Context(), nil, fakeProber{}).Status)
}
