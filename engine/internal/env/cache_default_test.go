package env

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Reads are on unless AF_CHECK_CACHE is set to 0. Unset, empty and any value
// other than 0 all leave the cache answering checks.
func TestCacheReadsEnabled_OnUnlessTurnedOff(t *testing.T) {
	// Only AF_CHECK_CACHE carries the value. Every other name is unset, so a value
	// such as "yes" is not also read as a CI marker.
	env := func(v string) func(string) string {
		return func(name string) string {
			if name == "AF_CHECK_CACHE" {
				return v
			}
			return ""
		}
	}
	require.True(t, cacheReadsEnabled(env("")), "unset reads are on")
	require.True(t, cacheReadsEnabled(env("1")))
	require.True(t, cacheReadsEnabled(env("yes")))
	require.False(t, cacheReadsEnabled(env("0")), "AF_CHECK_CACHE=0 turns reads off")
}

// The default path end to end: a passing check with inputs runs once, the second
// run with identical inputs is answered from its record and does not execute, and
// AF_CHECK_CACHE=0 makes the same run execute again. The command appends a line to
// a marker file each time it runs, so the marker counts the executions. The marker
// and the user's directories live outside the repository.
func TestCacheDefault_RerunIsAnsweredFromTheRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture command is a POSIX shell")
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skipf("no /bin/sh: %v", err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	clearCIEnv(t)

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "input.txt"), []byte("v1\n"), 0o644))
	marker := filepath.Join(t.TempDir(), "runs.txt")
	m := &schema.Manifest{Name: "worker", Checks: []schema.Check{{
		Name:    "count",
		Command: "sh",
		Args:    []string{"-c", `echo run >> "$0"`, marker},
		Inputs:  []string{"input.txt"},
	}}}
	o, err := New(Options{Root: root, Manifest: m})
	require.NoError(t, err)
	ctx := context.Background()

	// First run: nothing is recorded yet, so the command executes and passes.
	first, err := o.RunChecks(ctx, nil)
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Equal(t, check.VerdictPass, first[0].Verdict)
	require.False(t, first[0].Cached)
	require.Equal(t, 1, countRuns(t, marker), "the first run executes the command once")

	// Second run with identical inputs: answered from the record, no execution.
	second, err := o.RunChecks(ctx, nil)
	require.NoError(t, err)
	require.Len(t, second, 1)
	require.Equal(t, check.VerdictPass, second[0].Verdict)
	require.True(t, second[0].Cached, "identical inputs are answered from the record by default")
	require.NotEmpty(t, CheckResultsOf(second)[0].CachedAt, "a cached result says when it ran")
	require.Equal(t, 1, countRuns(t, marker), "the cached run must not execute the command")

	// AF_CHECK_CACHE=0 turns reads off: the same run executes again.
	t.Setenv("AF_CHECK_CACHE", "0")
	third, err := o.RunChecks(ctx, nil)
	require.NoError(t, err)
	require.Len(t, third, 1)
	require.False(t, third[0].Cached, "with reads off the result is not answered from the record")
	require.Equal(t, 2, countRuns(t, marker), "with AF_CHECK_CACHE=0 the command executes again")
}

// countRuns returns how many lines the command appended to the marker file.
func countRuns(t *testing.T, marker string) int {
	t.Helper()
	b, err := os.ReadFile(marker)
	require.NoError(t, err)
	return strings.Count(string(b), "\n")
}
