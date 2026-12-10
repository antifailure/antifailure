package local

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The local runtime's half of the chain from the database provider to the
// sidecar. The scopes arrive on the specification and have to be in the file
// the sidecar reads, under the key it reads them from: a runtime that drops
// them starts a sidecar that enforces the manifest's rules and lets a wildcard
// for the platform reach production's project.
func TestTheSidecarConfigurationCarriesTheHostScopes(t *testing.T) {
	t.Parallel()
	scopes := []provider.HostScope{{
		Platform: "Supabase",
		Hosts:    []string{"ownownownownownownow.supabase.co"},
		Suffixes: []string{".supabase.co", ".supabase.in"},
		Origin:   []string{"prodprodprodprodprod.supabase.co"},
	}}
	cfg := proxyConfig(provider.EnvSpec{
		EnvID: "e1", Egress: &schema.Egress{Default: schema.ModeAllow}, HostScopes: scopes,
	}, "172.30.0.0/24", []string{"web"}, nil)
	require.Equal(t, scopes, cfg.HostScopes)

	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	var file map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &file))
	require.JSONEq(t, `[{
		"platform": "Supabase",
		"hosts": ["ownownownownownownow.supabase.co"],
		"suffixes": [".supabase.co", ".supabase.in"],
		"origin": ["prodprodprodprodprod.supabase.co"]
	}]`, string(file["host_scopes"]),
		"the sidecar reads host_scopes, and this is not what it would find there")

	// An environment with no scope writes no key at all, so the file every
	// other provider's sidecar reads is the file it read before.
	raw, err = json.Marshal(proxyConfig(provider.EnvSpec{EnvID: "e1"}, "172.30.0.0/24", nil, nil))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "host_scopes")
}

// A sidecar already running for this environment is reused only when its
// configuration is the one about to be written. The scopes are part of that
// configuration, so an environment whose branch was replaced gets a sidecar
// confined to the new project rather than the old one kept for being "the
// same".
func TestAChangedHostScopeChangesTheSidecarFingerprint(t *testing.T) {
	t.Parallel()
	compile := func(own string) string {
		raw, err := json.Marshal(proxyConfig(provider.EnvSpec{EnvID: "e1", HostScopes: []provider.HostScope{
			{Platform: "Supabase", Hosts: []string{own}, Suffixes: []string{".supabase.co"}},
		}}, "172.30.0.0/24", nil, nil))
		require.NoError(t, err)
		return configurationFingerprint(string(raw), "")
	}
	require.NotEqual(t, compile("ownownownownownownow.supabase.co"), compile("newnewnewnewnewnewne.supabase.co"))
}
