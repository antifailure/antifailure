package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/state"
)

// projectWithLog is a project whose cleanup log holds the given bytes, or has
// no log when they are nil.
func projectWithLog(t *testing.T, log []byte) (dir, path string) {
	t.Helper()
	// The full name of the folder. Windows can hand out a short one, such as
	// RUNNER~1, and the message prints the full one.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(`version: 1
name: rebuilt-log
services:
  - name: web
    kind: web
    path: .
    port: 8000
database:
  provider: docker
`), 0o600))
	path = filepath.Join(dir, state.DirName, state.FileName)
	if log != nil {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, log, 0o600))
	}
	return dir, path
}

// A corrupt log used to be replaced in silence, so nobody learned that running
// environments had been forgotten.
func TestRebuiltLog_IsReportedOnceOnStderr(t *testing.T) {
	t.Parallel()
	// Two commands that open the log by different routes: one through the
	// environment engine, one through the MCP server.
	for _, args := range [][]string{{"golden", "list", "-o", "json"}, {"mcp"}} {
		t.Run(args[0], func(t *testing.T) {
			t.Parallel()
			dir, path := projectWithLog(t, []byte("not a database"))

			first := runCLI(t, dir, nil, args...)
			moved, err := filepath.Glob(path + ".corrupt.*")
			require.NoError(t, err)
			require.Len(t, moved, 1, first.stderr)

			said := prose(first.stderr)
			require.Equal(t, 1, strings.Count(said, "AF-RUN-011"), said)
			require.Contains(t, strings.ReplaceAll(said, " ", ""), moved[0])
			require.Contains(t, said, "'af env list'")
			require.Contains(t, said, "'af down --branch your-branch'")
			require.NotContains(t, first.stdout, "AF-RUN-011")
			if args[0] == "golden" {
				require.True(t, json.Valid([]byte(first.stdout)), first.stdout)
			}

			second := runCLI(t, dir, nil, args...)
			require.NotContains(t, second.stderr, "AF-RUN-011")
			require.Equal(t, second.code, first.code, "the notice must not change the exit code")
		})
	}
}

func TestRebuiltLog_AHealthyLogSaysNothing(t *testing.T) {
	t.Parallel()
	dir, path := projectWithLog(t, nil)
	for range 2 {
		got := runCLI(t, dir, nil, "mcp")
		require.Zero(t, got.code, got.stderr)
		require.NotContains(t, got.stderr, "AF-RUN-011")
		require.FileExists(t, path)
	}
}

func TestRebuiltLog_AnUnwritableFolderIsStillRefused(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("this user can write to a read only folder")
	}
	dir, _ := projectWithLog(t, nil)
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	got := runCLI(t, dir, nil, "golden", "list")
	require.NotZero(t, got.code)
	require.Contains(t, got.stderr, "AF-RUN-040")
	require.NotContains(t, got.stderr, "AF-RUN-011")
}
