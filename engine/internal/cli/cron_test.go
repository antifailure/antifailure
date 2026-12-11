package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const cronCLIManifest = `version: 1
name: crons
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /api/cron/tick
  - name: sync
    kind: cron
    schedule: "0 * * * *"
    health_path: /api/sync
    method: POST
  - name: sweep
    kind: cron
    schedule: "0 3 * * *"
    command: node sweep.js
`

func cronDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(cronCLIManifest), 0o600))
	return dir
}

func TestCron_ListSaysWhatEachScheduledRouteCalls(t *testing.T) {
	t.Parallel()
	got := runCLI(t, cronDir(t), nil, "cron", "list")
	require.Zero(t, got.code, got.stderr)
	out := prose(got.stdout)
	require.Contains(t, out, "tick")
	require.Contains(t, out, "GET /api/cron/tick on web")
	require.Contains(t, out, "POST /api/sync on web")
	require.Contains(t, out, "runs a command")
	require.Contains(t, out, "cannot be fired")
}

func TestCron_ListIsMachineReadable(t *testing.T) {
	t.Parallel()
	got := runCLI(t, cronDir(t), nil, "cron", "list", "-o", "json")
	require.Zero(t, got.code, got.stderr)
	var doc struct {
		Crons []struct {
			Name, Schedule, Method, Path, Service, Reason string
		} `json:"crons"`
	}
	require.NoError(t, json.Unmarshal([]byte(got.stdout), &doc))
	require.Len(t, doc.Crons, 3)
	require.Equal(t, "tick", doc.Crons[0].Name)
	require.Equal(t, "web", doc.Crons[0].Service)
	require.Equal(t, "POST", doc.Crons[1].Method)
	require.NotEmpty(t, doc.Crons[2].Reason)
}

func TestCron_RunRefusesAnUnknownNameBeforeTouchingDocker(t *testing.T) {
	t.Parallel()
	got := runCLI(t, cronDir(t), nil, "cron", "run", "nope")
	require.Equal(t, 2, got.code, got.stderr)
	require.Contains(t, got.stderr, "AF-RUN-053")
	require.Contains(t, got.stderr, "sweep, sync, tick")
}

func TestCron_RunRefusesACronThatRunsACommand(t *testing.T) {
	t.Parallel()
	got := runCLI(t, cronDir(t), nil, "cron", "run", "sweep")
	require.Equal(t, 1, got.code, got.stderr)
	require.Contains(t, got.stderr, "AF-RUN-054")
}
