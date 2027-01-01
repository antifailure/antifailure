package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestJourneyDownstreamScope(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{{Name: "mailer", DependsOn: []string{"orders"}}, {Name: "orders", DependsOn: []string{"gateway"}}},
		Checks:   []schema.Check{{Name: "other"}, {Name: "receipt", Service: "mailer"}, {Name: "checkout", Inputs: []string{"*.tfvars.json"}}},
	}
	for _, file := range []string{"edge.auto.tfvars.json", "edge.tf.json"} {
		require.Equal(t, change.SurfaceInfrastructure, change.SurfaceOf(file, nil))
	}
	p := &change.Profile{Facts: []change.Fact{{Path: "edge.auto.tfvars.json", Surface: change.SurfaceInfrastructure}, {Path: "api/main.go", Surface: change.SurfaceService, Subject: "gateway"}}}
	require.Equal(t, []string{"receipt", "checkout"}, affectedJourneys(p, m, ""))
	p.Facts = []change.Fact{{Path: "apps/shop/edge.auto.tfvars.json"}, {Path: "apps/other/receipt.yaml"}}
	require.Equal(t, []string{"checkout"}, affectedJourneys(p, m, "apps/shop/"))
	p.Truncated = true
	require.Empty(t, affectedJourneys(p, m, ""))
}

func TestJourneyDependenciesOfConsumers(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{
			{Name: "checkout", DependsOn: []string{"gateway", "inventory"}},
			{Name: "inventory", DependsOn: []string{"store"}},
			{Name: "billing", DependsOn: []string{"store"}},
		},
		Checks: []schema.Check{
			{Name: "unrelated", Service: "billing"},
			{Name: "records", Service: "store"},
			{Name: "receipt", Service: "checkout"},
		},
	}
	p := &change.Profile{Facts: []change.Fact{{Surface: change.SurfaceService, Subject: "gateway"}}}
	require.Equal(t, []string{"records", "receipt"}, affectedJourneys(p, m, ""))
}
