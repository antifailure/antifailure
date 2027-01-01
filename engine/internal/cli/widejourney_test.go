package cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
)

func TestWideJourneyDecisions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	t.Setenv("AF_CHECK_CACHE", "1")
	for _, tc := range []struct{ width, depth, firstBatchRoots, finalRoots int }{
		{32, 6, 10, 32},
		{8, 6, 8, 8},
		{32, 10, 5, 24},
		{8, 10, 5, 8},
		{2, 30, 0, 2},
		{9, 2, 9, 9},
	} {
		t.Run(fmt.Sprintf("%dx%d", tc.width, tc.depth), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			dir := t.TempDir()
			record := filepath.Join(t.TempDir(), "record.json")
			write := func(name, body string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
			}
			write("antifailure.yaml", `version: 1
name: wide
checks:
  - name: wide
    command: sh
    args: [adapter, --af-journey-v1]
    inputs: [adapter]
`)
			var actions []string
			for i := 1; i <= tc.width; i++ {
				actions = append(actions, fmt.Sprintf("option-%d", i))
			}
			offers, err := json.Marshal(actions)
			require.NoError(t, err)
			write("adapter", fmt.Sprintf(`node='{"facts":["synthetic"],"offers":%s}'
echo "$*" >> calls
printf '['
for step in "$@"; do
  if test "$step" != "--af-journey-v1"; then echo "$node,"; fi
done
if test "$#" -eq %d; then
  echo '{"facts":["single"],"verdict":"pass"}]'
else
  echo "$node]"
fi`, offers, tc.depth+1))
			run := func(mode string, extra ...string) ([]string, check.JourneyCounts) {
				write("calls", "")
				got := runCLI(t, dir, nil, append([]string{"test", "--scope", "app", "--attempts", "1", "-o", "json", "--" + mode + "-decisions", record}, extra...)...)
				var summary struct {
					Comparison string
					Journeys   []check.JourneyCounts
				}
				require.NoError(t, json.Unmarshal([]byte(got.stdout), &summary), "%+v", got)
				require.Len(t, summary.Journeys, 1)
				c := summary.Journeys[0]
				data, err := os.ReadFile(filepath.Join(dir, "calls"))
				require.NoError(t, err)
				calls := strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
				require.Equal(t, len(calls), c.Started)
				require.Equal(t, c.Generated, c.Started+c.Restored+c.Pending)
				require.Zero(t, c.Interrupted+c.Skipped)
				if c.Pending > 0 {
					require.NotZero(t, got.code)
					require.Contains(t, summary.Comparison, "No decisions saved or compared")
					if mode == "save" {
						require.NoFileExists(t, record)
					}
				} else {
					require.Zero(t, got.code)
					if mode == "replay" {
						require.Equal(t, "Decisions match", summary.Comparison)
					}
				}
				return calls, c
			}
			first, _ := run("save", "--no-cache")
			var saved []string
			seen := map[string]bool{}
			roots := map[string]bool{}
			completed := 0
			for batch := 0; batch < 4; batch++ {
				calls, c := run("save")
				require.Equal(t, len(saved), c.Restored)
				if batch == 0 {
					require.Equal(t, first, calls)
					require.Len(t, calls, 64)
				}
				for _, call := range calls {
					require.False(t, seen[call], call)
					seen[call] = true
					path := strings.Fields(call)[1:]
					if len(path) == tc.depth {
						completed++
						roots[path[0]] = true
					}
				}
				saved = append(saved, calls...)
				require.Equal(t, completed, c.Completed)
				require.Equal(t, 1+(len(saved)-completed)*tc.width, c.Generated)
				if batch == 0 {
					require.GreaterOrEqual(t, len(roots), tc.firstBatchRoots)
				}
				if c.Pending == 0 {
					break
				}
			}
			require.GreaterOrEqual(t, len(roots), tc.finalRoots)
			if tc.depth > 2 {
				require.Len(t, saved, 256)
				calls, c := run("save")
				require.Empty(t, calls)
				require.Equal(t, completed, c.Completed)
				require.Positive(t, c.Pending)
				require.Contains(t, c.Next, "Split")
				reports := func() []string {
					files, err := filepath.Glob(filepath.Join(home, ".antifailure", "state", "*", "last-run-*.json"))
					require.NoError(t, err)
					return files
				}
				before := reports()
				require.NotEmpty(t, before)
				again, restored := run("save")
				require.Empty(t, again)
				require.Equal(t, c, restored)
				require.Equal(t, before, reports())
			} else {
				require.Equal(t, 81, completed)
				a, _ := run("replay")
				b, c := run("replay")
				require.Zero(t, c.Pending)
				require.Equal(t, saved, append(a, b...))
			}
		})
	}
}
