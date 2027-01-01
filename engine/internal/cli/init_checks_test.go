package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

// af init in a Go module with tests and no service writes a checks-only
// manifest. The file it writes parses, validates and reports itself as
// checks-only, and its check carries the argv a person would type, without a
// shell.
func TestInit_GoOnlyModuleWritesAChecksBlockThatParses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/lib\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lib.go"), []byte("package lib\n\nfunc One() int { return 1 }\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lib_test.go"), []byte("package lib\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) {}\n"), 0o600))

	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)

	// The summary lists the check under its own heading, as a person types it,
	// and says that no environment is brought up for it.
	require.Contains(t, got.stdout, "Checks")
	require.Contains(t, got.stdout, "go test ./...")
	require.Contains(t, got.stdout, "af test")
	require.Contains(t, got.stdout, "No app to start was found")
	require.NotContains(t, got.stdout, "af up", "a checks-only draft has nothing to bring up")
	require.NotContains(t, got.stdout, "database", "a checks-only draft has no database to be missing")

	path := filepath.Join(dir, manifest.FileName)
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(body), "checks:\n", "the drafted check is written as a checks block")
	require.Contains(t, string(body), "argv", "the block says the command is argv, not a shell line")
	require.NotContains(t, string(body), "services:", "a checks-only file declares no services")

	m, err := manifest.Parse(body, path, dir)
	require.NoError(t, err, "the file af init wrote must validate")
	require.True(t, m.ChecksOnly())
	require.Len(t, m.Checks, 1)
	require.Equal(t, "go", m.Checks[0].Command)
	require.Equal(t, []string{"test", "./..."}, m.Checks[0].Args)
	require.False(t, strings.Contains(m.Checks[0].Command, " "), "the command is one program, never a line")

	explained := runCLI(t, dir, nil, "explain")
	require.Zero(t, explained.code, explained.stderr)
}

func TestLastSide(t *testing.T) {
	dir := repoWith(t, map[string]string{"apps/a/package.json": `{"name":"a","dependencies":{"next":"16"}}`, "apps/b/package.json": `{"name":"b","dependencies":{"next":"16"}}`, "migrations/alembic.ini": "[alembic]"})
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)
	require.Contains(t, got.stdout, "alembic upgrade head")
	require.FileExists(t, filepath.Join(dir, manifest.FileName))
}

func TestLastReference(t *testing.T) {
	dir := repoWith(t, map[string]string{"compose.yaml": "services:\n  api:\n    build: .\n    ports: [8080]\n    command: serve\n    depends_on:\n      - absent\n"})
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)
	require.Contains(t, got.stdout, "absent")
	m, err := manifest.Load(filepath.Join(dir, manifest.FileName))
	require.NoError(t, err)
	require.Empty(t, m.Services[0].DependsOn)
}
func TestLastCommand(t *testing.T) {
	dir := repoWith(t, map[string]string{"compose.yaml": "services:\n  api:\n    build: .\n    ports: [8080]\n    command: serve\n  side:\n    build: ./side\n    ports: [8081]\n", "side/README.md": "worker"})
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)
	require.Contains(t, got.stdout, "Add side")
	m, err := manifest.Load(filepath.Join(dir, manifest.FileName))
	require.NoError(t, err)
	require.Len(t, m.Services, 1)
	require.Equal(t, "api", m.Services[0].Name)
}

func TestOptionalInit(t *testing.T) {
	dir := repoWith(t, map[string]string{
		"Dockerfile": "FROM alpine\nEXPOSE 8080\nCMD [\"serve\"]\n",
		"compose.yaml": `services:
  website:
    build: .
    command: serve
    depends_on: [api]
    environment:
      FILES: http://files:8080
      OTHER: https://some.example/extra
  api:
    image: local/api
    depends_on:
      - jobs
  jobs:
    image: local/jobs
  files:
    image: local/files
  extra:
    image: local/extra
    ports:
      - "8082:8082"
  lab:
    image: local/lab
`})
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)
	file := filepath.Join(dir, manifest.FileName)
	m, err := manifest.Load(file)
	require.NoError(t, err)
	require.Len(t, m.Services, 6)
	require.NotEqual(t, "extra", m.OpenedService())
	for _, svc := range m.Services {
		require.Equal(t, svc.Name == "extra" || svc.Name == "lab", svc.Optional, svc.Name)
	}
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(data), "# If this service cannot start, af keeps going.\n    optional: true"))
}

func TestOptionalPublishedPort(t *testing.T) {
	dir := repoWith(t, map[string]string{
		"compose.yaml": `services:
  alpha:
    build: ./alpha
    command: serve
  site:
    build: ./site
    command: serve
    ports: ["8080:8080"]
    environment: [BACKEND=jobs:1234]
  jobs:
    image: local/jobs
`,
		"alpha/README.md": "test",
		"site/README.md":  "test",
	})
	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)
	m, err := manifest.Load(filepath.Join(dir, manifest.FileName))
	require.NoError(t, err)
	require.Len(t, m.Services, 3)
	require.Equal(t, "site", m.OpenedService())
	for _, s := range m.Services {
		require.Equal(t, s.Name == "alpha", s.Optional, s.Name)
	}
}

func TestInit_SQLite(t *testing.T) {
	for _, c := range []struct {
		name, driver string
		postgres     bool
	}{
		{"SQLite only", "", false},
		{"both", "psycopg2-binary", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			body, out := initManifest(t, map[string]string{
				"requirements.txt":           "Flask\ngunicorn\n" + c.driver + "\n",
				"app.py":                     "import sqlite3\nfrom flask import Flask\napp = Flask(__name__)\n",
				"templates/home.html":        "<html><body>Home</body></html>",
				"migrations/0001_create.sql": "CREATE TABLE orders (id INTEGER);",
			})
			m, err := manifest.Parse([]byte(body), "antifailure.yaml", "")
			require.NoError(t, err)
			require.Equal(t, c.postgres, m.HasPostgres())
			require.Equal(t, !c.postgres, strings.Contains(body, "provider: none"))
			note := "This app uses SQLite. Antifailure can copy and mask Postgres, MySQL and ClickHouse. The app starts with any SQLite file its image includes. Antifailure does not mask that file."
			out = strings.Join(strings.Fields(out), " ")
			if c.postgres {
				require.NotContains(t, out, note)
				require.Contains(t, out, "af mask init")
			} else {
				require.Equal(t, 1, strings.Count(out, note), out)
				require.NotContains(t, out, "af mask init")
				require.NotContains(t, out, "Does this application use Postgres")
				require.Empty(t, m.Datastores)
				require.NotContains(t, body, "psql ")
				require.NotContains(t, body, "empty database")
				require.NotEmpty(t, m.Personas)
				for _, p := range m.Personas {
					require.Equal(t, "none", string(p.Login))
				}
			}
		})
	}
}
