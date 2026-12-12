package check

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
)

// cacheKeySize is the length of the key that authenticates the entries. Thirty
// two random bytes is the HMAC-SHA256 key size the entries are signed with.
const cacheKeySize = 32

// repoIDLen is how many hex characters of the repository's hash name its cache
// directory. Thirty two hex characters is 128 bits, far more than the number of
// repositories one person has.
const repoIDLen = 32

// cacheKeyFile is the key's file name, in the user's configuration directory. It
// is deliberately not in the cache directory, so copying or restoring a cache
// directory never carries the key with it.
const cacheKeyFile = "check-cache.key"

// CacheLocation is where the result cache keeps the entries for the repository at
// root, the identity those entries are written for, and the key that
// authenticates them. The entries live in the user's cache directory, under a
// name derived from the repository's real path, so nothing in a checkout can
// stand in for them.
//
// It refuses, with an error, when the cache is not safe to use: the cache
// directory is inside the repository, the directory is shared or not the user's,
// the key is missing the right size or mode, is a link, or lies inside the
// repository. The caller then runs every check with no cache. A path that lies
// inside the repository is refused before anything is created there.
func CacheLocation(root string) (dir, repoID string, key []byte, err error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", "", nil, err
	}
	realRoot, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", "", nil, fmt.Errorf("check cache: the repository root cannot be resolved: %w", err)
	}
	sum := sha256.Sum256([]byte(realRoot))
	repoID = hex.EncodeToString(sum[:])[:repoIDLen]

	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		return "", "", nil, fmt.Errorf("check cache: there is no user cache directory: %w", err)
	}
	appDir := filepath.Join(cacheRoot, "antifailure")
	parent := filepath.Join(appDir, "check-cache")
	dir = filepath.Join(parent, repoID)
	// The path as written is checked before anything is created, so a cache that
	// points into the repository leaves nothing behind in it.
	if within(realRoot, dir) {
		return "", "", nil, errInsideRepo("the cache directory")
	}
	for _, p := range []string{appDir, parent, dir} {
		if err := ensurePrivateDir(p); err != nil {
			return "", "", nil, err
		}
	}
	if err := refuseInsideRepo(realRoot, dir, "the cache directory"); err != nil {
		return "", "", nil, err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", "", nil, fmt.Errorf("check cache: the cache directory cannot be read: %w", err)
	}
	if !fi.IsDir() {
		return "", "", nil, fmt.Errorf("check cache: %s is not a directory", dir)
	}
	if why := notPrivate(fi); why != "" {
		return "", "", nil, fmt.Errorf("check cache: the cache directory %s %s", dir, why)
	}

	machine, err := repoKey(realRoot)
	if err != nil {
		return "", "", nil, err
	}
	key, err = deriveRepoKey(machine, repoID)
	if err != nil {
		return "", "", nil, fmt.Errorf("check cache: the repository key cannot be derived: %w", err)
	}
	return dir, repoID, key, nil
}

// cacheKeyInfo is the HKDF context label. It names the cache version and is
// followed by the repository's id, so each repository gets its own key.
const cacheKeyInfo = "antifailure check cache v2 "

// deriveRepoKey is the key that authenticates the entries of one repository. It is
// HKDF-SHA256 over the user's machine key, with an empty salt and the repository's
// id in the info, so an entry written for one repository is not valid for another
// even when the two share the user's machine key. The machine key itself never
// signs an entry, so a leaked entry does not expose it.
func deriveRepoKey(machine []byte, repoID string) ([]byte, error) {
	return hkdf.Key(sha256.New, machine, nil, cacheKeyInfo+repoID, cacheKeySize)
}

// repoKey is the machine key that every repository's key is derived from. It lives
// in the user's configuration directory, outside any repository.
func repoKey(realRoot string) ([]byte, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("check cache: there is no user configuration directory: %w", err)
	}
	keyDir := filepath.Join(cfg, "antifailure")
	if within(realRoot, keyDir) {
		return nil, errInsideRepo("the key directory")
	}
	if err := ensurePrivateDir(keyDir); err != nil {
		return nil, err
	}
	if err := refuseInsideRepo(realRoot, keyDir, "the key directory"); err != nil {
		return nil, err
	}
	return loadOrCreateKey(filepath.Join(keyDir, cacheKeyFile))
}

