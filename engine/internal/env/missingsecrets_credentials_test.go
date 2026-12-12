package env

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
)

// TestDefaultCredentialsAreRefusedByPolicy iterates over every default
// credential variable the engine reads and asserts the check policy refuses
// each one. A provider added to providerKeyNames later must fail this test
// until the policy covers its default name.
func TestDefaultCredentialsAreRefusedByPolicy(t *testing.T) {
	names := make([]string, 0, len(providerKeyNames)+9)
	for _, name := range providerKeyNames {
		names = append(names, name)
	}
	names = append(names,
		"PRODUCTION_DATABASE_URL",
		"DATABASE_URL",
		"AF_PGURL_ADMIN_URL",
		"AF_NEON_API_KEY",
		"AF_XATA_API_KEY",
		"AF_SUPABASE_TOKEN",
		"GITHUB_TOKEN",
		"GH_TOKEN",
		"ANTHROPIC_API_KEY",
	)
	for _, name := range names {
		require.True(t, check.CredentialName(name),
			"%s is a default credential the engine reads and must be refused", name)
	}
}
