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
)

func TestCompletedJourneyReplay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	t.Setenv("AF_CHECK_CACHE", "1")
	for _, width := range []int{32, 9} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			dir, files := t.TempDir(), t.TempDir()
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
			for i := 1; i <= width; i++ {
				actions = append(actions, fmt.Sprintf("option-%d", i))
			}
			offers, err := json.Marshal(actions)
			require.NoError(t, err)
			depth := 6
			if width == 9 {
				depth = 2
			}
			write("adapter", fmt.Sprintf(`shift
echo "$*" >> calls
node='{"facts":["synthetic"],"offers":%s}'
if test %d = 2 && test "$*" = "option-1 option-1"; then exit 7; fi
printf '['
i=0
for step in "$@"; do
 echo "$node,"
 i=$((i+1))
 if test "$i" = 1 && test -e changed; then node='{"facts":["saved"],"offers":%[1]s}'; fi
done
if test "$#" = %[2]d; then
 if test "$1" = option-3; then
  echo '{"facts":["duplicate"],"verdict":"fail"}]'
 else
  echo '{"facts":["single"],"verdict":"pass"}]'
 fi
else
 echo "$node]"
fi`, offers, depth))
			full, path := filepath.Join(files, "full"), filepath.Join(files, "path")
			run := func(args ...string) (result, []string) {
				write("calls", "")
				got := runCLI(t, dir, nil, append([]string{"test", "--scope", "app", "-o", "json"}, args...)...)
				data, err := os.ReadFile(filepath.Join(dir, "calls"))
				require.NoError(t, err)
				if len(data) == 0 {
					return got, nil
				}
				return got, strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			}
			got, calls := run("--save-decisions", full, "--save-journey", path)
			require.Len(t, calls, 64, "%+v", got)
			afterHole := 1
			if width == 9 {
				require.Contains(t, got.stdout, `"interrupted": 1`)
				require.Contains(t, calls, "option-1 option-1")
				for _, c := range calls {
					if c == "option-1 option-1" {
						break
					}
					if len(strings.Fields(c)) == depth {
						afterHole++
					}
				}
			}
			require.NotZero(t, got.code)
			require.Contains(t, got.stdout, "No decisions saved or compared")
			require.NoFileExists(t, full)
			data, err := os.ReadFile(path)
			require.NoError(t, err, "%+v", got)
			require.NotContains(t, string(data), "duplicate")
			var record struct {
				Path struct {
					Actions     []string
					PathVerdict string
				}
			}
			require.NoError(t, json.Unmarshal(data, &record))
			require.Len(t, record.Path.Actions, depth)
			require.Equal(t, "fail", record.Path.PathVerdict)
			require.Equal(t, "option-3", record.Path.Actions[0])
			for range 2 {
				got, calls = run("--replay-journey", path)
				require.Equal(t, 8, got.code, "%+v", got)
				require.Contains(t, got.stdout, "Path matches")
				require.NotContains(t, got.stdout, `"verdict"`)
				require.Len(t, calls, depth+1)
				for i, call := range calls {
					require.Equal(t, strings.Join(record.Path.Actions[:i], " "), call)
				}
			}
			got, calls = run("--replay-decisions", path)
			require.NotZero(t, got.code)
			require.Empty(t, calls)
			bad := strings.Replace(string(data), "option-3", "not-an-action", 1)
			require.NoError(t, os.WriteFile(path+"-invalid", []byte(bad), 0600))
			got, calls = run("--replay-journey", path+"-invalid")
			require.NotZero(t, got.code)
			require.Empty(t, calls)
			write("changed", "")
			got, calls = run("--replay-journey", path)
			require.Equal(t, 8, got.code)
			require.Contains(t, got.stdout, "observation at step 1 changed")
			require.Len(t, calls, 2)
			require.NoError(t, os.Remove(filepath.Join(dir, "changed")))
			if width == 32 {
				got, calls = run("--save-decisions", full, "--save-journey", path+"-later", "--journey-number", "99")
				require.Equal(t, 8, got.code, "%+v", got)
				require.Len(t, calls, 64)
				require.Contains(t, got.stdout, "No path saved")
				require.Contains(t, got.stdout, `"restored": 64`)
				require.NoFileExists(t, path+"-later")
				for range 2 {
					got, calls = run("--save-decisions", full)
					require.Len(t, calls, 64)
				}
				got, calls = run("--save-decisions", full, "--save-journey", path+"-restored")
				require.Empty(t, calls)
				require.Contains(t, got.stdout, `"restored": 256`)
				require.Contains(t, got.stdout, `"pending": 6529`)
				restored, err := os.ReadFile(path + "-restored")
				require.NoError(t, err)
				require.Equal(t, data, restored)
				require.NoFileExists(t, full)
			} else {
				got, calls = run("--save-decisions", full, "--save-journey", path)
				require.Len(t, calls, 27)
				require.Equal(t, 8, got.code, "%+v", got)
				require.Contains(t, got.stdout, "Saved decisions")
				require.FileExists(t, full)
				got, _ = run("--no-cache", "--save-decisions", full, "--save-journey", path+"-one", "--journey-number", fmt.Sprint(afterHole))
				first, err := os.ReadFile(path + "-one")
				require.NoError(t, err, "%+v", got)
				require.NoError(t, json.Unmarshal(first, &record))
				require.Equal(t, []string{"option-1", "option-2"}, record.Path.Actions)
				got, calls = run("--replay-journey", path+"-one")
				require.Zero(t, got.code, "%+v", got)
				require.Len(t, calls, 3)
				require.Contains(t, got.stdout, `"pathVerdict": "pass"`)
			}
		})
	}
}

func TestFeatureJourneyBesideOrdinaryCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	files := t.TempDir()
	full, path := filepath.Join(files, "full"), filepath.Join(files, "path")
	project := func() string {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(`version: 1
name: mixed
checks:
  - name: profiles
    command: sh
    args: ["-c", "echo ran > ordinary"]
  - name: profile-save
    command: sh
    args: [adapter, --af-journey-v1]
`), 0600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "adapter"), []byte(`echo ran > selected
printf '[{"facts":["synthetic","ready"],"offers":["save"]}'
if test "$2" = save; then
  if test -e changed; then
    printf ',{"facts":["saved"],"verdict":"pass"}'
  else
    printf ',{"facts":["missing"],"verdict":"fail"}'
  fi
fi
echo ']'
`), 0600))
		return dir
	}
	dir := project()
	run := func(scope string, args ...string) result {
		got := runCLI(t, dir, nil, append([]string{"test", "-o", "json", "--scope", scope}, args...)...)
		require.NoFileExists(t, filepath.Join(dir, "ordinary"))
		return got
	}
	for _, scope := range []string{"app", "change", "", "feature:", "feature:missing", "feature:profiles"} {
		got := run(scope, "--save-decisions", full)
		require.NotZero(t, got.code, scope)
		require.NoFileExists(t, full)
		require.NoFileExists(t, filepath.Join(dir, "selected"))
	}
	const feature = "feature:profile"
	got := run(feature, "--save-decisions", full, "--save-journey", path)
	require.Equal(t, 8, got.code, "%+v", got)
	require.FileExists(t, full)
	require.FileExists(t, path)
	dir = project()
	for _, replay := range []struct{ flag, file, match string }{
		{"--replay-decisions", full, "Decisions match"},
		{"--replay-journey", path, "Path matches"},
	} {
		got = run(feature, replay.flag, replay.file)
		require.Equal(t, 8, got.code, "%+v", got)
		require.Contains(t, got.stdout, replay.match)
		changed := filepath.Join(dir, "changed")
		require.NoError(t, os.WriteFile(changed, nil, 0600))
		got = run(feature, replay.flag, replay.file)
		require.NotZero(t, got.code)
		require.Contains(t, got.stdout, "firstDifference")
		require.NoError(t, os.Remove(changed))
	}
	dir = project()
	manifest := filepath.Join(dir, "antifailure.yaml")
	body, err := os.ReadFile(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifest, []byte(strings.Replace(string(body), "profiles", "profile-format", 1)), 0600))
	got = run(feature, "--replay-decisions", full)
	require.Contains(t, got.stdout, "every selected check must be a local journey adapter")
	require.NoFileExists(t, filepath.Join(dir, "selected"))
}
