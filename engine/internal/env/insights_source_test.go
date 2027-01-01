package env

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestRehearsalSource(t *testing.T) {
	full := provenance{Project: "shop", Source: "SOURCE_URL", Postgres: 17}
	for _, tc := range []struct {
		name string
		p    provenance
		want bool
	}{
		{"full", full, true},
		{"seed", provenance{Seed: "seed"}, false},
		{"empty", provenance{}, false},
		{"mixed", provenance{Source: "SOURCE_URL", Seed: "seed"}, false},
		{"sample", provenance{Source: "SOURCE_URL", Subset: "sample"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := provider.GoldenVersion{Verified: true, Provenance: tc.p.digest()}
			require.Equal(t, tc.want, tc.p.fullSource(g))
		})
	}
	for _, g := range []provider.GoldenVersion{
		{Verified: true},
		{Provenance: full.digest()},
		{Verified: true, Provenance: provenance{Source: "OTHER_SOURCE"}.digest()},
	} {
		require.False(t, full.fullSource(g))
	}
}
