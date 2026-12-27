package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Check what a person can commit and what both output formats show. The port
// comes only from Compose, so losing the file cannot make a case pass.
func TestInitComposeLogins(t *testing.T) {
	t.Parallel()
	for name, field := range map[string]string{
		"substitution":     "command: serve --password $(echo canarytext)",
		"suffix":           "command: serve --password $(cat /run/secrets/db)canarytext",
		"backticks":        "command: serve --password `echo canarytext`",
		"unclosed":         "command: serve --password `canarytext",
		"delimiter":        "command: serve --password=$PASS,canarytext",
		"query":            "command: serve --token=$PASS?canarytext",
		"quoted":           "command: serve --token '$PASS canarytext'",
		"nested":           "command: [bash, -c, 'serve --password \"canarytext']",
		"redirect":         "command: serve --password >&2 canarytext",
		"list":             "command: [serve, --password, canarytext]",
		"header":           "command: 'curl -H \"Authorization: Bearer canarytext\"'",
		"proxy":            "command: curl --proxy-user guest:canarytext",
		"proxy short":      "command: curl -Uguest:canarytext",
		"entrypoint":       "entrypoint: [redis-cli, -a, canarytext]",
		"address":          "command: serve https://guest:canarytext@host",
		"address spaces":   "command: serve 'https://guest:canarytext more@host'",
		"address query":    "command: serve https://host/?password=canarytext",
		"address encoded":  "command: serve https://host/?pass%77ord=canarytext",
		"address default":  "command: serve https://guest:${PASS:-canarytext}@host",
		"argument":         "build: {context: ., args: {DB_PASSWORD: canarytext}}",
		"argument list":    "build: {context: ., args: ['TOKEN=canarytext']}",
		"argument literal": "build: {context: ., args: {DB_PASSWORD: '$$canarytext'}}",
		"argument shell":   "build: {context: ., args: {TOKEN: '$(echo canarytext)'}}",
		"argument address": "build: {context: ., args: {INDEX: 'https://guest:canarytext@host'}}",
		"label":            "labels: {admin.password: canarytext}",
		"label list":       "labels: ['admin.token=canarytext']",
		"variable":         "environment: {DB_PASSWORD: canarytext}",
		"variable list":    "environment: ['API_TOKEN=canarytext']",
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.HasPrefix(field, "build:") {
				field = "build: .\n    " + field
			}
			for _, args := range [][]string{{"init", "--non-interactive"}, {"init", "--non-interactive", "--output", "json"}} {
				dir := repoWith(t, map[string]string{
					"Dockerfile":   "FROM alpine\nCMD [\"serve\"]\n",
					"compose.yaml": "services:\n  web:\n    ports: ['4312:4312']\n    " + field + "\n",
				})
				got := runCLI(t, dir, nil, args...)
				require.Zerof(t, got.code, "init failed for %v", args)
				draft, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
				require.NoError(t, err)
				require.True(t, strings.Contains(string(draft), "4312"))
				if strings.Contains(string(draft), "canarytext") {
					t.Errorf("login in draft for %v", args)
				}
				if strings.Contains(got.stdout+got.stderr, "canarytext") {
					t.Errorf("login in output for %v", args)
				}
			}
		})
	}
}

func TestReliableMissingArgument(t *testing.T) {
	dir := repoWith(t, map[string]string{"Dockerfile": "FROM alpine\nCMD [\"serve\"]\n", "compose.yaml": "services:\n  web:\n    build: .\n    ports: [8080]\n    command: serve --token example\n"})
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)
	require.Contains(t, got.stdout, "omitted token")
}

func TestReliableOnlySkipped(t *testing.T) {
	dir := repoWith(t, map[string]string{"package.json": `{"scripts":{"lint":"eslint ."}}`, ".github/workflows/checks.yml": "jobs:\n  tests:\n    steps:\n      - run: echo ok\n"})
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Contains(t, got.stdout, "lint")
}

func TestLastListLogin(t *testing.T) {
	for _, cmd := range []string{"[serve, token, list, '--token=two canarytext']", "serve token list '--token' canarytext", "serve token list --token canarytext --other x --password canarytext", "[serve, '--token canarytext']", "\"serve\\n--token canarytext\"", "serve --token ${TOKEN:-canarytext}", "serve \"--api-key\" 'canarytext'"} {
		dir := repoWith(t, map[string]string{"Dockerfile": "FROM alpine\nCMD [\"serve\"]\n", "compose.yaml": "services:\n  web:\n    build: .\n    ports: [8080]\n    command: " + cmd + "\n"})
		got := runCLI(t, dir, nil, "init", "--non-interactive")
		require.Zero(t, got.code)
		b, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
		require.NoError(t, err)
		require.False(t, strings.Contains(string(b)+got.stdout+got.stderr, "canarytext"))
		require.Contains(t, got.stdout, "omitted")
	}
}
