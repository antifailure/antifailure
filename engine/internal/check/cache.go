package check

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// cacheFormat tags the key. It is the first thing hashed, so a change to what
// the key covers, made in a later version of this code, produces a different
// key for the same inputs and an old entry can never be mistaken for a hit.
const cacheFormat = "antifailure-check-cache-v1"

// cacheVersion is the version written into an entry file. A file with any other
// version is a miss, the same as a file that cannot be read.
const cacheVersion = 1

// gitTimeout bounds the one git call that names the commit a run was made at.
// The cache never fails on git, so a slow or broken git only costs the SHA.
const gitTimeout = 10 * time.Second

// errNoInputMatch is the reason an inputs glob that matched nothing blocks its
// check. The message names the glob, which is what the person needs to fix.
func errNoInputMatch(pattern string) error {
	return fmt.Errorf("inputs pattern %q matched no files, so there is nothing to key the cache on; fix the pattern or remove inputs", pattern)
}

// cacheKey is the identity of a check's inputs. Two runs with the same key ran
// the same command, against the same files, in the same service image, so a
// pass recorded for one is a valid answer for the other.
//
// Every field is written with a length prefix, so "ab" followed by "c" cannot
// hash the same as "a" followed by "bc". The fields are written in a fixed order,
// and the files last, in the order inputFiles gives them: sorted by their
// cleaned slash path in byte order, so the key does not depend on the operating
// system, the order a glob happened to find files in, or the directory the
// repository was checked out into. Paths are relative to Root for the same
// reason.
//
// digest is the service image digest for a service check and empty for a host
// check. The caller asks the service for it before the command runs, because it
// has to be part of the key before the run.
func cacheKey(s Spec, files []inputFile, digest string) string {
	h := sha256.New()
	writeField(h, cacheFormat)
	writeField(h, s.Name)
	writeField(h, s.Command)
	writeCount(h, len(s.Args))
	for _, a := range s.Args {
		writeField(h, a)
	}
	writeField(h, cleanCwd(s.Cwd))
	writeField(h, s.Service)
	writeField(h, strconv.Itoa(s.ExpectExit))
	writeField(h, digest)
	writeCount(h, len(files))
	for _, f := range files {
		writeField(h, f.rel)
		writeField(h, f.digest)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// writeField writes one string as its length, eight bytes big endian, and then
// its bytes. The length is what stops two adjacent fields from running together.
func writeField(h hash.Hash, s string) {
	writeCount(h, len(s))
	_, _ = io.WriteString(h, s)
}

// writeCount writes a non-negative count in the same fixed width as a length.
func writeCount(h hash.Hash, n int) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(n))
	_, _ = h.Write(b[:])
}

// cleanCwd is the working directory as the key sees it: slash separated and
// cleaned, so "web/" and "web" are the same check. The empty directory is the
// root, written as ".".
func cleanCwd(cwd string) string {
	return path.Clean(filepath.ToSlash(cwd))
}

// inputFile is one file an inputs glob matched, with what the key needs to know
// about it. rel is the cleaned slash path relative to Root. digest is
// "file:" and the SHA-256 of the content for a regular file, or "link:" and the
// target string for a symbolic link.
type inputFile struct {
	rel    string
	digest string
}

// inputFiles is every regular file and symbolic link the globs match, relative
// to root, sorted by path. Each glob must match at least one file, or the whole
// set is refused: a check with nothing to watch cannot say whether anything
// changed, and an empty set would otherwise key to a constant that every later
// run hits.
//
// Only regular files count as content. A directory a glob matches is ignored.
// A symbolic link is never followed: it is recorded by the text of its target,
// so a link that changes is a change. A link whose target resolves outside
// root is an error, because the check would then depend on files the key does
// not hash.
func inputFiles(root string, patterns []string) ([]inputFile, error) {
	seen := map[string]inputFile{}
	for _, p := range patterns {
		segs, err := splitPattern(p)
		if err != nil {
			return nil, err
		}
		matches, err := matchPattern(root, segs)
		if err != nil {
			return nil, err
		}
		if len(matches) == 0 {
			return nil, errNoInputMatch(p)
		}
		for _, f := range matches {
			seen[f.rel] = f
		}
	}
	out := make([]inputFile, 0, len(seen))
	for _, f := range seen {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out, nil
}

// splitPattern checks an inputs glob and splits it into segments. A glob must be
// relative and stay inside the repository, and "**" is only meaningful as a whole
// segment: "a**b" would be silently read as "a*b", which is not what anyone who
// wrote it meant.
func splitPattern(pattern string) ([]string, error) {
	if pattern == "" {
		return nil, errors.New("an inputs pattern is empty")
	}
	if filepath.IsAbs(pattern) || strings.HasPrefix(pattern, "/") {
		return nil, fmt.Errorf("inputs pattern %q must be relative to the directory that holds the manifest", pattern)
	}
	clean := path.Clean(filepath.ToSlash(pattern))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return nil, fmt.Errorf("inputs pattern %q leaves the directory that holds the manifest", pattern)
	}
	segs := strings.Split(clean, "/")
	for _, s := range segs {
		if s != "**" && strings.Contains(s, "**") {
			return nil, fmt.Errorf("inputs pattern %q: ** must be a whole path segment", pattern)
		}
		if _, err := path.Match(s, ""); err != nil {
			return nil, fmt.Errorf("inputs pattern %q is malformed: %w", pattern, err)
		}
	}
	return segs, nil
}

