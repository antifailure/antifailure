package cli_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

// The draft names a secret as required, so the next command refused to start
// until somebody made one.
func TestInitSecrets_TheOnesTheDraftNeedsAreMade(t *testing.T) {
	t.Parallel()
	dir := gitRepo(t, map[string]string{
		"package.json": `{"name":"shop","dependencies":{"express":"5"}}`,
		"docker-compose.yml": "services:\n  web:\n    build: .\n    ports: [\"3000:3000\"]\n    environment:\n" +
			"      SECRET_KEY: x\n      DATA_ENCRYPTION_KEY: data encryption key with 32 char\n      SHELL_SECRET: x\n",
	}, "add", "-A")
	init := func() string {
		got := runCLI(t, dir, map[string]string{"SHELL_SECRET": "mine"}, "init", "--non-interactive", "--force")
		require.Zero(t, got.code, got.stderr)
		body, err := os.ReadFile(filepath.Join(dir, ".antifailure", "generated.env"))
		require.NoError(t, err)
		for _, line := range regexp.MustCompile(`=(\S+)`).FindAllStringSubmatch(string(body), -1) {
			require.NotContains(t, got.stdout+got.stderr, line[1], "a value is never printed")
		}
		return string(body)
	}
	body := init()
	require.Regexp(t, `(?m)^SECRET_KEY=[0-9a-f]{64}$`, body)
	require.Regexp(t, `(?m)^DATA_ENCRYPTION_KEY=[0-9a-f]{64}$`, body)
	require.NotContains(t, body, "SHELL_SECRET", "this shell has one")
	require.Equal(t, body, init(), "what was signed with it depends on it staying the same")
}
