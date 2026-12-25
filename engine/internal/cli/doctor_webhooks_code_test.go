package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// webhookProject writes the files and returns the state doctor gives
// /webhooks/stripe, with one web service at each of the given paths.
func webhookProject(t *testing.T, services []string, files map[string]string) (string, CheckResult) {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o600))
	}
	m := &schema.Manifest{Egress: &schema.Egress{Rules: []schema.EgressRule{
		{Host: "api.stripe.com", Mode: schema.ModeBlock, WebhookPath: "/webhooks/stripe"},
	}}}
	for _, p := range services {
		m.Services = append(m.Services, schema.Service{Name: "web", Kind: schema.ServiceWeb, Path: p})
	}
	routing := webhookRoutingOf(m)
	webhookRouteStates(dir, m, routing)
	return routing["stripe"].RouteState, describeWebhookDelivery(routing)
}

// A Next app beside the service that takes the deliveries, which is what made
// doctor believe it had read the code.
func besideNext(files map[string]string) map[string]string {
	files["console/package.json"] = `{"dependencies":{"next":"14.2.3"}}`
	files["console/app/page.tsx"] = "export default function Page() { return null }\n"
	return files
}

const honoApp = "import { Hono } from 'hono'\nconst app = new Hono()\napp.get('/health', (c) => c.text('ok'))\n"

func TestWebhookRouteState_RoutesAddedByCallingAFramework(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"hono", map[string]string{"api/server.ts": honoApp + "app.post('/webhooks/stripe', async (c) => c.text('ok'))\n"}, routeFound},
		{"express, with a parameter", map[string]string{"api/server.js": "const express = require('express')\nconst app = express()\napp.post(\"/webhooks/:provider\", handler)\n"}, routeFound},
		{"hono, by method name", map[string]string{"api/server.ts": honoApp + "app.on('POST', '/webhooks/stripe', h)\n"}, routeFound},
		{"after a wildcard that looks like a comment", map[string]string{"api/server.ts": honoApp +
			"app.use('/trpc/*', limit)\napp.post('/webhooks/stripe', h)\n/* the end */\n"}, routeFound},

		// The bug this check is for: the application does not serve the path.
		{"the route has another name", map[string]string{"api/server.ts": honoApp + "app.post('/hooks/stripe', h)\n"}, routeMissing},
		{"the route answers only a GET", map[string]string{"api/server.ts": honoApp + "app.get('/webhooks/stripe', h)\n"}, routeMissing},
		{"the route is commented out", map[string]string{"api/server.ts": honoApp + "// app.post('/webhooks/stripe', h)\n"}, routeMissing},
		{"only a test calls it", map[string]string{"api/server.ts": honoApp, "api/test/server.ts": honoApp + "app.post('/webhooks/stripe', h)\n"}, routeMissing},

		// The code does not settle it, so it is not a warning.
		{"a path held in a variable", map[string]string{"api/server.ts": honoApp + "app.post(path, h)\n"}, routeUnclear},
		{"a router under a prefix", map[string]string{"api/server.js": "const express = require('express')\nconst app = express()\nrouter.post('/stripe', h)\napp.use('/webhooks', router)\n"}, routeUnclear},
		{"routes in a file without the import", map[string]string{"api/server.ts": honoApp, "api/hooks.ts": "export const add = (app) => app.post('/webhooks/stripe', h)\n"}, routeUnclear},
		{"a language that is not read", map[string]string{"api/main.py": "@app.post('/webhooks/stripe')\n"}, routeUnchecked},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, result := webhookProject(t, []string{"api"}, besideNext(tc.files))
			require.Equal(t, tc.want, got)
			want := CheckPass
			if tc.want == routeMissing {
				want = CheckWarn
			}
			require.Equal(t, want, result.Status, result.Detail)
			if tc.want == routeUnclear {
				require.Contains(t, result.Detail, "stripe at /webhooks/stripe (route not checked: the application adds some")
			}
		})
	}
}

func TestWebhookRouteState_ANextAppThatReceivesDeliveriesIsStillRead(t *testing.T) {
	// A browser call has the shape of a route, and is not a doubt about a
	// service that uses none of these frameworks.
	got, result := webhookProject(t, []string{"console"}, besideNext(map[string]string{
		"console/lib/pay.ts": "axios.post('/api/pay', body)\n",
		"shared/pay.ts":      "axios.post(url, body)\n",
	}))
	require.Equal(t, routeMissing, got)
	require.Equal(t, CheckWarn, result.Status, result.Detail)
}

func TestWebhookRouteState_EveryServiceThatCouldReceiveItHasToBeRead(t *testing.T) {
	got, _ := webhookProject(t, []string{"console", "api"}, besideNext(map[string]string{
		"api/main.go": "package main\n",
	}))
	require.Equal(t, routeUnchecked, got)
}

func TestWebhookRouteState_OurOwnWebhooksAreFound(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)
	r := checkWebhookDelivery(t.Context(), &Env{WorkDir: root}, nil)
	require.Equal(t, CheckPass, r.Status, r.Detail)
	require.Contains(t, r.Detail, "github at /webhooks/github (route found in the code)")
	require.Contains(t, r.Detail, "stripe at /webhooks/stripe (route found in the code)")
}
