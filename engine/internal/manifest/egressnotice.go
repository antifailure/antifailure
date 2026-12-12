package manifest

import (
	"fmt"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// EgressNotices returns one sentence for each egress rule that allows one
// Supabase project's exact host while the environment's database is not a
// Supabase branch. Such a rule is valid: an exact host is a deliberate choice,
// and the validator does not refuse it. But nothing confines the rule to that
// project's branch, so the application's key for the project reaches the real
// service, and that is worth saying every time af up runs.
//
// Nil for a manifest with no egress section.
func EgressNotices(m *schema.Manifest) []string {
	if m == nil || m.Egress == nil {
		return nil
	}
	var out []string
	for _, r := range m.Egress.Rules {
		if note := EgressNoticeFor(m, r); note != "" {
			out = append(out, note)
		}
	}
	return out
}

// EgressNoticeFor is the notice for one egress rule of a manifest, or the
// empty string when the rule needs none. A wildcard under the platform is
// refused at load and never reaches here. A shared domain, such as a
// connection pooler, is not one project's, so it gets no notice.
func EgressNoticeFor(m *schema.Manifest, r schema.EgressRule) string {
	if m == nil {
		return ""
	}
	switch r.Mode {
	case schema.ModeAllow:
		platform, ok := policy.PlatformProjectHost(r.Host)
		if !ok || databaseProvider(m) == schema.DBProvider(platform) {
			return ""
		}
		return fmt.Sprintf(
			"Egress allows %s, a Supabase project, and this environment's database is not a Supabase branch, "+
				"so the application's own key for that project is sent to the real service.", r.Host)
	case schema.ModeSandbox:
		platform, ok := policy.PlatformProjectHost(r.Host)
		if !ok || databaseProvider(m) == schema.DBProvider(platform) {
			return ""
		}
		return fmt.Sprintf(
			"Egress sends sandbox requests to %s, a Supabase project, and this environment's database is not a Supabase branch, "+
				"so the application's own key for that project is still sent to the real service in the apikey header.", r.Host)
	default:
		return ""
	}
}
