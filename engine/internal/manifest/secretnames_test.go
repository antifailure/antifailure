package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Each hosted provider reads its key from a fixed variable when api_key_env is
// left out, and that variable is a secret the manifest names by default.
func TestSecretEnvNames_OmittedAPIKeyEnvReturnsTheProvidersDefault(t *testing.T) {
	t.Parallel()
	cases := map[schema.DBProvider]string{
		schema.DBNeon:     "NEON_API_KEY",
		schema.DBXata:     "XATA_API_KEY",
		schema.DBSupabase: "SUPABASE_ACCESS_TOKEN",
		schema.DBDBLab:    "DBLAB_VERIFICATION_TOKEN",
		schema.DBPgURL:    "PGURL_ADMIN_URL",
	}
	for provider, want := range cases {
		t.Run(string(provider), func(t *testing.T) {
			t.Parallel()
			m := &schema.Manifest{Version: 1, Database: &schema.Database{Provider: provider}}
			require.Contains(t, manifest.SecretEnvNames(m), want)
		})
	}
}

// An explicit api_key_env is the variable the engine reads, so the provider's
// default is not a name the engine reads and is not returned.
func TestSecretEnvNames_ExplicitAPIKeyEnvReplacesTheDefault(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{Version: 1, Database: &schema.Database{
		Provider: schema.DBNeon, APIKeyEnv: "MY_NEON_KEY",
	}}
	names := manifest.SecretEnvNames(m)
	require.Contains(t, names, "MY_NEON_KEY")
	require.NotContains(t, names, "NEON_API_KEY")
}

func TestSecretEnvNames_EgressCredentialIsReturned(t *testing.T) {
	t.Parallel()
	m := mustParse(t, "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"+
		"egress:\n  rules:\n    - host: api.stripe.com\n      mode: sandbox\n      credential: STRIPE_LIVE_X\n")
	require.Contains(t, manifest.SecretEnvNames(m), "STRIPE_LIVE_X")
}

// The name matches no prefix or suffix in check.CredentialName, so the refusal
// can only come from the names the manifest itself declares as secrets.
func TestChecks_EnvRefusesAnEgressCredentialWhateverItsName(t *testing.T) {
	t.Parallel()
	body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" +
		"egress:\n  rules:\n    - host: api.example.com\n      mode: sandbox\n      credential: FOO_BAR_BAZ\n" +
		"checks:\n  - name: unit\n    command: go\n    env: [FOO_BAR_BAZ]\n"
	_, err := parse(t, body)
	ps := problems(t, err)
	require.True(t, hasProblem(ps, "checks[0].env[0]", "is one of the engine's own credentials"), messages(ps))
}

func TestSecretEnvNames_ServiceEnvWithoutAValueAndItsFromAreReturned(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{Version: 1, Services: []schema.Service{{
		Name: "web", Port: 3000,
		Env: []schema.EnvVar{
			{Name: "SVC_ONLY_NAME"},
			{Name: "PORT", Value: "8080"},
			{Name: "A_NAME", From: "B_SOURCE"},
		},
	}}}
	names := manifest.SecretEnvNames(m)
	require.Contains(t, names, "SVC_ONLY_NAME")
	require.Contains(t, names, "A_NAME")
	require.Contains(t, names, "B_SOURCE")
	require.NotContains(t, names, "PORT")
}

// The result is de-duplicated and sorted, so the same name from two places
// appears once.
func TestSecretEnvNames_IsDeduplicatedAndSorted(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{Version: 1,
		Database: &schema.Database{Provider: schema.DBNeon},
		Services: []schema.Service{{Name: "web", Port: 3000, Env: []schema.EnvVar{
			{Name: "NEON_API_KEY"}, {Name: "ZED_NAME"},
		}}},
	}
	names := manifest.SecretEnvNames(m)
	require.Equal(t, []string{"NEON_API_KEY", "ZED_NAME"}, names)
}

// What a manifest of another commit says does not depend on the files on this disk,
// on a folder to take its name from or on a fault that has nothing to do with names.
func TestReadSecretEnvNames_OnlyTheBytesCount(t *testing.T) {
	const body = "services:\n  - name: web\n    build:\n      dockerfile: no/such/Dockerfile\n    port: 99999999\n" +
		"database:\n  provider: neon\n  api_key_env: MY_KEY\n"
	_, err := manifest.Parse([]byte(body), "antifailure.yaml", t.TempDir())
	require.Error(t, err, "Parse refuses it")
	names, err := manifest.ReadSecretEnvNames([]byte(body), "antifailure.yaml")
	require.NoError(t, err)
	require.Contains(t, names, "MY_KEY")

	_, err = manifest.ReadSecretEnvNames([]byte("version: [unclosed\n"), "antifailure.yaml")
	require.Error(t, err)
	_, err = manifest.ReadSecretEnvNames([]byte("no_such_field: 1\n"), "antifailure.yaml")
	require.Error(t, err)
}
