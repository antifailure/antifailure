package check

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/privatefs"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
)

// cacheFormat tags the key. It is the first thing hashed, so a change to what
// the key covers, made by a new release, produces a different
// key for the same inputs and an old entry can never be mistaken for a hit.
const cacheFormat = "antifailure-check-cache-v2"

// cacheVersion is the version written into an entry file. A file with any other
// version is ignored as tampered, the same as a file that cannot be read.
const cacheVersion = 2

// cacheTamperedNote is what a result says when an entry for its check was present
// but failed its integrity check. The check ran in place of the entry.
const cacheTamperedNote = "a cached result for this check failed its integrity check and was ignored; the check ran"

// inputChangedNote is what a passing result says when its inputs, or the service
// image, changed while the check ran, or could not be read again after it. The
// pass is shown but not stored.
const inputChangedNote = "an input changed while the check ran, so the result was not cached"

// errDigestUnreadable is the reason the key cannot be computed again after a run
// when a service check's image digest cannot be read.
var errDigestUnreadable = errors.New("the service image digest could not be read after the run")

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
//
// env is the check's declared environment, one fingerprint per name (see
// envFingerprints). It comes after the files, so the fields above keep their
// order. A value the engine's environment holds changes the key through its
// fingerprint, and a name the check does not declare does not appear at all.
func cacheKey(s Spec, files []inputFile, digest string, env []envFingerprint) string {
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
	if s.Image != "" {
		writeField(h, "image:"+s.Image)
	}
	writeCount(h, len(files))
	for _, f := range files {
		writeField(h, f.rel)
		writeField(h, f.digest)
	}
	writeCount(h, len(env))
	for _, e := range env {
		writeField(h, e.name)
		if !e.set {
			writeField(h, "unset")
			continue
		}
		writeField(h, "set")
		writeField(h, e.mac)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// envFingerprint is what the key holds about one environment variable a check
// declares: its name, whether the engine's environment sets it, and when it does,
// the HMAC-SHA256 of its value under the cache key, hex encoded. The value itself
// never enters the key, an entry or a result, so a key on disk or in a report
// cannot be used to read the variable back.
type envFingerprint struct {
	name string
	set  bool
	mac  string
}

// envFingerprints is the fingerprint of every name in names, sorted and with
// duplicates removed, so the order a manifest lists them in does not matter. The
// values are read through lookup and authenticated with macKey, the per-repository
// key. A name that is not set has no MAC.
func envFingerprints(names []string, lookup func(string) (string, bool), macKey []byte) []envFingerprint {
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	var out []envFingerprint
	for i, name := range sorted {
		if i > 0 && sorted[i-1] == name {
			continue
		}
		fp := envFingerprint{name: name}
		if v, ok := lookup(name); ok {
			fp.set = true
			m := hmac.New(sha256.New, macKey)
			writeField(m, v)
			fp.mac = hex.EncodeToString(m.Sum(nil))
		}
		out = append(out, fp)
	}
	return out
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
// "file:" and the SHA-256 of the content for a regular file, or, for a symbolic
// link, "link:" and the target string, then ">file:" and the SHA-256 of the file
// the link resolves to.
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
// A symbolic link is keyed by its target text and by the content of the file it
// resolves to (see describe). The glob walk itself does not descend into links.
// A link that is dangling, resolves to a directory, or resolves outside root is
// an error, because the check would then depend on something the key cannot hash.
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
		if d.Type()&fs.ModeSymlink != 0 {
			if err := dirLinkError(p, slash, depth, segs, recursive); err != nil {
				return err
			}
		}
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

// dirLinkError refuses a symbolic link that resolves to a directory when files
// behind it could match the pattern. The walk does not follow links, so such a
// directory would be skipped and its files would be missing from the key. A
// recursive pattern can match anything beneath the link. A non-recursive pattern
// can match beneath it only when the link is shallower than the pattern. A link
// at the pattern's full depth is matched on its own name, and that case keeps
// the error describe gives it. A link that does not resolve, or resolves to
// something other than a directory, is not this error.
func dirLinkError(p, rel string, depth int, segs []string, recursive bool) error {
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return nil
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return nil
	}
	if !recursive && depth >= len(segs) {
		return nil
	}
	return fmt.Errorf("inputs: %s is a link to a directory, so the files behind it cannot be keyed; name the files, or point the pattern at the real directory", rel)
}

// hasMeta reports whether a path segment contains a glob metacharacter.
func hasMeta(seg string) bool {
	return strings.ContainsAny(seg, "*?[\\")
}

// describe is the key's view of one matched path. A symbolic link is followed to
// the file it names, and that file must be a regular file inside the repository.
// The link is keyed by its target text and by the SHA-256 of the file it resolves
// to, so repointing the link and changing the file behind it both change the key.
// A dangling link, a link to a directory, and a link to anything else cannot be
// keyed and are refused. Any other entry, such as a device or a socket, is refused
// rather than silently ignored.
func describe(root, realRoot, p, rel string, d fs.DirEntry) (inputFile, error) {
	if d.Type()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			return inputFile{}, fmt.Errorf("inputs: the link %s cannot be read: %w", rel, err)
		}
		resolved, err := filepath.EvalSymlinks(p)
		if errors.Is(err, fs.ErrNotExist) {
			return inputFile{}, fmt.Errorf("inputs: the link %s is dangling, so there is nothing to key it on", rel)
		}
		if err != nil {
			return inputFile{}, fmt.Errorf("inputs: the link %s cannot be followed to check where it goes: %w", rel, err)
		}
		if !within(realRoot, resolved) {
			return inputFile{}, fmt.Errorf("inputs: %s is a link that resolves outside the repository", rel)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return inputFile{}, fmt.Errorf("inputs: the link %s cannot be read: %w", rel, err)
		}
		if info.IsDir() {
			return inputFile{}, fmt.Errorf("inputs: %s is a link to a directory, and a link to a directory cannot be keyed", rel)
		}
		if !info.Mode().IsRegular() {
			return inputFile{}, fmt.Errorf("inputs: the link %s does not resolve to a regular file, so it cannot be keyed", rel)
		}
		sum, err := hashFile(resolved)
		if err != nil {
			return inputFile{}, fmt.Errorf("inputs: the link %s points at a file that cannot be read: %w", rel, err)
		}
		return inputFile{rel: rel, digest: "link:" + target + ">file:" + sum}, nil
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

// InputMatches reports whether a file, by its path from the directory that holds
// the manifest, is one an inputs pattern names. The file need not exist, so a
// deleted one can be asked about.
func InputMatches(pattern, file string) (bool, error) {
	segs, err := splitPattern(pattern)
	if err != nil {
		return false, err
	}
	return matchSegments(segs, strings.Split(path.Clean(file), "/")), nil
}

// cacheEntry is what one file holds: the last passing run of one check. The
// name is in the file as well as in the file's own name, so a file that was
// moved or written for another check is recognized and treated as tampered.
//
// Repo is the repository the entry was written for, and MAC authenticates every
// other field, Repo included, under the user's key. A file that a pull request
// or a copy put in place cannot carry a MAC that verifies, so no field of it is
// used until the MAC has been checked.
type cacheEntry struct {
	Prefixes   string    `json:"prefixes,omitempty"`
	V          int       `json:"v"`
	Repo       string    `json:"repo"`
	Name       string    `json:"name"`
	Key        string    `json:"key"`
	SHA        string    `json:"sha"`
	At         time.Time `json:"at"`
	DurationMs int64     `json:"durationMs"`
	MAC        string    `json:"mac"`
}

// entryStatus is what reading an entry found. A missing file is a miss, a file
// that verifies is a hit, and a file that is present but does not verify is
// tampered: the check runs, and the result says so.
type entryStatus int

const (
	entryMiss entryStatus = iota
	entryHit
	entryTampered
)

// entryMAC is the HMAC-SHA256, hex encoded, over every field of an entry except
// MAC itself. Each field is length prefixed, so no two entries can encode alike.
func entryMAC(e cacheEntry, macKey []byte) string {
	m := hmac.New(sha256.New, macKey)
	writeField(m, cacheFormat)
	writeField(m, strconv.Itoa(e.V))
	writeField(m, e.Repo)
	writeField(m, e.Name)
	writeField(m, e.Key)
	writeField(m, e.SHA)
	writeField(m, strconv.FormatInt(e.At.UnixNano(), 10))
	writeField(m, strconv.FormatInt(e.DurationMs, 10))
	if e.Prefixes != "" {
		writeField(m, e.Prefixes)
	}
	return hex.EncodeToString(m.Sum(nil))
}

// entryPath is where a check's entry lives. The file is named by a hash of the
// check's name, so a name with a slash or a space is still a safe file name.
func entryPath(dir, name string) string {
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".json")
}

// readEntry returns the stored entry for a check and what it is. A missing file is
// a miss. A file that cannot be read, is not JSON, or whose MAC does not verify
// under macKey is tampered, and so is one whose version, name or repository is
// not the expected one. Tampered is never an error: the check runs in its place.
// Nothing but the MAC is trusted until the MAC has verified.
func readEntry(dir, name, repoID string, macKey []byte) (cacheEntry, entryStatus) {
	data, err := os.ReadFile(entryPath(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return cacheEntry{}, entryMiss
	}
	if err != nil {
		return cacheEntry{}, entryTampered
	}
	var e cacheEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return cacheEntry{}, entryTampered
	}
	if !hmac.Equal([]byte(e.MAC), []byte(entryMAC(e, macKey))) {
		return cacheEntry{}, entryTampered
	}
	if e.V != cacheVersion || e.Name != name || e.Repo != repoID || e.Key == "" {
		return cacheEntry{}, entryTampered
	}
	return e, entryHit
}

// writeEntry stores a passing run, with its MAC under macKey. It is written to a
// temporary file in the same directory and renamed over the entry, so a reader
// sees either the old entry or the new one and never half of a write. Two
// processes running the same check both write valid entries for the same key,
// and the last rename wins; there is no lock, because either winner is a true
// record of a pass.
func writeEntry(dir string, e cacheEntry, macKey []byte) error {
	return storeEntry(dir, e, macKey, nil)
}

func storeEntry(dir string, e cacheEntry, macKey []byte, b *runStorage) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	e.MAC = entryMAC(e, macKey)
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	size := int64(len(data))
	if b != nil && size > b.limit-b.used {
		return fmt.Errorf("recording storage limit reached")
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
	path := entryPath(dir, e.Name)
	if err := privatefs.Replace(tmp.Name(), path); err != nil {
		return err
	}
	if b != nil {
		b.used += size - b.sizes[path]
		b.sizes[path] = size
	}
	return nil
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

// gitHead is the commit root is checked out at, or empty when root is not a git
// repository or git cannot be run. Errors are not reported: a cache entry without
// a commit is still a valid entry, and a report without one prints without it.
func gitHead(root string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	out, err := projectgit.Output(ctx, root, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// runSpec runs one check, or answers it from the cache when its inputs are
// unchanged since a pass. A check with no inputs always runs, because nothing
// says what it depends on. A check whose inputs cannot be keyed is blocked
// before anything runs.
//
// The key is computed before the run, and a pass is stored only if the key is
// computed again after the run and is the same. That second check covers the
// inputs and, for a service check, the image digest. A change made and reverted
// between the two computations is not seen: the cache vouches that the inputs
// matched before and after the run, not that they were stable during it. A check
// that fails removes its entry, as it always did.
func (r *Runner) runSpec(ctx context.Context, s Spec) Result {
	start := r.now()

	// The environment refusals come before the cache is read and before any key
	// is computed. A refused host check is blocked here and nothing in the cache
	// is touched: no read, no forget and no store. runOnHost checks the same
	// refusals again, so a check that reaches it another way is still refused.
	if s.Service == "" {
		if why := r.envRefusal(s); why != "" {
			return r.finish(s, outcome{blocked: why}, start)
		}
	}
	if len(s.Inputs) == 0 || !r.cacheOn() {
		return r.finish(s, r.runOne(ctx, s), start)
	}

	// The inputs are resolved before anything else, so a glob that matched
	// nothing blocks the check even when the service digest is not known yet.
	// The command is not run and no entry is written.
	files, err := inputFiles(r.Root, s.Inputs)
	if err != nil {
		return r.finish(s, outcome{blocked: err.Error()}, start)
	}

	// Files and the image digest cannot tell us whether live records still exist.
	if s.needsServiceEvidence() {
		return r.finish(s, r.runOne(ctx, s), start)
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
	key := cacheKey(s, files, digest, r.envPrints(s))

	// --no-cache skips the read only. A fresh pass is still written, so the run
	// after it can be answered from this one. An entry that fails its integrity
	// check is not an answer: the check runs, and the result says why.
	var note string
	if r.ReadCache && !r.NoCache {
		e, status := readEntry(r.CacheDir, s.Name, r.RepoID, r.CacheKey)
		switch {
		case status == entryHit && e.Key == key:
			res := r.hit(s, e, digest)
			res.InputsKey = key
			return res
		case status == entryTampered:
			note = cacheTamperedNote
		}
	}

	res := r.finish(s, r.runOne(ctx, s), start)
	res.CacheNote = note
	res.InputsKey = key
	switch res.Verdict {
	case VerdictPass:
		// A command that changed an input while it ran must not get its pass
		// stored under the key of the old content. The key is computed again
		// now, and the pass is stored only when it is the same key. A key that
		// changed, or that cannot be computed, removes any entry for this check,
		// so an older pass cannot answer later either.
		if again, err := r.keyNow(ctx, s); err != nil || again != key {
			forgetEntry(r.CacheDir, s.Name)
			res.CacheNote = inputChangedNote
			return res
		}
		// A cache that cannot be written costs the next run its answer and
		// nothing else, so the error is not a reason to fail this check.
		_ = writeEntry(r.CacheDir, cacheEntry{
			V: cacheVersion, Repo: r.RepoID, Name: s.Name, Key: key, SHA: r.commit(),
			At: start, DurationMs: res.Duration.Milliseconds(),
		}, r.CacheKey)
	case VerdictFail:
		forgetEntry(r.CacheDir, s.Name)
	}
	return res
}

// keyNow computes a check's key from the inputs and the service digest as they
// are at this moment. It is the same key runSpec computes before the run, so
// comparing the two says whether anything the key covers changed while the
// command ran. An unreadable digest is an error, because a key without it is not
// the key of the run.
func (r *Runner) keyNow(ctx context.Context, s Spec) (string, error) {
	files, err := inputFiles(r.Root, s.Inputs)
	if err != nil {
		return "", err
	}
	digest, ok := r.keyDigest(ctx, s)
	if !ok {
		return "", errDigestUnreadable
	}
	return cacheKey(s, files, digest, r.envPrints(s)), nil
}

// envPrints is the environment part of a check's key, read from the runner's
// environment and authenticated with the per-repository key.
func (r *Runner) envPrints(s Spec) []envFingerprint {
	return envFingerprints(s.Env, r.lookupEnv, r.CacheKey)
}

// lookupEnv reads one variable from the runner's environment. LookupEnv is the
// test seam; without it the engine's own environment is read.
func (r *Runner) lookupEnv(name string) (string, bool) {
	if r.LookupEnv != nil {
		return r.LookupEnv(name)
	}
	return os.LookupEnv(name)
}

// envRefusal is the reason a host check may not run because of its declared
// environment, or empty when it may. It is the one place these refusals are
// decided, so runSpec, before the cache, and runOnHost, before the command,
// cannot disagree. A check with no env is never refused here.
func (r *Runner) envRefusal(s Spec) string {
	if r.EnvBlocked != "" && len(s.Env) > 0 {
		return r.EnvBlocked
	}
	for _, name := range s.Env {
		for _, secret := range slices.Sorted(maps.Keys(r.RefusedBy)) {
			if isRefusedName(name, []string{secret}) {
				return fmt.Sprintf(
					"the check names %s in env, which %s on the base branch uses as a secret or without a value, so it was not run; "+
						"give the check a variable with a name of its own, or give this one a value in that file if it is no secret",
					name, r.RefusedBy[secret])
			}
		}
		if isRefusedName(name, r.Refused) || DeclaredEnvRefused(name) {
			return fmt.Sprintf(
				"the check names %s in env, which is one of the engine's own credentials, so it was not run", name)
		}
	}
	return ""
}

// cacheOn reports whether the result cache can be used at all. It needs a
// directory, a key of the right size and the repository's identity. Without any
// one of them every check runs, as it does with no cache.
func (r *Runner) cacheOn() bool {
	return r.CacheDir != "" && len(r.CacheKey) == cacheKeySize && r.RepoID != ""
}

// keyDigest is the image digest a service check's key includes. A host check has
// none, so it returns empty and true. ok is false when a service check's digest
// cannot be read, and the caller runs the check without the cache.
func (r *Runner) keyDigest(ctx context.Context, s Spec) (string, bool) {
	// An image check depends on a live database and an install in a fresh
	// volume. A tag and the files on disk cannot identify either one.
	if s.Image != "" {
		return "", false
	}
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
