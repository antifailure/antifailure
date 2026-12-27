package build

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// Context is the set of files a build sees, and a hash of exactly that.
//
// The hash is the point. It is taken over the normalized tar, which means two
// checkouts of the same commit on two machines produce the same value, and a
// rebuild with nothing changed can be skipped without asking the daemon. That
// only works if the tar carries no incidental variation, so modification
// times, owners, and directory order are all fixed rather than copied from the
// filesystem. Every one of those differs between two clones of the same
// repository.
//
// It also puts a bound on what is sent. A repository with a stray four
// gigabyte fixture should fail with a message naming the file, not stream for
// six minutes and then fail inside the daemon.
type Context struct {
	// Root is the directory the context was built from.
	Root string
	// Digest is sha256 of the normalized tar, hex encoded.
	Digest string
	// Files is every path included, sorted, relative and slash separated.
	Files []string
	// Bytes is the total size of the file contents included.
	Bytes int64
	// Excluded counts the paths .dockerignore left out, which is the number
	// worth printing when a build is slower than somebody expected.
	Excluded int
	// Largest names the top level entry holding most of Bytes, and
	// LargestBytes is how much of it that entry is.
	//
	// A build context is almost never large on purpose. It is large because
	// one directory nobody thought about is in it, and the only useful thing
	// to say about a slow build is which directory. Knowing the total is
	// what makes somebody ask; knowing the name is what makes them fix it.
	Largest      string
	LargestBytes int64
	// Worktrees lists the directories left out because each is a git
	// worktree checked out inside this one: another copy of the repository,
	// not a part of it.
	Worktrees []string
	// tarball holds the built archive.
	tarball []byte
}

// Oversized reports whether this context is large enough to be worth
// mentioning, which is a different question from whether it is refused.
//
// The refusal at DefaultMaxBytes catches a mistake so large the build cannot
// work. This catches the mistake that does work, slowly, forever: a context
// under the limit is sent in full on every build, hashed, and held in memory
// twice, and nothing about the run says why it takes four minutes. The
// threshold is set where a source tree stops being plausible. Nothing a
// compiler reads is a quarter of a gigabyte; a directory of dependencies or
// build output is, immediately.
func (c *Context) Oversized() bool { return c.Bytes >= OversizedBytes }

// Explain describes the context in one line, for a build that is about to
// send more than anybody intended.
func (c *Context) Explain() string {
	s := fmt.Sprintf("%s in %d files", humanBytes(c.Bytes), len(c.Files))
	if c.Largest != "" && c.Bytes > 0 {
		s += fmt.Sprintf(", %d%% of it %s", c.LargestBytes*100/c.Bytes, c.Largest)
	}
	return s
}

// ContextOptions configure a context walk.
type ContextOptions struct {
	// Root is the directory to walk.
	Root string
	// Ignore is the .dockerignore to apply. Nil excludes nothing.
	Ignore *Ignore
	// Service names the manifest service this context is for. It appears in
	// error messages, where "the build context for web is too large" is
	// actionable and "the build context is too large" is not.
	Service string
	// MaxBytes is the total size of file contents. Zero uses the default.
	MaxBytes int64
	// MaxFiles is the number of entries. Zero uses the default.
	MaxFiles int
}

// The defaults are generous enough for a real monorepo and small enough that
// hitting one means something is wrong: a build directory that is not ignored,
// or a fixture nobody meant to commit.
const (
	DefaultMaxBytes = 2 << 30 // 2 GiB
	DefaultMaxFiles = 200_000
)

// OversizedBytes is where a build context stops looking like source.
//
// A quarter of a gigabyte. The engine's own tree is 5 MiB of Go; this
// repository's control plane build sent 598 MiB, all but 2 of it a marketing
// site the image has no use for, because the ignore file named the six
// sibling directories its author thought of and not the seventh.
const OversizedBytes int64 = 256 << 20

// maxInt is the largest value an int holds on this platform. The size limits
// above are int64 and a 32 bit build cannot allocate 2 GiB, so the one place
// that converts a byte count to an int checks against this first.
const maxInt = int(^uint(0) >> 1)

