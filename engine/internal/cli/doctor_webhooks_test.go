package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The manifest the evaluator was working against on 2026-09-06: one
// captured outbound rule for api.resend.com, no webhook_path anywhere, and
// no service carrying a Stripe or GitHub secret. The application's startup
// log said billing and the GitHub App were off; nothing in the product said
// so before a delivery was refused with AF-NET-012.
func dogfoodLikeManifest() *schema.Manifest {
	return &schema.Manifest{
		Services: []schema.Service{{Name: "api", Env: []schema.EnvVar{
			{Name: "AF_RESEND_API_KEY", Value: "capture-mode-needs-no-key"},
		}}},
		Egress: &schema.Egress{Rules: []schema.EgressRule{
			{Host: "api.resend.com", Mode: schema.ModeCapture},
		}},
	}
}

func TestWebhookDelivery_SaysWhichProvidersAreOffBeforeAnythingIsSent(t *testing.T) {
	r := describeWebhookDelivery(webhookRoutingOf(dogfoodLikeManifest()))

	require.Equal(t, CheckPass, r.Status, "off is a state, not a problem")
	require.Contains(t, r.Detail, "github")
	require.Contains(t, r.Detail, "stripe")
	require.Contains(t, r.Detail, "off: no webhook_path in the manifest")
	require.Contains(t, r.Detail, "AF-NET-012", "the refusal is named before it is met")
	require.Contains(t, r.Detail, "resend (called, never calling back)",
		"an outbound capture is not an inbound configuration")
	require.Contains(t, r.Remediation, "webhook_path")
}

func TestWebhookDelivery_ARoutedProviderIsNamedWithItsPath(t *testing.T) {
	m := dogfoodLikeManifest()
	m.Egress.Rules = append(m.Egress.Rules, schema.EgressRule{
		Host: "api.stripe.com", Mode: schema.ModeMock, WebhookPath: "/webhooks/stripe",
	})

	routing := webhookRoutingOf(m)
	require.Equal(t, "/webhooks/stripe", routing["stripe"].Routed)
	require.Empty(t, routing["github"].Routed, "one provider's path is not another's")

	r := describeWebhookDelivery(routing)
	require.Equal(t, CheckPass, r.Status)
	require.True(t, strings.HasPrefix(r.Detail, "delivered to stripe at /webhooks/stripe"), r.Detail)
	require.Contains(t, r.Remediation, "af webhook send")
}

func TestWebhookDelivery_ASecretWithNoPathIsHalfAConfiguration(t *testing.T) {
	m := dogfoodLikeManifest()
	m.Services[0].Env = append(m.Services[0].Env, schema.EnvVar{Name: "GITHUB_WEBHOOK_SECRET"})

	routing := webhookRoutingOf(m)
	require.True(t, routing["github"].HasSecret)

	r := describeWebhookDelivery(routing)
	require.Equal(t, CheckWarn, r.Status, "the application will verify deliveries nothing can make")
	require.Contains(t, r.Detail, "github has its signing secret in a service but no webhook_path")
	require.Contains(t, r.Remediation, "Set webhook_path")
}

func TestWebhookDelivery_WithoutAManifestIsASkipAndNotAVerdict(t *testing.T) {
	r := checkWebhookDelivery(context.Background(), &Env{WorkDir: t.TempDir()}, nil)

	require.Equal(t, CheckSkip, r.Status)
	require.Contains(t, r.Detail, "no manifest")
}

func TestWebhookDelivery_ReadsTheManifestOnDisk(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(
		"version: 1\nname: fixture\nservices:\n  - name: web\n    kind: web\n    path: .\n"+
			"    port: 3000\n    build:\n      strategy: dockerfile\n      dockerfile: Dockerfile\n"+
			"egress:\n  default: block\n  rules:\n    - host: api.stripe.com\n      mode: mock\n"+
			"      webhook_path: /hooks/stripe\n"), 0o600))

	r := checkWebhookDelivery(context.Background(), &Env{WorkDir: dir}, nil)

	require.Equal(t, CheckPass, r.Status, r.Detail)
	require.Contains(t, r.Detail, "stripe at /hooks/stripe")
}

func TestDoctorCatalogIncludesWebhookDelivery(t *testing.T) {
	// A check that exists and is not in the catalog is a check nobody runs.
	// Compared by function identity rather than by running the catalog,
	// because the catalog's other checks read the real machine.
	want := reflect.ValueOf(checkWebhookDelivery).Pointer()
	for _, c := range doctorChecks {
		if reflect.ValueOf(c).Pointer() == want {
			return
		}
	}
	t.Fatal("checkWebhookDelivery is not in doctorChecks")
}

// nextProjectWithRoute lays out a Next app that serves POST at each of the
// given route files, the way the Next App Router writes them, and a package
// manifest that lists next so the detector counts it as a Next project.
func nextProjectWithRoute(t *testing.T, routeFiles ...string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(
		`{"name":"fixture","dependencies":{"next":"14.2.3"}}`), 0o600))
	for _, rel := range routeFiles {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(
			"export async function POST(request: Request) {\n  return new Response(\"ok\")\n}\n"), 0o600))
	}
	return dir
}

