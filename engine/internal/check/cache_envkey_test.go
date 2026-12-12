package check

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeLookup is a LookupEnv that reads from a map, so a test controls exactly which
// variables are set and to what.
func fakeLookup(vars map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := vars[name]
		return v, ok
	}
}

// envKeyOf is the key of a spec in a root with the given environment, computed the
// way the runner computes it. The MAC key is a test key, so the values are signed
// without touching the user's key.
func envKeyOf(t *testing.T, root string, s Spec, vars map[string]string) string {
	t.Helper()
	files, err := inputFiles(root, s.Inputs)
	require.NoError(t, err)
	return cacheKey(s, files, "", envFingerprints(s.Env, fakeLookup(vars), testMACKey()))
}

// A declared variable is part of the key: its value, and whether it is set at all.
// Set and unset are different keys, an empty value is a value, and a changed value
// is a changed key.
func TestCacheKey_DeclaredEnvChangesTheKeyOnValueSetAndUnset(t *testing.T) {
	root, spec := keyFixture(t)
	spec.Env = []string{"TOOL_FLAGS"}

	unset := envKeyOf(t, root, spec, map[string]string{})
	setA := envKeyOf(t, root, spec, map[string]string{"TOOL_FLAGS": "-v"})
	setB := envKeyOf(t, root, spec, map[string]string{"TOOL_FLAGS": "-x"})
	empty := envKeyOf(t, root, spec, map[string]string{"TOOL_FLAGS": ""})

	require.NotEqual(t, unset, setA, "set versus unset changes the key")
	require.NotEqual(t, setA, setB, "changing a declared variable's value changes the key")
	require.NotEqual(t, unset, empty, "a variable set to empty is not the same as unset")
	require.NotEqual(t, setA, empty, "an empty value is not the same as the value it replaced")
	require.Equal(t, setA, envKeyOf(t, root, spec, map[string]string{"TOOL_FLAGS": "-v"}),
		"the same value gives the same key on every run")
}

// A variable the check does not declare is not part of the key. Changing it does
// not change the key, so the cache does not lose hits to noise it never read.
func TestCacheKey_UndeclaredEnvDoesNotChangeTheKey(t *testing.T) {
	root, spec := keyFixture(t)
	spec.Env = []string{"TOOL_FLAGS"}

	before := envKeyOf(t, root, spec, map[string]string{"UNDECLARED_NAME": "one"})
	after := envKeyOf(t, root, spec, map[string]string{"UNDECLARED_NAME": "two"})
	require.Equal(t, before, after, "a variable the check does not declare is not in its key")
}

// The declared names are sorted and de-duplicated before they are hashed, so the
// order a manifest lists them in does not change the key.
func TestCacheKey_DeclaredEnvOrderAndDuplicatesDoNotMatter(t *testing.T) {
	root, spec := keyFixture(t)
	vars := map[string]string{"A_FLAG": "1", "B_FLAG": "2"}

	spec.Env = []string{"B_FLAG", "A_FLAG", "B_FLAG"}
	first := envKeyOf(t, root, spec, vars)
	spec.Env = []string{"A_FLAG", "B_FLAG"}
	require.Equal(t, first, envKeyOf(t, root, spec, vars))
}

// The value never appears in the key, in the entry on disk or in the result. The
// key carries a MAC of the value, and the result carries only the key's hex. A run
// with a secret-shaped value is answered from its record, and no byte of the value
// is found in any of them.
func TestCacheKey_EnvValueNeverReachesTheKeyEntryOrResult(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	spec.Env = []string{"TOOL_FLAGS"}
	secret := "value-" + strings.Repeat("7", 12)
	r, _ := cacheRunner(t, root)
	r.LookupEnv = fakeLookup(map[string]string{"TOOL_FLAGS": secret})

	first := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	second := one(t, r, spec)
	require.True(t, second.Cached, "the same value is answered from the record")
	require.Equal(t, 1, executions(t, counter))
	require.NotEmpty(t, first.InputsKey)
	require.Equal(t, first.InputsKey, second.InputsKey)

	entries := storedEntries(t, r.CacheDir)
	require.Len(t, entries, 1)
	onDisk, err := os.ReadFile(entries[0])
	require.NoError(t, err)
	require.NotContains(t, string(onDisk), secret, "the value is not written to the entry")

	for _, res := range []Result{first, second} {
		data, err := json.Marshal(res)
		require.NoError(t, err)
		require.NotContains(t, string(data), secret, "the value is not in the result")
		require.NotContains(t, res.InputsKey, secret, "the value is not in the key")
	}
}

// The key is computed from the environment the runner reads, so a changed value
// reaches the key through LookupEnv. A later run with a different value runs again.
func TestCacheKey_ChangedEnvValueRunsTheCheckAgain(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	spec.Env = []string{"TOOL_FLAGS"}
	r, _ := cacheRunner(t, root)

	r.LookupEnv = fakeLookup(map[string]string{"TOOL_FLAGS": "-v"})
	one(t, r, spec)
	require.True(t, one(t, r, spec).Cached)

	r.LookupEnv = fakeLookup(map[string]string{"TOOL_FLAGS": "-x"})
	changed := one(t, r, spec)
	require.False(t, changed.Cached, "a changed declared value is a different key")
	require.Equal(t, 2, executions(t, counter))
}

// The result carries the cache key the check was computed under. Two runs of the
// same inputs give the same key, and changing an input changes it. With the cache
// off there is no key, so the field is empty.
func TestCache_InputsKeyIsStableAndChangesWithAnInput(t *testing.T) {
	root, _, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)

	first := one(t, r, spec)
	require.Len(t, first.InputsKey, 64, "the key is a hex SHA-256")
	hit := one(t, r, spec)
	require.True(t, hit.Cached)
	require.Equal(t, first.InputsKey, hit.InputsKey, "a hit reports the key it was answered under")

	writeTree(t, root, map[string]string{"src/a.go": "package src\n\nvar changed = true\n"})
	changed := one(t, r, spec)
	require.NotEqual(t, first.InputsKey, changed.InputsKey, "a changed input is a changed key")

	r.CacheDir = ""
	off := one(t, r, spec)
	require.Empty(t, off.InputsKey, "with the cache off no key is computed")
}