func (o ContextOptions) withDefaults() ContextOptions {
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.MaxFiles <= 0 {
		o.MaxFiles = DefaultMaxFiles
	}
	if o.Service == "" {
		o.Service = "this service"
	}
	if o.Ignore == nil {
		o.Ignore = &Ignore{}
	}
	return o
}

// StateDirName is the directory Antifailure keeps its local state in, at the
// root of a repository. NewContext never sends it.
const StateDirName = ".antifailure"

// epoch is the modification time every entry gets.
//
// Not zero, because some tools treat a zero time as missing, and not now,
// because then the digest would change on every run and the cache would never
// hit. A fixed date in the past is unambiguous and stable forever.
var epoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// NewContext walks a directory and builds the context for it.
//
// Symlinks are followed only when they stay inside the root. A link pointing
// outside is dropped rather than resolved, because a build context that reads
// /etc or a sibling checkout is not reproducible on anyone else's machine, and
// it is how a secret from outside the repository ends up in an image layer.
func NewContext(opts ContextOptions) (*Context, error) {
	opts = opts.withDefaults()
	absRoot, err := filepath.Abs(opts.Root)
	if err != nil {
		return nil, err
	}
	ig := opts.Ignore

	type entry struct {
		rel  string
		size int64
		mode fs.FileMode
		link string
	}
	var entries []entry
	var total int64
	excluded := 0
	var worktrees []string
	empty := map[string]bool{}

	walkErr := filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// A file that vanished mid walk is normal in a repository somebody
			// is working in. Anything else is reported.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if p == absRoot {
			return nil
		}
		rel, relErr := filepath.Rel(absRoot, p)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)

		// Antifailure's own state directory is never part of what is built,
		// and no ignore rule can put it back. It holds the state database, the
		// generated secrets file and recordings, and a generated Dockerfile
		// copies the whole context with COPY . ., so a repository with no
		// .dockerignore entry for it baked generated.env into the image. The
		// generated Dockerfile itself is added to the archive from memory, so
		// nothing on disk here is needed. On Windows it was also the cause of
		// af up failing: the walk read state.db-shm while the state database
		// held a lock on it, which Windows enforces on readers.
		if d.IsDir() && d.Name() == StateDirName {
			excluded++
			return fs.SkipDir
		}

		if drop, _ := ig.Excluded(rel, d.IsDir()); drop {
			excluded++
			if d.IsDir() {
				// Skipping the whole subtree is what makes ignoring
				// node_modules fast rather than merely correct. It is skipped
				// only when nothing inside it could be re-included, because
				// pruning a directory that holds an exception is how a file
				// somebody explicitly asked for goes missing with no error.
				if !ig.MayHoldAnException(rel) {
					return fs.SkipDir
				}
				return nil
			}
			return nil
		}
		if d.IsDir() {
			// A git worktree checked out inside the repository is a second
			// copy of the repository, never a part of it. Agents and editors
			// create them in .worktrees, .claude/worktrees and the like, one
			// per task, and they are invisible to the person running the
			// build because git status does not list them as changes. A
			// design partner's monorepo carried 76 GB of them, which turned
			// af up into a refusal at the size limit for a context whose
			// actual source was a small fraction of that. Docker would send
			// them; nothing in them can be what the image is built from.
			if isNestedWorktree(p) {
				excluded++
				worktrees = append(worktrees, rel)
				return fs.SkipDir
			}
			empty[rel] = true
			delete(empty, path.Dir(rel))
			return nil
		}

		info, infoErr := d.Info()
		if infoErr != nil {
			if errors.Is(infoErr, fs.ErrNotExist) {
				return nil
			}
			return infoErr
		}
		mode := info.Mode()

		switch {
		case mode&fs.ModeSymlink != 0:
			target, linkErr := os.Readlink(p)
			if linkErr != nil {
				return nil
			}
			if !withinRoot(absRoot, p, target) {
				// Dropped rather than resolved. A context that reads outside
				// the repository is not reproducible anywhere else, and it is
				// how a file nobody audited ends up in an image layer.
				excluded++
				return nil
			}
			entries = append(entries, entry{rel: rel, mode: mode, link: filepath.ToSlash(target)})
			return nil
		case !mode.IsRegular():
			// Sockets, devices, and named pipes are not source code and Docker
			// cannot use them.
			excluded++
			return nil
		}

		total += info.Size()
		if total > opts.MaxBytes {
			return aferrors.Coded(aferrors.AFBLD003,
				"service", opts.Service,
				"size", "over "+humanBytes(opts.MaxBytes)+" at "+rel,
				"limit", humanBytes(opts.MaxBytes))
		}
		entries = append(entries, entry{rel: rel, size: info.Size(), mode: mode})
		if len(entries) > opts.MaxFiles {
			return aferrors.Coded(aferrors.AFBLD004,
				"service", opts.Service, "count", fmt.Sprint(opts.MaxFiles), "path", rel)
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}

	// A file creates its parents when unpacked. Only a folder with
	// no children left after the ignore rules needs its own entry.
	for _, e := range entries {
		delete(empty, path.Dir(e.rel))
	}
	for dir := range empty {
		if len(entries) >= opts.MaxFiles {
			return nil, aferrors.Coded(aferrors.AFBLD004,
				"service", opts.Service, "count", fmt.Sprint(opts.MaxFiles), "path", dir)
		}
		entries = append(entries, entry{rel: dir + "/", mode: fs.ModeDir | 0755})
	}

	// Sorted, so the archive does not depend on the order the filesystem
	// happened to return. Two clones of one commit must hash the same.
	sort.Slice(entries, func(a, b int) bool { return entries[a].rel < entries[b].rel })

	// Which top level entry the weight is in. Top level rather than deepest,
	// because the fix is a line in .dockerignore and that line names a
	// directory somebody recognizes. "www" is a thing to exclude;
	// "www/node_modules/.pnpm/next@15.5.4/dist" is a thing to stare at.
	byTop := make(map[string]int64, 16)
	for _, e := range entries {
		top, _, nested := strings.Cut(e.rel, "/")
		if !nested {
			top = e.rel
		} else {
			top += "/"
		}
		byTop[top] += e.size
	}
	var largest string
	var largestBytes int64
	for top, n := range byTop {
		// Ties broken by name so two clones report the same thing.
		if n > largestBytes || (n == largestBytes && top < largest) {
			largest, largestBytes = top, n
		}
	}

	// Sized from the walk rather than grown from nothing. A buffer that
	// doubles reallocates twenty times for a 600 MiB context and holds both
	// halves at the peak, so the archive costs a gigabyte of headroom to
	// assemble. The tar layout is arithmetic: one 512 byte header an entry,
	// contents padded up to the next 512, and two empty blocks at the end.
	// A long path adds a PAX header this does not count, which is why Grow
	// is a hint and not a bound.
	hint := int64(2 * 512)
	for _, e := range entries {
		hint += 512 + (e.size+511)/512*512
	}
	var buf bytes.Buffer
	if hint > 0 && hint <= int64(maxInt) {
		buf.Grow(int(hint))
	}
	sum := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(hashOnly{sum}, &buf))

	files := make([]string, 0, len(entries))
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.rel,
			Mode:     int64(normalizeMode(e.mode)),
			ModTime:  epoch,
			Format:   tar.FormatPAX,
			Uid:      0,
			Gid:      0,
			Uname:    "",
			Gname:    "",
			Typeflag: tar.TypeReg,
			Size:     e.size,
		}
		if e.mode.IsDir() {
			hdr.Typeflag = tar.TypeDir
		} else if e.link != "" {
			hdr.Typeflag, hdr.Linkname, hdr.Size = tar.TypeSymlink, e.link, 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if e.link == "" && e.size > 0 {
			if err := copyFileInto(tw, filepath.Join(absRoot, filepath.FromSlash(e.rel)), e.size); err != nil {
				return nil, err
			}
		}
		if !e.mode.IsDir() {
			files = append(files, e.rel)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}

	return &Context{
		Root:         absRoot,
		Digest:       hex.EncodeToString(sum.Sum(nil)),
		Files:        files,
		Bytes:        total,
		Excluded:     excluded,
		Largest:      largest,
		LargestBytes: largestBytes,
		Worktrees:    worktrees,
		tarball:      buf.Bytes(),
	}, nil
}