// loadOrCreateKey returns the key at p, or makes one when there is none. A new key
// is random bytes, created exclusively and readable only by its owner.
func loadOrCreateKey(p string) ([]byte, error) {
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return createKey(p)
	}
	if err != nil {
		return nil, fmt.Errorf("check cache: the key cannot be read: %w", err)
	}
	return readKey(p, fi)
}

// createKey writes a new key to p. O_EXCL makes it fail when another run created
// the key first, and that run's key is then read instead.
func createKey(p string) ([]byte, error) {
	key := make([]byte, cacheKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("check cache: no random key can be made: %w", err)
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		fi, err := os.Lstat(p)
		if err != nil {
			return nil, fmt.Errorf("check cache: the key cannot be read: %w", err)
		}
		return readKey(p, fi)
	}
	if err != nil {
		return nil, fmt.Errorf("check cache: the key cannot be created: %w", err)
	}
	_, werr := f.Write(key)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(p)
		return nil, fmt.Errorf("check cache: the key cannot be written: %w", errors.Join(werr, cerr))
	}
	return key, nil
}

// readKey returns the key at p, given its Lstat. A link is refused rather than
// followed, because a link could point at a file the user did not make. The key
// must be exactly cacheKeySize bytes and private to its owner.
func readKey(p string, fi fs.FileInfo) ([]byte, error) {
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("check cache: the key %s is not a regular file, so it is refused", p)
	}
	if why := notPrivate(fi); why != "" {
		return nil, fmt.Errorf("check cache: the key %s %s", p, why)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("check cache: the key cannot be read: %w", err)
	}
	if len(data) != cacheKeySize {
		return nil, fmt.Errorf("check cache: the key %s is %d bytes, want %d", p, len(data), cacheKeySize)
	}
	return data, nil
}

// ensurePrivateDir makes p a directory readable only by its owner. A missing p is
// created, and so is each missing ancestor, and every directory this creates is
// set to 0700 whatever the umask. A path that exists and is not a real directory,
// a symbolic link included, is an error and is never followed.
func ensurePrivateDir(p string) error {
	fi, err := os.Lstat(p)
	switch {
	case err == nil:
		if !fi.IsDir() {
			return fmt.Errorf("check cache: %s is not a directory", p)
		}
		return nil
	case errors.Is(err, fs.ErrNotExist):
	default:
		return fmt.Errorf("check cache: %s cannot be read: %w", p, err)
	}
	if parent := filepath.Dir(p); parent != p {
		if err := ensurePrivateDir(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(p, 0o700); err != nil {
		return fmt.Errorf("check cache: %s cannot be created: %w", p, err)
	}
	if err := os.Chmod(p, 0o700); err != nil {
		return fmt.Errorf("check cache: %s cannot be made private: %w", p, err)
	}
	return nil
}

// refuseInsideRepo is an error when p, with its links resolved, is the repository
// or lies inside it. A directory in a checkout can be written by any pull request,
// which is the thing the cache must not allow.
func refuseInsideRepo(realRoot, p, what string) error {
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return fmt.Errorf("check cache: %s cannot be resolved: %w", what, err)
	}
	if within(realRoot, resolved) {
		return errInsideRepo(what)
	}
	return nil
}

// errInsideRepo is the refusal for a cache path inside the repository.
func errInsideRepo(what string) error {
	return fmt.Errorf("check cache: %s is inside the repository, where a checkout could write it", what)
}

// notPrivate says why a file or directory is not private to the user running af,
// or returns empty when it is. Permission bits and the owner are POSIX ideas, so
// on Windows neither check applies.
func notPrivate(fi fs.FileInfo) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "is readable or writable by other users, so it is refused"
	}
	if !ownedByCurrentUser(fi) {
		return "is not owned by the user running af, so it is refused"
	}
	return ""
}

// ownedByCurrentUser reports whether fi's owner is the user running this process.
// The owner id is read from the platform's stat record. Go's portable FileInfo has
// no owner, and the stat record has a different type on each platform, so the
// field is read by name. A record with no owner field is not trusted.
func ownedByCurrentUser(fi fs.FileInfo) bool {
	st := reflect.ValueOf(fi.Sys())
	if st.Kind() == reflect.Pointer {
		st = st.Elem()
	}
	if st.Kind() != reflect.Struct {
		return false
	}
	uid := st.FieldByName("Uid")
	switch {
	case !uid.IsValid():
		return false
	case uid.Kind() >= reflect.Uint && uid.Kind() <= reflect.Uintptr:
		return uid.Uint() == uint64(os.Getuid())
	default:
		return false
	}
}
