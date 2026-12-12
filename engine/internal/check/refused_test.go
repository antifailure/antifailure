package check

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// markerSpec is a check that would create a marker file if it ran. The tests
// that block it assert the file is absent, so a process that started is caught
// even when its verdict says blocked.
func markerSpec(t *testing.T, name string, env ...string) (Spec, string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran")
	spec := helperSpec(name, 0, "record", marker, name)
	spec.Env = env
	return spec, marker
}

func requireNotRun(t *testing.T, marker string) {
	t.Helper()
	_, err := os.Stat(marker)
	require.True(t, os.IsNotExist(err), "the check must not start, but its marker file exists")
}

// A check that declares a name the manifest refuses is blocked before it starts,
// and the reason names the variable.
func TestRun_DeclaredRefusedNameBlocksTheCheckBeforeItStarts(t *testing.T) {
	r := runner(t)
	r.Refused = []string{"FOO_BAR_BAZ"}
	spec, marker := markerSpec(t, "uses", "FOO_BAR_BAZ")

	res := one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict, res.Detail)
	require.Contains(t, res.Detail, "FOO_BAR_BAZ")
	requireNotRun(t, marker)
}

// A declared credential name blocks the check even when the manifest refuses
// nothing, so the rule does not depend on the manifest being complete.
func TestRun_DeclaredCredentialBlocksTheCheckWithNoRefusedList(t *testing.T) {
	r := runner(t)
	spec, marker := markerSpec(t, "uses", "DATABASE_URL")

	res := one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict, res.Detail)
	require.Contains(t, res.Detail, "DATABASE_URL")
	requireNotRun(t, marker)
}

// With EnvBlocked set, a check that declares env is blocked with exactly that
// reason and never starts, while a check that declares no env still runs.
func TestRun_EnvBlockedBlocksOnlyChecksThatDeclareEnv(t *testing.T) {
	r := runner(t)
	const reason = "the secret names could not be established"
	r.EnvBlocked = reason
	withEnv, marker := markerSpec(t, "with-env", "PLAIN_SETTING_NAME")
	noEnv := helperSpec("no-env", 0, "exit", "0")

	results := r.Run(t.Context(), []Spec{withEnv, noEnv})
	require.Len(t, results, 2)
	require.Equal(t, VerdictBlocked, results[0].Verdict)
	require.Equal(t, reason, results[0].Detail, "the blocked reason is exactly the one the runner was given")
	requireNotRun(t, marker)

	require.Equal(t, VerdictPass, results[1].Verdict, results[1].Detail)
}

// AllowedEnv never inherits a refused name through the allowlist, even one that
// is otherwise allowed. PATH is allowed, and is dropped here because it is listed.
func TestAllowedEnv_RefusedAllowlistedNameIsNotInherited(t *testing.T) {
	got := AllowedEnv([]string{"PATH=/bin", "HOME=/home/x"}, nil, nil, []string{"PATH"})
	require.Equal(t, []string{"HOME=/home/x"}, got)
}

// A refused name a check declares is not passed, and a declared credential is not
// passed even when the parent holds it and the refused list is empty.
func TestAllowedEnv_DeclaredRefusedAndCredentialNamesAreNotPassed(t *testing.T) {
	got := AllowedEnv(
		[]string{"FOO_BAR_BAZ=v", "PATH=/bin"},
		[]string{"FOO_BAR_BAZ"}, nil, []string{"FOO_BAR_BAZ"})
	require.Equal(t, []string{"PATH=/bin"}, got, "a refused name is not passed as a declared name")

	got = AllowedEnv(
		[]string{"DATABASE_URL=postgres://localhost:5432/db", "PATH=/bin"},
		[]string{"DATABASE_URL"}, nil, nil)
	require.Equal(t, []string{"PATH=/bin"}, got, "a declared credential is never passed, even with an empty refused list")
}

// Refused names match exactly. A name that only shares a prefix with a refused
// name is not refused.
func TestAllowedEnv_RefusedNamesMatchExactly(t *testing.T) {
	got := AllowedEnv([]string{"FOO_BAR=1", "PATH=/bin"}, []string{"FOO_BAR"}, nil, []string{"FOO_BAR_BAZ"})
	require.Equal(t, []string{"PATH=/bin", "FOO_BAR=1"}, got)
}

// A check that declares a secret-word name, with no credential rule matching
// it, is blocked before it starts and the marker file is absent.
func TestRun_DeclaredSecretWordNameBlocksTheCheckBeforeItStarts(t *testing.T) {
	r := runner(t)
	spec, marker := markerSpec(t, "uses", "MY_AUTH_HEADER")

	res := one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict, res.Detail)
	require.Contains(t, res.Detail, "MY_AUTH_HEADER")
	requireNotRun(t, marker)
}
