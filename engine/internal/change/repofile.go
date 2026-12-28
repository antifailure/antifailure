package change

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/projectgit"
)

// maxRepoFile bounds one file read whole. A lockfile of a large project is a
// few megabytes.
const maxRepoFile = 32 << 20

// ErrNotAFile is a path that names a link, a submodule or a directory. What it
// leads to is not in the change, so nobody can say what it holds.
var ErrNotAFile = errors.New("it is a link or a folder, and not a file")

// RepoReader returns a function that reads files of the repository on both
// sides of the change a source names: base is the commit the two share.
func RepoReader(ctx context.Context, s Source) (func(path string, base bool) (string, bool, error), error) {
	if s.DiffPath != "" {
		return nil, errors.New("the change came as a patch, without the files")
	}
	getenv := s.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	base, head := s.Base, s.Head
	if head == "" {
		head = "HEAD"
	}
	if base == "" {
		var err error
		if base, err = ResolveBase(ctx, s.Root, getenv); err != nil {
			return nil, err
		}
	}
	// A tag can bear the name of either branch.
	base, head = ResolveCommit(ctx, s.Root, base), ResolveCommit(ctx, s.Root, head)
	shared, err := gitOutput(ctx, s.Root, "merge-base", base, head)
	if err != nil {
		return nil, fmt.Errorf("git could not find where the change starts: %w", err)
	}
	from := strings.TrimSpace(string(shared))
	return func(path string, atBase bool) (string, bool, error) {
		ref := head
		if atBase {
			ref = from
		}
		entry, err := gitOutput(ctx, s.Root, "ls-tree", "-z", "-l", "--full-tree", ref, "--", path)
		if err != nil {
			return "", false, err
		}
		if len(entry) == 0 {
			return "", false, nil
		}
		// "<mode> <type> <hash> <size>", a tab, then the name.
		fields := strings.Fields(string(bytes.SplitN(entry, []byte("\t"), 2)[0]))
		if len(fields) != 4 || fields[1] != "blob" || fields[0] == "120000" {
			return "", true, ErrNotAFile
		}
		var size int
		if _, err := fmt.Sscan(fields[3], &size); err != nil || size > maxRepoFile {
			return "", true, fmt.Errorf("it is larger than %d MB", maxRepoFile>>20)
		}
		body, err := gitOutput(ctx, s.Root, "cat-file", "blob", fields[2])
		if err != nil {
			return "", true, err
		}
		return string(body), true, nil
	}, nil
}

func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd, err := projectgit.Command(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	cmd.Env = append(cmd.Env, "GIT_NO_REPLACE_OBJECTS=1")
	return cmd.Output()
}
