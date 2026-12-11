package supabase

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// pg_net's queue and responses carry request URLs, Authorization headers and
// bodies, and supabase_functions.hooks carries webhook payloads. Their rows must
// never reach a golden or an environment, and the way that is guaranteed is that
// their schemas are never copied: they exist on every branch already, owned by
// Supabase, and the copy leaves them out. The masking preset keeps none of them
// either (only the migration ledgers), so nothing relies on a rule.
func TestPgNetAndTheFunctionHooksAreNeverCopiedFromTheSource(t *testing.T) {
	require.Contains(t, managedSchemas, "net")
	require.Contains(t, managedSchemas, "supabase_functions")
	for _, carried := range carriedPlatformTables {
		require.NotContains(t, carried, "net.")
		require.NotContains(t, carried, "supabase_functions.")
	}
}
