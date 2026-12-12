package manifest_test

import (
	"testing"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/stretchr/testify/require"
)

func TestParse_RefusesWildcardSupabaseAllowWithDockerDatabase(t *testing.T) {
	t.Parallel()
	// Patterns that should be refused with egress_wildcard_platform_allow when database is docker
	wildcardPatterns := []string{
		"*.supabase.co",
		"*.supabase.co:443",
		"*.SUPABASE.CO",
		"*.SUPABASE.CO:443",
		"db.*.supabase.co",
		"db.*.supabase.co:5432",
		"*.db.supabase.co",
		"*.db.supabase.co:443",
		"*.storage.supabase.co",
		"*.storage.supabase.co:443",
		"*.supabase.in",
		"*.supabase.in:443",
		"*.supabase.com",
		"*.supabase.com:443",
	}

	for _, pattern := range wildcardPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			got := supabaseAllowRefusals(t, allowBody("docker", pattern, "allow", ""))
			require.Len(t, got, 1, "pattern %q should be refused", pattern)
			require.Equal(t, supabaseAllowCode, got[0].Code, "pattern %q", pattern)
			require.Equal(t, "egress.rules[0].host", got[0].Path, "pattern %q", pattern)
		})
	}
}

func TestParse_RefusesWildcardSupabaseAllowWithNeonDatabase(t *testing.T) {
	t.Parallel()
	wildcardPatterns := []string{
		"*.supabase.co",
		"*.supabase.co:443",
		"*.SUPABASE.CO",
		"db.*.supabase.co",
		"*.db.supabase.co",
		"*.storage.supabase.co",
		"*.supabase.in",
		"*.supabase.com",
	}

	for _, pattern := range wildcardPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			got := supabaseAllowRefusals(t, allowBody("neon", pattern, "allow", ""))
			require.Len(t, got, 1, "pattern %q should be refused", pattern)
			require.Equal(t, supabaseAllowCode, got[0].Code, "pattern %q", pattern)
		})
	}
}

func TestParse_RefusesWildcardSupabaseAllowWithNoDatabaseSection(t *testing.T) {
	t.Parallel()
	wildcardPatterns := []string{
		"*.supabase.co",
		"*.supabase.co:443",
		"*.SUPABASE.CO",
		"db.*.supabase.co",
		"*.db.supabase.co",
		"*.storage.supabase.co",
		"*.supabase.in",
		"*.supabase.com",
	}

	for _, pattern := range wildcardPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			got := supabaseAllowRefusals(t, allowBody("", pattern, "allow", ""))
			require.Len(t, got, 1, "pattern %q should be refused", pattern)
			require.Equal(t, supabaseAllowCode, got[0].Code, "pattern %q", pattern)
		})
	}
}

func TestParse_AcceptsWildcardSupabaseAllowWhenDatabaseIsSupabase(t *testing.T) {
	t.Parallel()
	wildcardPatterns := []string{
		"*.supabase.co",
		"*.supabase.co:443",
		"*.SUPABASE.CO",
		"db.*.supabase.co",
		"db.*.supabase.co:5432",
		"*.db.supabase.co",
		"*.storage.supabase.co",
		"*.supabase.in",
		"*.supabase.com",
	}

	for _, pattern := range wildcardPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			_, err := parse(t, allowBody("supabase", pattern, "allow", ""))
			require.NoError(t, err, "pattern %q should be accepted with supabase database", pattern)
		})
	}
}

func TestParse_AcceptsExactSupabaseHostAndProducesNotice(t *testing.T) {
	t.Parallel()
	// With docker database, exact host should be accepted but produce a notice
	m := mustParse(t, allowBody("docker", "ref.supabase.co:443", "allow", ""))
	notices := manifest.EgressNotices(m)
	require.Len(t, notices, 1)
	require.Contains(t, notices[0], "ref.supabase.co:443")
	require.Contains(t, notices[0], "Supabase project")
	require.Contains(t, notices[0], "not a Supabase branch")

	// With supabase database, no notice
	m = mustParse(t, allowBody("supabase", "ref.supabase.co:443", "allow", ""))
	notices = manifest.EgressNotices(m)
	require.Empty(t, notices)

	// Case insensitive
	m = mustParse(t, allowBody("docker", "REF.Supabase.CO", "allow", ""))
	notices = manifest.EgressNotices(m)
	require.Len(t, notices, 1)
	require.Contains(t, notices[0], "ref.supabase.co")
}

