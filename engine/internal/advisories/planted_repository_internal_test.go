package advisories

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

// The lockfiles are those of the clone, also when git by itself takes the
// project's folder for a repository of its own.
func TestLockfiles_APlantedRepositoryNeitherRunsNorAnswers(t *testing.T) {
	ctx := context.Background()
	r := plantedrepo.New(t, map[string]string{"package-lock.json": "{}\n"})
	top, err := git(ctx, r.App, "rev-parse", "--show-toplevel")
	require.NoError(t, err)
	require.Equal(t, filepath.ToSlash(r.Top)+"\n", string(top))
	now, err := checkout(ctx, r.App)
	require.NoError(t, err)
	require.Contains(t, now.paths, "package-lock.json")
	then, err := commitTree(ctx, r.App, r.Commit)
	require.NoError(t, err)
	body, err := then.read("package-lock.json")
	require.NoError(t, err)
	require.Equal(t, "{}\n", string(body))
	r.NothingRan()

	_, err = git(ctx, t.TempDir(), "rev-parse", "HEAD")
	require.EqualError(t, err, "git rev-parse failed: fatal: not a git repository (or any of the parent directories): .git")
}
