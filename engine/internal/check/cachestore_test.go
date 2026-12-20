package check

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

// isolateHome points the user's cache, configuration and home directories at fresh
// temporary directories, so no test reads or writes the real ones. On macOS the
// cache and configuration directories sit under the home directory; on Linux the
// XDG variables are read. Both are set.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	return home
}

// keyFilePath is where the user's key lives, as CacheLocation finds it.
func keyFilePath(t *testing.T) string {
	t.Helper()
	cfg, err := os.UserConfigDir()
	require.NoError(t, err)
	return filepath.Join(cfg, "antifailure", cacheKeyFile)
}

// The cache directory and the key are created private to the user, outside the
// repository, and the key is the size the entries are signed with.
func TestCacheLocation_IsPrivateOutsideTheRepository(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions do not apply on Windows")
	}
	isolateHome(t)
	root := t.TempDir()
	dir, repoID, key, err := CacheLocation(root)
	require.NoError(t, err)
	require.Len(t, repoID, repoIDLen)
	require.Len(t, key, cacheKeySize)

	info, err := os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	require.False(t, within(root, dir), "the cache directory %s must not be inside %s", dir, root)

	keyInfo, err := os.Stat(keyFilePath(t))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), keyInfo.Mode().Perm())
}

// The same repository gets the same directory and key on every call, and two
// repositories never share a directory.
func TestCacheLocation_IsStablePerRepository(t *testing.T) {
	isolateHome(t)
	rootA, rootB := t.TempDir(), t.TempDir()
	dirA, idA, keyA, err := CacheLocation(rootA)
	require.NoError(t, err)
	dirAgain, idAgain, keyAgain, err := CacheLocation(rootA)
	require.NoError(t, err)
	dirB, idB, keyB, err := CacheLocation(rootB)
	require.NoError(t, err)

	require.Equal(t, dirA, dirAgain)
	require.Equal(t, idA, idAgain)
	require.Equal(t, keyA, keyAgain, "the key is derived from the user's key and the repository, so it is the same on every call for one repository")
	require.NotEqual(t, keyA, keyB, "each repository has its own key, derived with its own id")
	require.NotEqual(t, dirA, dirB)
	require.NotEqual(t, idA, idB)
}

// A cache directory inside the repository is refused, so a checkout can never
// hold the entries. The checks still run, with no cache.
func TestCacheLocation_RefusesACacheDirectoryInsideTheRepository(t *testing.T) {
	root, counter, spec := cacheRepo(t)
	t.Setenv("HOME", root)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, ".cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config"))
	// Windows reads neither HOME nor XDG: os.UserCacheDir is %LocalAppData% and
	// os.UserConfigDir is %AppData%, so those are pointed the same way.
	t.Setenv("LocalAppData", filepath.Join(root, ".cache"))
	t.Setenv("AppData", filepath.Join(t.TempDir(), "config"))

	_, _, _, err := CacheLocation(root)
	require.Error(t, err, "a cache directory inside the repository must be refused")

	r := &Runner{Root: root, Clock: clock.NewFake(time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)), Env: helperEnv, ReadCache: true}
	first := one(t, r, spec)
	second := one(t, r, spec)
	require.Equal(t, VerdictPass, first.Verdict, first.Detail)
	require.False(t, second.Cached, "with no cache every check runs")
	require.Equal(t, 2, executions(t, counter))
	require.Empty(t, first.CacheNote)
}

// A cache directory that other users can read or write is refused.
func TestCacheLocation_RefusesACacheDirectoryOpenToOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions do not apply on Windows")
	}
	isolateHome(t)
	root := t.TempDir()
	dir, _, _, err := CacheLocation(root)
	require.NoError(t, err)

	require.NoError(t, os.Chmod(dir, 0o755))
	_, _, _, err = CacheLocation(root)
	require.Error(t, err, "a cache directory other users can enter must be refused")
	require.NoError(t, os.Chmod(dir, 0o700))
	_, _, _, err = CacheLocation(root)
	require.NoError(t, err)
}