// matchPattern walks the part of root a pattern can reach and returns what it
// matches. The walk starts at the literal leading directories of the pattern,
// so a glob such as "src/**/*.go" never reads the rest of the tree, and it does
// not descend into symbolic links, so nothing outside the tree is entered.
// Without "**" a directory deeper than the pattern cannot match and is skipped.
func matchPattern(root string, segs []string) ([]inputFile, error) {
	literal := 0
	for literal < len(segs)-1 && !hasMeta(segs[literal]) {
		literal++
	}
	base := filepath.Join(append([]string{root}, segs[:literal]...)...)
	recursive := false
	for _, s := range segs {
		if s == "**" {
			recursive = true
		}
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("the repository root cannot be read: %w", err)
	}

	var out []inputFile
	err = filepath.WalkDir(base, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		slash := filepath.ToSlash(rel)
		depth := strings.Count(slash, "/") + 1
		if d.IsDir() {
			if !recursive && depth >= len(segs) {
				return filepath.SkipDir
			}
			return nil
		}
		if !matchSegments(segs, strings.Split(slash, "/")) {
			return nil
		}
		f, err := describe(root, realRoot, p, slash, d)
		if err != nil {
			return err
		}
		out = append(out, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// hasMeta reports whether a path segment contains a glob metacharacter.
func hasMeta(seg string) bool {
	return strings.ContainsAny(seg, "*?[\\")
}

// describe is the key's view of one matched path. A symbolic link is checked to
// resolve inside the repository and then recorded by its target text, without
// reading through it. A regular file is hashed by its content. Any other entry,
// such as a device or a socket, is refused rather than silently ignored, because
// it cannot be keyed.
func describe(root, realRoot, p, rel string, d fs.DirEntry) (inputFile, error) {
	if d.Type()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			return inputFile{}, fmt.Errorf("inputs: the link %s cannot be read: %w", rel, err)
		}
		resolved, err := filepath.EvalSymlinks(p)
		switch {
		case err == nil:
			if !within(realRoot, resolved) {
				return inputFile{}, fmt.Errorf("inputs: %s is a link that resolves outside the repository", rel)
			}
		case !errors.Is(err, fs.ErrNotExist):
			return inputFile{}, fmt.Errorf("inputs: the link %s cannot be followed to check where it goes: %w", rel, err)
		}
		return inputFile{rel: rel, digest: "link:" + target}, nil
	}
	if !d.Type().IsRegular() {
		return inputFile{}, fmt.Errorf("inputs: %s is not a regular file, so it cannot be keyed", rel)
	}
	sum, err := hashFile(p)
	if err != nil {
		return inputFile{}, fmt.Errorf("inputs: %s cannot be read: %w", rel, err)
	}
	return inputFile{rel: rel, digest: "file:" + sum}, nil
}

// hashFile is the SHA-256 of a file's content, hex encoded.
func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// matchSegments reports whether a path's segments match a pattern's. "**" matches
// any number of whole segments, including none; every other segment is matched
// with path.Match, so "*" stays inside one directory.
func matchSegments(pat, p []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(p); i++ {
				if matchSegments(pat[1:], p[i:]) {
					return true
				}
			}
			return false
		}
		if len(p) == 0 {
			return false
		}
		ok, err := path.Match(pat[0], p[0])
		if err != nil || !ok {
			return false
		}
		pat, p = pat[1:], p[1:]
	}
	return len(p) == 0
}

// cacheEntry is what one file holds: the last passing run of one check. The
// name is in the file as well as in the file's own name, so a file that was
// moved or written for another check is recognised and treated as a miss.
type cacheEntry struct {
	V          int       `json:"v"`
	Name       string    `json:"name"`
	Key        string    `json:"key"`
	SHA        string    `json:"sha"`
	At         time.Time `json:"at"`
	DurationMs int64     `json:"durationMs"`
}

// entryPath is where a check's entry lives. The file is named by a hash of the
// check's name, so a name with a slash or a space is still a safe file name.
func entryPath(dir, name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".json")
}

// readEntry returns the stored entry for a check, and whether it is usable. A
// missing, unreadable, corrupt, wrong-version or wrong-name file is a miss, never
// an error: the cache is an optimisation, and a damaged entry must cost one run,
// not a failed check.
func readEntry(dir, name string) (cacheEntry, bool) {
	data, err := os.ReadFile(entryPath(dir, name))
	if err != nil {
		return cacheEntry{}, false
	}
	var e cacheEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return cacheEntry{}, false
	}
	if e.V != cacheVersion || e.Name != name || e.Key == "" {
		return cacheEntry{}, false
	}
	return e, true
}

