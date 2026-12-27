package cli_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func repoWith(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
	return dir
}

// gitRepo writes files and gives them to git, which decides what is shared.
func gitRepo(t *testing.T, files map[string]string, add ...string) string {
	t.Helper()
	dir := repoWith(t, files)
	for _, args := range append([][]string{{"init", "-q"}}, add) {
		if len(args) == 0 {
			continue
		}
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	return dir
}

func TestInitSecrets_AFileGitHoldsIsNotWritten(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t, map[string]string{
		"package.json":               `{"name":"shop","scripts":{"start":"node s.js"},"dependencies":{"express":"5"}}`,
		"s.js":                       "process.env.SESSION_SECRET",
		".antifailure/generated.env": "OTHER_SECRET=x\n",
	}, "add", "-A", "-f")
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.NotZero(t, got.code)
	require.Contains(t, got.stdout+got.stderr, "git tracks")
	body, err := os.ReadFile(filepath.Join(dir, ".antifailure", "generated.env"))
	require.NoError(t, err)
	require.NotContains(t, string(body), "SESSION_SECRET")
}
