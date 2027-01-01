// Package credentials is the security check family that reads every file git
// tracks and reports a live key or a private key written into one.
//
// It has no pattern list of its own. The shapes come from engine/pkg/livekey,
// the detector the egress sidecar refuses requests with, so the check on the
// tree and the refusal at run time agree about what a key looks like. The
// verify package has a detector too, and it is the wrong one here: it answers
// "could this database value identify a person or an account", so it counts
// sandbox keys, and it accepts any sixteen characters after a prefix.
//
// What this package adds is where the key is, on which line, and whether the
// match is a key at all. The detector was built to stop a request, where a
// wrong refusal costs a retry. Here a wrong finding stops a merge, and the
// functions of the Node addon interface start with the same letters as a Neon
// key, so the two have to be told apart. See judge in judge.go.
//
// It reads the whole tree on every run rather than the change. A key that was
// committed last year still works today.
//
// The value never leaves this package: a finding carries the kind of key, the
// path and the line numbers.
package credentials

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/pkg/livekey"
)

// Name is the family id. It is the one the change package reserved and the
// read_security_findings tool already lists.
const Name = "secret_exposure"

const docs = "concepts/leaked-keys"

const (
	// KeyInRepository is a secret that works against production, in a tracked file.
	KeyInRepository report.PolicyKey = "security.secret_exposure.in_repository"
	// KeyTestPrivateKey is a private key in a test file. Nothing in a private
	// key says whether it is used anywhere, and tests are full of ones made
	// for them, so this warns where the same key in source fails.
	KeyTestPrivateKey report.PolicyKey = "security.secret_exposure.private_key_in_test"
	// KeyInOldTest is a key in a test file that was there before the change, which
	// did not touch the file. Tests of code that looks for keys are full of made up
	// ones, and stopping every change for them stops people who cannot know.
	KeyInOldTest report.PolicyKey = "security.secret_exposure.in_untouched_test"
	// KeyOldPrivate is a private key that was there before the change, which did not
	// touch the file. Nothing in it says whose it is or whether anything trusts it, so
	// nobody can call it live. A key that names its service stays where it was.
	KeyOldPrivate report.PolicyKey = "security.secret_exposure.private_key_untouched"
	// KeyPublic is a live value its provider documents as safe to publish.
	KeyPublic report.PolicyKey = "security.secret_exposure.public_identifier"
	// KeyExcused is a key marked as made up for a test, in a file the change
	// touches, so that somebody looks at it. The ones in every other file are a
	// note, because a warning on every run is one nobody reads.
	KeyExcused report.PolicyKey = "security.secret_exposure.marked_as_test"
	// KeyNotChecked is a tracked file nothing could read.
	KeyNotChecked report.PolicyKey = "security.secret_exposure.not_checked"
)

// maxFile bounds one file. It is the size GitHub refuses a push above, so on
// most repositories nothing reaches it, and what does is reported.
const maxFile = 100 << 20

// serviceAccount is what the detector calls a Google service account key.
const serviceAccount = "GCP service account key"

// privateKey is what it calls a private key that does not say whose it is.
const privateKey = "Private key"

// largeFile is the size above which files are read one at a time, so that
// several of them together do not decide how much memory the run needs.
const largeFile = 8 << 20

// maxNamed bounds how many files, or lines of one file, a finding names.
const maxNamed = 10

// Options is what the family needs from the run it is part of.
type Options struct {
	// Touched reads which files the change touches, so that a marked key in one
	// of them gets looked at. It is asked only when a key is marked.
	Touched func(context.Context) (Touched, error)
	// SinceTarget reads which files a pull request touches, counted from the commit
	// it goes into. It fails when this is no such pull request, and then no key counts
	// as an old one: "not touched" could be a branch compared with itself.
	SinceTarget func(context.Context) (Touched, error)
	// SinceHere is the same for a run on somebody's own machine, which holds back no
	// merge. Only a private key that nobody can name goes by it.
	SinceHere func(context.Context) (Touched, error)
	// Note takes a sentence for the report about something that is not a finding.
	Note func(string)
}

// Touched reports whether the change touches a file, or may do.
type Touched func(path string) bool

type family struct {
	dir     string
	maxFile int64
	opts    Options
}

// New returns the family for the repository dir is in. dir may be any
// directory of the checkout: the whole repository is read from its top.
func New(dir string, opts Options) security.Family {
	return family{dir: dir, maxFile: maxFile, opts: opts}
}

