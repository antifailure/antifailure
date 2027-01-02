package check

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRecordingStorageReplacement(t *testing.T) {
	r := Runner{CacheDir: t.TempDir()}
	dir := r.recordingDir("one")
	require.NoError(t, ensurePrivateDir(dir))
	guard, err := r.lockRecording("one")
	require.NoError(t, err)
	defer func() { require.NoError(t, guard.Release()) }()
	_, err = r.lockRecording("one")
	require.Error(t, err)
	require.NotEqual(t, dir, r.recordingDir("two"))
	c := checkpoint{dir: dir, key: make([]byte, cacheKeySize), entry: cacheEntry{V: cacheVersion, Name: "status", Key: "input", Repo: "test", Prefixes: "fail"}}
	require.NoError(t, c.account(1024, true))
	require.NoError(t, c.write(c.entry))
	size := c.storage.used
	require.Positive(t, size)
	require.NoError(t, c.account(2*size-1, true))
	replace := c.entry
	replace.Prefixes = "pass"
	require.Error(t, c.write(replace))
	require.Equal(t, size, c.storage.used)
	saved, status := readEntry(dir, c.entry.Name, c.entry.Repo, c.key)
	require.Equal(t, entryHit, status)
	require.Equal(t, "fail", saved.Prefixes)
	require.NoError(t, c.account(2*size, true))
	require.NoError(t, c.write(replace))
	require.Equal(t, size, c.storage.used)
	t.Logf("%d-byte entry: refused at %d, replaced at %d", size, 2*size-1, 2*size)
	flat := filepath.Dir(dir)
	require.NoError(t, writeEntry(flat, c.entry, c.key))
	require.Equal(t, flat, r.localRecordingDir("one", c.entry.Name))
	tmp := filepath.Join(flat, ".tmp-other")
	require.NoError(t, os.WriteFile(tmp, []byte("active"), 0600))
	c.dir = flat
	require.NoError(t, c.account(1024, false))
	require.FileExists(t, tmp)
	require.GreaterOrEqual(t, c.storage.used, size+6)
}
