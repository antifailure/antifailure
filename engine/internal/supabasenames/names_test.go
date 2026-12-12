package supabasenames_test

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/supabasenames"
)

func TestProvidedNamesAreSortedUniqueAndNeverRemoved(t *testing.T) {
	provided := supabasenames.ProvidedEnvNames()
	require.True(t, sort.StringsAreSorted(provided))
	seen := map[string]bool{}
	for _, name := range provided {
		require.False(t, seen[name], "%s is listed twice", name)
		seen[name] = true
	}
	for _, name := range supabasenames.RemovedEnvNames() {
		require.False(t, seen[name], "%s is removed and must not also be provided", name)
	}
	require.Contains(t, provided, "NEXT_PUBLIC_SUPABASE_URL")
	require.Contains(t, provided, "SUPABASE_SECRET_KEY")
}

func TestBrowserPublicNamesCarryAPublicPrefix(t *testing.T) {
	public := supabasenames.BrowserPublicEnvNames()
	require.NotEmpty(t, public)
	for _, name := range public {
		ok := false
		for _, prefix := range []string{"NEXT_PUBLIC_", "VITE_", "PUBLIC_", "EXPO_PUBLIC_"} {
			ok = ok || strings.HasPrefix(name, prefix)
		}
		require.True(t, ok, "%s is not a browser public name", name)
	}
}