// isNestedWorktree reports whether a directory is the top of a linked git
// worktree.
//
// A linked worktree's .git is a FILE holding one line, `gitdir: <common
// dir>/worktrees/<name>`. A submodule's .git is also a file, and it points
// into `<superproject>/.git/modules/<name>`, which is source that belongs to
// the build, so the worktrees segment is what decides and a bare .git file is
// not enough. A nested .git DIRECTORY is an independent clone, which a
// repository may vendor on purpose, so it is left alone.
func isNestedWorktree(dir string) bool {
	f, err := os.Open(filepath.Join(dir, ".git")) //nolint:gosec // a path inside the context being walked
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	head := make([]byte, 4096)
	n, _ := io.ReadFull(f, head)
	line := strings.TrimSpace(string(head[:n]))
	target, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return false
	}
	return strings.Contains(filepath.ToSlash(strings.TrimSpace(target)), "/worktrees/")
}

// Tar returns a reader over the archive to send to the daemon.
//
// Over the bytes rather than a copy of them. `strings.NewReader(string(b))`
// reads as a cheap adapter and is a full copy of the archive on every call,
// which for a real monorepo is hundreds of megabytes allocated to hand the
// daemon something it only reads. A bytes.Reader never writes through.
func (c *Context) Tar() io.Reader { return bytes.NewReader(c.tarball) }

