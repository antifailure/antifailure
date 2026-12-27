package secrets_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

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