// Name identifies the family.
func (family) Name() string { return Name }

// Surfaces is every surface, because this family reads the tree and not the
// change: no kind of change makes a committed key safe.
func (family) Surfaces() []change.Surface {
	return []change.Surface{
		change.SurfaceSchema, change.SurfaceService, change.SurfaceCode,
		change.SurfaceAsset, change.SurfaceBuild, change.SurfaceDependency,
		change.SurfaceConfig, change.SurfaceInfrastructure, change.SurfacePipeline,
		change.SurfaceManifest, change.SurfaceMasking, change.SurfaceTest,
		change.SurfaceDocs, change.SurfaceEgress, change.SurfaceDatabaseConfig,
		change.SurfaceCapacity, change.SurfaceNetworkRule, change.SurfaceAuth,
		change.SurfaceUnknown,
	}
}

// Checks is the check the family contributes to the plan and the report.
func (family) Checks() []change.Check { return []change.Check{change.CheckSecretExposure} }

// Licensed is empty: every edition gets this.
func (family) Licensed() string { return "" }

// Keys declares the family's policy keys.
func (family) Keys() []security.KeySpec {
	spec := func(key report.PolicyKey, level report.Level) security.KeySpec {
		return security.KeySpec{Key: key, Default: level, Title: titles[key],
			Docs: docs, Exit: security.ExitFor(key)}
	}
	return []security.KeySpec{
		spec(KeyInRepository, report.LevelFail),
		spec(KeyTestPrivateKey, report.LevelWarn),
		spec(KeyInOldTest, report.LevelWarn),
		spec(KeyOldPrivate, report.LevelWarn),
		spec(KeyPublic, report.LevelIgnore),
		spec(KeyExcused, report.LevelWarn),
		spec(KeyNotChecked, report.LevelWarn),
	}
}

var titles = map[report.PolicyKey]string{
	KeyInRepository:   "A live key is written in a file in the repository.",
	KeyTestPrivateKey: "A private key is written in a test file.",
	KeyInOldTest:      "A key is written in a test file that this change does not touch.",
	KeyOldPrivate:     "A private key is written in a file that this change does not touch.",
	KeyPublic:         "A live public identifier is written in a file in the repository.",
	KeyExcused:        "A file this change touches holds a key marked as made up for a test.",
	KeyNotChecked:     "Some files were not checked for leaked keys.",
}

// Probe reads every tracked file and reports the keys in them.
//
// A tree git cannot list is a finding and not an error. The collector turns an
// error into a note, which no policy can act on, and a project that wants an
// unread tree to stop a merge has to be able to say so.
func (f family) Probe(ctx context.Context, in security.Input) ([]report.Finding, error) {
	res := scan(ctx, f.dir, f.maxFile)
	// A project that ignores live keys has nothing to be told about old ones.
	if in.Policy.Level(KeyInRepository) != report.LevelIgnore {
		f.old(ctx, res.hits)
	}
	var out []report.Finding
	var live, excused []hit
	for _, h := range res.hits {
		switch {
		case in.Policy.Level(h.key) == report.LevelIgnore:
		case h.excused:
			excused = append(excused, h)
		default:
			live = append(live, h)
		}
	}
	for _, h := range group(live) {
		out = append(out, h.finding(in.Policy.Level(h.key)))
	}
	if len(excused) > 0 {
		touched := f.touched(ctx, excused)
		if level := in.Policy.Level(KeyExcused); level != report.LevelIgnore && len(touched) > 0 {
			out = append(out, excusedFinding(touched, level))
		}
	}
	if res.pointers > 0 {
		f.opts.Note(fmt.Sprintf("%s%d. The files they stand for are not in git, so this check does not apply to them.",
			notePointers, res.pointers))
	}
	if level := in.Policy.Level(KeyNotChecked); level != report.LevelIgnore && len(res.unread) > 0 {
		out = append(out, unreadFinding(res.unread, level))
	}
	// Beside the findings rather than instead of them: what was found before the
	// run was stopped is still there.
	return out, ctx.Err()
}

// hit is one key at one place.
type hit struct {
	key      report.PolicyKey
	path     string
	provider string
	line     int
	// at is where the key starts in the file, in bytes.
	at int
	// excused reports that a marker beside the key says it was made up.
	excused bool
}

// unread is one thing the scan could not look at.
type unread struct{ path, reason string }