func TestParse_RefusesBareWildcardAllow(t *testing.T) {
	t.Parallel()
	// Bare * allow should be refused (by some problem code)
	body := minimal + dbSection("docker") +
		"egress:\n  default: block\n  rules:\n    - host: '*'\n      mode: allow\n"
	_, err := parse(t, body)
	require.Error(t, err, "bare * allow should be refused")
	probs := problems(t, err)
	require.Greater(t, len(probs), 0)
}

func TestParse_RefusesWildcardAllowWithPort(t *testing.T) {
	t.Parallel()
	// *:443 allow should be refused
	body := minimal + dbSection("docker") +
		"egress:\n  default: block\n  rules:\n    - host: '*:443'\n      mode: allow\n"
	_, err := parse(t, body)
	require.Error(t, err, "*:443 allow should be refused")
}

func TestParse_RefusesPaddedWildcardAllow(t *testing.T) {
	t.Parallel()
	// " * " padded allow should be refused
	body := minimal + dbSection("docker") +
		"egress:\n  default: block\n  rules:\n    - host: ' * '\n      mode: allow\n"
	_, err := parse(t, body)
	require.Error(t, err, "padded * allow should be refused")
}

func TestParse_RefusesStarDotOnly(t *testing.T) {
	t.Parallel()
	// *. should be refused (compile error)
	body := minimal + dbSection("docker") +
		"egress:\n  default: block\n  rules:\n    - host: '*.'\n      mode: allow\n"
	_, err := parse(t, body)
	require.Error(t, err, "*. should be refused")
}

func TestParse_RefusesEgressDefaultAllow(t *testing.T) {
	t.Parallel()
	// egress default: allow should be refused
	body := minimal + dbSection("docker") +
		"egress:\n  default: allow\n  rules: []\n"
	_, err := parse(t, body)
	require.Error(t, err, "egress default allow should be refused")
	probs := problems(t, err)
	require.Contains(t, probs[0].Message, "default egress mode is allow")
}

func TestParse_IPRuleDoesNotTriggerWildcardPlatformAllow(t *testing.T) {
	t.Parallel()
	// IP rules should not trigger egress_wildcard_platform_allow
	ipPatterns := []string{
		"10.0.0.1",
		"10.0.0.1:443",
		"192.168.1.1",
		"10.0.0.0/8",
		"10.0.0.0/8:443",
	}

	for _, pattern := range ipPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			got := supabaseAllowRefusals(t, allowBody("docker", pattern, "allow", ""))
			require.Empty(t, got, "IP pattern %q should not trigger egress_wildcard_platform_allow", pattern)
		})
	}
}

func TestParse_CIDRNotationDoesNotTriggerWildcardPlatformAllow(t *testing.T) {
	t.Parallel()
	// CIDR notation is treated as exact host string by compile, not a name under Supabase
	body := minimal + dbSection("docker") +
		"egress:\n  default: block\n  rules:\n    - host: '10.0.0.0/8'\n      mode: allow\n"
	_, err := parse(t, body)
	require.Error(t, err, "CIDR notation should be refused by validHostPattern")
	probs := problems(t, err)
	// Should not have egress_wildcard_platform_allow
	for _, p := range probs {
		require.NotEqual(t, supabaseAllowCode, p.Code, "CIDR should not trigger wildcard platform allow code")
	}
}

func TestParse_InvalidHostPatternsRefusedBySomeProblem(t *testing.T) {
	t.Parallel()
	// Patterns that validHostPattern itself refuses (trailing dot, padding)
	// should be refused by some problem (not necessarily egress_wildcard_platform_allow)
	invalidPatterns := []string{
		"*.supabase.co.",  // trailing dot
		"  *.supabase.co", // leading padding
		"*.supabase.co  ", // trailing padding
		"*.",              // star dot only
	}

	for _, pattern := range invalidPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			body := allowBody("docker", pattern, "allow", "")
			_, err := parse(t, body)
			require.Error(t, err, "invalid pattern %q should be refused", pattern)
		})
	}
}

