package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
}

func sprintfSupabase(extra string) string {
	return `{"name":"shop","scripts":{"start":"next start"},` +
		`"dependencies":{"next":"15.1.0","@supabase/supabase-js":"2.45.0"}` + extra + `}`
}

func initManifest(t *testing.T, files map[string]string, answers ...string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	args := []string{"init", "--non-interactive"}
	for _, a := range answers {
		args = append(args, "--answer", a)
	}
	got := runCLI(t, dir, nil, args...)
	require.Zero(t, got.code, got.stderr)
	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	return string(body), got.stdout
}

// af init wrote `migrate: supabase db push` for a Next.js app on Supabase, and
// the image af generates has no Supabase CLI, so af up died inside a container
// after building everything. The manifest it writes now carries no such command
// and says why, in the file, for the reader who never ran the command.
func TestInit_ASupabaseAppOnAGeneratedImageGetsNoMigrateCommand(t *testing.T) {
	t.Parallel()
	body, out := initManifest(t, map[string]string{
		"package.json":                       sprintfSupabase(""),
		"supabase/config.toml":               "[api]\nport = 54321\n",
		"supabase/migrations/20260101_a.sql": "create table a (id int);\n",
	})
	require.NotRegexp(t, `(?m)^\s+migrate:`, body)
	flat := strings.ReplaceAll(body, "\n# ", " ")
	require.Contains(t, flat, "No migrate command was written for")
	require.Contains(t, flat, "supabase db push")
	require.Contains(t, flat, "AF-BLD-013")
	require.Contains(t, flat, "af golden refresh")
	require.Contains(t, flat, "supabase/migrations")
	require.Contains(t, prose(out), "No migrate command was written")
}

func TestInit_ASupabaseAppThatInstallsTheCLIKeepsItsMigrateCommand(t *testing.T) {
	t.Parallel()
	body, _ := initManifest(t, map[string]string{
		"package.json":         sprintfSupabase(`,"devDependencies":{"supabase":"2.0.0"}`),
		"supabase/config.toml": "[api]\nport = 54321\n",
	})
	require.Regexp(t, `(?m)^\s+migrate: supabase db push$`, body)
	require.NotContains(t, body, "No migrate command was written")
}

// The plain SQL directory guess is a psql line, and psql is no more in a
// generated image than the Supabase CLI is.
func TestInit_ASQLDirectoryOnAGeneratedImageGetsNoPsqlMigrate(t *testing.T) {
	t.Parallel()
	body, _ := initManifest(t, map[string]string{
		"go.mod":                   "module example.test/orders\n\ngo 1.24\n",
		"main.go":                  "package main\n\nfunc main() {}\n",
		"migrations/0001_init.sql": "create table orders (id bigint);\n",
		"migrations/0002_more.sql": "create table more (id bigint);\n",
	})
	require.NotRegexp(t, `(?m)^\s+migrate:`, body)
	require.Contains(t, body, "psql")
	require.Contains(t, body, "No migrate command was written")
	flat := strings.ReplaceAll(body, "\n# ", " ")
	require.Contains(t, flat, "starts with a database that has no tables", "nothing is copied, so nothing has them")
	require.NotContains(t, flat, "already has the schema")
}

func TestInit_ASQLDirectoryWithADockerfileThatInstallsPsqlKeepsIt(t *testing.T) {
	t.Parallel()
	body, _ := initManifest(t, map[string]string{
		"go.mod":                   "module example.test/orders\n\ngo 1.24\n",
		"main.go":                  "package main\n\nfunc main() {}\n",
		"Dockerfile":               "FROM golang:1.24\nRUN apt-get update && apt-get install -y postgresql-client\nEXPOSE 8080\nCMD [\"./app\"]\n",
		"migrations/0001_init.sql": "create table orders (id bigint);\n",
	})
	require.Regexp(t, `(?m)^\s+migrate: psql`, body)
	require.NotContains(t, body, "No migrate command was written")
}

func TestInit_AToolThatShipsInTheImageKeepsItsMigrateCommand(t *testing.T) {
	t.Parallel()
	body, _ := initManifest(t, map[string]string{
		"requirements.txt": "flask\nalembic\n",
		"alembic.ini":      "[alembic]\n",
		"app.py":           "from flask import Flask\napp = Flask(__name__)\n",
	})
	require.Regexp(t, `(?m)^\s+migrate: alembic upgrade head$`, body)
}
