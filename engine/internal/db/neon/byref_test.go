package neon_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/db/neon"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A removal goes by the id, so the answer about the id decides it. "Not found" alone does
// not say that a branch is gone: a project that the key does not reach answers the same.
func TestBranchByRefSaysWhatBecameOfTheBranch(t *testing.T) {
	ours := provider.Branch{EnvID: "env_one", ProviderRef: "br-one"}
	for name, c := range map[string]struct {
		change  func(*branchStore)
		want    provider.BranchState
		unknown bool
	}{
		"as it was made": {func(*branchStore) {}, provider.BranchState{There: true, Name: neon.PrefixEnv + "env-one"}, false},
		"renamed": {func(bs *branchStore) { bs.branches["br-one"] = storedBranch{name: "production", parent: "br-gold"} },
			provider.BranchState{There: true, Name: "production", Renamed: true}, false},
		"without a parent": {func(bs *branchStore) { bs.branches["br-one"] = storedBranch{name: neon.PrefixEnv + "env-one"} },
			provider.BranchState{There: true, Name: neon.PrefixEnv + "env-one", Main: true}, false},
		"gone":                      {func(bs *branchStore) { delete(bs.branches, "br-one") }, provider.BranchState{}, false},
		"a project without any":     {func(bs *branchStore) { clear(bs.branches) }, provider.BranchState{}, true},
		"gone, and the list is not": {func(bs *branchStore) { delete(bs.branches, "br-one"); bs.listStatus = http.StatusForbidden }, provider.BranchState{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			p, bs := newBranchStore(t)
			bs.branches["br-one"] = storedBranch{name: neon.PrefixEnv + "env-one", parent: "br-gold"}
			c.change(bs)
			got, err := p.BranchByRef(t.Context(), ours, "")
			if c.unknown {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			c.want.Account = "the project proj"
			require.Equal(t, c.want, got)
		})
	}
}
