package check

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

func TestGitHead_APlantedRepositoryDoesNotAnswer(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{"antifailure.yaml": "name: shop\n"})
	require.Equal(t, r.Commit, gitHead(r.App))
	r.NothingRan()
}
