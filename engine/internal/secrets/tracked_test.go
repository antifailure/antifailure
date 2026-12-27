package secrets_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// A secret goes into the file only when git says it does not hold it, or where
// there is no repository. Not being able to ask is a no.
func TestWriteGenerated_AsksGitFirst(t *testing.T) {
	git := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	file := func(dir string) string { return filepath.Join(dir, ".antifailure", "generated.env") }
	track := func(t *testing.T, dir string) {
		t.Helper()
		git(t, dir, "init", "-q")
		require.NoError(t, os.MkdirAll(filepath.Dir(file(dir)), 0o750))
		require.NoError(t, os.WriteFile(file(dir), []byte("OLD_SECRET=x\n"), 0o600))
		git(t, dir, "add", "-A", "-f")
	}
	distrust := func(t *testing.T) {
		t.Helper()
		t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	}
	for name, c := range map[string]struct {
		prepare func(t *testing.T, dir string)
		refused string
	}{
		"no repository": {func(*testing.T, string) {}, ""},
		"no repository and no git": {func(t *testing.T, _ string) {
			t.Helper()
			t.Setenv("PATH", t.TempDir())
		}, ""},
		"not tracked": {func(t *testing.T, dir string) { t.Helper(); git(t, dir, "init", "-q") }, ""},
		"tracked":     {track, "AF-RUN-056"},
		"tracked and gone from the disk": {func(t *testing.T, dir string) {
			t.Helper()
			track(t, dir)
			require.NoError(t, os.RemoveAll(filepath.Dir(file(dir))))
		}, "git tracks"},
		"git is missing": {func(t *testing.T, dir string) {
			t.Helper()
			track(t, dir)
			t.Setenv("PATH", t.TempDir())
		}, "git could not say"},
		"git is missing and nothing is there yet": {func(t *testing.T, dir string) {
			t.Helper()
			git(t, dir, "init", "-q")
			t.Setenv("PATH", t.TempDir())
		}, "git could not say"},
		"git does not trust the folder": {func(t *testing.T, dir string) {
			t.Helper()
			track(t, dir)
			distrust(t)
		}, "AF-RUN-056"},
		"gone from the disk, in a folder that git does not trust": {func(t *testing.T, dir string) {
			t.Helper()
			track(t, dir)
			require.NoError(t, os.RemoveAll(filepath.Dir(file(dir))))
			distrust(t)
		}, "git could not say"},
		"a broken index": {func(t *testing.T, dir string) {
			t.Helper()
			track(t, dir)
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("no index"), 0o600))
		}, "git could not say"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			c.prepare(t, dir)
			before, _ := os.ReadFile(file(dir))
			err := secrets.WriteGenerated(dir, "APP_SECRET", "made-up-value")
			body, _ := os.ReadFile(file(dir))
			if c.refused == "" {
				require.NoError(t, err)
				require.Contains(t, string(body), "APP_SECRET=made-up-value")
				return
			}
			require.ErrorContains(t, err, c.refused)
			require.NotContains(t, err.Error(), "made-up-value")
			require.Equal(t, string(before), string(body))
			if before == nil {
				require.NoFileExists(t, file(dir))
			}
		})
	}
}

// The repository that holds the project says what is tracked, and not a folder of
// the clone that git takes for a repository of its own. The file is gone from the
// disk, because one that is there is refused before git is asked this.
func TestWriteGenerated_APlantedRepositoryDoesNotAnswer(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{".antifailure/generated.env": "OLD_SECRET=x\n"})
	require.NoError(t, os.RemoveAll(filepath.Join(r.App, ".antifailure")))
	require.ErrorContains(t, secrets.WriteGenerated(r.App, "APP_SECRET", "made-up-value"), "git tracks")
	require.NoFileExists(t, filepath.Join(r.App, ".antifailure", "generated.env"))

	free := plantedrepo.New(t, map[string]string{"antifailure.yaml": "name: shop\n"})
	require.NoError(t, secrets.WriteGenerated(free.App, "APP_SECRET", "made-up-value"))
	r.NothingRan()
	free.NothingRan()
}

// The project is a folder further down in its repository, or is reached through a
// link. The file is found there as well, whichever way it is named.
func TestWriteGenerated_FindsATrackedFileWhereverTheProjectLies(t *testing.T) {
	for _, tracked := range []bool{true, false} {
		for name, reach := range map[string]func(t *testing.T, app string) string{
			"in a subfolder": func(_ *testing.T, app string) string { return app },
			"through a link": func(t *testing.T, app string) string {
				t.Helper()
				link := filepath.Join(t.TempDir(), "link")
				if err := os.Symlink(app, link); err != nil {
					t.Skipf("no link can be made here: %v", err)
				}
				return link
			},
			"relative to where af runs": func(t *testing.T, app string) string {
				t.Helper()
				t.Chdir(filepath.Dir(app))
				return filepath.Base(app)
			},
		} {
			t.Run(fmt.Sprintf("%s, tracked %v", name, tracked), func(t *testing.T) {
				top := t.TempDir()
				app := filepath.Join(top, "services", "app")
				file := filepath.Join(app, ".antifailure", "generated.env")
				plantedrepo.Git(t, top, "init", "-q")
				plantedrepo.Write(t, filepath.Join(app, "antifailure.yaml"), "name: shop\n")
				if tracked {
					plantedrepo.Write(t, file, "OLD_SECRET=x\n")
				}
				plantedrepo.Git(t, top, "add", "-A", "-f")
				require.NoError(t, os.RemoveAll(filepath.Dir(file)))
				err := secrets.WriteGenerated(reach(t, app), "APP_SECRET", "made-up-value")
				if tracked {
					require.ErrorContains(t, err, "git tracks")
					require.NoFileExists(t, file)
					return
				}
				require.NoError(t, err)
				body, err := os.ReadFile(file)
				require.NoError(t, err)
				require.Contains(t, string(body), "APP_SECRET=made-up-value")
			})
		}
	}
}

// GIT_DIR can name a repository that tracks the file, and af does not follow it.
// So nothing is written, and the message says what to change, since git status
// works there and shows nothing wrong.
func TestWriteGenerated_ARepositoryOnlyInGitDirIsNamedAsTheReason(t *testing.T) {
	app := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.git")
	plantedrepo.Git(t, app, "init", "-q", "--bare", elsewhere)
	t.Setenv("GIT_DIR", elsewhere)
	t.Setenv("GIT_WORK_TREE", app)
	err := secrets.WriteGenerated(app, "APP_SECRET", "made-up-value")
	require.ErrorContains(t, err, "unset GIT_DIR for this command")
	require.NotContains(t, err.Error(), "git status")
	require.NotContains(t, err.Error(), "made-up-value")
	require.NoFileExists(t, filepath.Join(app, ".antifailure", "generated.env"))

	t.Setenv("GIT_DIR", "")
	require.NoError(t, secrets.WriteGenerated(app, "APP_SECRET", "made-up-value"), "as the message says")
}
