package env

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// clearCIEnv removes every CI marker, the pull request variables and the explicit
// switch for one test, so the machine that runs the tests cannot change the answer
// by itself. An empty value counts as unset.
func clearCIEnv(t *testing.T) {
	t.Helper()
	for _, name := range ciMarkers {
		t.Setenv(name, "")
	}
	t.Setenv("GITHUB_BASE_REF", "")
	t.Setenv("GITHUB_EVENT_NAME", "")
	t.Setenv("AF_CHECK_CACHE", "")
}

// envMap is the getenv a test hands to cacheReadsEnabled.
func envMap(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// The read switch over the combinations that matter. The explicit switch beats
// everything, CI turns reads off, a pull request turns them off, and a developer's
// machine leaves them on.
func TestCacheReadsEnabled_TableOverTheEnvironment(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"nothing set is a developer's machine", nil, true},
		{"CI set turns reads off", map[string]string{"CI": "true"}, false},
		{"CI empty is unset", map[string]string{"CI": ""}, true},
		{"CI=false is not a marker", map[string]string{"CI": "false"}, true},
		{"CI=0 is not a marker", map[string]string{"CI": "0"}, true},
		{"GITHUB_ACTIONS turns reads off", map[string]string{"GITHUB_ACTIONS": "true"}, false},
		{"CI=false does not hide another marker", map[string]string{"CI": "false", "GITHUB_ACTIONS": "true"}, false},
		{"GITHUB_BASE_REF is a pull request", map[string]string{"GITHUB_BASE_REF": "main"}, false},
		{"a pull_request event turns reads off", map[string]string{"GITHUB_EVENT_NAME": "pull_request"}, false},
		{"a pull_request_target event turns reads off", map[string]string{"GITHUB_EVENT_NAME": "pull_request_target"}, false},
		{"a push event is not a pull request", map[string]string{"GITHUB_EVENT_NAME": "push"}, true},
		{"explicit 1 beats CI", map[string]string{"AF_CHECK_CACHE": "1", "CI": "true"}, true},
		{"explicit 1 beats a pull request", map[string]string{"AF_CHECK_CACHE": "1", "GITHUB_BASE_REF": "main", "GITHUB_EVENT_NAME": "pull_request"}, true},
		{"explicit 0 beats nothing", map[string]string{"AF_CHECK_CACHE": "0"}, false},
		{"explicit 0 beats a developer's machine with no markers", map[string]string{"AF_CHECK_CACHE": "0", "CI": ""}, false},
		{"explicit 0 with CI", map[string]string{"AF_CHECK_CACHE": "0", "CI": "true"}, false},
		{"another value is not an explicit switch", map[string]string{"AF_CHECK_CACHE": "yes"}, true},
		{"another value in CI is still CI", map[string]string{"AF_CHECK_CACHE": "yes", "CI": "true"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, cacheReadsEnabled(envMap(c.env)))
		})
	}
}

// Every marker on its own turns reads off, so none of them can be dropped from the
// list without a test noticing.
func TestCacheReadsEnabled_EveryCIMarkerTurnsReadsOff(t *testing.T) {
	for _, name := range ciMarkers {
		require.False(t, cacheReadsEnabled(envMap(map[string]string{name: "1"})), "%s must turn reads off", name)
	}
}

// The runner reads the switch from the real environment, so the wiring is tested
// through the orchestrator and not only through the function.
func TestCacheReads_TheRunnerFollowsTheEnvironment(t *testing.T) {
	clearCIEnv(t)
	root := t.TempDir()
	o, err := New(Options{Root: root, Manifest: &schema.Manifest{Name: "worker"}})
	require.NoError(t, err)
	require.True(t, o.checkRunner().ReadCache, "a developer's machine reads the cache")

	t.Setenv("CI", "true")
	require.False(t, o.checkRunner().ReadCache, "CI does not read the cache")

	t.Setenv("CI", "")
	t.Setenv("AF_CHECK_CACHE", "1")
	require.True(t, o.checkRunner().ReadCache, "an explicit 1 reads the cache")

	t.Setenv("AF_CHECK_CACHE", "0")
	require.False(t, o.checkRunner().ReadCache, "an explicit 0 does not read the cache")
}