func TestWebhookRouteState_ASignedPathIsCheckedAgainstTheCode(t *testing.T) {
	tests := []struct {
		name        string
		dir         func(t *testing.T) string
		webhookPath string
		cronPath    string
		wantState   string
		wantStatus  CheckStatus
		wantDetail  string
	}{
		{
			name: "the app serves POST at the path the egress rule names",
			dir: func(t *testing.T) string {
				return nextProjectWithRoute(t, "app/api/webhooks/stripe/route.ts")
			},
			webhookPath: "/api/webhooks/stripe",
			wantState:   routeFound,
			wantStatus:  CheckPass,
			wantDetail:  "delivered to stripe at /api/webhooks/stripe (route found in the code)",
		},
		{
			name: "the app serves the route somewhere else",
			dir: func(t *testing.T) string {
				return nextProjectWithRoute(t, "app/api/hooks/stripe/route.ts")
			},
			webhookPath: "/api/webhooks/stripe",
			wantState:   routeMissing,
			wantStatus:  CheckWarn,
			wantDetail: "stripe at /api/webhooks/stripe, but no route at that path was found " +
				"in the code, so a delivery would get a 404",
		},
		{
			name: "a query string on the path does not stop the route being found",
			dir: func(t *testing.T) string {
				return nextProjectWithRoute(t, "app/api/webhooks/stripe/route.ts")
			},
			webhookPath: "/api/webhooks/stripe?token=not-a-route-part",
			wantState:   routeFound,
			wantStatus:  CheckPass,
			wantDetail:  "delivered to stripe at /api/webhooks/stripe?token=not-a-route-part (route found in the code)",
		},
		{
			name: "an empty directory has no framework to read, so the route is not checked",
			dir: func(t *testing.T) string {
				return t.TempDir()
			},
			webhookPath: "/api/webhooks/stripe",
			wantState:   routeUnchecked,
			wantStatus:  CheckPass,
			wantDetail: "delivered to stripe at /api/webhooks/stripe (route not checked: " +
				"no supported framework was found, so the code was not read)",
		},
		{
			name: "a platform cron at the path is not a route the application serves",
			dir: func(t *testing.T) string {
				return nextProjectWithRoute(t, "app/api/health/route.ts")
			},
			webhookPath: "/api/webhooks/stripe",
			cronPath:    "/api/webhooks/stripe",
			wantState:   routeMissing,
			wantStatus:  CheckWarn,
			wantDetail:  "but no route at that path was found in the code",
		},
		{
			name: "a catch-all route serves the path even when a cron also names it",
			dir: func(t *testing.T) string {
				return nextProjectWithRoute(t, "app/api/webhooks/[...rest]/route.ts")
			},
			webhookPath: "/api/webhooks/stripe",
			cronPath:    "/api/webhooks/stripe",
			wantState:   routeFound,
			wantStatus:  CheckPass,
			wantDetail:  "delivered to stripe at /api/webhooks/stripe (route found in the code)",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &schema.Manifest{Egress: &schema.Egress{Rules: []schema.EgressRule{
				{Host: "api.stripe.com", Mode: schema.ModeMock, WebhookPath: tc.webhookPath},
			}}}
			if tc.cronPath != "" {
				m.Services = []schema.Service{{Name: "stripe-sync", Kind: schema.ServiceCron, HealthPath: tc.cronPath}}
			}
			routing := webhookRoutingOf(m)
			webhookRouteStates(tc.dir(t), m, routing)

			require.Equal(t, tc.wantState, routing["stripe"].RouteState)
			r := describeWebhookDelivery(routing)
			require.Equal(t, tc.wantStatus, r.Status, r.Detail)
			require.Contains(t, r.Detail, tc.wantDetail)
		})
	}
}

func TestWebhookRouteState_OnlyAskedWhenAProviderHasAPath(t *testing.T) {
	m := dogfoodLikeManifest()
	routing := webhookRoutingOf(m)
	webhookRouteStates(t.TempDir(), m, routing)

	for name, entry := range routing {
		require.Empty(t, entry.RouteState, "%s was never routed, so its route was not asked about", name)
	}
	r := describeWebhookDelivery(routing)
	require.Equal(t, CheckPass, r.Status)
	require.Contains(t, r.Detail, "off: no webhook_path in the manifest")
}

func TestWebhookDelivery_ChecksTheRouteOfTheManifestOnDisk(t *testing.T) {
	dir := nextProjectWithRoute(t, "app/hooks/stripe/route.ts")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(
		"version: 1\nname: fixture\nservices:\n  - name: web\n    kind: web\n    path: .\n"+
			"    port: 3000\n    build:\n      strategy: dockerfile\n      dockerfile: Dockerfile\n"+
			"egress:\n  default: block\n  rules:\n    - host: api.stripe.com\n      mode: mock\n"+
			"      webhook_path: /hooks/stripe\n"), 0o600))

	r := checkWebhookDelivery(context.Background(), &Env{WorkDir: dir}, nil)

	require.Equal(t, CheckPass, r.Status, r.Detail)
	require.Contains(t, r.Detail, "stripe at /hooks/stripe (route found in the code)")
}
