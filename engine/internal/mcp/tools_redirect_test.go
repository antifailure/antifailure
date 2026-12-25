package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// An agent learns that nothing was delivered, where the redirect leads, and which
// setting to change.
func TestARedirectIsNeitherADeliveryNorARun(t *testing.T) {
	t.Parallel()
	webhook := newSendWebhookEventTool(testProject(t),
		func(context.Context, string, string, map[string]any) (local.Delivery, bool, error) {
			return local.Delivery{Service: "web", URL: "http://127.0.0.1:4000/hook", Status: 308, RedirectsTo: "/hook/"}, true, nil
		})
	sent := mustInvoke(t, webhook, `{"project_id":"test-project","provider":"stripe","event":"invoice.paid"}`).(webhookDeliveryResult)
	require.False(t, sent.Accepted)
	require.Equal(t, "/hook/", sent.RedirectsTo)
	require.Empty(t, sent.Response)
	require.Equal(t, "stripe invoice.paid was sent and the application answered 308, a redirect to /hook/. Stripe counts "+
		"a redirect as a failed delivery, and other senders differ. Set webhook_path to /hook/.", sent.Summary)

	cron := newFireScheduledRouteTool(testProject(t), func(context.Context, string) (env.CronRun, error) {
		return env.CronRun{Job: env.CronJob{Name: "tick", Method: "GET", Path: "/api/tick", Service: "web"},
			URL: "http://127.0.0.1:4000/api/tick", Status: 308, RedirectsTo: "/api/tick/"}, nil
	})
	fired := mustInvoke(t, cron, `{"project_id":"test-project","name":"tick"}`).(cronFiredResult)
	require.False(t, fired.Passed)
	require.Equal(t, "/api/tick/", fired.RedirectsTo)
	require.Contains(t, fired.Summary, "Vercel does not follow a redirect from a cron. Set health_path to /api/tick/.")
	require.NotContains(t, fired.Summary, "response below", "there is none")
}