type result struct {
	// files are the tracked files read to the end.
	files  []string
	hits   []hit
	unread []unread
	// pointers is how many files are a note about a file Git LFS keeps.
	pointers int
}

// stopped is the reason for every file a cancelled run did not finish.
const stopped = "the run was stopped first"

// scan reads every file git tracks in the repository dir is in. Everything it
// could not do is in unread, including each file a cancelled run did not reach.
func scan(ctx context.Context, dir string, limit int64) result {
	top, paths, err := tracked(ctx, dir)
	if err != nil {
		reason := err.Error()
		if ctx.Err() != nil {
			reason = stopped
		}
		return result{unread: []unread{{path: "the whole repository", reason: reason}}}
	}

	// Every file is opened through this, which refuses a path that leaves the
	// repository. The files can be a stranger's.
	root, err := os.OpenRoot(top)
	if err != nil {
		return result{unread: []unread{{path: "the whole repository", reason: why(err)}}}
	}
	defer func() { _ = root.Close() }()

	var (
		mu    sync.Mutex
		large sync.Mutex
		wg    sync.WaitGroup
		res   result
		work  = make(chan string)
	)
	for range min(runtime.NumCPU(), 8) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range work {
				hits, pointer, read, reason := scanFile(ctx, root, path, limit, &large)
				mu.Lock()
				res.hits = append(res.hits, hits...)
				if pointer {
					res.pointers++
				}
				if reason != "" {
					res.unread = append(res.unread, unread{path: display(path), reason: reason})
				} else if read {
					res.files = append(res.files, path)
				}
				mu.Unlock()
			}
		}()
	}
	for _, path := range paths {
		work <- path
	}
	close(work)
	wg.Wait()

	sort.Strings(res.files)
	sort.Slice(res.unread, func(i, j int) bool { return res.unread[i].path < res.unread[j].path })
	return res
}

// scanFile reads one tracked path. reason is why some of it may be unread, and
// is never a reason not to look at the rest: whatever bytes there are get
// scanned. A submodule that is not checked out is neither read nor a failure: it
// is another repository, and git keeps only a commit id for it here.
func scanFile(ctx context.Context, root *os.Root, path string, limit int64, large *sync.Mutex) (hits []hit, pointer, read bool, reason string) {
	if ctx.Err() != nil {
		return nil, false, false, stopped
	}
	name := filepath.FromSlash(path)
	info, err := root.Lstat(name)
	if err != nil {
		return nil, false, false, why(err)
	}
	var body []byte
	switch {
	case info.IsDir():
		// Git leaves an empty directory for a submodule it did not fetch.
		if inside, readErr := fs.ReadDir(root.FS(), path); readErr != nil || len(inside) > 0 {
			return nil, false, false, "it is a directory in this checkout"
		}
		return nil, false, false, ""
	case info.Mode()&fs.ModeSymlink != 0:
		// What git stores for a link is the text of its target. Following it
		// could read a file outside the repository.
		target, linkErr := root.Readlink(name)
		if linkErr != nil {
			return nil, false, false, why(linkErr)
		}
		body = []byte(target)
	case !info.Mode().IsRegular():
		return nil, false, false, "it is not a regular file"
	default:
		if info.Size() > largeFile {
			large.Lock()
			defer large.Unlock()
		}
		if body, err = readUpTo(root, name, limit); err != nil {
			reason = why(err)
		} else if int64(len(body)) > limit {
			body, reason = body[:limit], fmt.Sprintf("only its first %d MB were read", limit>>20)
		}
	}
	hits, problem, finished := scanBody(ctx, body, path)
	switch {
	case !finished:
		reason = stopped
	case reason == "":
		reason = problem
	}
	return hits, isLFSPointer(body), reason == "", reason
}

