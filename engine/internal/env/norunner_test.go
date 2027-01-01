package env

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// It has to answer the same as findRunner, which the tasks ask later.
func TestNoRunner_AnswersLikeTheSearchForOne(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // the same on Windows
	o := &Orchestrator{opts: Options{Root: t.TempDir()}}
	_, err := o.findRunner("")
	require.Error(t, err)
	require.True(t, o.NoRunner(""))
	require.False(t, o.NoRunner("mine"), "findRunner says what is wrong with a named one")

	src := filepath.Join(home, ".antifailure", "runner", "src")
	require.NoError(t, os.MkdirAll(src, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(src, "main.ts"), []byte("// runner\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "..", "package.json"), []byte(`{"dependencies":{"playwright":"1"}}`), 0o644))
	_, err = o.findRunner("")
	require.Error(t, err)
	require.True(t, o.NoRunner(""), "its packages are not installed")

	require.NoError(t, os.MkdirAll(filepath.Join(src, "..", "node_modules", "playwright"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(src, "..", "node_modules", "playwright", "package.json"), []byte("{}"), 0o644))
	_, err = o.findRunner("")
	require.NoError(t, err)
	require.False(t, o.NoRunner(""))
}
