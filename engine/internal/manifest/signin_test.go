package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const googlePersona = `
personas:
  - name: owner
    login: google
`

// decided is what a manifest's own policy says about one request.
func decided(t *testing.T, m *schema.Manifest, host, path string) schema.Mode {
	t.Helper()
	rules, err := policy.NewForManifest(m)
	require.NoError(t, err)
	return rules.Evaluate(policy.Request{Host: host, Port: 443, Method: "GET", Path: path, TLS: true}).Mode
}

func TestAPersonaWhoSignsInWithAProviderMocksItsAddresses(t *testing.T) {
	m := mustParse(t, minimal+googlePersona)
	require.Equal(t, schema.ModeMock, decided(t, m, "accounts.google.com", "/o/oauth2/v2/auth"))
	require.Equal(t, schema.ModeMock, decided(t, m, "oauth2.googleapis.com", "/token"))
	require.Equal(t, schema.ModeBlock, decided(t, m, "www.googleapis.com", "/calendar/v3/calendars"))
	require.Equal(t, schema.ModeBlock, decided(t, m, "github.com", "/login/oauth/authorize"), "nobody signs in with GitHub here")
	require.Contains(t, manifest.Explain(m, 120), "accounts.google.com")

	require.Empty(t, mustParse(t, minimal).Egress.Rules)
}

func TestARuleForTheHostKeepsTheRestOfItAndNotTheSignIn(t *testing.T) {
	m := mustParse(t, minimal+`
personas:
  - name: owner
    login: github
egress:
  rules:
    - host: github.com
      mode: allow
    - host: "*.github.com"
      mode: allow
`)
	require.Equal(t, schema.ModeAllow, decided(t, m, "github.com", "/acme/shop.git"))
	require.Equal(t, schema.ModeMock, decided(t, m, "github.com", "/login"))
	require.Equal(t, schema.ModeMock, decided(t, m, "github.com", "/login/oauth/authorize"))
	require.Equal(t, schema.ModeAllow, decided(t, m, "api.github.com", "/repos/acme/shop"))
	require.Equal(t, schema.ModeMock, decided(t, m, "api.github.com", "/user/emails"))
}

func TestARuleThatWouldOpenTheRealSignInIsRefused(t *testing.T) {
	for name, rule := range map[string]string{
		"by its method":    "{ host: accounts.google.com, methods: [GET], mode: allow }",
		"by a longer path": "{ host: accounts.google.com, paths: [/o/oauth2], mode: allow }",
		"by the same path": "{ host: oauth2.googleapis.com, paths: [/], mode: allow }",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parse(t, minimal+googlePersona+"egress:\n  rules:\n    - "+rule+"\n")
			ps := problems(t, err)
			require.Contains(t, messages(ps), "where a persona's test sign in has to answer")
			require.Equal(t, "egress.rules[0]", ps[0].Path)
		})
	}
}

func TestACompanyLoginNeedsAnIssuerItCanAnswerFor(t *testing.T) {
	oidc := "\npersonas:\n  - name: owner\n    login: oidc\n"
	m := mustParse(t, minimal+oidc+"auth:\n  url: https://login.example.com/acme\n")
	require.Equal(t, schema.ModeMock, decided(t, m, "login.example.com", "/acme/authorize"))
	m = mustParse(t, minimal+oidc+"auth:\n  domain: acme.us.auth0.com\n")
	require.Equal(t, schema.ModeMock, decided(t, m, "acme.us.auth0.com", "/authorize"))

	for name, auth := range map[string]string{
		"none":         "",
		"not https":    "auth:\n  url: http://login.example.com\n",
		"another port": "auth:\n  url: https://login.example.com:8443\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parse(t, minimal+oidc+auth)
			require.Contains(t, messages(problems(t, err)), "the issuer cannot be used")
		})
	}
}

func TestAHostedServiceThatAsksGoogleItselfIsRefused(t *testing.T) {
	_, err := parse(t, minimal+googlePersona+"auth:\n  adapter: clerk\n  token_env: CLERK_SECRET_KEY\n  sandbox: true\n")
	require.Contains(t, messages(problems(t, err)), "outside this environment")
}
