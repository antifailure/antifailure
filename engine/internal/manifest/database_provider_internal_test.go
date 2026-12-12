package manifest

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// databaseProvider decides which provider a manifest's database is, and an
// absent section, or one with no provider named, counts as docker. The
// Supabase allow refusal leans on this answer, so it is pinned here directly.

func TestDatabaseProviderDefaultsToDocker(t *testing.T) {
	t.Parallel()

	require.Equal(t, schema.DBDocker, databaseProvider(nil), "a nil manifest")

	require.Equal(t, schema.DBDocker, databaseProvider(&schema.Manifest{}),
		"a manifest with no database section")

	require.Equal(t, schema.DBDocker, databaseProvider(&schema.Manifest{
		Database: &schema.Database{},
	}), "a database section with an empty provider")

	require.Equal(t, schema.DBSupabase, databaseProvider(&schema.Manifest{
		Database: &schema.Database{Provider: schema.DBSupabase},
	}), "a supabase database")

	require.Equal(t, schema.DBNeon, databaseProvider(&schema.Manifest{
		Database: &schema.Database{Provider: schema.DBNeon},
	}), "a neon database")
}

func TestWildcardSupabaseAllowIsRefusedWhenTheDatabaseSectionIsMissingOrEmpty(t *testing.T) {
	t.Parallel()

	allowAll := &schema.Egress{
		Rules: []schema.EgressRule{{Host: "*.supabase.co", Mode: schema.ModeAllow}},
	}

	supabaseProblems := func(t *testing.T, m *schema.Manifest) []Problem {
		t.Helper()
		v := &validator{}
		v.egress(m)
		var out []Problem
		for _, p := range v.problems {
			if p.Code == "egress_wildcard_platform_allow" {
				out = append(out, p)
			}
		}
		return out
	}

	t.Run("nil database section", func(t *testing.T) {
		t.Parallel()
		got := supabaseProblems(t, &schema.Manifest{Egress: allowAll})
		require.Len(t, got, 1)
		require.Equal(t, "egress_wildcard_platform_allow", got[0].Code)
	})

	t.Run("empty provider", func(t *testing.T) {
		t.Parallel()
		got := supabaseProblems(t, &schema.Manifest{
			Egress:   allowAll,
			Database: &schema.Database{},
		})
		require.Len(t, got, 1)
		require.Equal(t, "egress_wildcard_platform_allow", got[0].Code)
	})

	t.Run("supabase provider", func(t *testing.T) {
		t.Parallel()
		got := supabaseProblems(t, &schema.Manifest{
			Egress:   allowAll,
			Database: &schema.Database{Provider: schema.DBSupabase},
		})
		require.Empty(t, got)
	})
}
