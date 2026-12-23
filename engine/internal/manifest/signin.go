package manifest

import (
	"fmt"
	"slices"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/internal/signin"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// normalizeSignIn adds the rules a persona's provider needs.
//
// They are ordinary rules in the manifest, so af explain and af net explain print
// them, the runtime enforces them and the test browser follows them, with nothing
// that has to know about signing in.
func normalizeSignIn(m *schema.Manifest) {
	for _, r := range signin.For(m).Rules() {
		// One the author wrote is the same rule, or one signIn refuses by its line.
		if !slices.ContainsFunc(m.Egress.Rules, func(have schema.EgressRule) bool {
			return have.Host == r.Host && slices.Equal(have.Paths, r.Paths) && len(have.Methods) == 0
		}) {
			m.Egress.Rules = append(m.Egress.Rules, r)
		}
	}
}

// signIn checks a persona that signs in with a provider.
func (v *validator) signIn(m *schema.Manifest) {
	for i := range m.Personas {
		p := &m.Personas[i]
		path := fmt.Sprintf("personas[%d].login", i)
		switch p.Login {
		case schema.LoginOIDC:
			if m.Auth != nil && m.Auth.Adapter == schema.AuthSupabaseAPI {
				v.add(path, fmt.Sprintf("Persona %q signs in with an issuer, and auth.url is the Supabase project.", p.Name),
					"Use login: session for a hosted Supabase project.")
				continue
			}
			if err := signin.CheckIssuer(signin.IssuerOf(m.Auth)); err != nil {
				v.add(path, fmt.Sprintf("Persona %q signs in with a company's issuer, and the issuer cannot be used: %s.", p.Name, err),
					"Set auth.url to the issuer the app is given, for example https://login.example.com.")
			}
		case schema.LoginGoogle, schema.LoginGitHub:
			// These services ask the provider from their own servers, which no
			// environment contains. The code given out here would go to the real one.
			if m.Auth == nil {
				continue
			}
			switch m.Auth.Adapter {
			case schema.AuthClerk, schema.AuthAuth0, schema.AuthWorkOS, schema.AuthSupabaseAPI:
				v.add(path, fmt.Sprintf("Persona %q signs in with %s through %s, which asks it from its own servers, outside this environment.",
					p.Name, p.Login, m.Auth.Adapter),
					"Use another login for this persona, or login: oidc when the app asks the hosted service as an issuer.")
			}
		}
	}

	people := signin.For(m)
	if people == nil {
		return
	}
	rules, err := policy.NewForManifest(m)
	if err != nil {
		return // The egress section has a problem of its own, and it is reported there.
	}
	for _, probe := range people.Probes() {
		d := rules.Evaluate(policy.Request{Host: probe.Host, Port: 443, Method: probe.Method, Path: probe.Path, TLS: true})
		if d.Mode == schema.ModeMock {
			continue
		}
		path := "egress.rules"
		for i, r := range m.Egress.Rules {
			if r.Host == d.RuleHost && r.Mode == d.Mode {
				path = fmt.Sprintf("egress.rules[%d]", i)
			}
		}
		v.add(path, fmt.Sprintf("This rule decides %s https://%s%s, where a persona's test sign in has to answer.", probe.Method, probe.Host, probe.Path),
			"Remove the rule, or take the sign in's address out of its paths. Antifailure adds the rules its own sign in needs.")
		return
	}
}
