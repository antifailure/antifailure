package detect

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

func TestAskGitForRemotes_APlantedRepositoryDoesNotAnswer(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{"antifailure.yaml": "name: shop\n"})
	addresses, known := askGitForRemotes(r.App)
	require.True(t, known)
	require.Len(t, addresses, 1)
	require.NotContains(t, addresses[0], "planted/planted")
	r.NothingRan()
}