// A key that is not exactly private, is a link, or has the wrong size is refused,
// and the cache is off until it is put right.
func TestCacheLocation_RefusesAKeyThatIsNotPrivateOrNotARegularFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions do not apply on Windows")
	}
	isolateHome(t)
	root := t.TempDir()
	_, _, derived, err := CacheLocation(root)
	require.NoError(t, err)
	keyPath := keyFilePath(t)
	// The machine key is the file's bytes. The derived key is what CacheLocation
	// returns, and it is not written back to the file.
	key, err := os.ReadFile(keyPath)
	require.NoError(t, err)

	require.NoError(t, os.Chmod(keyPath, 0o644))
	_, _, _, err = CacheLocation(root)
	require.Error(t, err, "a key other users can read must be refused")
	require.NoError(t, os.Chmod(keyPath, 0o600))

	require.NoError(t, os.Remove(keyPath))
	other := filepath.Join(t.TempDir(), "elsewhere.key")
	require.NoError(t, os.WriteFile(other, key, 0o600))
	require.NoError(t, os.Symlink(other, keyPath))
	_, _, _, err = CacheLocation(root)
	require.Error(t, err, "a key that is a symbolic link must be refused, not followed")

	require.NoError(t, os.Remove(keyPath))
	require.NoError(t, os.WriteFile(keyPath, key[:cacheKeySize-1], 0o600))
	_, _, _, err = CacheLocation(root)
	require.Error(t, err, "a key of the wrong size must be refused")

	require.NoError(t, os.Remove(keyPath))
	require.NoError(t, os.WriteFile(keyPath, key, 0o600))
	_, _, restored, err := CacheLocation(root)
	require.NoError(t, err)
	require.Equal(t, derived, restored, "once the key is right again it is derived the same way")
}

// A key directory inside the repository is refused. On macOS the cache directory is
// under the home directory too, so the cache check refuses first; either way the
// location is an error and no key is made inside the repository.
func TestCacheLocation_RefusesAKeyDirectoryInsideTheRepository(t *testing.T) {
	root, _, _ := cacheRepo(t)
	t.Setenv("HOME", root)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, ".config"))
	// Windows reads %LocalAppData% and %AppData% instead, as above.
	t.Setenv("LocalAppData", filepath.Join(t.TempDir(), "cache"))
	t.Setenv("AppData", filepath.Join(root, ".config"))

	_, _, _, err := CacheLocation(root)
	require.Error(t, err)
	_, statErr := os.Stat(filepath.Join(root, ".config", "antifailure", cacheKeyFile))
	require.Error(t, statErr, "no key may be created inside the repository")
}

// The key is not in the cache directory, and its bytes, raw or hex encoded, never
// appear in an entry or in a result. Only the MAC is written, and a MAC does not
// reveal the key.
func TestCache_TheKeyIsOutsideTheCacheAndItsBytesNeverAppear(t *testing.T) {
	root, _, spec := cacheRepo(t)
	r, _ := cacheRunner(t, root)
	first := one(t, r, spec)
	second := one(t, r, spec)
	require.True(t, second.Cached)

	keyPath := keyFilePath(t)
	require.False(t, within(r.CacheDir, keyPath), "the key %s must not be in the cache directory %s", keyPath, r.CacheDir)
	key, err := os.ReadFile(keyPath)
	require.NoError(t, err)
	require.Equal(t, cacheKeySize, len(key))
	keyHex := hex.EncodeToString(key)

	err = filepath.WalkDir(r.CacheDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		data, readErr := os.ReadFile(p)
		require.NoError(t, readErr)
		require.False(t, strings.Contains(string(data), string(key)), "raw key bytes in %s", p)
		require.False(t, strings.Contains(string(data), keyHex), "hex key in %s", p)
		return nil
	})
	require.NoError(t, err)

	for _, res := range []Result{first, second} {
		text := res.Name + res.Command + res.Detail + res.Output + res.CacheNote + res.CachedSHA
		require.False(t, strings.Contains(text, string(key)), "raw key bytes in a result")
		require.False(t, strings.Contains(text, keyHex), "hex key in a result")
	}
}
