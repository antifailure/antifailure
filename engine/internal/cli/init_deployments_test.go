package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const deploymentTask = `{"family":"shop","containerDefinitions":[{"name":"api","image":"vendor/unrelated:v1","portMappings":[{"containerPort":9090}],"command":["fixture-command"],"environment":[{"name":"REGION_ID","value":"fixture-value"}]}]}`

func TestDeploymentOnly(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "task.json"), []byte(deploymentTask), 0o600))
	got := runCLI(t, dir, nil, "init", "-o", "json", "--answer", "service.api.command=redis-cli --pass fixture-login")
	if strings.Contains(got.stderr+got.stdout, "fixture-login") {
		t.Fatal("the answer reached the output")
	}
	require.NotZero(t, got.code)
	require.NoFileExists(t, dir+"/antifailure.yaml")
	require.Contains(t, got.stderr+got.stdout, "AF-DET-001")
	require.Contains(t, got.stderr+got.stdout, "task.json")
}

// withoutFolder takes the path of root out of text, in each way it can be written:
// as given, with its links and short names resolved, with slashes, and as JSON.
func withoutFolder(t *testing.T, text, root string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	for _, path := range []string{resolved, root} {
		quoted, err := json.Marshal(path)
		require.NoError(t, err)
		for _, written := range []string{strings.Trim(string(quoted), `"`), path, filepath.ToSlash(path)} {
			text = strings.ReplaceAll(text, written, "(folder)")
		}
	}
	return text
}

func TestDeploymentReport(t *testing.T) {
	for _, mode := range []string{"text", "json"} {
		t.Run(mode, func(t *testing.T) {
			// The output names the folder, and a temporary folder has a random number
			// in its name that can contain the port. This one always does.
			root := filepath.Join(t.TempDir(), "9090")
			dir := filepath.Join(root, "api")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			require.NoError(t, os.WriteFile(dir+"/Dockerfile", []byte("FROM node:22\nEXPOSE 3000\nCMD [\"node\",\"app.js\"]"), 0o600))
			require.NoError(t, os.WriteFile(dir+"/task.json", []byte(deploymentTask), 0o600))
			got := runCLI(t, dir, nil, "init", "--non-interactive", "-o", mode)
			require.Zero(t, got.code)
			file, err := os.ReadFile(dir + "/antifailure.yaml")
			require.NoError(t, err)
			for name, text := range map[string]string{"antifailure.yaml": string(file), "stdout": got.stdout, "stderr": got.stderr} {
				text = withoutFolder(t, text, root)
				for _, word := range []string{"fixture-command", "vendor/unrelated", "REGION_ID", "fixture-value", "9090"} {
					require.NotContains(t, text, word, "a deployment setting reached %s", name)
				}
			}
			require.Contains(t, prose(got.stdout), "Not added")
			require.Contains(t, got.stdout, "api")
			require.Contains(t, got.stdout, "task.json")
			require.NotContains(t, strings.ToLower(got.stdout), "compose file")
			if mode == "text" {
				require.Contains(t, got.stdout, "\nNot added\n")
			}
		})
	}
}

func TestDeploymentKeepsCommandAnswer(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(dir+"/web", 0o700))
	require.NoError(t, os.WriteFile(dir+"/web/Dockerfile", []byte("FROM node:22\nEXPOSE 3000"), 0o600))
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "service.web.command=next start -p 3000")
	require.Zero(t, got.code)
	body, err := os.ReadFile(dir + "/antifailure.yaml")
	require.NoError(t, err)
	require.Contains(t, string(body), "next start -p 3000")
}

func TestDeploymentKeepsDefaultPort(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shop")
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.WriteFile(dir+"/Dockerfile", []byte("FROM node:22\nCMD [\"node\",\"local.js\"]"), 0o600))
	require.NoError(t, os.WriteFile(dir+"/task.json", []byte(strings.Replace(deploymentTask, "vendor/unrelated", "vendor/shop", 1)), 0o600))
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code)
	body, err := os.ReadFile(dir + "/antifailure.yaml")
	require.NoError(t, err)
	require.Contains(t, string(body), "name: shop")
	require.Contains(t, string(body), "dockerfile: Dockerfile")
	require.NotContains(t, string(body), "command:")
	require.NotContains(t, string(body), "args:")
	require.Contains(t, string(body), "port: 3000")
}
