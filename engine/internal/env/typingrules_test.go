package env

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func mayTypeAt(rules []typingRule, host string, port int) bool {
	for _, r := range rules {
		if regexp.MustCompile(r.Host).MatchString(fmt.Sprintf("%s:%d", host, port)) {
			return r.Allow
		}
	}
	return false
}

// The runner's answer has to be the policy's own for every host a rule could mean, or a
// password is typed where the sidecar would not let it go, or not typed where it may.
func TestAPasswordIsTypedWhereTheRulesAllowAndNowhereElse(t *testing.T) {
	m := &schema.Manifest{Egress: &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "*.auth0.com", Mode: schema.ModeAllow},
		{Host: "admin.auth0.com", Mode: schema.ModeBlock},
		{Host: "Login.Example.com", Mode: schema.ModeAllow},
		{Host: "id.*.example.org", Mode: schema.ModeAllow},
		{Host: "sso.example.net:8443", Mode: schema.ModeAllow},
	}}}
	rules := typingRules(m)
	eng, err := policy.NewForManifest(m)
	require.NoError(t, err)

	allowed := 0
	for _, host := range []string{
		"acme.auth0.com", "acme.eu.auth0.com", "auth0.com", "admin.auth0.com", "x.admin.auth0.com", "evilauth0.com",
		"acme.auth0.com.evil.test", "login.example.com", "loginxexample.com", "a.login.example.com",
		"id.eu.example.org", "id.a.b.example.org", "id.example.org", "sso.example.net", "github.com",
	} {
		for _, port := range []int{443, 8443} {
			want := eng.Evaluate(policy.Request{Host: host, Port: port, TLS: true, Method: "POST"}).Mode == schema.ModeAllow
			require.Equal(t, want, mayTypeAt(rules, host, port), "%s:%d", host, port)
			if want {
				allowed++
			}
		}
	}
	require.Equal(t, 11, allowed, "the hosts here must include some that are allowed")
}

func TestARuleThatCannotSendAFormSaysNothingAboutTyping(t *testing.T) {
	m := &schema.Manifest{Egress: &schema.Egress{Default: schema.ModeAllow, Rules: []schema.EgressRule{
		{Host: "read.example.com", Mode: schema.ModeAllow, Methods: []string{"GET"}},
		{Host: "mocked.example.com", Mode: schema.ModeMock},
	}}}
	rules := typingRules(m)
	require.False(t, mayTypeAt(rules, "read.example.com", 443))
	require.False(t, mayTypeAt(rules, "mocked.example.com", 443))
	require.False(t, mayTypeAt(rules, "anywhere.example.com", 443), "a default of allow is not a rule")
	require.Nil(t, typingRules(nil))
}
