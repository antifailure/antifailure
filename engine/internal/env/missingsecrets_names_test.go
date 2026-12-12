package env

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The provider key names setup asks for must be the names the checks may never
// receive. The two maps are written separately, so this holds them together.
func TestProviderKeyNames_AreSecretEnvNamesWhenAPIKeyEnvIsOmitted(t *testing.T) {
	t.Parallel()
	for provider, want := range providerKeyNames {
		t.Run(string(provider), func(t *testing.T) {
			t.Parallel()
			m := &schema.Manifest{Version: 1, Database: &schema.Database{Provider: provider}}
			require.Contains(t, manifest.SecretEnvNames(m), want)
		})
	}
}
