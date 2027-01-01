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

func TestJourneyParts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	t.Setenv("AF_CHECK_CACHE", "1")
	dir := t.TempDir()
	record := filepath.Join(t.TempDir(), "record.json")
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
	}
	write("antifailure.yaml", `version: 1
name: tree
checks:
  - name: tree
    command: sh
    args: [adapter, --af-journey-v1]
    inputs: [adapter]
`)
	var actions []string
	for i := 1; i <= 18; i++ {
		actions = append(actions, fmt.Sprintf("option-%d", i))
	}
	offers, err := json.Marshal(actions)
	require.NoError(t, err)
	write("adapter", fmt.Sprintf(`node='{"facts":["synthetic"],"offers":%s}'
echo "$*" >> calls
printf '['
if test "$#" -gt 1; then echo "$node,"; fi
if test -f changed; then node='{"facts":["synthetic"],"offers":["option-1"]}'; fi
if test "$#" -eq 3; then
 echo "$node,"
 if test "$2" = option-1 && test "$3" = option-1 || test -f fail; then
   echo '{"facts":["single"],"verdict":"fail"}]'
 else
   echo '{"facts":["single"],"verdict":"pass"}]'
 fi
else
 echo "$node]"
fi`, offers))
	type summary struct {
		Verdict, PartVerdict, FirstDifference string
		Part                                  *check.JourneyPart
		Journeys                              []check.JourneyCounts
	}
	seen := map[string]bool{}
	run := func(part string, count int) summary {
		write("calls", "")
		args := []string{"test", "--scope", "app", "--attempts", "1", "-o", "json", "--save-decisions", record}
		if part != "" {
			args = append(args, "--journey-part", part)
		}
		got := runCLI(t, dir, nil, args...)
		require.NotZero(t, got.code)
		require.NoFileExists(t, record)
		data, err := os.ReadFile(filepath.Join(dir, "calls"))
		require.NoError(t, err)
		calls := strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
		require.Len(t, calls, count, "%+v", got)
		var s summary
		if count == 0 && !strings.Contains(got.stdout, "journeys") {
			return s
		}
		require.NoError(t, json.Unmarshal([]byte(got.stdout), &s))
		require.Len(t, s.Journeys, 1)
		require.Equal(t, count, s.Journeys[0].Started)
		if s.FirstDifference == "" {
			for _, call := range calls {
				require.False(t, seen[call], call)
				seen[call] = true
			}
		}
		return s
	}
	var stop summary
	for range 4 {
		stop = run("", 64)
	}
	c := stop.Journeys[0]
	require.Equal(t, 87, c.Pending)
	require.NotNil(t, c.Split)
	require.Equal(t, 2, c.Split.Parts)
	require.Equal(t, c.Split, run("", 0).Journeys[0].Split)
	id := c.Split.ID
	run(id+":3", 0)
	run(strings.Repeat("0", 64)+":1", 0)
	write("changed", "")
	diff := run(id+":1", 1)
	require.Contains(t, diff.FirstDifference, "copy changed at step 1")
	require.Equal(t, 64, diff.Journeys[0].Pending)
	require.NoError(t, os.Remove(filepath.Join(dir, "changed")))
	write("fail", "")
	second := run(id+":2", 23)
	require.Equal(t, 1, second.Part.FinishedParts)
	require.Equal(t, "fail", second.Part.ParentVerdict)
	require.NoError(t, os.Remove(filepath.Join(dir, "fail")))
	first := run(id+":1", 64)
	require.Equal(t, "pass", first.PartVerdict)
	require.Equal(t, "fail", first.Verdict)
	require.Equal(t, []int{2}, first.Part.FailedParts)
	require.Equal(t, 2, first.Part.FinishedParts)
	require.Equal(t, 64, run(id+":1", 0).Journeys[0].Restored)
	require.Len(t, seen, 343)
	for _, a := range actions {
		for _, b := range actions {
			require.True(t, seen["--af-journey-v1 "+a+" "+b])
		}
	}
	write("adapter", "echo wrong >> calls")
	run(id+":1", 0)
}