// Size is the archive's size in bytes.
func (c *Context) Size() int { return len(c.tarball) }

// Has reports whether a path is in the context, which is how a plan checks for
// a Dockerfile without touching the disk a second time and getting a different
// answer than the build will.
func (c *Context) Has(p string) bool {
	i := sort.SearchStrings(c.Files, p)
	return i < len(c.Files) && c.Files[i] == p
}

// Read returns the content of a file in the context.
//
// It refuses anything the context does not contain, which is the point: a file
// excluded by .dockerignore must not be able to decide how the build works and
// then be missing when the build runs. Reading the directory directly would
// allow exactly that.
func (c *Context) Read(p string) ([]byte, bool) {
	if !c.Has(p) {
		return nil, false
	}
	// Bounded, because this reads configuration files and a caller asking for
	// a hundred megabyte one has made a mistake worth failing on rather than
	// absorbing.
	const maxRead = 4 << 20
	f, err := os.Open(filepath.Join(c.Root, filepath.FromSlash(p)))
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, maxRead))
	if err != nil {
		return nil, false
	}
	return body, true
}

// normalizeMode reduces a file mode to the only distinction that matters
// inside an image, which is whether it is executable.
//
// Copying the real mode would make the digest depend on the umask of whoever
// cloned the repository, so the same commit would produce two different
// digests on two machines and the cache would never hit across them.
func normalizeMode(m fs.FileMode) fs.FileMode {
	if m&0o111 != 0 {
		return 0o755
	}
	return 0o644
}

// withinRoot reports whether a symlink stays inside the context.
func withinRoot(root, linkPath, target string) bool {
	resolved := target
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(filepath.Dir(linkPath), target)
	}
	resolved = filepath.Clean(resolved)
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func copyFileInto(w io.Writer, path string, size int64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	n, err := io.Copy(w, io.LimitReader(f, size))
	if err != nil {
		return err
	}
	if n < size {
		// The file shrank between the walk and the read. The tar header
		// already declares the old size, so the archive would be corrupt;
		// padding keeps it valid and the next build picks up the new content.
		_, err = w.Write(make([]byte, size-n))
	}
	return err
}

// hashOnly adapts a hash to an io.Writer that never fails, so a MultiWriter
// over it cannot short circuit the tar writer.
type hashOnly struct{ w io.Writer }

func (h hashOnly) Write(p []byte) (int, error) {
	_, _ = h.w.Write(p)
	return len(p), nil
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