// readUpTo reads a file to one byte past the limit, and returns what it got
// beside an error that came later.
func readUpTo(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

// why is the reason a file could not be read, without its path: the caller has
// the path and decides how to show it.
func why(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "it is missing from this checkout"
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	return "it could not be opened"
}

// tracked lists what git tracks in the repository dir is in, including the
// submodules that are checked out, relative to the top.
//
// The index is the list of what the repository publishes. Ignored files are
// left alone, and so are untracked ones: a CI job writes its own short lived
// cloud credentials into the workspace, and nobody committed those.
func tracked(ctx context.Context, dir string) (string, []string, error) {
	out, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", nil, err
	}
	top := strings.TrimRight(string(out), "\r\n")
	out, err = git(ctx, top, "ls-files", "-z", "--cached", "--recurse-submodules")
	if err != nil {
		return "", nil, err
	}
	var paths []string
	seen := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		// A file in a merge conflict is listed once for each side.
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return "", nil, errors.New("git tracks no files here")
	}
	return top, paths, nil
}

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd, err := projectgit.Command(ctx, dir, args...)
	if err != nil {
		said, _, _ := strings.Cut(err.Error(), "\n")
		return nil, fmt.Errorf("git could not list its files: %s", said)
	}
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	said, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
	if said == "" {
		said = err.Error()
	}
	return nil, fmt.Errorf("git could not list its files: %s", said)
}

// grouped is every line of one file that holds the same kind of key.
type grouped struct {
	hit
	lines []int
}

func group(hits []hit) []grouped {
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.path != b.path {
			return a.path < b.path
		}
		if a.provider != b.provider {
			return a.provider < b.provider
		}
		if a.key != b.key {
			return a.key < b.key
		}
		return a.line < b.line
	})
	var out []grouped
	for _, h := range hits {
		if n := len(out); n > 0 && out[n-1].path == h.path &&
			out[n-1].provider == h.provider && out[n-1].key == h.key {
			if lines := out[n-1].lines; lines[len(lines)-1] != h.line {
				out[n-1].lines = append(lines, h.line)
			}
			continue
		}
		out = append(out, grouped{hit: h, lines: []int{h.line}})
	}
	return out
}

func (g grouped) finding(level report.Level) report.Finding {
	var lines []string
	for _, n := range g.lines[:min(len(g.lines), maxNamed)] {
		lines = append(lines, strconv.Itoa(n))
	}
	on := "line " + lines[0]
	if more := len(g.lines) - len(lines); more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}
	if len(lines) > 1 {
		on = "lines " + strings.Join(lines, ", ")
	}
	path := display(g.path)
	f := report.Finding{
		// The path is text somebody else chose, so the report must not read it
		// as markup.
		FromPage: true,
		Rule:     string(g.key), Level: level, Title: titles[g.key], Count: len(g.lines),
		Where: path + ":" + lines[0],
	}
	const testKey = " If it was made up for a test, write \"" + marker + "\" on the same line or the line above."
	switch g.key {
	case KeyPublic:
		f.Detail = fmt.Sprintf("%s, %s: %s. The provider treats it as public, and it points at your live account.", path, on, g.provider)
		f.Fix = "Load it from an environment variable, so a preview does not use the live account."
	case KeyInOldTest:
		f.Detail = fmt.Sprintf("%s, %s: %s. It was there before this change. The value is not shown.", path, on, g.provider)
		f.Fix = "If it was ever real, revoke it: anyone who can read the repository can use it." + testKey
	case KeyOldPrivate:
		f.Detail = fmt.Sprintf("%s, %s: %s. It was there before this change. Whether anything uses it is not known. The value is not shown.", path, on, g.provider)
		f.Fix = "If anything real trusts this key, replace it and take it out of the repository." + testKey
	case KeyTestPrivateKey:
		f.Detail = fmt.Sprintf("%s, %s: %s. The value is not shown.", path, on, g.provider)
		f.Fix = "If anything real trusts this key, replace it and take it out of the repository." + testKey
	default:
		f.Detail = fmt.Sprintf("%s, %s: %s. Anyone who can read the repository can use it. The value is not shown.", path, on, g.provider)
		f.Fix = "Revoke the key first: deleting the line leaves it in the git history. Then load the new one from an environment variable." + testKey
	}
	return f
}

// The first words of each note. They are fixed, because the report sorts notes by
// how they start.
const (
	noteMarked   = "Keys marked as made up for a test: "
	notePointers = "Git LFS pointers read: "
	noteUnknown  = "The change could not be read, so every key marked as made up for a test has to be looked at: "
)

// programText is a file of code, by its name. Settings that lie in a folder called
// test, for an environment of that name, can hold a key that is used.
var programText = regexp.MustCompile(`(?i)\.(?:[cm]?[jt]sx?|vue|svelte|go|py|rb|php|java|kts?|scala|cs|fs|vb|rs|swift|m|mm|c|cc|cpp|h|hpp|ex|exs|erl|clj|dart|lua|pl|r|jl|hs|ml)$`)

