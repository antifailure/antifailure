package check

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// A refusal that applies to a check is decided before the cache is read. A genuine
// entry exists for the check, the check then declares a name the runner now refuses,
// and the second run is blocked rather than answered from the entry. The command
// does not run, and the entry is neither read into a result nor changed.
func TestCache_RefusalsAreEvaluatedBeforeTheCacheIsRead(t *testing.T) {
	cases := map[string]func(r *Runner){
		"a declared name is refused": func(r *Runner) {
			r.Refused = []string{"FOO_BAR_BAZ"}
		},
		"the environment cannot be established": func(r *Runner) {
			r.EnvBlocked = "the secret names could not be established"
		},
	}
	for label, refuse := range cases {
		t.Run(label, func(t *testing.T) {
			root, counter, spec := cacheRepo(t)
			spec.Env = []string{"FOO_BAR_BAZ"}
			r, _ := cacheRunner(t, root)

			first := one(t, r, spec)
			require.Equal(t, VerdictPass, first.Verdict, first.Detail)
			require.Equal(t, 1, executions(t, counter))
			entry := entryPath(r.CacheDir, spec.Name)
			before, err := os.ReadFile(entry)
			require.NoError(t, err)

			hit := one(t, r, spec)
			require.True(t, hit.Cached, "precondition: the genuine entry answers an unrefused run")

			refuse(r)
			refused := one(t, r, spec)
			require.Equal(t, VerdictBlocked, refused.Verdict, refused.Detail)
			require.False(t, refused.Cached, "a refused check is blocked, not answered from the record")
			require.Equal(t, 1, executions(t, counter), "the command does not run")
			require.Empty(t, refused.InputsKey, "no key is computed for a refused check")

			after, err := os.ReadFile(entry)
			require.NoError(t, err)
			require.Equal(t, before, after, "the entry is neither changed nor forgotten by a refused check")
		})
	}
}

// A refused check that has no entry is blocked the same way, and nothing is stored
// for it. The refusal costs the cache nothing and gives it nothing.
func TestCache_ARefusedCheckWritesNothing(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	spec.Env = []string{"FOO_BAR_BAZ"}
	r, _ := cacheRunner(t, root)
	r.Refused = []string{"FOO_BAR_BAZ"}

	res := one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict, res.Detail)
	require.Equal(t, 0, executions(t, counter))
	require.Empty(t, storedEntries(t, r.CacheDir), "nothing is stored for a refused check")
}
