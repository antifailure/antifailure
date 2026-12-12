package detect_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// stripeApp is a Next.js application that depends on Stripe. Its files are the
// only thing a test varies, so each case shows exactly which file decides the
// route.
func stripeApp(extra map[string]string) map[string]string {
	files := map[string]string{
		"package.json": `{"name":"shop","dependencies":{"next":"16","stripe":"17"},"scripts":{"start":"next start"}}`,
	}
	for k, v := range extra {
		files[k] = v
	}
	return files
}

const stripeRouteBody = `import Stripe from "stripe";
export async function POST(req: Request) {
  const sig = req.headers.get("stripe-signature");
  const event = stripe.webhooks.constructEvent(await req.text(), sig, secret);
  return Response.json({ received: true, type: event.type });
}
`

// stripeRules returns the Stripe rules of the drafted egress, which are the
// rules a provider's webhook path can land on.
func stripeRules(t *testing.T, egress []schema.EgressRule) []schema.EgressRule {
	t.Helper()
	var out []schema.EgressRule
	for _, r := range egress {
		if r.Host == "api.stripe.com" || r.Host == "checkout.stripe.com" || r.Host == "files.stripe.com" {
			out = append(out, r)
		}
	}
	return out
}

func webhookRulesOf(egress []schema.EgressRule) []schema.EgressRule {
	var out []schema.EgressRule
	for _, r := range egress {
		if r.WebhookPath != "" {
			out = append(out, r)
		}
	}
	return out
}

func TestWebhookRoute_AppRouterVerifierReplacesTheCatalogGuess(t *testing.T) {
	res := run(t, "shop", stripeApp(map[string]string{
		"src/app/api/stripe/webhook/route.ts": stripeRouteBody,
	}))
	with := webhookRulesOf(res.Draft.Egress.Rules)
	require.Len(t, with, 1, "exactly one host carries the webhook path")
	require.Equal(t, "api.stripe.com", with[0].Host, "the path goes on the host that serves the API")
	require.Equal(t, "/api/stripe/webhook", with[0].WebhookPath)
	require.Contains(t, with[0].Note, "The webhook route was read from src/app/api/stripe/webhook/route.ts.")
}

func TestWebhookRoute_WithoutAVerifierTheCatalogDefaultStands(t *testing.T) {
	res := run(t, "shop", stripeApp(nil))
	with := webhookRulesOf(res.Draft.Egress.Rules)
	require.Len(t, with, 1)
	require.Equal(t, "/api/webhooks/stripe", with[0].WebhookPath)
	require.NotContains(t, with[0].Note, "The webhook route was read from")
}

// Each case is a shape that must NOT be read as the webhook route, and the
// catalog default must survive it. The comment case is the one that matters:
// a header named in a comment describes a route without serving it.
func TestWebhookRoute_NonServingFilesAreNotUsed(t *testing.T) {
	cases := map[string]map[string]string{
		"a comment mentions the signature and the verifier": {
			"src/app/api/stripe/webhook/route.ts": "// read the stripe-signature header and call webhooks.constructEvent( here\nexport function POST() { return new Response(\"ok\") }\n",
		},
		"the verifier lives in a test file": {
			"src/app/api/stripe/webhook/route.test.ts": stripeRouteBody,
		},
		"the verifier lives under a fixtures directory": {
			"fixtures/app/api/stripe/webhook/route.ts": stripeRouteBody,
		},
		"the verifier lives under a hidden directory": {
			".port-ref/app/api/stripe/webhook/route.ts": stripeRouteBody,
		},
		"a helper verifies but serves no route": {
			"src/lib/stripe.ts": stripeRouteBody,
		},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			res := run(t, "shop", stripeApp(extra))
			with := webhookRulesOf(res.Draft.Egress.Rules)
			require.Len(t, with, 1)
			require.Equal(t, "/api/webhooks/stripe", with[0].WebhookPath)
		})
	}
}

func TestWebhookRoute_PagesRouterApiFileIsServedAtItsPath(t *testing.T) {
	res := run(t, "shop", stripeApp(map[string]string{
		"pages/api/stripe/webhook.ts": stripeRouteBody,
	}))
	with := webhookRulesOf(res.Draft.Egress.Rules)
	require.Len(t, with, 1)
	require.Equal(t, "/api/stripe/webhook", with[0].WebhookPath)
}

func TestWebhookRoute_ExpressRegistrationIsReadWhenTheFileVerifies(t *testing.T) {
	res := run(t, "shop", map[string]string{
		"package.json": `{"name":"shop","dependencies":{"express":"5","stripe":"17"}}`,
		"server.ts": "app.post(\"/api/orders\", placeOrder)\n" +
			"app.post(\"/stripe/webhook\", express.raw({ type: \"*/*\" }), (req, res) => {\n" +
			"  const sig = req.headers[\"stripe-signature\"];\n" +
			"  stripe.webhooks.constructEvent(req.body, sig, secret);\n" +
			"});\n",
	})
	with := webhookRulesOf(res.Draft.Egress.Rules)
	require.Len(t, with, 1)
	require.Equal(t, "/stripe/webhook", with[0].WebhookPath, "the application's own POST route is not the webhook")
}

func TestWebhookRoute_TwoVerifiersChooseTheShortestRouteAndNameTheOther(t *testing.T) {
	res := run(t, "shop", stripeApp(map[string]string{
		"src/app/api/stripe/webhook/route.ts": stripeRouteBody,
		"src/app/api/hooks/stripe/route.ts":   stripeRouteBody,
	}))
	with := webhookRulesOf(res.Draft.Egress.Rules)
	require.Len(t, with, 1, "one provider gets one route, never two forwarders")
	require.Equal(t, "/api/hooks/stripe", with[0].WebhookPath, "the shortest route wins")
	require.Contains(t, with[0].Note, "The webhook route was read from src/app/api/hooks/stripe/route.ts.")
	require.Contains(t, with[0].Note, "src/app/api/stripe/webhook/route.ts", "the other verifier is named")
}

func TestWebhookRoute_DraftIsDeterministic(t *testing.T) {
	files := stripeApp(map[string]string{
		"src/app/api/stripe/webhook/route.ts": stripeRouteBody,
		"src/app/api/hooks/stripe/route.ts":   stripeRouteBody,
	})
	first := run(t, "shop", files)
	second := run(t, "shop", files)
	require.Equal(t, first.Draft.Egress, second.Draft.Egress)
	require.Equal(t, first.Questions, second.Questions)
}

func TestWebhookRoute_StripeRulesKeepTheirSandboxMode(t *testing.T) {
	res := run(t, "shop", stripeApp(map[string]string{
		"src/app/api/stripe/webhook/route.ts": stripeRouteBody,
	}))
	stripe := stripeRules(t, res.Draft.Egress.Rules)
	require.NotEmpty(t, stripe)
	for _, r := range stripe {
		require.Equal(t, schema.ModeSandbox, r.Mode, "the catalog mode is untouched by a detected route")
	}
}
