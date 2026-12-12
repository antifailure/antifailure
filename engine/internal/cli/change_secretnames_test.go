package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Every name the job export reads from the manifest must also be a name the
// checks may never receive. If it were not, a check could be handed a secret
// the job did not export, or the job could export one the checks are not
// refused.
func TestManifestSecrets_EveryNameIsAlsoASecretEnvName(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{
		Version: 1,
		Services: []schema.Service{{
			Name: "web", Port: 3000,
			Env: []schema.EnvVar{
				{Name: "PORT", Value: "8080"},
				{Name: "APP_DB_URL", From: "PRODUCTION_DATABASE_URL"},
				{Name: "SVC_SECRET", Sandbox: true},
				{Name: "SVC_ONLY_NAME"},
				{Name: "SANDBOX_LITERAL", Value: "x", Sandbox: true},
			},
		}},
		Database: &schema.Database{
			Provider: schema.DBNeon, SourceURLEnv: "SOURCE_URL_VAR", APIKeyEnv: "NEON_KEY_VAR",
		},
		Egress: &schema.Egress{Rules: []schema.EgressRule{{
			Host: "api.stripe.com", Mode: schema.ModeSandbox, Credential: "STRIPE_LIVE_X",
		}}},
		Auth: &schema.Auth{TokenEnv: "AUTH_TOKEN_VAR"},
	}
	secretNames := manifest.SecretEnvNames(m)
	exported := manifestSecrets(m)
	require.NotEmpty(t, exported)
	for _, name := range exported {
		require.Contains(t, secretNames, name)
	}
}
