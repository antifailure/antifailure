package secrets_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// localChainFor builds the real local chain over a temporary repository. The
// passphrase comes from the environment, so the file store never asks the
// developer's keychain, and no keyring is passed.
func localChainFor(t *testing.T, root string, shell map[string]string) *secrets.Chain {
	t.Helper()
	getenv := func(name string) string {
		if name == "AF_SECRET_PASSPHRASE" {
			return "a passphrase for the chain order test"
		}
		return shell[name]
	}
	return secrets.LocalChain(root, getenv, nil, nil)
}

func TestLocalChain_GeneratedEnvIsListedAfterDotEnv(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	chain := localChainFor(t, root, nil)

	// Nothing exists yet, so each source reports itself as not present. The
	// order of that report is the order of the chain.
	require.Equal(t,
		[]string{"this shell's environment", ".env (not present)", "generated.env (not present)"},
		chain.Considered(t.Context())[:3])
}

func TestLocalChain_AShellVariableBeatsBothFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".env"), "SESSION_SECRET=from-dotenv\n")
	require.NoError(t, secrets.WriteGenerated(root, "SESSION_SECRET", "from-generated"))
	chain := localChainFor(t, root, map[string]string{"SESSION_SECRET": "from-shell"})

	value, res, found, err := chain.Lookup(t.Context(), "SESSION_SECRET")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "from-shell", value.Reveal())
	require.Equal(t, "this shell's environment", res.Source)
}

func TestLocalChain_AValueInDotEnvBeatsTheGeneratedOne(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".env"), "SESSION_SECRET=from-dotenv\n")
	require.NoError(t, secrets.WriteGenerated(root, "SESSION_SECRET", "from-generated"))
	chain := localChainFor(t, root, nil)

	value, res, found, err := chain.Lookup(t.Context(), "SESSION_SECRET")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "from-dotenv", value.Reveal())
	require.Equal(t, ".env", res.Source)
}

func TestLocalChain_AGeneratedValueAnswersWhenNothingElseDoes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, secrets.WriteGenerated(root, "SESSION_SECRET", "from-generated"))
	chain := localChainFor(t, root, nil)

	value, res, found, err := chain.Lookup(t.Context(), "SESSION_SECRET")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "from-generated", value.Reveal())
	require.Equal(t, "generated.env", res.Source, "af explain must say where the value came from")
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}
