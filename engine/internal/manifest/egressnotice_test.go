package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

var _ = schema.ModeAllow // ensure schema import is used

const exactSupabaseHost = "abcdefghijklmnopqrst.supabase.co"

func egressNoticeTextAllow(host string) string {
	return "Egress allows " + host + ", a Supabase project, and this environment's database is not a Supabase branch, " +
		"so the application's own key for that project is sent to the real service."
}

func egressNoticeTextSandbox(host string) string {
	return "Egress sends sandbox requests to " + host + ", a Supabase project, and this environment's database is not a Supabase branch, " +
		"so the application's own key for that project is still sent to the real service in the apikey header."
}

func TestEgressNotices_NamesAnExactSupabaseHostBesideANonSupabaseDatabase(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"", "docker", "neon", "pgurl"} {
		m := mustParse(t, allowBody(provider, exactSupabaseHost, "allow", ""))
		require.Equal(t, []string{egressNoticeTextAllow(exactSupabaseHost)}, manifest.EgressNotices(m), provider)
	}
}

func TestEgressNotices_SandboxModeProducesNoticeForExactSupabaseHost(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"", "docker", "neon", "pgurl"} {
		m := mustParse(t, allowBody(provider, exactSupabaseHost, "sandbox", "      credential: SYNTHETIC_KEY\n"))
		require.Equal(t, []string{egressNoticeTextSandbox(exactSupabaseHost)}, manifest.EgressNotices(m), provider)
	}
}

func TestEgressNotices_SilentWhenTheDatabaseIsSupabaseOrTheRuleIsNotAllowOrSandbox(t *testing.T) {
	t.Parallel()
	// Supabase database - no notice for allow
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("supabase", exactSupabaseHost, "allow", ""))),
		"a Supabase branch is confined by the scope, so there is nothing to say")
	// Supabase database - no notice for sandbox
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("supabase", exactSupabaseHost, "sandbox", "      credential: SYNTHETIC_KEY\n"))),
		"a Supabase branch is confined by the scope, so there is nothing to say")
	// Block mode - no notice
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", exactSupabaseHost, "block", ""))))
	// Emulate mode - no notice
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", exactSupabaseHost, "emulate", "      emulator: supabase-storage\n"))),
		"emulate does not reach the real service")
	// Mock mode - no notice
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", exactSupabaseHost, "mock", "      fixtures: fixtures/supabase.json\n"))),
		"mock does not reach the real service")
	// Capture mode - no notice
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", exactSupabaseHost, "capture", ""))),
		"capture does not reach the real service")
	// Non-Supabase host - no notice for allow
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", "example.com", "allow", ""))),
		"a host that is not a Supabase project gets no Supabase notice")
	// Non-Supabase host - no notice for sandbox
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", "example.com", "sandbox", "      credential: SYNTHETIC_KEY\n"))),
		"a host that is not a Supabase project gets no Supabase notice")
	// Shared Supabase domain - no notice for allow
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", "pooler.supabase.com", "allow", ""))),
		"a shared Supabase domain is not one project's")
	// Shared Supabase domain - no notice for sandbox
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", "pooler.supabase.com", "sandbox", "      credential: SYNTHETIC_KEY\n"))),
		"a shared Supabase domain is not one project's")
	require.Empty(t, manifest.EgressNotices(mustParse(t, minimal)), "no egress section")
	require.Empty(t, manifest.EgressNotices(nil))
}

func TestEgressNotices_OneSentenceForEachSuchRule(t *testing.T) {
	t.Parallel()
	body := minimal + dbSection("docker") +
		"egress:\n  default: block\n  rules:\n" +
		"    - host: abcdefghijklmnopqrst.supabase.co\n      mode: allow\n" +
		"    - host: zyxwvutsrqponmlkjihg.supabase.in\n      mode: allow\n"
	got := manifest.EgressNotices(mustParse(t, body))
	require.Equal(t, []string{
		egressNoticeTextAllow("abcdefghijklmnopqrst.supabase.co"),
		egressNoticeTextAllow("zyxwvutsrqponmlkjihg.supabase.in"),
	}, got)
}

func TestEgressNotices_MixedAllowAndSandboxRules(t *testing.T) {
	t.Parallel()
	body := minimal + dbSection("docker") +
		"egress:\n  default: block\n  rules:\n" +
		"    - host: abcdefghijklmnopqrst.supabase.co\n      mode: allow\n" +
		"    - host: zyxwvutsrqponmlkjihg.supabase.in\n      mode: sandbox\n      credential: SYNTHETIC_KEY\n"
	got := manifest.EgressNotices(mustParse(t, body))
	require.Equal(t, []string{
		egressNoticeTextAllow("abcdefghijklmnopqrst.supabase.co"),
		egressNoticeTextSandbox("zyxwvutsrqponmlkjihg.supabase.in"),
	}, got)
}
