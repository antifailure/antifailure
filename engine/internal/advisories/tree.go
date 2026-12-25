package advisories

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// maxLockfile bounds one lockfile, and maxAccepted the list of accepted
// advisories.
const (
	maxLockfile = 64 << 20
	maxAccepted = 1 << 20
)

// tree is the files of one version of the repository: the checkout, or the
// commit the change started from. Both are read by the same code, because a
// difference between two ways of reading would look like a difference between
// two versions.
type tree struct {
	paths []string
	read  func(path string) ([]byte, error)
}

// errGone is a file git lists and the checkout does not have.
var errGone = errors.New("it is not in the checkout")

// checkout is the tracked files as they are on the disk.
func checkout(ctx context.Context, top string) (tree, error) {
	raw, err := git(ctx, top, "ls-files", "-z", "--cached", "--deduplicate")
	if err != nil {
		return tree{}, err
	}
	return tree{paths: names(raw), read: func(p string) ([]byte, error) { return readRegular(top, p, maxLockfile) }}, nil
}

// commitTree is the files of a commit.
func commitTree(ctx context.Context, top, commit string) (tree, error) {
	raw, err := git(ctx, top, "ls-tree", "-r", "-z", commit)
	if err != nil {
		return tree{}, err
	}
	t := tree{}
	blobs := map[string]string{}
	for _, line := range names(raw) {
		// "100644 blob 0123abcd<tab>path". Anything but a file, such as a link,
		// is listed and has no blob here.
		about, p, _ := strings.Cut(line, "\t")
		t.paths = append(t.paths, p)
		if f := strings.Fields(about); len(f) == 3 && strings.HasPrefix(f[0], "100") {
			blobs[p] = f[2]
		}
	}
	t.read = func(p string) ([]byte, error) {
		if blobs[p] == "" {
			return nil, errors.New("it is not a regular file")
		}
		return git(ctx, top, "cat-file", "blob", blobs[p])
	}
	return t, nil
}

func names(raw []byte) []string {
	return strings.FieldsFunc(string(raw), func(r rune) bool { return r == 0 })
}

// readRegular reads a file of the repository, and refuses a link. A change could
// point one at a file outside the repository, and its text would end up in a
// report other people can read.
func readRegular(top, p string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(top)
	if err != nil {
		return nil, errors.New("the repository could not be opened")
	}
	defer func() { _ = root.Close() }()
	name := filepath.FromSlash(p)
	info, err := root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, errGone
	case err != nil:
		return nil, errors.New("it could not be opened")
	case !info.Mode().IsRegular():
		return nil, errors.New("it is a link, or not a regular file")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, errors.New("it could not be opened")
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	switch {
	case err != nil:
		return nil, errors.New("it could not be read to the end")
	case int64(len(body)) > limit:
		return nil, fmt.Errorf("it is larger than %d MB", limit>>20)
	}
	return body, nil
}

// lockfile is what one lockfile says.
type lockfile struct {
	path string
	contents
}

// lockfiles is what one version of the repository says.
type lockfiles struct {
	files []lockfile
	// exists is every file there is, read or not.
	exists map[string]bool
	// failed is every lockfile that should have been read and was not, and why.
	failed map[string]string
	// dangling is every file a requirements file asks for that was not found.
	dangling []string
	// uncovered is every place that holds packages no advisory can be matched
	// with, and why.
	uncovered []string
	// skipped are the lockfiles in folders set aside.
	skipped []string
}

// collect reads the lockfiles of a tree. A requirements file can name others,
// under any name and in any folder, and those are read too.
func collect(t tree) lockfiles {
	out := lockfiles{exists: map[string]bool{}, failed: map[string]string{}}
	for _, p := range t.paths {
		out.exists[p] = true
	}
	seen := map[string]bool{}
	var visit func(p string, parse parser)
	visit = func(p string, parse parser) {
		if seen[p] {
			return
		}
		seen[p] = true
		body, err := t.read(p)
		if errors.Is(err, errGone) {
			// Deleted here and not yet committed.
			delete(out.exists, p)
			return
		}
		if err != nil {
			out.failed[p] = oneLine(err.Error())
			return
		}
		c, err := parse(body)
		if err != nil {
			// What the decoder says can quote the file, so it is not repeated.
			out.failed[p] = "it is not in the form its name says"
			return
		}
		out.files = append(out.files, lockfile{path: p, contents: c})
		for _, i := range c.includes {
			target := path.Join(path.Dir(p), i.file)
			if strings.Contains(i.file, "://") || path.IsAbs(i.file) || !out.exists[target] {
				out.dangling = append(out.dangling, fmt.Sprintf("the file %s names, %s, which is not in the repository", display(p), display(i.file)))
				continue
			}
			next := parserFor(target)
			if next == nil {
				next = parseRequirements
			}
			visit(target, next)
		}
	}
	for _, p := range t.paths {
		if parse := parserFor(p); parse != nil && !aside(p) {
			visit(p, parse)
		}
	}
	out.cover()
	for _, p := range t.paths {
		switch {
		case unsupported[path.Base(p)] && !aside(p):
			out.uncovered = append(out.uncovered, display(p)+", a kind of lockfile this check cannot read")
		case parserFor(p) != nil && aside(p) && !seen[p]:
			out.skipped = append(out.skipped, p)
		}
	}
	return out
}

// cover lists the packages that were read and that no advisory can be matched
// with. A loose name is answered when a file read with it names the version, as
// a constraints file does, and a constraints file installs nothing itself.
func (l *lockfiles) cover() {
	byPath := map[string]lockfile{}
	installs := map[string]bool{}
	for _, f := range l.files {
		byPath[f.path] = f
	}
	for _, f := range l.files {
		if parserFor(f.path) != nil {
			installs[f.path] = true
		}
		for _, i := range f.includes {
			installs[path.Join(path.Dir(f.path), i.file)] = installs[path.Join(path.Dir(f.path), i.file)] || !i.constraint
		}
	}
	for _, f := range l.files {
		pinned := map[string]bool{}
		seen := map[string]bool{}
		var walk func(p string)
		walk = func(p string) {
			if seen[p] {
				return
			}
			seen[p] = true
			for _, one := range byPath[p].packages {
				pinned[one.name] = true
			}
			for _, i := range byPath[p].includes {
				walk(path.Join(path.Dir(p), i.file))
			}
		}
		walk(f.path)
		loose := 0
		for _, name := range f.loose {
			if !pinned[name] && installs[f.path] {
				loose++
			}
		}
		foreign := f.foreign
		for _, folder := range f.folders {
			// A folder of this repository is the project's own code.
			if inside := path.Join(path.Dir(f.path), folder); path.IsAbs(folder) || inside == ".." || strings.HasPrefix(inside, "../") {
				foreign++
			}
		}
		if loose > 0 {
			l.uncovered = append(l.uncovered, fmt.Sprintf("%s in %s without an exact version", count(loose, "package"), display(f.path)))
		}
		if f.partial != "" {
			l.uncovered = append(l.uncovered, display(f.path)+", because "+f.partial)
		}
		if foreign > 0 {
			l.uncovered = append(l.uncovered, fmt.Sprintf("%s in %s from git, a file or a download", count(foreign, "package"), display(f.path)))
		}
	}
}
