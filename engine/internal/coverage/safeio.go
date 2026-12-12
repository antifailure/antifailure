package coverage

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Caps on what a scan reads from a repository. A file over its cap is refused
// with a note, so one huge or hostile file cannot make a scan read without
// bound.
const (
	// maxDocumentBytes caps an OpenAPI document and a package.json.
	maxDocumentBytes int64 = 2 << 20
	// maxSourceBytes caps a source file scanned for exported methods or for a
	// middleware matcher.
	maxSourceBytes int64 = 256 << 10
	// maxOperations caps the path and method pairs read from one OpenAPI document.
	maxOperations = 20000
	// maxRoutes caps the routes an inventory keeps. Routes past the cap are
	// dropped with one note.
	maxRoutes = 20000
)

// errOutsideRoot is returned when a file resolves to a place outside the project.
var errOutsideRoot = errors.New("outside the project")

// errNotRegular is returned when a path is not a regular file.
var errNotRegular = errors.New("not a regular file")

// errTooLarge is returned when a file is over the cap it was read with.
var errTooLarge = errors.New("larger than the limit")

// readProjectFile reads one file that belongs to the project. The path is the
// file as the caller walked to it, under root. Both the root and the path are
// resolved through their symlinks first, and the resolved file must be a regular
// file inside the resolved root.
// A file over maxBytes is refused, and the read never takes more than maxBytes
// plus one byte.
//
// The error says what was refused, and a caller turns it into a note that names
// the file and never the error text, because an error can carry a fragment of the
// file it was reading.
func readProjectFile(root, path string, maxBytes int64) ([]byte, error) {
	resolved, err := resolveInside(root, path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	if info.Size() > maxBytes {
		return nil, errTooLarge
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errTooLarge
	}
	return data, nil
}

// resolveInside resolves path through its symlinks and returns the result when it
// is inside the resolved root. A path that resolves outside is errOutsideRoot.
func resolveInside(root, path string) (string, error) {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if !within(resolvedRoot, resolved) {
		return "", errOutsideRoot
	}
	return resolved, nil
}

// insideRoot reports whether path, after its symlinks are resolved, lies inside
// root. A path that does not exist, or that cannot be resolved, is not inside.
func insideRoot(root, path string) bool {
	_, err := resolveInside(root, path)
	return err == nil
}

// within reports whether p is root itself or a path below it. Both must already
// be resolved and cleaned.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// isSymlink reports whether a directory entry is a symbolic link. The walks read
// entries without following them, so a link shows as a link here.
func isSymlink(d fs.DirEntry) bool {
	return d.Type()&fs.ModeSymlink != 0
}

// readFailed is the note for a file that could not be read or was refused. It
// names the file and nothing from the error.
func readFailed(root, path string) string {
	return relSlash(root, path) + " could not be read"
}
