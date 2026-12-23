package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestTheOutboundCountKnowsWhenAnAppRan(t *testing.T) {
	t.Parallel()
	for surface, apart := range map[schema.Surface]bool{
		schema.SurfaceWeb: false, schema.SurfaceIOS: true, schema.SurfaceAndroid: true, schema.SurfaceDesktop: true,
	} {
		m := &schema.Manifest{Workflows: []schema.Workflow{{Name: "w", Surface: surface}}}
		sum := besideTheApp(summariseEgress([]local.Decision{{Host: "api.example.com"}}), m)
		require.NotNil(t, sum)
		require.Equal(t, apart, sum.AppApart, "surface %s", surface)
	}
}
