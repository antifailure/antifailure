package advisories

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/pip"
)

// maxLockfile bounds one lockfile, maxTotal all of them together, and
// maxAccepted the list of accepted advisories. Next.js has the largest JavaScript
// lockfile of sixteen real ones, with 1.4 MB.
const (
	maxLockfile = 16 << 20
	maxTotal    = 256 << 20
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
		return readBlob(ctx, top, blobs[p], maxLockfile)
	}
	return t, nil
}

// readBlob checks the size before asking Git for the contents. The object
// name comes from a commit, so both commands read the same object.
func readBlob(ctx context.Context, top, id string, limit int64) ([]byte, error) {
	raw, err := git(ctx, top, "cat-file", "-s", id)
	if err != nil {
		return nil, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || size < 0 {
		return nil, errors.New("git could not determine its size")
	}
	if size > limit {
		return nil, fmt.Errorf("it is larger than %d MB", limit>>20)
	}
	return git(ctx, top, "cat-file", "blob", id)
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
	// root is the project that installs the packages. Two projects can
	// share a file without sharing a comparison.
	root string
	path string
	// named is a file read because -r or -c names it. It is a requirements file
	// whatever it is called, and one called yarn.lock may be read twice.
	named bool
	contents
}

func (l lockfile) id() string { return fmt.Sprint(l.path, "\x00", l.named) }

type moduleUse struct{ member, name string }
type includeUse struct{ root, target string }

// lockfiles is what one version of the repository says.
type lockfiles struct {
	files []lockfile
	// exists is every file there is, read or not.
	exists map[string]bool
	// failed is every lockfile that should have been read and was not, and why.
	failed map[string]string
	// Each workspace override is local to a member and module.
	replaced    map[moduleUse]bool
	constraints map[string]bool
	// A broken include can explain a new pin only if its contents or use changed.
	unread         map[includeUse]string
	failedContents map[string]string
	// dangling is every file a requirements file asks for that was not found.
	dangling []string
	omitted  int
	// uncovered are the packages no advisory can be matched with.
	uncovered []uncovered
	// unknown are the lockfiles of a kind this check never reads, and skipped the
	// ones in folders set aside.
	unknown, skipped []string
}

// uncovered is one kind of package nobody can answer for, in one lockfile. ids
// tell the packages apart, so that the ones a change adds can be told from the
// ones that were there.
type uncovered struct {
	path string
	ids  []string
	says func(n int) string
	// whole is a file that leaves something out, where ids are all it says.
	whole bool
}

// collect reads the lockfiles of a tree. A requirements file can name others,
// under any name and in any folder, and those are read too.
func collect(t tree) lockfiles {
	out := lockfiles{
		exists: map[string]bool{}, failed: map[string]string{}, replaced: map[moduleUse]bool{},
		unread: map[includeUse]string{}, failedContents: map[string]string{},
	}
	for _, p := range t.paths {
		out.exists[p] = true
	}
	seen := map[string]bool{}
	total, included := 0, 0
	var visit func(p string, named bool, parse parser)
	visit = func(p string, named bool, parse parser) {
		id := lockfile{path: p, named: named}.id()
		if seen[id] {
			return
		}
		seen[id] = true
		if total > maxTotal {
			out.failed[p] = fmt.Sprintf("the lockfiles before it have more than %d MB together", maxTotal>>20)
			return
		}
		body, err := t.read(p)
		if err == nil && int64(len(body)) > maxLockfile {
			err = fmt.Errorf("it is larger than %d MB", maxLockfile>>20)
		}
		if err != nil {
			out.failed[p] = oneLine(err.Error())
			return
		}
		total += len(body)
		c, err := parse(body)
		if err == nil && c.limit != "" {
			err = tooMuch(c.limit)
		}
		if err != nil {
			// What the decoder says can quote the file, so it is not repeated.
			out.failedContents[p] = fmt.Sprintf("%x", sha256.Sum256(body))
			out.failed[p] = "it is not in the form its name says"
			if limit := tooMuch(""); errors.As(err, &limit) {
				out.failed[p] = limit.Error()
			}
			return
		}
		if len(c.outside) > 0 {
			skip := map[pkg]int{}
			for _, p := range c.outside {
				skip[p]++
			}
			c.packages = slices.DeleteFunc(c.packages, func(p pkg) bool {
				if skip[p] == 0 {
					return false
				}
				skip[p]--
				return true
			})
		}
		out.files = append(out.files, lockfile{path: p, named: named, contents: c})
		for _, i := range c.includes {
			target := path.Join(path.Dir(p), i.file)
			if strings.Contains(i.file, "://") || path.IsAbs(i.file) || !out.exists[target] {
				if len(out.dangling) < maxNamed {
					out.dangling = append(out.dangling, fmt.Sprintf("the file %s names, %s, which is not in the repository", display(p), display(includeName(i.file))))
				} else {
					out.omitted++
				}
				continue
			}
			known := parserFor(target) != nil && language(target) == pypi && strings.HasSuffix(target, ".txt")
			if !known && !seen[lockfile{path: target, named: true}.id()] {
				if included++; included > pip.MaxFiles {
					out.failed[p] = fmt.Sprintf("the requirements files lead to more than %d others", pip.MaxFiles)
					return
				}
			}
			// One that is known by its name is the same file read the same way.
			visit(target, !known, parseRequirements)
		}
	}
	for _, p := range t.paths {
		if parse := parserFor(p); parse != nil && !aside(p) {
			visit(p, false, parse)
		}
	}
	out.cover()
	for _, p := range t.paths {
		switch {
		case unsupported[path.Base(p)] && !aside(p):
			out.unknown = append(out.unknown, p)
		case parserFor(p) != nil && aside(p) && !seen[lockfile{path: p}.id()] && !seen[lockfile{path: p, named: true}.id()]:
			out.skipped = append(out.skipped, p)
		}
	}
	return out
}

// A private token may appear anywhere in an address, including the path.
func includeName(name string) string {
	if strings.Contains(name, "://") {
		u, err := url.Parse(name)
		if err != nil || u.Hostname() == "" {
			return "a private address"
		}
		return u.Hostname()
	}
	return name
}

// cover lists the packages that were read and that no advisory can be matched
// with. A loose name is answered when a file read with it pins it everywhere, as
// a constraints file does, and a constraints file installs nothing itself.
func (l *lockfiles) cover() {
	// Parse once, then resolve includes separately for each installation.
	byPath := map[string]lockfile{}
	modules := map[string]map[string]string{}
	constrained := map[string]bool{}
	for _, f := range l.files {
		if f.requires != nil {
			modules[f.path] = f.requires
		}
		if f.named || strings.HasSuffix(f.path, ".txt") {
			byPath[f.path] = f
		}
		for _, i := range f.includes {
			// A project's requirements.txt remains an entry point even
			// when another project borrows its pins as constraints.
			if i.constraint && path.Base(i.file) != "requirements.txt" {
				constrained[path.Join(path.Dir(f.path), i.file)] = true
			}
		}
	}
	// A workspace can override both require and replace in its members.
	// We do not resolve the build list, so do not blame a change for
	// a version the workspace may not install.
	for _, work := range l.files {
		if work.workspace == nil {
			continue
		}
		for _, use := range work.workspace.Use {
			member := path.Join(path.Dir(work.path), use.Path, "go.mod")
			requires := modules[member]
			for _, r := range work.workspace.Replace {
				if v := requires[r.Old.Path]; v != "" && (r.Old.Version == "" || r.Old.Version == v) {
					l.replaced[moduleUse{member, r.Old.Path}] = true
				}
			}
		}
	}
	l.constraints = maps.Clone(constrained)
	files := l.files
	l.files = nil
	for _, root := range files {
		if root.named || (constrained[root.path] && strings.HasSuffix(root.path, ".txt")) {
			continue
		}
		l.project(root, byPath)
	}
	// A cycle made only of constraints has no installation root.
	for _, f := range l.files {
		delete(constrained, f.path)
	}
	for p := range constrained {
		if _, ok := byPath[p]; ok && l.failed[p] == "" {
			l.failed[p] = "the constraints have no requirements file to apply to"
		}
	}
}

func (l *lockfiles) project(root lockfile, byPath map[string]lockfile) {
	group := []lockfile{root}
	seen := map[string]bool{root.path: true}
	installs := map[string]bool{root.path: true}
	for n := 0; n < len(group); n++ {
		f := group[n]
		for _, i := range f.includes {
			target := path.Join(path.Dir(f.path), i.file)
			if !i.constraint {
				installs[target] = true
				delete(l.constraints, target)
			}
			next, ok := byPath[target]
			// A file may also have failed as a different kind of lockfile.
			// Only its requirements parse counts for this include.
			if !ok && !i.constraint {
				fingerprint := l.failedContents[target]
				if !l.exists[target] {
					fingerprint = "missing"
				}
				l.unread[includeUse{root.path, target}] = fingerprint
			}
			if ok && !seen[target] {
				seen[target] = true
				group = append(group, next)
			}
		}
	}
	requested, sure := map[string]bool{}, map[string]bool{}
	for _, f := range group {
		maps.Copy(sure, f.sure)
		if len(group) > 1 && installs[f.path] {
			for _, p := range f.packages {
				requested[p.name] = true
			}
			for _, p := range f.loose {
				requested[p.name] = true
			}
		}
	}
	for _, f := range group {
		f.root = root.path
		if !installs[f.path] {
			f.packages = slices.DeleteFunc(slices.Clone(f.packages), func(p pkg) bool { return !requested[p.name] })
		}
		l.files = append(l.files, f)
		add := func(ids []string, says func(int) string) {
			if len(ids) > 0 {
				l.uncovered = append(l.uncovered, uncovered{path: f.root, ids: ids, says: says})
			}
		}
		if len(f.loose) > 0 && installs[f.path] {
			var ids []string
			for _, one := range f.loose {
				if !sure[one.name] {
					ids = append(ids, one.line)
				}
			}
			add(ids, func(n int) string {
				return fmt.Sprintf("%s in %s without an exact version", count(n, "package"), display(f.path))
			})
		}
		foreign := slices.Clone(f.foreign)
		for _, folder := range f.folders {
			// A folder of this repository is the project's own code.
			if inside := path.Join(path.Dir(f.path), folder); path.IsAbs(folder) || inside == ".." || strings.HasPrefix(inside, "../") {
				foreign = append(foreign, folder)
			}
		}
		add(foreign, func(n int) string {
			return fmt.Sprintf("%s in %s from git, a file or a download", count(n, "package"), display(f.path))
		})
		if f.partial != "" {
			// Whatever changes in the file can change what it leaves out.
			ids := append([]string{f.partial}, f.about...)
			for _, p := range f.packages {
				ids = append(ids, p.name+" "+p.version)
			}
			add(ids, func(int) string { return display(f.path) + ", because " + f.partial })
			l.uncovered[len(l.uncovered)-1].whole = true
		}
	}
}
