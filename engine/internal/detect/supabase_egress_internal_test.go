package detect

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The two hosts the Supabase catalog entry produces, as the analyzer reports
// them. The catalog's own mode is allow, and mergeEgress is what decides what
// it becomes.
func supabaseCatalogFindings() []Finding {
	extra := map[string]string{"provider": "Supabase", "why": "catalog text"}
	return []Finding{
		{Kind: KindThirdParty, Subject: "*.supabase.co", Value: "allow", Extra: extra},
		{Kind: KindThirdParty, Subject: "*.supabase.in", Value: "allow", Extra: extra},
	}
}

// The draft's egress, written into a manifest the way af init writes it, and
// read back through the same parser af up uses.
func requireEgressValidates(t *testing.T, provider schema.DBProvider, e *schema.Egress) {
	t.Helper()
	var db string
	switch provider {
	case "":
		db = ""
	case schema.DBDocker:
		db = "database:\n  provider: docker\n"
	case schema.DBPgURL:
		db = "database:\n  provider: pgurl\n  api_key_env: PG_URL\n"
	case schema.DBXata:
		db = "database:\n  provider: xata\n  project: my-org/my-project\n  api_key_env: XATA_KEY\n"
	default:
		db = "database:\n  provider: " + string(provider) + "\n  project: shop\n  api_key_env: SYNTHETIC_KEY\n"
	}
	body := "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n" + db
	egress, err := yaml.Marshal(struct {
		Egress *schema.Egress `yaml:"egress"`
	}{e})
	require.NoError(t, err)
	_, err = manifest.Parse([]byte(body+string(egress)), "antifailure.yaml", "")
	require.NoError(t, err, "the drafted egress for provider %q is refused by the validator", provider)
}

// With any database that is not a Supabase branch, the catalog's allow never
// reaches the draft: the storage emulator is drafted for *.supabase.co, and
// the .in host is left to the default block. The draft validates.
func TestMergeEgress_SupabaseIsStorageEmulatedUnlessTheDatabaseIsASupabaseBranch(t *testing.T) {
	t.Parallel()
	for _, provider := range []schema.DBProvider{"", schema.DBDocker, schema.DBNeon, schema.DBPgURL, schema.DBDBLab, schema.DBXata} {
		provider := provider
		t.Run(string(provider), func(t *testing.T) {
			t.Parallel()
			e, _ := mergeEgress(supabaseCatalogFindings(), nil, provider)

			var supabase []schema.EgressRule
			for _, rule := range e.Rules {
				if rule.Host == "*.supabase.co" || rule.Host == "*.supabase.in" {
					supabase = append(supabase, rule)
				}
			}
			require.Len(t, supabase, 1, "only the storage rule may name a Supabase wildcard, got %+v", supabase)
			storage := supabase[0]
			require.Equal(t, "*.supabase.co", storage.Host)
			require.Equal(t, schema.ModeEmulate, storage.Mode)
			require.Equal(t, "supabase-storage", storage.Emulator)
			require.Equal(t, []string{"/storage/v1"}, storage.Paths)
			for _, rule := range e.Rules {
				if rule.Mode == schema.ModeAllow {
					require.NotContains(t, rule.Host, "supabase", "an allow for the platform was drafted: %+v", rule)
				}
			}
			requireEgressValidates(t, provider, e)
		})
	}
}

// On a Supabase branch the scope confines the environment to its own project,
// so no rule is drafted for the platform at all, as before.
func TestMergeEgress_SupabaseBranchDraftsNoPlatformRule(t *testing.T) {
	t.Parallel()
	scopes := policy.ManifestScopes(&schema.Manifest{Database: &schema.Database{
		Provider: schema.DBSupabase, Project: "abcdefghijklmnopqrst",
	}})
	require.NotEmpty(t, scopes)
	e, _ := mergeEgress(supabaseCatalogFindings(), scopes, schema.DBSupabase)
	for _, rule := range e.Rules {
		require.NotContains(t, rule.Host, "supabase", "a rule for the platform was drafted: %+v", rule)
	}
	requireEgressValidates(t, schema.DBSupabase, e)
}