func TestParse_ExactSupabaseHostWithNeonDatabaseProducesNotice(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"docker", "neon", "pgurl", "xata"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			m := mustParse(t, allowBody(provider, "ref.supabase.co:443", "allow", ""))
			notices := manifest.EgressNotices(m)
			require.Len(t, notices, 1, "provider %s", provider)
			require.Contains(t, notices[0], "ref.supabase.co:443")
		})
	}
}

func TestParse_WildcardWithPortOnComDoesNotTriggerSupabaseCode(t *testing.T) {
	t.Parallel()
	// *.example.com:443 is not under a Supabase domain, so should not trigger the code
	got := supabaseAllowRefusals(t, allowBody("docker", "*.example.com:443", "allow", ""))
	require.Empty(t, got, "*.example.com:443 should not trigger supabase wildcard code")
}

// Sandbox mode tests for wildcard Supabase hosts
func TestParse_RefusesWildcardSupabaseSandboxWithDockerDatabase(t *testing.T) {
	t.Parallel()
	wildcardPatterns := []string{
		"*.supabase.co",
		"*.supabase.co:443",
		"*.SUPABASE.CO",
		"*.SUPABASE.CO:443",
		"db.*.supabase.co",
		"db.*.supabase.co:5432",
		"*.db.supabase.co",
		"*.db.supabase.co:443",
		"*.storage.supabase.co",
		"*.storage.supabase.co:443",
		"*.supabase.in",
		"*.supabase.in:443",
		"*.supabase.com",
		"*.supabase.com:443",
	}

	for _, pattern := range wildcardPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			body := allowBody("docker", pattern, "sandbox", "      credential: SYNTHETIC_KEY\n")
			got := supabaseAllowRefusals(t, body)
			require.Len(t, got, 1, "pattern %q should be refused for sandbox", pattern)
			require.Equal(t, supabaseAllowCode, got[0].Code, "pattern %q", pattern)
			require.Equal(t, "egress.rules[0].host", got[0].Path, "pattern %q", pattern)
			// Verify the message mentions "sandbox"
			require.Contains(t, got[0].Message, "sandbox", "pattern %q", pattern)
		})
	}
}

func TestParse_RefusesWildcardSupabaseSandboxWithNeonDatabase(t *testing.T) {
	t.Parallel()
	wildcardPatterns := []string{
		"*.supabase.co",
		"*.supabase.co:443",
		"*.SUPABASE.CO",
		"db.*.supabase.co",
		"*.db.supabase.co",
		"*.storage.supabase.co",
		"*.supabase.in",
		"*.supabase.com",
	}

	for _, pattern := range wildcardPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			body := allowBody("neon", pattern, "sandbox", "      credential: SYNTHETIC_KEY\n")
			got := supabaseAllowRefusals(t, body)
			require.Len(t, got, 1, "pattern %q should be refused for sandbox", pattern)
			require.Equal(t, supabaseAllowCode, got[0].Code, "pattern %q", pattern)
			require.Contains(t, got[0].Message, "sandbox", "pattern %q", pattern)
		})
	}
}

func TestParse_RefusesWildcardSupabaseSandboxWithNoDatabaseSection(t *testing.T) {
	t.Parallel()
	wildcardPatterns := []string{
		"*.supabase.co",
		"*.supabase.co:443",
		"*.SUPABASE.CO",
		"db.*.supabase.co",
		"*.db.supabase.co",
		"*.storage.supabase.co",
		"*.supabase.in",
		"*.supabase.com",
	}

	for _, pattern := range wildcardPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			body := allowBody("", pattern, "sandbox", "      credential: SYNTHETIC_KEY\n")
			got := supabaseAllowRefusals(t, body)
			require.Len(t, got, 1, "pattern %q should be refused for sandbox", pattern)
			require.Equal(t, supabaseAllowCode, got[0].Code, "pattern %q", pattern)
			require.Contains(t, got[0].Message, "sandbox", "pattern %q", pattern)
		})
	}
}