// old moves two kinds of key that the change does not touch to policy keys of their
// own: one in the code of a test, and a private key that nobody can name, in any file.
// A Google service account key says whose it is, so nobody made it up and it stays
// where it was. When nobody can say what the change touches, all stay.
func (f family) old(ctx context.Context, hits []hit) {
	// Each is read once, and only when there is a key to ask about.
	target, here := once(ctx, f.opts.SinceTarget), once(ctx, f.opts.SinceHere)
	for i, h := range hits {
		if h.excused || h.key != KeyInRepository || h.provider == serviceAccount {
			continue
		}
		inTest := programText.MatchString(h.path) && change.SurfaceOf(h.path, nil) == change.SurfaceTest
		if !inTest && h.provider != privateKey {
			continue
		}
		touched := target()
		if touched == nil && h.provider == privateKey {
			touched = here()
		}
		switch {
		case touched == nil || touched(h.path):
		case inTest:
			hits[i].key = KeyInOldTest
		default:
			hits[i].key = KeyOldPrivate
		}
	}
}

// once asks at the first call and keeps the answer, which is nothing when it could
// not be had.
func once(ctx context.Context, ask func(context.Context) (Touched, error)) func() Touched {
	return sync.OnceValue(func() Touched {
		if ask == nil {
			return nil
		}
		touched, err := ask(ctx)
		if err != nil {
			return nil
		}
		return touched
	})
}

// touched puts every marked key in a note, and returns the ones in files the
// change touches. When nobody can say which those are, it returns all of them.
func (f family) touched(ctx context.Context, marked []hit) []hit {
	sort.Slice(marked, func(i, j int) bool {
		if marked[i].path != marked[j].path {
			return marked[i].path < marked[j].path
		}
		return marked[i].line < marked[j].line
	})
	f.opts.Note(fmt.Sprintf("%s%d, at %s.", noteMarked, len(marked), places(marked, inNote)))
	isTouched, err := f.opts.Touched(ctx)
	if err != nil {
		f.opts.Note(noteUnknown + err.Error())
		return marked
	}
	var out []hit
	for _, h := range marked {
		if isTouched(h.path) {
			out = append(out, h)
		}
	}
	return out
}

func places(hits []hit, show func(string) string) string {
	var named []string
	for _, h := range hits[:min(len(hits), maxNamed)] {
		named = append(named, fmt.Sprintf("%s:%d", show(h.path), h.line))
	}
	if more := len(hits) - maxNamed; more > 0 {
		named = append(named, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(named, ", ")
}

// plainPath is a path with nothing in it a report could read as markup. A note
// has no field to say that it quotes somebody.
var plainPath = regexp.MustCompile(`^[A-Za-z0-9._/() +-]+$`)

func inNote(path string) string {
	if shown := display(path); plainPath.MatchString(shown) {
		return shown
	}
	return "a file with an unusual name"
}

func excusedFinding(hits []hit, level report.Level) report.Finding {
	return report.Finding{
		FromPage: true, Rule: string(KeyExcused), Level: level, Title: titles[KeyExcused],
		Detail: fmt.Sprintf("Marked \"%s\", so not reported as leaked: %d. %s.", marker, len(hits), places(hits, display)),
		Fix:    "Check that it does not work anywhere real.",
		Count:  len(hits), Where: fmt.Sprintf("%s:%d", display(hits[0].path), hits[0].line),
	}
}

func unreadFinding(files []unread, level report.Level) report.Finding {
	var named []string
	for _, u := range files[:min(len(files), maxNamed)] {
		named = append(named, u.path+" ("+u.reason+")")
	}
	if more := len(files) - len(named); more > 0 {
		named = append(named, fmt.Sprintf("and %d more", more))
	}
	return report.Finding{
		FromPage: true, Rule: string(KeyNotChecked), Level: level, Title: titles[KeyNotChecked],
		Detail: "A key in one of these would not be found: " + strings.Join(named, ", ") + ".",
		Fix:    "Make all of it readable in this checkout and run the check again.",
		Count:  len(files), Where: files[0].path,
	}
}

// display is a path as a finding shows it. A path is text somebody chose, so
// it can hold a key itself, or a line break that would end the line it is in.
func display(path string) string {
	if len(livekey.Scan(path, "")) > 0 {
		return "a file whose name holds a key"
	}
	if quoted := strconv.Quote(path); quoted != `"`+path+`"` {
		return quoted
	}
	return path
}
