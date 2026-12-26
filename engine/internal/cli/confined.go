package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// Every file this package writes into a checkout goes through here, and so does
// every file it reads in order to write it back.
//
// A checkout can come from a stranger, and git stores links. A .gitignore that is
// a link to a private file outside would be read, given one more line and written
// into the repository, ready to be committed. A .github that is a link to a folder
// outside would take the workflow there. So a link is refused in every part of the
// path, also one that stays inside the checkout, and os.Root holds the same line
// if the disk changes between the look and the write.

// notPlain is the refusal for a path that is, or leads through, something other
// than a plain file or folder.
func notPlain(rel string) error {
	return aferrors.Coded(aferrors.AFDET007, "path", rel)
}

// plainPath looks at each part of a path in the checkout, from the top. It returns
// whether the last part is there, and refuses a link, a folder where the file
// should be, and anything that is neither.
func plainPath(root *os.Root, rel string) (exists bool, err error) {
	parts := strings.Split(rel, "/")
	for i := range parts {
		at := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			// Nothing below it can be there either.
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("look at %s: %w", at, err)
		}
		last := i == len(parts)-1
		if last && !info.Mode().IsRegular() || !last && !info.IsDir() {
			return false, notPlain(at)
		}
	}
	return true, nil
}

// inCheckout opens dir and gives path as os.Root wants it.
func inCheckout(dir, file string) (*os.Root, string, error) {
	rel, err := filepath.Rel(dir, file)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", err
	}
	return root, filepath.ToSlash(rel), nil
}

// refuseUnplain reports the first of these files that could not be written safely.
// It is asked before the first write, so that a refusal leaves nothing behind.
func refuseUnplain(dir string, files ...string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, rel := range files {
		if _, err := plainPath(root, rel); err != nil {
			return err
		}
	}
	return nil
}

// readPlain reads a file of the checkout. A file that is not there is
// fs.ErrNotExist.
func readPlain(dir, file string) ([]byte, error) {
	root, rel, err := inCheckout(dir, file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	exists, err := plainPath(root, rel)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, &fs.PathError{Op: "open", Path: file, Err: fs.ErrNotExist}
	}
	return root.ReadFile(rel)
}

// writePlain writes a file of the checkout through a temporary file and a rename,
// so an interrupted write leaves the previous file and not half of a new one. It
// makes the folders above it with dirPerm.
func writePlain(dir, file string, data []byte, perm, dirPerm fs.FileMode) error {
	root, rel, err := inCheckout(dir, file)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if _, err := plainPath(root, rel); err != nil {
		return err
	}
	folder := path.Dir(rel)
	if folder != "." {
		if err := root.MkdirAll(folder, dirPerm); err != nil {
			return fmt.Errorf("create %s: %w", folder, err)
		}
	}
	tmp := path.Join(folder, fmt.Sprintf(".af-%d-%d", os.Getpid(), time.Now().UnixNano()))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("create a temporary file for %s: %w", rel, err)
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("write %s: %w", rel, err)
	}
	// The umask can have taken permissions away.
	if err := root.Chmod(tmp, perm); err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("set permissions on %s: %w", rel, err)
	}
	if err := root.Rename(tmp, rel); err != nil {
		_ = root.Remove(tmp)
		return fmt.Errorf("replace %s: %w", rel, err)
	}
	return nil
}
