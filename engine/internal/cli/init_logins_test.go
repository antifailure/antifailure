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
		"split login":      "entrypoint: [redis-cli, -a]\n    command: [canarytext]",
		"block login":      "command:\n      - redis-cli\n      - -a\n      - canarytext",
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

func TestComposeStartLogin(t *testing.T) {
	fields := []string{
		"entrypoint: [curl, --user, 'alice:fictional-login']",
		"entrypoint: curl -u\n    command: alice:fictional-login",
		"command: [curl, --pass=fictional-login]",
		"command: [sh, -c, 'curl --user=alice:fictional-login']",
	}
	for _, flag := range []string{"--user", "-u"} {
		fields = append(fields, "command: [serve, "+flag+", alice:fictional-login]", "command: serve "+flag+"=alice:fictional-login")
	}
	for _, flag := range []string{"--password", "--pass", "--token", "--secret", "--api-key"} {
		fields = append(fields, "command: [serve, "+flag+", fictional-login]", "command: serve "+flag+"=fictional-login")
	}
	for _, field := range fields {
		dir := repoWith(t, map[string]string{
			"Dockerfile":   "FROM node:22\nCOPY . .\nEXPOSE 8000\n",
			"package.json": `{"name":"web","scripts":{"start":"node app.js"}}`,
			"compose.yaml": "services:\n  web:\n    build: .\n    " + field + "\n",
		})
		got := runCLI(t, dir, nil, "init", "--non-interactive")
		require.Zero(t, got.code, got.stderr)
		body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
		require.NoError(t, err)
		shown := runCLI(t, dir, nil, "explain", "-o", "json")
		require.Zero(t, shown.code, shown.stderr)
		require.NotContains(t, string(body)+got.stdout+got.stderr+shown.stdout+shown.stderr, "fictional-login")
		require.NotContains(t, string(body), "command:")
		require.NotContains(t, string(body), "args:")
		require.Contains(t, got.stdout, "login")
	}
}

func TestComposeReadNotes(t *testing.T) {
	for _, tc := range []struct{ body, note string }{
		{"services:\n  web:\n    image: [private-canary\n", "compose.yaml could not be read, so its services are missing: line"},
		{"services:\n  bad:\n    image: [private-canary]\n  good:\n    image: example/tool:1\n    command: serve\n", "bad"},
	} {
		files := map[string]string{"compose.yaml": tc.body}
		if tc.note != "bad" {
			files["Dockerfile"] = "FROM nginx\nEXPOSE 80\n"
		}
		dir := repoWith(t, files)
		got := runCLI(t, dir, nil, "init", "--non-interactive")
		require.Zero(t, got.code, got.stderr)
		out := strings.Join(strings.Fields(got.stdout), " ")
		require.NotContains(t, out+got.stderr, "private-canary")
		require.Equal(t, 1, strings.Count(out, tc.note), out)
		if tc.note == "bad" {
			require.Contains(t, out, "good")
		} else {
			require.Regexp(t, `line [0-9]+`, out)
		}
	}
}

func TestStartLoginGaps(t *testing.T) {
	for _, tc := range []struct{ name, compose, proc, value string }{
		{"curl", "curl -u KEY", "", "KEY"},
		{"curl-empty", `"curl -u KEY:"`, "", "KEY:"},
		{"curl-spaces", "curl -u 'a b:pw'", "", "a b:pw"},
		{"quoted-tail", `[sh, -c, 'serve --password "$$X"rest']`, "", "rest"},
		{"variable-tail", `[sh, -c, 'serve --password $$X-rest']`, "", "$X-rest"},
		{"default", "serve ${DB_PASSWORD:-hunter2}", "", "hunter2"},
		{"default-one-word", "", "web: serve ${PGPASSWORD:-hunter2}", "hunter2"},
		{"postgres-variable", `[sh, -c, "PGPASSWORD=canarytext psql -h db"]`, "", "canarytext"},
		{"mysql-variable", `[sh, -c, "MYSQL_PWD=canarytext mysql -h db"]`, "", "canarytext"},
		{"redis-variable", `[sh, -c, "wait;REDISCLI_AUTH=canarytext redis-cli ping"]`, "", "canarytext"},
		{"mysql", "\n      - mysql\n      - -uroot\n      - -pcanarytext", "", "canarytext"},
		{"mysql-line", "mysqldump -h db -pcanarytext shop", "", "canarytext"},
		{"mysql-quoted", `[sh, -c, 'mysql -e "select 1;" "-pcanarytext"']`, "", "canarytext"},
		{"mysql-value", `[sh, -c, "mysql -uroot -p'canarytext'"]`, "", "canarytext"},
		{"curl-next-line", "|\n      curl \\\n        -u KEY", "", "KEY"},
		{"curl-joined", "|\n      curl \\\n        -uuser:pass", "", "user:pass"},
		{"proc", "", "web: serve --password fictional-login", "fictional-login"},
		{"proc-quoted", "", `web: sh -c "serve \"--token\" \"fictional-login\""`, "fictional-login"},
		{"proc-value", "", `web: mysql -p"fictional-login" shop`, "fictional-login"},
		{"release", "", "release: migrate --token fictional-login", "fictional-login"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"Dockerfile": "FROM alpine\nEXPOSE 8000\n"}
			if tc.proc != "" {
				files["Procfile"] = tc.proc + "\n"
			} else {
				files["compose.yaml"] = "services:\n  web:\n    build: .\n    ports: [8000]\n    command: " + tc.compose + "\n"
			}
			dir := repoWith(t, files)
			got := runCLI(t, dir, nil, "init", "--non-interactive")
			require.Zero(t, got.code, got.stderr)
			body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
			require.NoError(t, err)
			require.NotContains(t, string(body)+got.stdout+got.stderr, tc.value)
			require.Contains(t, got.stdout, "omitted")
			require.Contains(t, got.stdout, "login")
			require.NotContains(t, string(body), "migrate:")
			require.NotContains(t, string(body), "command:")
			require.NotContains(t, string(body), "args:")
		})
	}
}

// Names that only look like a login, and a login read from a variable.
func TestStartWithoutLoginStays(t *testing.T) {
	for _, cmd := range []string{"COMPASS=north serve", "AUTHOR=ada serve", "PWD=/app serve", "ENABLE_AUTH=true serve", "PGPASSWORD=$$DB_PASSWORD psql"} {
		dir := repoWith(t, map[string]string{"Dockerfile": "FROM alpine\nEXPOSE 8000\n", "compose.yaml": "services:\n  web:\n    build: .\n    ports: [8000]\n    command: [sh, -c, '" + cmd + "']\n"})
		got := runCLI(t, dir, nil, "init", "--non-interactive")
		require.Zero(t, got.code, got.stderr)
		require.NotContains(t, got.stdout, "omitted", cmd)
	}
}
