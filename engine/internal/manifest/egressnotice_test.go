package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

const exactSupabaseHost = "abcdefghijklmnopqrst.supabase.co"

func egressNoticeText(host string) string {
	return "Egress allows " + host + ", a Supabase project, and this environment's database is not a Supabase branch, " +
		"so the application's own key for that project is sent to the real service."
}

func TestEgressNotices_NamesAnExactSupabaseHostBesideANonSupabaseDatabase(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"", "docker", "neon", "pgurl"} {
		m := mustParse(t, allowBody(provider, exactSupabaseHost, "allow", ""))
		require.Equal(t, []string{egressNoticeText(exactSupabaseHost)}, manifest.EgressNotices(m), provider)
	}
}

func TestEgressNotices_SilentWhenTheDatabaseIsSupabaseOrTheRuleIsNotAnAllow(t *testing.T) {
	t.Parallel()
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("supabase", exactSupabaseHost, "allow", ""))),
		"a Supabase branch is confined by the scope, so there is nothing to say")
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", exactSupabaseHost, "block", ""))))
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", "example.com", "allow", ""))),
		"a host that is not a Supabase project gets no Supabase notice")
	require.Empty(t, manifest.EgressNotices(mustParse(t, allowBody("docker", "pooler.supabase.com", "allow", ""))),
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
		egressNoticeText("abcdefghijklmnopqrst.supabase.co"),
		egressNoticeText("zyxwvutsrqponmlkjihg.supabase.in"),
	}, got)
}
