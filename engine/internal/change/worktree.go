package change

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// WorkingTree is the head a report names when it read files as they are on disk.
const WorkingTree = "your working tree"

// engineDir is where the engine keeps its own state, beside antifailure.yaml. A
// project that does not ignore it would otherwise see every run as a change of
// its own.
const engineDir = ".antifailure"

// maxUntrackedBytes is how much of one new file is read for its lines.
const maxUntrackedBytes = 1 << 20

// FromWorkingTree returns the difference between where this branch left base and
// the files as they are on disk: what is committed, what is not, and new files
// git has not been told about.
//
// Somebody checking a change before they commit it is the usual case at a
// terminal. The commits alone would call a change with a migration in it a
// documentation change, because only the documentation was committed.
func FromWorkingTree(ctx context.Context, dir, base string) ([]File, bool, error) {
	fail := func(err error) error {
		return aferrors.Coded(aferrors.AFDET010, "base", base, "head", WorkingTree, "detail", gitError(err))
	}
	git := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
		return string(out), err
	}
	top, state, err := layout(ctx, dir)
	if err != nil {
		return nil, false, fail(err)
	}
	dir = top
	from, err := git("merge-base", base, "HEAD")
	if err != nil {
		return nil, false, fail(err)
	}
	r, err := readGit(ctx, dir, strings.TrimSpace(from))
	if err != nil {
		return nil, false, fail(err)
	}
	files := r.files
	listed, err := git("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, r.truncated, fail(err)
	}
	for _, path := range strings.Split(listed, "\x00") {
		if path == "" || strings.HasPrefix(path, state) {
			continue
		}
		if len(files) > MaxFiles {
			// The change is over the limit, and that alone runs everything.
			return files, true, nil
		}
		files = append(files, untracked(dir, path))
	}
	return files, r.truncated, nil
}

// layout is the top of the repository dir is in, and where the engine keeps its
// state, as git prints that path. Only new files are ever left out for being
// there. A file somebody committed there is part of their change.
func layout(ctx context.Context, dir string) (top, state string, err error) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel", "--show-prefix").Output()
	if err != nil {
		return "", "", err
	}
	top, prefix, _ := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")
	return top, prefix + engineDir + "/", nil
}

// inside is the full path of a file of the repository, and false when the file is
// a link or a link leads to it. What is read there goes to a model, and a link can
// lead anywhere on this machine.
func inside(top, path string) (string, bool) {
	real, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", false
	}
	full := filepath.Join(real, filepath.FromSlash(path))
	if !strings.HasPrefix(full, real+string(filepath.Separator)) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil || resolved != full {
		return "", false
	}
	info, err := os.Lstat(full)
	return full, err == nil && info.Mode().IsRegular()
}

// untracked is a file git does not know yet, as the diff that adds it would show
// it. A file that cannot be read keeps its path, which is what classifies it.
func untracked(dir, path string) File {
	// git names a repository inside this one as a directory and looks no further.
	f := File{Path: strings.TrimSuffix(path, "/"), Status: StatusAdded, Opaque: strings.HasSuffix(path, "/")}
	full, ok := inside(dir, path)
	if !ok || f.Opaque {
		f.Binary = true
		return f
	}
	file, err := os.Open(full)
	if err != nil {
		f.Binary = true
		return f
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, maxUntrackedBytes+1))
	if err != nil || bytes.IndexByte(body, 0) >= 0 {
		f.Binary = true
		return f
	}
	if len(body) > maxUntrackedBytes {
		body, f.LinesTruncated = body[:maxUntrackedBytes], true
	}
	if len(body) == 0 {
		return f
	}
	for i, line := range strings.Split(strings.TrimSuffix(string(body), "\n"), "\n") {
		f.Added++
		if i >= MaxAddedLines {
			f.LinesTruncated = true
			continue
		}
		f.AddedLines = append(f.AddedLines, AddedLine{N: i + 1, Text: line})
	}
	return f
}

// FileOnDisk is FileAtRef for the working tree.
func FileOnDisk(ctx context.Context, dir, path string) (string, bool, error) {
	top, _, err := layout(ctx, dir)
	if err != nil {
		return "", false, nil
	}
	full, ok := inside(top, path)
	if !ok {
		return "", false, nil
	}
	body, err := os.ReadFile(full)
	if err != nil {
		return "", false, nil
	}
	return string(body), true, nil
}

// Fingerprint names the code in a repository as it is on disk: the commit, what
// is changed since it, and the new files. Two equal fingerprints are the same
// code. It is how a result kept from an earlier run says whether it is still
// about what is there now.
func Fingerprint(ctx context.Context, dir string) (string, error) {
	git := func(args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).Output()
	}
	dir, state, err := layout(ctx, dir)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	for _, args := range [][]string{
		{"rev-parse", "HEAD"},
		append(slices.Clone(diffArgs), "--binary", "HEAD", "--"),
	} {
		out, err := git(args...)
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(sum, "%d:", len(out))
		_, _ = sum.Write(out)
	}
	listed, err := git("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	for _, path := range strings.Split(string(listed), "\x00") {
		if path == "" || strings.HasPrefix(path, state) {
			continue
		}
		if err := hashFile(sum, dir, path); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// hashFile adds one new file. A link is its target's name, as it is to git.
func hashFile(sum io.Writer, dir, path string) error {
	full := filepath.Join(dir, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(sum, "%d:%s:%o:%d:", len(path), path, info.Mode(), info.Size())
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return err
		}
		_, _ = io.WriteString(sum, target)
		return nil
	case !info.Mode().IsRegular():
		return nil
	}
	file, err := os.Open(full)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	_, err = io.Copy(sum, file)
	return err
}
