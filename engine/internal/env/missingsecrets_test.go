package env_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// missingFixture builds an orchestrator whose only sources are the shell map
// and the generated file under root. The real local chain is not used, so the
// developer's keychain is never touched.
func missingFixture(t *testing.T, root string, m *schema.Manifest, shell map[string]string) *env.Orchestrator {
	t.Helper()
	chain := secrets.NewChain(
		&secrets.EnvSource{
			Label: "this shell's environment",
			Getenv: func(name string) (string, bool) {
				v, ok := shell[name]
				return v, ok
			},
		},
		secrets.NewDotEnvSource(secrets.GeneratedEnvPath(root)),
	)
	o, err := env.New(env.Options{
		Root:     root,
		Manifest: m,
		Branch:   "main",
		Clock:    clock.New(),
		Redactor: redact.New(),
		Getenv:   func(k string) string { return shell[k] },
		Secrets:  chain,
	})
	require.NoError(t, err)
	return o
}

func serviceNeeding(service string, vars ...schema.EnvVar) *schema.Manifest {
	return &schema.Manifest{
		Name:     "app",
		Services: []schema.Service{{Name: service, Env: vars}},
	}
}

func TestMissingSecrets_ARequiredNameFoundInTheChainIsNotMissing(t *testing.T) {
	t.Parallel()
	m := serviceNeeding("web", schema.EnvVar{Name: "SESSION_SECRET"})
	o := missingFixture(t, t.TempDir(), m, map[string]string{"SESSION_SECRET": "a-value"})

	missing, err := o.MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Empty(t, missing)
}

func TestMissingSecrets_AMissingRequiredNameIsReportedAsAService(t *testing.T) {
	t.Parallel()
	m := serviceNeeding("web", schema.EnvVar{Name: "WORKER_TOKEN"})
	o := missingFixture(t, t.TempDir(), m, nil)

	missing, err := o.MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Equal(t, []env.MissingSecret{
		{Name: "WORKER_TOKEN", Kind: "service", Service: "web"},
	}, missing)
}

func TestMissingSecrets_AnOptionalNameIsSkipped(t *testing.T) {
	t.Parallel()
	optional := false
	m := serviceNeeding("web", schema.EnvVar{Name: "EXTRA_TOKEN", Required: &optional})
	o := missingFixture(t, t.TempDir(), m, nil)

	missing, err := o.MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Empty(t, missing)
}

func TestMissingSecrets_ALiteralValueIsSkipped(t *testing.T) {
	t.Parallel()
	// A literal is in the repository, so it is never looked up and never missing.
	m := serviceNeeding("web", schema.EnvVar{Name: "PUBLIC_LABEL", Value: "shown in the header"})
	o := missingFixture(t, t.TempDir(), m, nil)

	missing, err := o.MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Empty(t, missing)
}

func TestMissingSecrets_ARenamedVariableIsLookedUpUnderItsFromName(t *testing.T) {
	t.Parallel()
	m := serviceNeeding("web", schema.EnvVar{Name: "DATABASE_URL", From: "STORED_DATABASE_URL"})

	missing, err := missingFixture(t, t.TempDir(), m, nil).MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Equal(t, []env.MissingSecret{
		{Name: "STORED_DATABASE_URL", Kind: "service", Service: "web"},
	}, missing)

	found, err := missingFixture(t, t.TempDir(), m,
		map[string]string{"STORED_DATABASE_URL": "a-value"}).MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Empty(t, found)
}

func TestMissingSecrets_ASandboxCredentialIsReportedAsSandbox(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{
		Name: "app",
		Egress: &schema.Egress{Rules: []schema.EgressRule{{
			Host: "api.example.test", Mode: schema.ModeSandbox, Credential: "EXAMPLE_API_KEY",
		}}},
	}
	missing, err := missingFixture(t, t.TempDir(), m, nil).MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Equal(t, []env.MissingSecret{{Name: "EXAMPLE_API_KEY", Kind: "sandbox"}}, missing)
}

func TestMissingSecrets_AMissingDatabaseKeyIsReportedAsDatabase(t *testing.T) {
	t.Parallel()
	cases := []struct {
		label string
		db    schema.Database
		want  string
	}{
		{"neon uses its conventional name", schema.Database{Provider: schema.DBNeon}, "NEON_API_KEY"},
		{"supabase uses its conventional name", schema.Database{Provider: schema.DBSupabase, Project: "abc"}, "SUPABASE_ACCESS_TOKEN"},
		{"an api_key_env overrides the default", schema.Database{Provider: schema.DBNeon, Project: "p", APIKeyEnv: "MY_NEON_KEY"}, "MY_NEON_KEY"},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			t.Parallel()
			m := &schema.Manifest{Name: "app", Database: &c.db}
			missing, err := missingFixture(t, t.TempDir(), m, nil).MissingSecrets(t.Context())
			require.NoError(t, err)
			require.Equal(t, []env.MissingSecret{{Name: c.want, Kind: "database"}}, missing)
		})
	}
}

