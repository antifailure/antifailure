package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

// A project whose only declarations are commands has no process to run, so a
// manifest with checks and no services is the right shape for it. It parses,
// and it reports itself as checks-only, which is what lets af test and af ci
// skip the environment entirely.
func TestChecksOnly_AManifestWithOnlyChecksParses(t *testing.T) {
	t.Parallel()
	m := mustParse(t, "version: 1\nname: worker\nchecks:\n"+validCheck)
	require.Empty(t, m.Services)
	require.True(t, m.ChecksOnly())
}

// The relaxation is for the checks-only shape and nothing else. A manifest with
// no checks and no services is still refused, and says why in the same words it
// always has.
func TestChecksOnly_NoChecksAndNoServicesIsStillRefused(t *testing.T) {
	t.Parallel()
	_, err := manifest.Parse([]byte("version: 1\nname: worker\n"), "antifailure.yaml", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "declares no services")
}

// A checks-only manifest that also declares a database is not checks-only: the
// database needs an environment, so the services requirement comes back and the
// file is refused for having no service. The refusal is the proof that the shape
// was read as an environment, not as a checks-only project.
func TestChecksOnly_ADeclaredDatabaseTakesTheManifestOutOfChecksOnly(t *testing.T) {
	t.Parallel()
	_, err := manifest.Parse([]byte("version: 1\nname: worker\nchecks:\n"+validCheck+
		"database:\n  provider: docker\n"), "antifailure.yaml", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "declares no services")
}
