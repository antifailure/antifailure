package cli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeRunner(t *testing.T, dir string, withModules bool) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "main.ts"), []byte("// runner"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"dependencies":{"playwright":"1.0.0"}}`), 0o644))
	if withModules {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "node_modules", "playwright"), 0o755))
	}
}

// The docs said af doctor checked the agent runner and it did not (fifth
// Posthouse proof), and the error it then gave told a binary built from source
// to run a command that fails the same way.
func TestDoctorAgentRunner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	work := t.TempDir()
	env := &Env{WorkDir: work}

	t.Run("none anywhere warns with the remedy for a build from source", func(t *testing.T) {
		r := checkAgentRunner(context.Background(), env, nil)
		require.Equal(t, CheckWarn, r.Status)
		require.Contains(t, r.Detail, "no runner was found")
		require.Contains(t, r.Remediation, "--from <your antifailure checkout>/runner")
	})

	t.Run("source in the checkout without dependencies warns and names it", func(t *testing.T) {
		repo := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
		writeRunner(t, filepath.Join(repo, "runner"), false)
		e := &Env{WorkDir: repo}
		r := checkAgentRunner(context.Background(), e, nil)
		require.Equal(t, CheckWarn, r.Status)
		require.Contains(t, r.Detail, "has no node_modules")
		require.Contains(t, r.Remediation, "af runner install")
		require.Contains(t, r.Remediation, filepath.Join(repo, "runner"), "it names the source it would copy")
	})

	t.Run("a runner that can run passes", func(t *testing.T) {
		writeRunner(t, filepath.Join(home, ".antifailure", "runner"), true)
		r := checkAgentRunner(context.Background(), env, nil)
		require.Equal(t, CheckPass, r.Status)
		require.Contains(t, r.Detail, filepath.Join(home, ".antifailure", "runner"))
	})
}

func TestDoctorListsTheAgentRunnerCheck(t *testing.T) {
	want := reflect.ValueOf(checkAgentRunner).Pointer()
	for _, c := range doctorChecks {
		if reflect.ValueOf(c).Pointer() == want {
			return
		}
	}
	t.Fatal("the agent runner check is not in the doctor's catalog, so af doctor never asks")
}
