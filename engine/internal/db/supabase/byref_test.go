package supabase

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestBranchByRefAsksForTheBranchAndNotForItsName(t *testing.T) {
	p, bs := newBranchProvider(t, PrefixEnv+"env-one")
	ours := provider.Branch{EnvID: "env_one", ProviderRef: "id-a"}
	bs.branches["id-a"] = Branch{ID: "id-a", Name: "production", ProjectRef: "ref-id-a"}
	got, err := p.BranchByRef(t.Context(), ours, "")
	require.NoError(t, err)
	require.Equal(t, provider.BranchState{There: true, Account: "the project proj"}, got)

	delete(bs.branches, "id-a")
	got, err = p.BranchByRef(t.Context(), ours, "")
	require.NoError(t, err)
	require.False(t, got.There)

	// A project that this token does not reach does not say that the branch is gone.
	p.client.ProjectRef = "another"
	_, err = p.BranchByRef(t.Context(), ours, "")
	require.Error(t, err)
}
