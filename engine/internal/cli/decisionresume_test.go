package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
)

func TestDecisionResumeFreshCopies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	t.Setenv("AF_CHECK_CACHE", "1")
	dir := t.TempDir()
	record := filepath.Join(t.TempDir(), "profile.json")
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
	}
	write("antifailure.yaml", `version: 1
name: profiles
checks:
  - name: profile-save
    command: sh
    args: [adapter, --af-journey-v1]
    inputs: [adapter, "*.auto.tfvars.json"]
  - name: profile-view
    command: sh
    args: [view, --af-journey-v1]
    inputs: [view]
`)
	const adapter = `node='{"facts":["ready"],"offers":["option-1","option-2","option-3","option-4","option-5","option-6","option-7","option-8"]}'
echo call >> calls
case "$#" in
1) echo "[$node]" ;;
2) echo "[$node,$node]" ;;
3) echo "[$node,$node,{\"facts\":[\"saved\"],\"verdict\":\"pass\"}]" ;;
esac`
	write("adapter", adapter)
	write("gateway.auto.tfvars.json", `{"timeout_ms":100}`)
	write("view", `case "$#" in
1) echo '[{"facts":["ready"],"offers":["reload"]}]' ;;
2) echo '[{"facts":["ready"],"offers":["reload"]},{"facts":["unchanged"],"verdict":"pass"}]' ;;
esac`)
	run := func(flag string, wantPending int, wantRestored int, extra ...string) {
		t.Helper()
		write("calls", "")
		got := runCLI(t, dir, nil, append([]string{"test", "--scope", "feature:profile", "-o", "json", flag, record}, extra...)...)
		var summary struct {
			Comparison string
			Journeys   []check.JourneyCounts
		}
		require.NoError(t, json.Unmarshal([]byte(got.stdout), &summary), "%+v", got)
		require.Len(t, summary.Journeys, 2, "%+v", got)
		counts := summary.Journeys[0]
		require.Equal(t, 1, summary.Journeys[1].Completed)
		if wantRestored > 0 {
			require.Equal(t, 1, summary.Journeys[1].Restored)
		}
		require.Equal(t, wantPending, counts.Pending, "%+v", got)
		require.Equal(t, wantRestored, counts.Restored)
		calls, err := os.ReadFile(filepath.Join(dir, "calls"))
		require.NoError(t, err)
		require.Equal(t, counts.Started, strings.Count(string(calls), "call\n"))
		if wantPending > 0 {
			require.NotZero(t, got.code)
			require.Contains(t, summary.Comparison, "No decisions saved or compared")
			require.Equal(t, 55, counts.Completed)
			if len(extra) > 0 {
				require.Contains(t, counts.Next, "No usable checkpoint")
			} else {
				require.Contains(t, counts.Next, "Repeat")
			}
			return
		}
		require.Zero(t, got.code, "%+v", got)
		require.Equal(t, 64, counts.Completed)
		require.Equal(t, 9, counts.Started)
		if flag == "--replay-decisions" {
			require.Equal(t, "Decisions match", summary.Comparison)
		}
	}
	run("--save-decisions", 9, 0)
	require.NoFileExists(t, record)
	// A changed infrastructure input invalidates the unfinished frontier.
	write("gateway.auto.tfvars.json", `{"timeout_ms":200}`)
	run("--save-decisions", 9, 0)
	require.NoFileExists(t, record)
	run("--save-decisions", 0, 64)
	require.FileExists(t, record)
	run("--replay-decisions", 9, 0)
	run("--replay-decisions", 9, 0, "--no-cache")
	body, err := os.ReadFile(record)
	require.NoError(t, err)
	require.NotContains(t, string(body), "Resume journey")
	require.NoError(t, os.WriteFile(record, append(body, '\n'), 0600))
	run("--replay-decisions", 9, 0)
	write("adapter", adapter+"\n")
	run("--replay-decisions", 9, 0)
	run("--replay-decisions", 0, 64)
	run("--replay-decisions", 9, 0)
}
