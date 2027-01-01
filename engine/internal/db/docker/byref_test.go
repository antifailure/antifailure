package docker

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Docker takes a name for an id. The next container of the same environment has the name of
// the one before it, and is another one.
func TestBranchByRefGoesByTheIDAlone(t *testing.T) {
	p := settleProvider(t, &settleDaemon{inspectGone: 1})
	got, err := p.BranchByRef(t.Context(), provider.Branch{ProviderRef: settleRef}, "")
	require.NoError(t, err)
	require.False(t, got.There, "the daemon answers with the container abc123, which only has the name")

	got, err = p.BranchByRef(t.Context(), provider.Branch{ProviderRef: settleRef}, "")
	require.NoError(t, err)
	require.False(t, got.There)

	p = settleProvider(t, &settleDaemon{inspectGone: -1, id: settleRef + "0123"})
	got, err = p.BranchByRef(t.Context(), provider.Branch{ProviderRef: settleRef}, "")
	require.NoError(t, err)
	require.True(t, got.There)
	require.Contains(t, got.Account, "Docker at ")

	require.NoError(t, p.cli.Close())
	broken := settleProvider(t, &settleDaemon{inspectGone: -1, broken: true})
	_, err = broken.BranchByRef(t.Context(), provider.Branch{ProviderRef: settleRef}, "")
	require.Error(t, err)
}
