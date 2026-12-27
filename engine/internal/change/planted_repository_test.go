package change_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

func TestReading_APlantedRepositoryNeitherRunsNorAnswers(t *testing.T) {
	ctx := context.Background()
	r := plantedrepo.New(t, map[string]string{"antifailure.yaml": "name: shop\n"})
	base, err := change.ResolveBase(ctx, r.App, nil)
	require.NoError(t, err)
	require.Equal(t, "refs/remotes/origin/HEAD", base)
	// None of the usual names, so the error lists the branches of the clone.
	plantedrepo.Git(t, r.Top, "branch", "develop", "HEAD^")
	plantedrepo.Git(t, r.Top, "branch", "-m", "main", "feature")
	plantedrepo.Git(t, r.Top, "remote", "rename", "origin", "elsewhere")
	_, err = change.ResolveBase(ctx, r.App, nil)
	require.ErrorContains(t, err, "develop")
	// Without a branch checked out, the one at this commit is the change itself.
	plantedrepo.Git(t, r.Top, "checkout", "-q", "--detach")
	_, err = change.ResolveBase(ctx, r.App, nil)
	require.ErrorContains(t, err, "develop")
	require.NotContains(t, err.Error(), "feature")
	plantedrepo.Git(t, r.Top, "remote", "rename", "elsewhere", "origin")
	plantedrepo.Git(t, r.Top, "remote", "set-head", "origin", "main")

	before, err := change.Fingerprint(ctx, r.App)
	require.NoError(t, err)
	plantedrepo.Write(t, r.Top+"/README.md", "new\n")
	after, err := change.Fingerprint(ctx, r.App)
	require.NoError(t, err)
	require.NotEqual(t, before, after, "a change outside the planted folder is seen")
	files, _, err := change.FromWorkingTree(ctx, r.App, base)
	require.NoError(t, err)
	require.Len(t, files, 1)
	files, _, err = change.FromGit(ctx, change.GitOptions{Dir: r.App, Base: "HEAD^"})
	require.NoError(t, err)
	require.NotEmpty(t, files)
	body, ok, err := change.FileAtRef(ctx, r.App, "HEAD", "app/antifailure.yaml")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "name: shop\n", body)
	body, ok, err = change.FileOnDisk(ctx, r.App, "README.md")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "new\n", body)
	read, err := change.RepoReader(ctx, change.Source{Root: r.App, Base: "HEAD^", Head: "HEAD"})
	require.NoError(t, err)
	body, ok, err = read("app/antifailure.yaml", true)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "name: shop\n", body)
	r.NothingRan()
}

// With no repository around it, the planted folder is not one, and the error is
// the one that says so.
func TestResolveBase_APlantedRepositoryAloneIsNone(t *testing.T) {
	dir := t.TempDir()
	plantedrepo.Git(t, dir, "init", "-q", "--bare", dir)
	_, err := change.ResolveBase(context.Background(), dir, nil)
	require.ErrorContains(t, err, "AF-DET-012")
}
