//go:build unix

package credentials

// These two are here because Windows has neither a named pipe in a directory
// nor a permission bit that stops a read.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestAFileThatCouldNotBeReadIsReported(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	r.track("big.bin", "gh"+"p_"+tail(mixed, 36, 69)+strings.Repeat("\na", 1<<20))
	r.track("gone.txt", "x")
	r.track("pipe", "x")
	r.track("fine.txt", "x")
	r.track("key.txt", "gh"+"p_"+tail(mixed, 36, 68))
	require.NoError(t, os.Remove(filepath.Join(r.dir, "gone.txt")))
	require.NoError(t, os.Remove(filepath.Join(r.dir, "pipe")))
	require.NoError(t, syscall.Mkfifo(filepath.Join(r.dir, "pipe"), 0o600))

	got := probe(t, limited(r.dir, 1<<20), nil)
	require.Equal(t, []string{"big.bin:1", "key.txt:1", "big.bin"}, wheres(got), "what can be read of a file is searched")
	require.Equal(t, string(KeyNotChecked), got[2].Rule)
	require.Equal(t, report.LevelWarn, got[2].Level)
	require.Equal(t, 3, got[2].Count)
	require.Contains(t, got[2].Detail, "big.bin (only its first 1 MB were read)")
	require.Contains(t, got[2].Detail, "gone.txt (it is missing from this checkout)")
	require.Contains(t, got[2].Detail, "pipe (it is not a regular file)")
	require.NotContains(t, got[2].Detail, "fine.txt")
}

func TestAFileWithoutPermissionIsReported(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root can read every file")
	}
	r := newRepo(t)
	r.track("shut.txt", "x")
	require.NoError(t, os.Chmod(filepath.Join(r.dir, "shut.txt"), 0))
	got := probe(t, fam(r.dir), nil)
	require.Len(t, got, 1)
	require.Contains(t, got[0].Detail, "shut.txt (permission denied)")
}