func TestParse_AcceptsWildcardSupabaseSandboxWhenDatabaseIsSupabase(t *testing.T) {
	t.Parallel()
	// db.*.supabase.co:5432 is excluded because port 5432 is PostgreSQL and
	// sandbox mode cannot read inside PostgreSQL to replace the credential.
	wildcardPatterns := []string{
		"*.supabase.co",
		"*.supabase.co:443",
		"*.SUPABASE.CO",
		"db.*.supabase.co",
		"*.db.supabase.co",
		"*.storage.supabase.co",
		"*.supabase.in",
		"*.supabase.com",
	}

	for _, pattern := range wildcardPatterns {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			body := allowBody("supabase", pattern, "sandbox", "      credential: SYNTHETIC_KEY\n")
			_, err := parse(t, body)
			require.NoError(t, err, "pattern %q should be accepted with supabase database for sandbox", pattern)
		})
	}
}

func TestParse_AcceptsExactSupabaseHostSandboxAndProducesNotice(t *testing.T) {
	t.Parallel()
	// With docker database, exact host should be accepted but produce a sandbox notice
	m := mustParse(t, allowBody("docker", "ref.supabase.co:443", "sandbox", "      credential: SYNTHETIC_KEY\n"))
	notices := manifest.EgressNotices(m)
	require.Len(t, notices, 1)
	require.Contains(t, notices[0], "ref.supabase.co:443")
	require.Contains(t, notices[0], "Supabase project")
	require.Contains(t, notices[0], "not a Supabase branch")
	require.Contains(t, notices[0], "apikey header")

	// With supabase database, no notice
	m = mustParse(t, allowBody("supabase", "ref.supabase.co:443", "sandbox", "      credential: SYNTHETIC_KEY\n"))
	notices = manifest.EgressNotices(m)
	require.Empty(t, notices)

	// Case insensitive
	m = mustParse(t, allowBody("docker", "REF.Supabase.CO", "sandbox", "      credential: SYNTHETIC_KEY\n"))
	notices = manifest.EgressNotices(m)
	require.Len(t, notices, 1)
	require.Contains(t, notices[0], "ref.supabase.co")
	require.Contains(t, notices[0], "apikey header")
}

func TestParse_OtherModesOnWildcardSupabaseAreNotRefusedByWildcardCode(t *testing.T) {
	t.Parallel()
	// Other modes on wildcard Supabase hosts should NOT be refused by egress_wildcard_platform_allow
	// (they may be refused for other reasons like missing emulator/credential/fixtures)
	// sandbox is now refused by this code, so it's not in this list.
	otherModes := map[schema.Mode]string{
		schema.ModeEmulate: "      emulator: supabase-storage\n",
		schema.ModeMock:    "      fixtures: fixtures/supabase.json\n",
		schema.ModeCapture: "",
		schema.ModeBlock:   "",
	}

	for mode, extra := range otherModes {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			body := allowBody("docker", "*.supabase.co", string(mode), extra)
			got := supabaseAllowRefusals(t, body)
			require.Empty(t, got, "mode %s should not trigger egress_wildcard_platform_allow", mode)
		})
	}
}

func TestParse_SandboxWithoutCredentialIsRefusedForMissingCredentialAndWildcard(t *testing.T) {
	t.Parallel()
	// A sandbox rule without a credential is refused for BOTH missing credential
	// AND the wildcard platform allow code (since sandbox also sends to real host)
	body := allowBody("docker", "*.supabase.co", "sandbox", "")
	_, err := parse(t, body)
	require.Error(t, err)
	probs := problems(t, err)
	// Should have both problems
	foundCredentialProblem := false
	foundWildcardProblem := false
	for _, p := range probs {
		if p.Code == supabaseAllowCode {
			foundWildcardProblem = true
		}
		if p.Path == "egress.rules[0].credential" {
			foundCredentialProblem = true
		}
	}
	require.True(t, foundCredentialProblem, "expected credential problem for sandbox without credential")
	require.True(t, foundWildcardProblem, "expected wildcard platform allow problem for sandbox without credential")
}
