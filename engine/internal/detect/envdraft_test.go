package detect_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/supabasenames"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// supabaseFixture is a Next.js application on Supabase, with the names a real
// Posthouse run needed by hand, and the third party and public names the draft
// must treat differently. Each name appears in .env.example, and the code reads
// the three that the draft must find in source.
func supabaseFixture() map[string]string {
	return map[string]string{
		"package.json": `{
  "name": "shop",
  "scripts": {"dev": "next dev", "build": "next build", "start": "next start"},
  "dependencies": {"next": "15.0.0", "react": "19.0.0", "stripe": "17.0.0",
                   "@supabase/supabase-js": "2.0.0", "resend": "4.0.0"}
}`,
		"pnpm-lock.yaml":       "lockfileVersion: '9.0'\n",
		"supabase/config.toml": "project_id = \"shop\"\n",
		"vercel.json":          `{"crons": [{"path": "/api/cron/sync", "schedule": "0 * * * *"}]}`,
		"app/page.tsx":         "export default function Page() { return null }",
		"lib/env.ts": "export const seal = process.env.TOKEN_SEAL_KEY;\n" +
			"export const worker = process.env.WORKER_TOKEN;\n" +
			"export const hook = process.env.STRIPE_WEBHOOK_SECRET;\n",
		".env.example": "NEXT_PUBLIC_SUPABASE_URL=\n" +
			"NEXT_PUBLIC_SUPABASE_PUBLISHABLE_KEY=\n" +
			"SUPABASE_SECRET_KEY=\n" +
			"CRON_SECRET=\n" +
			"TOKEN_SEAL_KEY=\n" +
			"WORKER_TOKEN=\n" +
			"STRIPE_WEBHOOK_SECRET=\n" +
			"STRIPE_SECRET_KEY=\n" +
			"ADMIN_EMAIL=\n" +
			"RESEND_API_KEY=\n" +
			"TIKTOK_CLIENT_SECRET=\n" +
			"ANTHROPIC_API_KEY=\n" +
			"WORKER_URL=\n" +
			"NEXT_PUBLIC_SITE_URL=\n" +
			"POSTGRES_HOST=\n" +
			"CUSTOM_STRIPE_SECRET=\n",
	}
}

// draftEntries returns the env block of the web service, by name.
func draftEntries(t *testing.T, m *schema.Manifest) map[string]schema.EnvVar {
	t.Helper()
	out := map[string]schema.EnvVar{}
	for _, s := range m.Services {
		if s.Kind != schema.ServiceWeb {
			continue
		}
		for _, e := range s.Env {
			out[e.Name] = e
		}
	}
	return out
}

func decisionsByName(decisions []detect.EnvDecision) map[string]detect.EnvDecision {
	out := map[string]detect.EnvDecision{}
	for _, d := range decisions {
		out[d.Name] = d
	}
	return out
}

// The table is the contract: every name in the fixture, and what the draft does
// with it. A change to any row is a change to what af init writes.
func TestEnvDraft_EveryNameInTheSupabaseFixtureIsClassifiedAsStated(t *testing.T) {
	t.Parallel()
	res := run(t, "shop", supabaseFixture())
	require.Equal(t, schema.DBSupabase, res.Draft.Database.Provider)

	entries := draftEntries(t, res.Draft)
	decisions := decisionsByName(res.Env)

	for _, want := range []struct {
		name, class string
		declared    bool
		required    bool
		sandbox     bool
	}{
		{"NEXT_PUBLIC_SUPABASE_URL", detect.EnvClassProvided, true, false, false},
		{"NEXT_PUBLIC_SUPABASE_PUBLISHABLE_KEY", detect.EnvClassProvided, true, false, false},
		{"SUPABASE_SECRET_KEY", detect.EnvClassProvided, true, false, false},
		{"CRON_SECRET", detect.EnvClassDerived, true, true, false},
		{"TOKEN_SEAL_KEY", detect.EnvClassGenerated, true, true, false},
		{"WORKER_TOKEN", detect.EnvClassGenerated, true, true, false},
		{"STRIPE_WEBHOOK_SECRET", detect.EnvClassDerived, true, true, false},
		{"STRIPE_SECRET_KEY", detect.EnvClassSandbox, true, true, true},
		{"ADMIN_EMAIL", detect.EnvClassValue, true, true, false},
		{"RESEND_API_KEY", detect.EnvClassUnset, false, false, false},
		{"TIKTOK_CLIENT_SECRET", detect.EnvClassUnset, false, false, false},
		{"ANTHROPIC_API_KEY", detect.EnvClassUnset, false, false, false},
		{"POSTGRES_HOST", detect.EnvClassUnset, false, false, false},
		{"NEXT_PUBLIC_SITE_URL", detect.EnvClassUnset, false, false, false},
		{"WORKER_URL", detect.EnvClassUnknown, false, false, false},
		{"CUSTOM_STRIPE_SECRET", detect.EnvClassUnknown, false, false, false},
	} {
		d, ok := decisions[want.name]
		require.True(t, ok, "no decision for %s", want.name)
		require.Equal(t, want.class, d.Class, "class of %s (why: %s)", want.name, d.Why)
		require.NotEmpty(t, d.Why, "%s has no reason", want.name)

		e, declared := entries[want.name]
		require.Equal(t, want.declared, declared, "%s declared in the draft", want.name)
		if declared {
			require.Equal(t, want.required, e.IsRequired(), "required flag of %s", want.name)
			require.Equal(t, want.sandbox, e.Sandbox, "sandbox flag of %s", want.name)
		}
	}
}

