package change_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const productionCall = `diff --git a/api/admin.ts b/api/admin.ts
index 9241cad..dfb2ff2 100644
--- a/api/admin.ts
+++ b/api/admin.ts
@@ -3,0 +4,3 @@ export function admin() {
+export async function backfill() {
+  return fetch("https://prodprodprodprodprod.supabase.co/rest/v1/profiles");
+}
`

// A change that adds a call to production's Supabase project, in a repository
// whose database is Supabase and whose manifest still carries the wildcard af
// init used to write. The analysis reported it as routed to allow, because it
// compiled the rules alone, while the sidecar refuses it.
func TestAnalyze_ACallToAnotherSupabaseProjectIsReportedAsRefused(t *testing.T) {
	files, truncated, err := change.ParseUnifiedDiff(strings.NewReader(productionCall))
	require.NoError(t, err)
	require.False(t, truncated)

	m := billingManifest()
	m.Database = &schema.Database{Provider: schema.DBSupabase, Project: "prodprodprodprodprod"}
	m.Egress.Rules = append(m.Egress.Rules, schema.EgressRule{Host: "*.supabase.co", Mode: schema.ModeAllow})

	egress := func(m *schema.Manifest) change.Fact {
		t.Helper()
		for _, f := range change.Analyze(change.Options{Manifest: m, Files: files}).Facts {
			if f.Surface == change.SurfaceEgress {
				return f
			}
		}
		t.Fatal("the added host was not noticed at all")
		return change.Fact{}
	}

	fact := egress(m)
	assert.Equal(t, "prodprodprodprodprod.supabase.co", fact.Subject)
	assert.Contains(t, fact.Evidence, "production")
	assert.Contains(t, fact.Evidence, "refused")
	assert.NotContains(t, fact.Evidence, "routes to mode allow")

	// With the database anywhere else the wildcard means what it says.
	m.Database.Provider = schema.DBDocker
	assert.Contains(t, egress(m).Evidence, "routes to mode allow")
}
