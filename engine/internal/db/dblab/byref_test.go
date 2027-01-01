package dblab

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestBranchByRefGoesByTheClonesThatThereAre(t *testing.T) {
	p := testProvider(t, snapshotsHandler(nil, []Clone{{ID: "clone-one"}}))
	for ref, there := range map[string]bool{"clone-one": true, "clone-two": false} {
		got, err := p.BranchByRef(t.Context(), provider.Branch{EnvID: "env_one", ProviderRef: ref}, "")
		require.NoError(t, err)
		require.Equal(t, there, got.There)
		require.Contains(t, got.Account, "the Database Lab at 127.0.0.1:")
	}
	broken := testProvider(t, http.NotFoundHandler())
	_, err := broken.BranchByRef(t.Context(), provider.Branch{ProviderRef: "clone-one"}, "")
	require.Error(t, err, "an engine that finds nothing at all has a fault")
}
