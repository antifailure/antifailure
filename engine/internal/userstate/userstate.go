// Package userstate says where the engine keeps what it must be able to believe
// about a checkout.
//
// That is ~/.antifailure/state, with one directory for each checkout, named from
// its real path. It is never in the checkout, whose files belong to the change that
// is being checked.
package userstate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/antifailure/antifailure/engine/internal/privatefs"
)

// Dir is the directory for the state of the project in root, which is the folder
// that holds antifailure.yaml. It makes the directory, private to this user.
//
// The error says why nothing can be kept or believed here: there is no home
// directory, it cannot be written, or it is inside the checkout.
func Dir(root string) (string, error) {
	dir, err := Path(root)
	if err != nil {
		return "", err
	}
	if err := privatefs.MkdirAll(dir); err != nil {
		return "", err
	}
	return Path(root)
}

// Path is the same answer without making anything, for a command that only reads.
// The directory may not exist.
func Path(root string) (string, error) {
	root, err := resolved(root)
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if home, err = resolved(home); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(root))
	dir := filepath.Join(home, ".antifailure", "state", hex.EncodeToString(sum[:]))
	there, err := existing(dir)
	if err != nil {
		return "", err
	}
	// Both, because a link on the way can lead back into the checkout.
	checkout := checkoutOf(root)
	for _, at := range []string{home, there} {
		if within(checkout, at) {
			return "", fmt.Errorf("%s is in the checkout, whose files belong to the change", at)
		}
	}
	// Asked by writing. A record that could not be replaced is an old answer.
	probe, err := os.CreateTemp(there, "probe-")
	if err != nil {
		return "", err
	}
	_ = probe.Close()
	return dir, os.Remove(probe.Name())
}

// existing is the real path of dir, or of the nearest folder above it that exists.
func existing(dir string) (string, error) {
	for {
		at, err := filepath.EvalSymlinks(dir)
		if err == nil || !errors.Is(err, fs.ErrNotExist) {
			return at, err
		}
		if _, linkErr := os.Lstat(dir); linkErr == nil {
			return "", fmt.Errorf("%s is a link to nothing", dir)
		}
		dir = filepath.Dir(dir)
	}
}

func resolved(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

// checkoutOf is the top of the repository that holds root, or root.
func checkoutOf(root string) string {
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		if dir == filepath.Dir(dir) {
			return root
		}
	}
}

func within(top, path string) bool {
	rel, err := filepath.Rel(top, path)
	return err == nil && filepath.IsLocal(rel)
}