func TestMissingSecrets_ASourceVariableIsReportedAndOptional(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{
		Name:     "app",
		Database: &schema.Database{SourceURLEnv: "PRODUCTION_DATABASE_URL"},
	}
	missing, err := missingFixture(t, t.TempDir(), m, nil).MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Equal(t, []env.MissingSecret{
		{Name: "PRODUCTION_DATABASE_URL", Kind: "source", Optional: true},
	}, missing)
}

func TestMissingSecrets_AValueThatIsOnlyWhiteSpaceIsMissing(t *testing.T) {
	t.Parallel()
	// The database and source paths refuse a blank value, so setup must not
	// report it as present.
	m := serviceNeeding("web", schema.EnvVar{Name: "SESSION_SECRET"})
	missing, err := missingFixture(t, t.TempDir(), m,
		map[string]string{"SESSION_SECRET": "   "}).MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Equal(t, []env.MissingSecret{{Name: "SESSION_SECRET", Kind: "service", Service: "web"}}, missing)
}

func TestMissingSecrets_AValueInGeneratedEnvResolves(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	m := serviceNeeding("web", schema.EnvVar{Name: "SESSION_SECRET"})
	require.NoError(t, secrets.WriteGenerated(root, "SESSION_SECRET", "generated-value"))

	missing, err := missingFixture(t, root, m, nil).MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Empty(t, missing, "a value af generated must count as present")
}

func TestMissingSecrets_OrderIsDatabaseThenSourceThenSandboxThenService(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{
		Name:     "app",
		Services: []schema.Service{{Name: "web", Env: []schema.EnvVar{{Name: "A_SESSION_SECRET"}, {Name: "A_CRON_SECRET"}}}},
		Database: &schema.Database{Provider: schema.DBNeon, SourceURLEnv: "PRODUCTION_DATABASE_URL"},
		Egress: &schema.Egress{Rules: []schema.EgressRule{{
			Host: "api.example.test", Mode: schema.ModeSandbox, Credential: "EXAMPLE_API_KEY",
		}}},
	}
	missing, err := missingFixture(t, t.TempDir(), m, nil).MissingSecrets(t.Context())
	require.NoError(t, err)

	kinds := make([]string, 0, len(missing))
	for _, s := range missing {
		kinds = append(kinds, s.Kind)
	}
	require.Equal(t, []string{"database", "source", "sandbox", "service", "service"}, kinds)
	require.Equal(t, "A_CRON_SECRET", missing[3].Name, "services sort by name within their kind")
	require.Equal(t, "A_SESSION_SECRET", missing[4].Name)
}

func TestMissingSecrets_ASameNameTwiceIsReportedOnce(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{
		Name: "app",
		Services: []schema.Service{
			{Name: "web", Env: []schema.EnvVar{{Name: "SHARED_SECRET"}}},
			{Name: "worker", Env: []schema.EnvVar{{Name: "SHARED_SECRET"}}},
		},
	}
	missing, err := missingFixture(t, t.TempDir(), m, nil).MissingSecrets(t.Context())
	require.NoError(t, err)
	require.Len(t, missing, 1)
}

// failingSource is a chain source whose lookup breaks, such as a keyring that
// will not open. The error must come back rather than read as "not set".
type failingSource struct{}

func (failingSource) Name() string { return "a locked keyring" }

func (failingSource) Available(context.Context) (bool, string) { return true, "" }

func (failingSource) Lookup(context.Context, string) (secrets.Value, bool, error) {
	return secrets.Value{}, false, errors.New("keyring is locked")
}

func TestMissingSecrets_ASourceThatCannotBeReadIsAnErrorNotMissing(t *testing.T) {
	t.Parallel()
	m := serviceNeeding("web", schema.EnvVar{Name: "SESSION_SECRET"})
	o, err := env.New(env.Options{
		Root:     t.TempDir(),
		Manifest: m,
		Branch:   "main",
		Clock:    clock.New(),
		Redactor: redact.New(),
		Getenv:   func(string) string { return "" },
		Secrets:  secrets.NewChain(failingSource{}),
	})
	require.NoError(t, err)

	missing, err := o.MissingSecrets(t.Context())
	require.Error(t, err)
	require.Nil(t, missing)
}
