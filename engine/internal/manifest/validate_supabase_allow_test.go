package manifest_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A wildcard allow under a platform's own domain is refused unless the
// environment's database is a branch of that platform. Nothing else confines
// such a rule, so the application's Supabase key, production's included, would
// reach the real service.

const supabaseAllowCode = "egress_wildcard_platform_allow"

const supabaseAllowMessage = `The rule for %q allows every Supabase project, and this environment's database is not a Supabase branch, so nothing confines it to one project: the application's own Supabase key, production's included, would be sent to the real service.`

const supabaseAllowHint = "Emulate the storage routes instead (mode: emulate, emulator: supabase-storage, paths: [/storage/v1]) and leave the other Supabase hosts to the default block, or name the exact project host you mean to allow, such as abcdefghijklmnopqrst.supabase.co."

// dbSection is the database section a manifest carries for a provider. An
// empty provider name means there is no database section at all.
func dbSection(provider string) string {
	switch provider {
	case "":
		return ""
	case "docker":
		return "database:\n  provider: docker\n"
	case "pgurl":
		return "database:\n  provider: pgurl\n  api_key_env: PG_URL\n"
	case "xata":
		return "database:\n  provider: xata\n  project: my-org/my-project\n  api_key_env: XATA_KEY\n"
	default:
		return "database:\n  provider: " + provider + "\n  project: shop\n  api_key_env: SYNTHETIC_KEY\n"
	}
}

// allowBody is a manifest with one egress rule, which is the shape every case
// below varies. extra is the rule's remaining lines, already indented.
func allowBody(provider, host, mode, extra string) string {
	return minimal + dbSection(provider) +
		"egress:\n  default: block\n  rules:\n    - host: '" + host + "'\n      mode: " + mode + "\n" + extra
}

// supabaseAllowRefusals is every problem with the supabase allow code in a
// manifest. Other problems are not this test's business, so they are ignored.
func supabaseAllowRefusals(t *testing.T, body string) []manifest.Problem {
	t.Helper()
	_, err := parse(t, body)
	if err == nil {
		return nil
	}
	var e *manifest.Errors
	require.ErrorAs(t, err, &e, "expected validation problems, got %v", err)
	var out []manifest.Problem
	for _, p := range e.Problems {
		if p.Code == supabaseAllowCode {
			out = append(out, p)
		}
	}
	return out
}

func TestParse_RefusesAWildcardSupabaseAllowWhenTheDatabaseIsNotSupabase(t *testing.T) {
	t.Parallel()
	// The database provider decides the refusal, and a missing section counts
	// as docker. Each provider is its own subtest so a regression names it.
	for _, provider := range []string{"", "docker", "neon", "pgurl", "dblab", "xata"} {
		name := provider
		if name == "" {
			name = "no-database-section"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := supabaseAllowRefusals(t, allowBody(provider, "*.supabase.co", "allow", ""))
			require.Len(t, got, 1, "provider %q", provider)
			require.Equal(t, supabaseAllowCode, got[0].Code)
			require.Equal(t, "egress.rules[0].host", got[0].Path)
			require.Equal(t, sprintfHost(supabaseAllowMessage, "*.supabase.co"), got[0].Message)
			require.Equal(t, supabaseAllowHint, got[0].Hint)
		})
	}
}

func TestParse_RefusesEveryWildcardUnderASupabaseDomain(t *testing.T) {
	t.Parallel()
	// The parser lowercases a host before the validator reads it, so the message
	// names the lowercase form.
	for host, named := range map[string]string{
		"*.supabase.in":         "*.supabase.in",
		"*.storage.supabase.co": "*.storage.supabase.co",
		"*.SUPABASE.co":         "*.supabase.co",
		"*.supabase.com":        "*.supabase.com",
	} {
		got := supabaseAllowRefusals(t, allowBody("docker", host, "allow", ""))
		require.Len(t, got, 1, host)
		require.Equal(t, sprintfHost(supabaseAllowMessage, named), got[0].Message, host)
	}
}

func TestParse_RefusedProblemStringCarriesTheCodeAfterThePath(t *testing.T) {
	t.Parallel()
	got := supabaseAllowRefusals(t, allowBody("neon", "*.supabase.co", "allow", ""))
	require.Len(t, got, 1)
	require.Contains(t, got[0].String(), "egress.rules[0].host ["+supabaseAllowCode+"]: The rule for ",
		"the code sits after the path, before the message")
}

func TestParse_AcceptsTheSameWildcardWhenTheDatabaseIsSupabase(t *testing.T) {
	t.Parallel()
	_, err := parse(t, allowBody("supabase", "*.supabase.co", "allow", ""))
	require.NoError(t, err)
}

func TestParse_AcceptsAWildcardSupabaseEmulateRule(t *testing.T) {
	t.Parallel()
	body := allowBody("docker", "*.supabase.co", "emulate",
		"      emulator: supabase-storage\n      paths:\n        - /storage/v1\n")
	_, err := parse(t, body)
	require.NoError(t, err)
}

func TestParse_AcceptsAnExactSupabaseHostForEveryProvider(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"docker", "neon", "pgurl", "dblab", "xata"} {
		_, err := parse(t, allowBody(provider, "abcdefghijklmnopqrst.supabase.co", "allow", ""))
		require.NoError(t, err, provider)
	}
}

func TestParse_DoesNotRefuseAHostThatOnlyLooksLikeSupabase(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"notsupabase.co", "*.notsupabase.co", "*.notsupabase.in", "*.example.com"} {
		require.Empty(t, supabaseAllowRefusals(t, allowBody("docker", host, "allow", "")), host)
	}
}

func TestParse_DoesNotRefuseOtherModesOnAWildcardSupabaseHost(t *testing.T) {
	t.Parallel()
	extras := map[schema.Mode]string{
		schema.ModeEmulate: "      emulator: supabase-storage\n",
		schema.ModeSandbox: "      credential: SYNTHETIC_KEY\n",
		schema.ModeMock:    "      fixtures: fixtures/supabase.json\n",
	}
	for _, mode := range otherModes(schema.ModeAllow) {
		if mode == schema.ModeSandbox {
			continue // refused like allow: it also leaves the environment, with the apikey header untouched
		}
		body := allowBody("docker", "*.supabase.co", string(mode), extras[mode])
		require.Empty(t, supabaseAllowRefusals(t, body), "mode %s", mode)
	}
}

func TestProblemString_LeavesAnUncodedProblemAsItWas(t *testing.T) {
	t.Parallel()
	p := manifest.Problem{Path: "egress.default", Message: "m.", Hint: "h."}
	require.Equal(t, "egress.default: m. h.", p.String())
}

// sprintfHost fills the host into the message, the way the validator does.
func sprintfHost(format, host string) string {
	return strings.Replace(format, "%q", `"`+host+`"`, 1)
}
