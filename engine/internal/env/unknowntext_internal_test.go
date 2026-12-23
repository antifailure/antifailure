package env

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A golden masked by the old defaults holds text as production had it. The same
// rules must not give it the identity a golden has now.
func TestRulesHash_ChangesWithTheBuiltInDecisions(t *testing.T) {
	require.Equal(t, 2, masking.DefaultsVersion)
	for _, rules := range [][]masking.Rule{nil, {{Column: "email", Transform: "email"}}} {
		require.NotEqual(t, legacyRulesHash(rules), rulesHash(rules))
		require.Len(t, rulesHash(rules), 16)
	}
	// What a project with no masking.yaml recorded until now, as provenance.go
	// quotes it. If this moves, no old golden is recognised.
	require.Equal(t, "74234e98afe7498f", legacyRulesHash(nil))
	require.NotEqual(t, legacyRulesHash(nil), rulesHash(nil))
}

func TestGoldenFromOldDefaults_IsNamedAndNotUsed(t *testing.T) {
	o := &Orchestrator{opts: Options{Root: t.TempDir(), Manifest: &schema.Manifest{Name: "shop"}}}
	old, err := o.LegacyGoldenIdentity()
	require.NoError(t, err)
	now, err := o.GoldenIdentity()
	require.NoError(t, err)
	require.NotEqual(t, old, now)

	goldens := []provider.GoldenVersion{{ID: "gv_other", Verified: true, Provenance: "gp1-somebody"}, {ID: "gv_old", Verified: true, Provenance: old}}
	picked, _ := pickGolden(goldens, now)
	require.Empty(t, picked, "a golden that still holds the text is not branched")
	said := o.goldenFromOldDefaults(goldens)
	require.Contains(t, said, "gv_old")
	require.Contains(t, said, "af golden refresh")
	require.Empty(t, o.goldenFromOldDefaults(goldens[:1]), "another project's golden is not ours to talk about")
}

func TestMaskedByDefaultNote_NamesTheColumnsAndTheWayToKeepOne(t *testing.T) {
	require.Empty(t, maskedByDefaultNote(nil))
	note := maskedByDefaultNote([]string{"public.orders.status"})
	require.Contains(t, note, "public.orders.status")
	require.Contains(t, note, "af mask decide public.orders.status preserve --why")

	many := strings.Split(strings.Repeat("public.t.c,", 40), ",")[:40]
	note = maskedByDefaultNote(many)
	require.Contains(t, note, "28 more")
}