func TestEnvDraft_ThirdPartyCredentialsAreNeverDeclared(t *testing.T) {
	t.Parallel()
	res := run(t, "shop", supabaseFixture())
	entries := draftEntries(t, res.Draft)
	for _, name := range []string{"RESEND_API_KEY", "TIKTOK_CLIENT_SECRET", "ANTHROPIC_API_KEY", "CUSTOM_STRIPE_SECRET"} {
		_, declared := entries[name]
		require.False(t, declared, "%s is a third party credential and must not be declared at all", name)
	}
}

// The only literal the draft writes is the admin address, and it is the address
// of the admin persona, so that /admin works in the environment.
func TestEnvDraft_NoValueIsWrittenExceptTheAdminAddress(t *testing.T) {
	t.Parallel()
	res := run(t, "shop", supabaseFixture())
	var admin string
	for _, p := range res.Draft.Personas {
		if p.Role == "admin" {
			admin = p.Email
			break
		}
	}
	require.NotEmpty(t, admin, "the fixture drafts an admin persona")

	for _, s := range res.Draft.Services {
		for _, e := range s.Env {
			if e.Value != "" {
				require.Equal(t, "ADMIN_EMAIL", e.Name, "%s carries a literal value, and only the admin address may", e.Name)
				require.Equal(t, admin, e.Value)
			}
			if e.Sandbox {
				require.Empty(t, e.Value, "sandbox entry %s must never carry a value", e.Name)
			}
		}
	}
}

// S4: a name the engine supplies from the branch is never demanded, so
// production's value cannot be the fallback. This runs over every public name the
// Supabase lists name, whatever the fixture reads.
func TestEnvDraft_SupabaseNamesAreNeverRequired(t *testing.T) {
	t.Parallel()
	res := run(t, "shop", supabaseFixture())
	entries := draftEntries(t, res.Draft)
	for _, name := range supabasenames.ProvidedEnvNames() {
		e, declared := entries[name]
		if !declared {
			continue
		}
		require.False(t, e.IsRequired(), "%s is supplied by the branch and must be declared required: false", name)
		require.Empty(t, e.Value, "%s is supplied by the branch and must not carry a value", name)
	}
	for _, name := range supabasenames.BrowserPublicEnvNames() {
		if e, declared := entries[name]; declared {
			require.False(t, e.IsRequired(), "the public name %s must never be a required secret", name)
		}
	}
	for _, name := range supabasenames.RemovedEnvNames() {
		_, declared := entries[name]
		require.False(t, declared, "%s is removed by the provider and must not be declared", name)
	}
}

// Without a Supabase project the same names are not provided by anyone. They are
// unset, and the reason is the third party one, not the branch one.
func TestEnvDraft_PlainPostgresDoesNotTreatSupabaseNamesAsProvided(t *testing.T) {
	t.Parallel()
	files := supabaseFixture()
	delete(files, "supabase/config.toml")
	files["prisma/schema.prisma"] = "datasource db {\n  provider = \"postgresql\"\n  url = env(\"DATABASE_URL\")\n}\n"
	res := run(t, "shop", files)
	require.NotEqual(t, schema.DBSupabase, res.Draft.Database.Provider)

	entries := draftEntries(t, res.Draft)
	decisions := decisionsByName(res.Env)
	for _, name := range []string{"NEXT_PUBLIC_SUPABASE_URL", "SUPABASE_SECRET_KEY"} {
		d, ok := decisions[name]
		require.True(t, ok, "no decision for %s", name)
		require.Equal(t, detect.EnvClassUnset, d.Class, "%s is not provided without a Supabase branch", name)
		require.NotContains(t, d.Why, "branch", "%s must not be explained by a branch that does not exist", name)
		_, declared := entries[name]
		require.False(t, declared, "%s must not be declared without a Supabase branch", name)
	}
}

