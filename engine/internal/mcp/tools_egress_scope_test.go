package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const mcpProdRef = "prodprodprodprodprod"

// The manifest af init used to write for an application on Supabase: the
// database is Supabase, and the SDK's rule allows every Supabase project.
func supabaseProject(provider schema.DBProvider) *Project {
	return &Project{Manifest: &schema.Manifest{
		Database: &schema.Database{Provider: provider, Project: mcpProdRef},
		Egress: &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
			{Host: "*.supabase.co", Mode: schema.ModeAllow},
		}},
	}}
}

func nothingObserved(context.Context, int) ([]local.Decision, bool, error) { return nil, false, nil }

func probeProduction(t *testing.T, p *Project) egressResult {
	t.Helper()
	raw, fault := inspectEgress(context.Background(), p, nothingObserved, map[string]any{"probe": []any{
		map[string]any{"method": "GET", "url": "https://" + mcpProdRef + ".supabase.co/rest/v1/profiles"},
		map[string]any{"method": "GET", "url": "https://siblingsiblingsiblin.supabase.co/"},
	}})
	require.Nil(t, fault)
	out, ok := raw.(egressResult)
	require.True(t, ok, "%T", raw)
	require.Len(t, out.Probes, 2)
	return out
}

// An agent asking this tool whether the environment can reach production's
// Supabase project was told yes, from the wildcard, while the sidecar it was
// asking about refuses the request. The tool and the sidecar now compile the
// same thing.
func TestInspectEgress_SaysWhatTheSidecarSaysAboutAnotherSupabaseProject(t *testing.T) {
	t.Parallel()
	p := supabaseProject(schema.DBSupabase)
	out := probeProduction(t, p)

	sidecar, err := policy.NewForManifest(p.Manifest)
	require.NoError(t, err)
	for _, probe := range out.Probes {
		require.False(t, probe.Allowed, "%s was reported as allowed", probe.Request)
		require.Equal(t, "block", probe.Mode)
		require.Empty(t, probe.Caution)
	}
	require.Contains(t, out.Probes[0].Reason, "production")
	require.Equal(t, sidecar.Evaluate(policy.Request{
		Host: mcpProdRef + ".supabase.co", TLS: true, Method: "GET", Path: "/rest/v1/profiles",
	}).Reason(), out.Probes[0].Reason)

	// The declared policy says so too, and does not print under the wildcard
	// that it reaches every host under the domain.
	require.Len(t, out.Policy.Scopes, 1)
	require.Contains(t, out.Policy.Scopes[0], "its own Supabase project")
	require.Len(t, out.Policy.Rules, 1)
	require.Empty(t, out.Policy.Rules[0].Caution)
}

// With any other database the same manifest means what it always meant, and
// the tool says what it always said.
func TestInspectEgress_AnotherDatabaseProviderIsUnchanged(t *testing.T) {
	t.Parallel()
	out := probeProduction(t, supabaseProject(schema.DBDocker))
	for _, probe := range out.Probes {
		require.True(t, probe.Allowed, probe.Request)
		require.Equal(t, "*.supabase.co", probe.Rule)
		require.Contains(t, probe.Caution, "names no host")
	}
	require.Empty(t, out.Policy.Scopes)
	require.Contains(t, out.Policy.Rules[0].Caution, "names no host")
}
