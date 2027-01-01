package xata

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A removal goes by the id, so the answer about the id decides it. "Not found" alone does
// not say that a branch is gone: a project that the key does not reach answers the same.
func TestBranchByRefSaysWhatBecameOfTheBranch(t *testing.T) {
	for name, c := range map[string]struct {
		ref     string
		change  func(*unrecordedProject)
		want    provider.BranchState
		unknown bool
	}{
		"as it was made":            {"br-one", func(*unrecordedProject) {}, provider.BranchState{There: true, Name: PrefixEnv + "env-one"}, false},
		"renamed":                   {"br-one", func(up *unrecordedProject) { up.branches["br-one"] = "production" }, provider.BranchState{There: true, Name: "production", Renamed: true}, false},
		"the main one":              {"br-root", func(up *unrecordedProject) { up.branches["br-root"] = PrefixEnv + "env-one" }, provider.BranchState{There: true, Name: PrefixEnv + "env-one", Main: true}, false},
		"gone":                      {"br-one", func(up *unrecordedProject) { delete(up.branches, "br-one") }, provider.BranchState{}, false},
		"a project without any":     {"br-one", func(up *unrecordedProject) { clear(up.branches) }, provider.BranchState{}, true},
		"gone, and the list is not": {"br-one", func(up *unrecordedProject) { delete(up.branches, "br-one"); up.listCode = http.StatusForbidden }, provider.BranchState{}, true},
		"an answer without a name":  {"br-one", func(up *unrecordedProject) { up.branches["br-one"] = "" }, provider.BranchState{}, true},
		"the provider has a fault":  {"br-one", func(up *unrecordedProject) { up.statusCode = http.StatusForbidden }, provider.BranchState{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			p, up := newUnrecordedProject(t)
			up.named = true
			up.branches["br-one"] = PrefixEnv + "env-one"
			c.change(up)
			got, err := p.BranchByRef(t.Context(), provider.Branch{EnvID: "env_one", ProviderRef: c.ref}, "")
			if c.unknown {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			c.want.Account = "the project org/proj"
			require.Equal(t, c.want, got)
		})
	}
}