func TestEnvDraft_TheDraftValidates(t *testing.T) {
	t.Parallel()
	files := supabaseFixture()
	res := run(t, "shop", files)
	requireDraftValidates(t, res.Draft, files)
}

func TestEnvDraft_TwoRunsWriteByteIdenticalManifests(t *testing.T) {
	t.Parallel()
	a, err := yaml.Marshal(run(t, "shop", supabaseFixture()).Draft)
	require.NoError(t, err)
	b, err := yaml.Marshal(run(t, "shop", supabaseFixture()).Draft)
	require.NoError(t, err)
	require.Equal(t, string(a), string(b))
}

// With no web service there is nowhere to put an env block, so nothing is drafted
// and nothing is explained.
func TestEnvDraft_NoWebServiceDraftsNothing(t *testing.T) {
	t.Parallel()
	// A variable declared with no application around it: the finding exists,
	// and there is still no service to hold an env block.
	res := run(t, "worker", map[string]string{
		".env.example": "RESEND_API_KEY=\nTOKEN_SEAL_KEY=\n",
	})
	var found bool
	for _, f := range res.Findings {
		found = found || (f.Kind == detect.KindEnvVar && f.Subject == "RESEND_API_KEY")
	}
	require.True(t, found, "detection must find the variable, or the empty result proves nothing")
	for _, s := range res.Draft.Services {
		require.NotEqual(t, schema.ServiceWeb, s.Kind, "the fixture has no web service")
	}
	for _, s := range res.Draft.Services {
		require.Empty(t, s.Env, "%s must not carry an env block", s.Name)
	}
	require.Empty(t, res.Env)
}

// Every decision is kept. The report is the complete account of what the draft
// did, so a repository with hundreds of variables gets hundreds of decisions, and
// the summary, not the data, decides what to show.
func TestEnvDraft_EveryDecisionIsKept(t *testing.T) {
	t.Parallel()
	var example strings.Builder
	for i := 1; i <= 70; i++ {
		fmt.Fprintf(&example, "CONFIG_VALUE_%02d=\n", i)
	}
	res := run(t, "shop", map[string]string{
		"package.json": `{"name":"shop","dependencies":{"next":"15.0.0"}}`,
		"app/page.tsx": "export default function Page() { return null }",
		".env.example": example.String(),
	})
	require.Len(t, res.Env, 70)
	for _, d := range res.Env {
		require.Equal(t, detect.EnvClassUnknown, d.Class, "%s", d.Name)
		require.NotContains(t, d.Why, "more", "no decision is a count of others")
	}
	require.Len(t, draftEntries(t, res.Draft), 0, "unknown variables are not declared")
}

// E4 names a credential only when a vendor word leads the name and a credential
// word appears in it, or when the catalog names it exactly. Everything else that
// no rule explains is an unknown purpose, and nothing about it is declared.
func TestEnvDraft_VendorCredentialNeedsAVendorWordAndACredentialWord(t *testing.T) {
	t.Parallel()
	res := run(t, "shop", map[string]string{
		"package.json": `{"name":"shop","dependencies":{"next":"15.0.0"}}`,
		"app/page.tsx": "export default function Page() { return null }",
		".env.example": "API_VERSION=\nBASE=\nAZURE_AI_KEY=\nAZURE_AI_ENDPOINT=\nANTHROPIC_API_KEY=\n",
	})
	decisions := decisionsByName(res.Env)
	for _, name := range []string{"API_VERSION", "BASE"} {
		require.Equal(t, detect.EnvClassUnknown, decisions[name].Class, "%s has no vendor credential meaning", name)
	}
	for _, name := range []string{"AZURE_AI_KEY", "AZURE_AI_ENDPOINT", "ANTHROPIC_API_KEY"} {
		require.Equal(t, detect.EnvClassUnset, decisions[name].Class, "%s is a vendor credential", name)
		require.Contains(t, decisions[name].Why, "credential", "%s says why it is left unset", name)
	}
	require.Empty(t, draftEntries(t, res.Draft), "nothing a third party issues is declared")
}

// A catalog credential's reason is a sentence a person would say: calls to
// Resend are captured into the inbox and calls to Anthropic are answered by the
// mock, rather than "are capture" and "are mock".
func TestEnvDraft_TheReasonACredentialIsUnsetSaysWhatHappensToItsCalls(t *testing.T) {
	t.Parallel()
	decisions := decisionsByName(run(t, "shop", supabaseFixture()).Env)
	require.Equal(t,
		"Resend credential: environment calls to it are captured into the inbox, so the application gets no key",
		decisions["RESEND_API_KEY"].Why)
	require.Equal(t,
		"Anthropic credential: environment calls to it are answered from a mock, so the application gets no key",
		decisions["ANTHROPIC_API_KEY"].Why)
}
