package cli

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// accessNotTested says what the manifest lacks for the access probe to compare
// two users, and nil when it lacks nothing or when nobody signs in. A project
// whose personas are all visitors has no users to keep apart, so it is not told
// about a check that has no meaning for it.
//
// A probe that is configured and could not run is not this. It was meant to run,
// so accessProbeConfigured reports it as unfinished.
func accessNotTested(m *schema.Manifest) *report.AccessNotTested {
	if m == nil || m.ChecksOnly() {
		return nil
	}
	var signsIn []schema.Persona
	for _, p := range m.Personas {
		if p.Login != schema.LoginNone {
			signsIn = append(signsIn, p)
		}
	}
	if len(signsIn) == 0 {
		return nil
	}
	var out report.AccessNotTested
	if len(signsIn) == 1 && !opensAnothers(m, signsIn[0]) {
		out.Persona = secondPersona(m.Personas, signsIn[0])
	}
	if !env.HasAccessProbes(m) {
		out.Block = fmt.Sprintf(`security:
  access:
    objects:
      - route: /api/orders/{id}
        id: "1001"
        owner:
          persona: %q
        object_class: another user's order
        canary: only-in-order-1001
`, signsIn[0].Name)
	}
	if out == (report.AccessNotTested{}) {
		return nil
	}
	return &out
}

// opensAnothers reports that the manifest names an object which does not belong to
// this account. An owner need not be a persona, so one account is enough to open
// another user's data.
func opensAnothers(m *schema.Manifest, p schema.Persona) bool {
	return env.HasAccessProbes(m) && slices.ContainsFunc(m.Security.Access.Objects, func(o schema.AccessObject) bool {
		return o.Owner.Persona != p.Name
	})
}

// secondPersona is an account that signs in the way the first one does, under a
// name no persona has. What has to differ between two accounts differs.
func secondPersona(all []schema.Persona, first schema.Persona) string {
	p := env.SecondPersona(all, first)
	lines := fmt.Sprintf("- name: %s\n  email: %s\n", p.Name, p.Email)
	if first.Role != "" {
		lines += fmt.Sprintf("  role: %q\n", first.Role)
	}
	if first.Login != "" {
		lines += fmt.Sprintf("  login: %s\n", first.Login)
	}
	if first.SignInPath != "" {
		lines += fmt.Sprintf("  sign_in_path: %q\n", first.SignInPath)
	}
	if first.SessionStorage != "" {
		lines += fmt.Sprintf("  session_storage: %s\n", first.SessionStorage)
	}
	if first.Phone != "" {
		lines += fmt.Sprintf("  phone: %q\n", p.Phone)
	}
	if first.MFA {
		lines += "  mfa: true\n"
	}
	if first.Tenant != "" {
		lines += fmt.Sprintf("  tenant: %q\n", first.Tenant)
	}
	if len(first.Attributes) > 0 {
		var names []string
		for _, n := range slices.Sorted(maps.Keys(first.Attributes)) {
			names = append(names, fmt.Sprintf("%q", n))
		}
		lines += "  # Add attributes with values of its own for " + strings.Join(names, ", ") + ".\n"
	}
	return lines
}
