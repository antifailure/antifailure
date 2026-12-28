//go:build !windows

package secrets

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Starting git can take half a second on a busy machine. Twenty writers that each
// did it while they had the lock used up the ten seconds the last one waits.
func TestWriteGenerated_DoesNotKeepTheLockWhileGitIsAsked(t *testing.T) {
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	root, bin := t.TempDir(), t.TempDir()
	require.NoError(t, exec.Command(real, "init", "-q", root).Run())
	asked := filepath.Join(bin, "asked")
	script := fmt.Sprintf("#!/bin/sh\n[ -e '%s.lock' ] && echo locked >> '%s' || echo free >> '%s'\nexec '%s' \"$@\"\n",
		GeneratedEnvPath(root), asked, asked, real)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	require.NoError(t, WriteGenerated(root, "SESSION_SECRET", "value"))
	starts, err := os.ReadFile(asked)
	require.NoError(t, err, "git was not asked, so this checks nothing")
	require.Contains(t, string(starts), "free")
	require.NotContains(t, string(starts), "locked")
}
