package change

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// WorkingTree is the head a report names when it read files as they are on disk.
const WorkingTree = "your working tree"

// engineDir is where the engine keeps its own state, beside antifailure.yaml. A
// project that does not ignore it would otherwise see every run as a change of
// its own.
const engineDir = ".antifailure"

// FromWorkingTree returns the difference between where this branch left base and
// the files as they are on disk: what is committed, what is not, and new files
// git has not been told about.
//
// Somebody checking a change before they commit it is the usual case at a
// terminal. The commits alone would call a change with a migration in it a
// documentation change, because only the documentation was committed.
func FromWorkingTree(ctx context.Context, dir, base string) ([]File, bool, error) {
	t, err := treeOnDisk(ctx, dir)
	if err != nil {
		return nil, false, failedOnDisk(base, err)
	}
	defer t.remove()
	return t.changes(ctx, dir, base, nil)
}

func failedOnDisk(base string, err error) error {
	return aferrors.Coded(aferrors.AFDET010, "base", ShortBranch(base), "head", WorkingTree, "detail", gitError(err))
}

// diskTree is the tree that a commit of everything on disk would have. It is in a
// store of its own, so that nothing is written to the repository, and what reads
// commits reads these files with the same rules.
type diskTree struct {
	id  string
	tmp string
	// env makes git look in that store as well.
	env []string
	// left are the files that are in the change and not in the tree.
	left []File
}

func (t *diskTree) remove() { _ = os.RemoveAll(t.tmp) }

// within is a context in which git finds the files of the tree.
func (t *diskTree) within(ctx context.Context) context.Context {
	return context.WithValue(ctx, gitEnv{}, t.env)
}

func (t *diskTree) changes(ctx context.Context, dir, base string, rules *schema.Change) ([]File, bool, error) {
	ctx = t.within(ctx)
	from, err := gitOut(ctx, dir, "merge-base", ResolveCommit(ctx, dir, base), "HEAD")
	if err != nil {
		return nil, false, failedOnDisk(base, err)
	}
	files, truncated, err := compare(ctx, dir, rules, strings.TrimSpace(from), t.id)
	if err != nil {
		return nil, false, failedOnDisk(base, err)
	}
	for _, f := range t.left {
		// An old one that could not be read may be listed as it was committed.
		files = slices.DeleteFunc(files, func(c File) bool { return c.Path == f.Path })
		files, truncated = append(files, f), truncated || f.TooLarge
	}
	return files, truncated, nil
}

