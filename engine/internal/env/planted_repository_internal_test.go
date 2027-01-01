package env

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A folder of a clone that git takes for a repository does not decide what this
// change is compared with, and what its configuration names is not run.
func TestOrchestrator_APlantedRepositoryNeitherRunsNorAnswers(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{"antifailure.yaml": "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"})
	plantedrepo.Git(t, r.Top, "checkout", "-qb", "work")
	c := checkout{t: t, root: r.App, env: map[string]string{"GITHUB_BASE_REF": "main"}}
	o := c.orchestrator()
	require.True(t, c.extent().same, "it is level with main")
	plantedrepo.Write(t, filepath.Join(r.Top, "tool.py"), "new\n")
	o.ReadChange(context.Background(), "", true)
	require.Equal(t, []string{"tool.py"}, o.change.files)

	paths, read := o.changedPaths(context.Background(), true)
	require.False(t, read, "nothing is committed on this branch: %v", paths)
	plantedrepo.Git(t, r.Top, "add", "tool.py")
	plantedrepo.Git(t, r.Top, "commit", "-qm", "tool")
	paths, read = o.changedPaths(context.Background(), true)
	require.True(t, read)
	require.Equal(t, []string{"../tool.py"}, paths)

	require.Equal(t, plantedrepo.Git(t, r.Top, "rev-parse", "HEAD"), CheckedOut(r.App))

	rev, _, err := resolveBaseline(r.App, schema.BaselineMergeBase, "")
	require.NoError(t, err)
	require.Equal(t, r.Commit, rev)
	_, why := o.baseSecretNames(context.Background(), nil)
	require.Empty(t, why)

	reader, err := o.RepoReader(context.Background(), ChangeOptions{Base: "HEAD^", WorkingTree: true})
	require.NoError(t, err)
	body, found, err := reader("tool.py", false)
	require.NoError(t, err)
	require.True(t, found, "it is above the project's folder")
	require.Equal(t, "new\n", body)
	absent, err := absentAtRef(context.Background(), r.App, r.Commit, "app/antifailure.yaml")
	require.NoError(t, err, "the planted repository does not have the commit")
	require.False(t, absent)
	listed, _, err := checkoutFiles(context.Background(), r.App, false)
	require.NoError(t, err)
	require.Contains(t, listed, "antifailure.yaml")
	require.Contains(t, listed, "HEAD", "the clone tracks the planted files, and the planted repository does not")

	for name, export := range map[string]func() (string, func(), error){
		"the archive":  func() (string, func(), error) { return o.baselineTree(context.Background(), rev) },
		"the worktree": func() (string, func(), error) { return o.exportCommit(rev) },
	} {
		dir, clean, err := export()
		require.NoError(t, err, name)
		body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
		require.NoError(t, err, name)
		require.Contains(t, string(body), "name: shop", name)
		clean()
		require.NoDirExists(t, dir, name)
	}
	require.NotContains(t, plantedrepo.Git(t, r.Top, "worktree", "list"), "af-previous-")
	r.NothingRan()
}

// The folder is typed in another case than it has on the disk. The base is still
// the project's own folder, and its manifest is still found.
func TestOrchestrator_AFolderTypedInAnotherCaseIsTheSameProject(t *testing.T) {
	top := filepath.Join(t.TempDir(), "Shop")
	app := filepath.Join(top, "App")
	plantedrepo.Git(t, filepath.Dir(top), "init", "-q", "-b", "main", top)
	plantedrepo.Write(t, filepath.Join(top, "README.md"), "top\n")
	plantedrepo.Write(t, filepath.Join(app, "antifailure.yaml"), "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"+
		"database:\n  provider: docker\n  version: 17\n  url_env: SHOP_DATABASE_URL\n")
	plantedrepo.Git(t, top, "add", "-A")
	plantedrepo.Git(t, top, "commit", "-qm", "first")
	names := func(root string) map[string]string {
		c := checkout{t: t, root: root, env: map[string]string{"GITHUB_BASE_REF": "main"}}
		names, why := c.orchestrator().baseSecretNames(context.Background(), nil)
		require.Empty(t, why)
		return names
	}
	want := names(app)
	require.Contains(t, want, "SHOP_DATABASE_URL")

	typed := plantedrepo.InAnotherCase(t, app)
	require.Equal(t, want, names(typed), "the manifest of the base is read")
	o := checkout{t: t, root: typed}.orchestrator()
	dir, clean, err := o.baselineTree(context.Background(), "HEAD")
	require.NoError(t, err)
	defer clean()
	require.FileExists(t, filepath.Join(dir, "antifailure.yaml"))
	require.NoFileExists(t, filepath.Join(dir, "README.md"), "only the project's folder")
}

// Somebody's other worktree can be on a disk that is not there now. Checking out the
// previous release must not make git forget it.
func TestThePreviousReleaseLeavesOtherWorktreesAlone(t *testing.T) {
	c := checkout{t: t, root: t.TempDir()}
	c.git("init", "-q", "-b", "main")
	c.write("a.txt", "a")
	c.commit()
	// Git lists the long name of a folder, and Windows gives the short one, RUNNER~1.
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	away := filepath.Join(elsewhere, "away")
	c.git("worktree", "add", "-q", "--detach", away)
	require.NoError(t, os.RemoveAll(away))

	_, cleanup, err := c.orchestrator().exportCommit("HEAD")
	require.NoError(t, err)
	cleanup()
	list := c.gitOut("worktree", "list", "--porcelain")
	require.Contains(t, list, filepath.ToSlash(away))
	require.NotContains(t, list, "af-previous-")
}

// On a Mac the temporary directory is behind a link, and git writes down where it leads. A
// run that was killed leaves its worktree there, and a sweeper takes only the files.
func TestThePreviousReleaseIsCheckedOutAgainBehindALink(t *testing.T) {
	link := filepath.Join(t.TempDir(), "tmp")
	require.NoError(t, os.Symlink(t.TempDir(), link))
	c := checkout{t: t, root: t.TempDir()}
	c.git("init", "-q", "-b", "main")
	c.write("a.txt", "a")
	c.commit()
	// Git lists the long name of a folder, and Windows gives the short one, RUNNER~1.
	elsewhere, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	away := filepath.Join(elsewhere, "away")
	c.git("worktree", "add", "-q", "--detach", away)
	require.NoError(t, os.RemoveAll(away))
	t.Setenv("TMPDIR", link)

	dir, _, err := c.orchestrator().exportCommit("HEAD")
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(dir))
	_, cleanup, err := c.orchestrator().exportCommit("HEAD")
	require.NoError(t, err)
	cleanup()
	list := c.gitOut("worktree", "list", "--porcelain")
	require.NotContains(t, list, "af-previous-")
	require.Contains(t, list, filepath.ToSlash(away), "only ours is forgotten")
}