// writeEntry stores a passing run. It is written to a temporary file in the same
// directory and renamed over the entry, so a reader sees either the old entry or
// the new one and never half of a write. Two processes running the same check
// both write valid entries for the same key, and the last rename wins; there is
// no lock, because either winner is a true record of a pass.
func writeEntry(dir string, e cacheEntry) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := ignoreDir(dir); err != nil {
		return err
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), entryPath(dir, e.Name))
}

// forgetEntry removes a check's entry after a failure. A failure is a result the
// cache must not keep answering for. If an identical key later passes again,
// that pass is recorded fresh; if it fails again, nothing is left to hit.
//
// The reasoning: a key identical to a stored pass means the same inputs. A
// failure with that key means the check is not a pure function of its inputs,
// so the stored pass cannot be trusted to predict the next run. Deleting the
// entry makes the next run execute for real.
func forgetEntry(dir, name string) {
	_ = os.Remove(entryPath(dir, name))
}

// ignoreDir writes a .gitignore inside the cache directory that ignores the
// directory's contents, the file included. It follows the convention the state
// directory uses. af init also adds .antifailure to the repository's .gitignore,
// but a repository that never ran af init still gets its cache kept out of git.
func ignoreDir(dir string) error {
	path := filepath.Join(dir, ".gitignore")
	if _, err := os.Lstat(path); err == nil {
		return nil
	}
	return os.WriteFile(path, []byte("# Antifailure check cache. Never committed.\n*\n"), 0o600) //nolint:gosec // af's own directory
}

// gitHead is the commit root is checked out at, or empty when root is not a git
// repository or git cannot be run. Errors are not reported: a cache entry without
// a commit is still a valid entry, and a report without one prints without it.
func gitHead(root string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// runSpec runs one check, or answers it from the cache when its inputs are
// unchanged since a pass. A check with no inputs always runs, because nothing
// says what it depends on. A check whose inputs cannot be keyed is blocked
// before anything runs.
func (r *Runner) runSpec(ctx context.Context, s Spec) Result {
	start := r.now()
	if len(s.Inputs) == 0 || r.CacheDir == "" {
		return r.finish(s, r.runOne(ctx, s), start)
	}

	// The inputs are resolved before anything else, so a glob that matched
	// nothing blocks the check even when the service digest is not known yet.
	// The command is not run and no entry is written.
	files, err := inputFiles(r.Root, s.Inputs)
	if err != nil {
		return r.finish(s, outcome{blocked: err.Error()}, start)
	}

	// A service check's image is part of its key, and the digest is only known
	// from the running service, so it is asked for first. If it cannot be read,
	// the check runs without the cache: when the service works the check runs
	// and reports its own result, and when it does not the check is blocked the
	// same way it would be without the cache.
	digest, ok := r.keyDigest(ctx, s)
	if !ok {
		return r.finish(s, r.runOne(ctx, s), start)
	}
	key := cacheKey(s, files, digest)

	// --no-cache skips the read only. A fresh pass is still written, so the run
	// after it can be answered from this one.
	if r.ReadCache && !r.NoCache {
		if e, found := readEntry(r.CacheDir, s.Name); found && e.Key == key {
			return r.hit(s, e, digest)
		}
	}

	res := r.finish(s, r.runOne(ctx, s), start)
	switch res.Verdict {
	case VerdictPass:
		// A cache that cannot be written costs the next run its answer and
		// nothing else, so the error is not a reason to fail this check.
		_ = writeEntry(r.CacheDir, cacheEntry{
			V: cacheVersion, Name: s.Name, Key: key, SHA: r.commit(),
			At: start, DurationMs: res.Duration.Milliseconds(),
		})
	case VerdictFail:
		forgetEntry(r.CacheDir, s.Name)
	}
	return res
}

// keyDigest is the image digest a service check's key includes. A host check has
// none, so it returns empty and true. ok is false when a service check's digest
// cannot be read, and the caller runs the check without the cache.
func (r *Runner) keyDigest(ctx context.Context, s Spec) (string, bool) {
	if s.Service == "" {
		return "", true
	}
	if r.Service == nil {
		return "", false
	}
	d, err := r.Service.ImageDigest(ctx, s.Service)
	if err != nil || d == "" {
		return "", false
	}
	return d, true
}

// hit is the Result for a check answered from the cache. Nothing ran, so the
// duration is zero, and the exit status is the expected one, which is the only
// status a pass can have. CachedAt and CachedSHA say when and at which commit the
// recorded pass happened.
func (r *Runner) hit(s Spec, e cacheEntry, digest string) Result {
	return Result{
		Name:        s.Name,
		Verdict:     VerdictPass,
		Command:     displayCommand(s.Command, s.Args),
		Service:     s.Service,
		ExitCode:    s.ExpectExit,
		Cached:      true,
		CachedAt:    e.At,
		CachedSHA:   e.SHA,
		ImageDigest: digest,
	}
}

// commit is the commit root is checked out at, read once per Runner. Empty when
// root is not a git repository.
func (r *Runner) commit() string {
	r.headOnce.Do(func() { r.headSHA = gitHead(r.Root) })
	return r.headSHA
}