// treeOnDisk makes the tree. Whoever asked for it calls remove.
func treeOnDisk(ctx context.Context, dir string) (_ *diskTree, err error) {
	top, state, err := layout(ctx, dir)
	if err != nil {
		return nil, err
	}
	at := func(what string) (string, error) {
		out, err := gitOut(ctx, top, "rev-parse", "--git-path", what)
		p := strings.TrimSuffix(out, "\n")
		if err == nil && !filepath.IsAbs(p) {
			p = filepath.Join(top, p)
		}
		return p, err
	}
	index, err := at("index")
	if err != nil {
		return nil, err
	}
	objects, err := at("objects")
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "af-files-")
	if err != nil {
		return nil, err
	}
	t := &diskTree{tmp: tmp}
	defer func() {
		if err != nil {
			t.remove()
		}
	}()
	own := filepath.Join(tmp, "objects")
	if err := os.Mkdir(own, 0o700); err != nil {
		return nil, err
	}
	was, err := os.ReadFile(index)
	if err == nil {
		err = keepIndex(filepath.Join(tmp, "index"), index, was)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	t.env = []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index"), "GIT_OBJECT_DIRECTORY=" + own,
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + strconv.Quote(objects)}
	ctx = t.within(ctx)

	// Nobody's settings may stop this halfway or leave a submodule out.
	git := func(stdin string, args ...string) (string, error) {
		cmd, err := gitIn(ctx, top, append([]string{"-c", "core.safecrlf=false", "-c", "diff.ignoreSubmodules=none",
			"-c", "core.compression=0", "-c", "core.splitIndex=false"}, args...)...)
		if err != nil {
			return "", err
		}
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		return string(out), err
	}
	// It fails when it could not read one file and still takes the others. Those
	// that it did not take are asked for below.
	_, addErr := git("", "add", "--update", "--ignore-errors", "--", ":/")
	missed, err := git("", "diff-files", "--raw", "--no-abbrev", "--no-renames", "--ignore-submodules=none", "-z")
	if err != nil {
		return nil, err
	}
	still, err := parseRaw(missed)
	if err != nil {
		return nil, err
	}
	for _, e := range still {
		f := File{Path: e.path, Status: StatusModified, unseen: true}
		if e.module {
			// Its commit is in the tree. What was edited inside it is not.
			f = File{Path: e.path, Status: StatusModified, Kind: KindSubmodule, Opaque: true, edited: true}
		}
		t.left = append(t.left, f)
	}
	if addErr != nil && len(t.left) == 0 {
		return nil, addErr
	}

	listed, err := git("", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	var add strings.Builder
	for _, path := range names(listed) {
		if strings.HasPrefix(path, state) {
			continue
		}
		if f, ok := notForTheTree(top, path); ok {
			t.left = append(t.left, f)
			continue
		}
		add.WriteString(path + "\x00")
	}
	if _, err := git(add.String(), "update-index", "--add", "--replace", "-z", "--stdin"); err != nil {
		return nil, err
	}
	id, err := git("", "write-tree")
	t.id = strings.TrimSpace(id)
	return t, err
}

// keepIndex copies git's index with its time. Git looks into a file whose time is
// not before that of the index, since an edit in the same moment leaves its size
// and its time as they were. A copy from later would call such a file unchanged.
func keepIndex(to, from string, index []byte) error {
	about, err := os.Stat(from)
	if err != nil {
		return err
	}
	if err := os.WriteFile(to, index, 0o600); err != nil {
		return err
	}
	return os.Chtimes(to, about.ModTime(), about.ModTime())
}

func names(listed string) []string {
	return strings.FieldsFunc(listed, func(r rune) bool { return r == 0 })
}

// notForTheTree is a new file as the change has it when git is not asked to read
// it: a repository inside this one, a file that is too large to be read by any
// check, and one that this process may not open.
func notForTheTree(top, path string) (File, bool) {
	f := File{Path: strings.TrimSuffix(path, "/"), Status: StatusAdded}
	// git names a repository inside this one as a directory and looks no further.
	if f.Path != path {
		f.Kind, f.Opaque = KindSubmodule, true
		return f, true
	}
	full := filepath.Join(top, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	switch {
	case err != nil:
		f.unseen = true
	case info.Mode()&os.ModeSymlink != 0:
		return f, false
	case info.Size() > MaxFileBytes:
		f.Kind, f.TooLarge, f.LinesTruncated = KindFile, true, true
		// Without an ending, those two bytes are all that says it is code.
		first := make([]byte, 2)
		file, err := os.Open(full)
		if err == nil {
			_, err = io.ReadFull(file, first)
			_ = file.Close()
		}
		f.Script, f.unseen = string(first) == "#!", err != nil
	default:
		file, err := os.Open(full)
		if err == nil {
			_ = file.Close()
			return f, false
		}
		f.unseen = true
	}
	return f, true
}

// gitError is what git said, which its exit status does not repeat.
func gitError(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if said := strings.TrimSpace(string(exit.Stderr)); said != "" {
			return said
		}
	}
	return err.Error()
}

// layout is the top of the repository dir is in, and where the engine keeps its
// state, as git prints that path. Only new files are ever left out for being
// there. A file somebody committed there is part of their change.
func layout(ctx context.Context, dir string) (top, state string, err error) {
	out, err := projectgit.Output(ctx, dir, "rev-parse", "--show-toplevel", "--show-prefix")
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
		return projectgit.Output(ctx, dir, args...)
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
