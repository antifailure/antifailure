package credentials

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

func TestTracked_APlantedRepositoryDoesNotAnswer(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{"antifailure.yaml": "name: shop\n"})
	top, files, err := tracked(context.Background(), r.App)
	require.NoError(t, err)
	require.Equal(t, filepath.ToSlash(r.Top), top)
	require.Contains(t, files, "app/antifailure.yaml")
	r.NothingRan()
}
