package env

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestOpeningPage(t *testing.T) {
	o := &Orchestrator{opts: Options{Redactor: redact.New(), Manifest: &schema.Manifest{Services: []schema.Service{{Name: "site", Kind: schema.ServiceWeb, HealthPath: "/health", HealthTimeout: "340ms"}}}}}
	o.opts.Redactor.Register("private-canary")
	up := &Result{Services: []provider.RunningService{{Name: "other", URL: "http://other.test", Ready: true}, {Name: "site", Ready: true}}}
	for _, code := range []int{200, 302, 401, 403, 404} {
		require.NoError(t, o.openingResult(up, "site", "1s", code, "", nil))
		require.True(t, up.Services[1].Ready)
	}
	err := o.openingResult(up, "site", "1s", 503, "Waiting\n for database private-canary", nil)
	require.ErrorContains(t, err, "HTTP 503")
	require.ErrorContains(t, err, "Waiting for database")
	require.NotContains(t, err.Error(), "private-canary")
	require.False(t, up.Services[1].Ready)
	require.ErrorContains(t, o.checkOpeningPage(t.Context(), up, nil, local.WaitForOpeningPage), "did not answer")
}

type startLog struct {
	provider.Runtime
	decisions []local.Decision
}

func (s startLog) OwnDecisions(context.Context, string, int) ([]local.Decision, error) {
	return s.decisions, nil
}

func TestRefusalsFromThisStart(t *testing.T) {
	o := &Orchestrator{opts: Options{Redactor: redact.New()}}
	now := time.Now()
	log := startLog{decisions: []local.Decision{
		{Host: "old.test", At: now.Add(-time.Second), Mode: "block"},
		{Host: "browser.test", At: now, Mode: "block", Browser: true},
		{Host: "mock.test", At: now, Mode: "mock"},
		{Host: "fresh.test", At: now, Mode: "block"},
		{Host: "fresh.test", At: now, Mode: "block"},
	}}
	require.Equal(t, []string{"fresh.test"}, o.startRefusals(t.Context(), log, now))
	require.Empty(t, o.startRefusals(t.Context(), log, now.Add(time.Second)))
}

func TestResolvedDependency(t *testing.T) {
	for _, fail := range []bool{false, true} {
		services := []provider.ServiceSpec{
			{Name: "web", Env: map[string]secrets.Value{"MONGO_URL": secrets.New("mongodb://user:private-canary@store:27017/db")}},
			{Name: "store", Optional: true, DependsOn: []string{"worker"}},
			{Name: "worker", Optional: true},
			{Name: "extra", Optional: true},
		}
		if fail {
			services[1].SkipReason = "build failed"
		}
		err := requireResolvedServices(services)
		if fail {
			require.ErrorContains(t, err, "store")
			require.NotContains(t, err.Error(), "private-canary")
			continue
		}
		require.NoError(t, err)
		require.False(t, services[1].Optional)
		require.False(t, services[2].Optional)
		require.True(t, services[3].Optional)
	}
}

func TestOpeningPageRefusal(t *testing.T) {
	o := &Orchestrator{opts: Options{Redactor: redact.New(), Manifest: &schema.Manifest{Services: []schema.Service{{Name: "site", Kind: schema.ServiceWeb, HealthTimeout: "10s"}}}}}
	o.opts.Redactor.Register("private-canary")
	const ip = "10.0.0.3"
	now := time.Now()
	denied := local.Decision{Host: "origin.test", Peer: ip, At: now, Mode: "block", Status: 403, Via: "transparent"}
	for _, tc := range []struct {
		name          string
		status        int
		blocked, want bool
	}{
		{"proxy error", 504, true, true},
		{"unrelated traffic", 504, false, false},
		{"no reply", 0, true, true},
		{"login", 401, true, false},
		{"recovered", 200, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := &Result{Services: []provider.RunningService{{Name: "site", URL: "http://site.test", Ready: true, HealthWait: time.Second, GatewayPeers: []string{"10.0.0.2", ip}}}}
			log := startLog{decisions: []local.Decision{
				{Host: "old.test", Peer: ip, At: now.Add(-time.Minute), Mode: "block", Status: 403},
				{Host: "between.test", Peer: ip, At: now.Add(-2 * time.Second), Mode: "block", Status: 403},
				{Host: "after.test", Peer: ip, At: now.Add(2 * time.Second), Mode: "block", Status: 403},
				{Host: "other.test", Peer: "10.0.0.4", At: now, Mode: "block", Status: 403},
				{Host: "browser.test", Peer: ip, At: now, Mode: "block", Browser: true, Status: 403},
				{Host: "allowed.test", Peer: ip, At: now, Mode: "block", Allowed: true, Status: 403},
				{Host: "mock.test", Peer: ip, At: now, Mode: "mock", Status: 403},
				{Host: "bad.test/path", Peer: ip, At: now, Mode: "block", Status: 403},
			}}
			if tc.blocked {
				log.decisions = append(log.decisions, denied, denied)
			}
			err := o.checkOpeningPage(t.Context(), up, log, func(_ context.Context, address string, wait time.Duration, _ func(string)) (int, string, []local.PageAttempt) {
				require.Equal(t, "http://site.test", address)
				require.Equal(t, 9*time.Second, wait)
				return tc.status, "Proxy error private-canary", []local.PageAttempt{
					{Start: now.Add(-4 * time.Second), End: now.Add(-3 * time.Second)},
					{Start: now.Add(-time.Second), End: now.Add(time.Second)},
				}
			})
			if tc.status == 200 || tc.status == 401 {
				require.NoError(t, err)
				require.True(t, up.Services[0].Ready)
				return
			}
			require.Error(t, err)
			require.False(t, up.Services[0].Ready)
			require.Empty(t, up.Services[0].URL)
			require.NotContains(t, err.Error(), "private-canary")
			if tc.status == 504 {
				require.ErrorContains(t, err, "HTTP 504")
			}
			if tc.want {
				require.ErrorContains(t, err, "The gateway refused access to origin.test during the page request.")
			} else {
				require.NotContains(t, err.Error(), "gateway")
			}
		})
	}
}
