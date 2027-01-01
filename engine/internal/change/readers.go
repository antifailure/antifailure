package change

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Reader is a check that reads what a change adds to a file.
type Reader string

const (
	CodeReview      Reader = "code review"
	DependencyCheck Reader = "dependency check"
)

// Kind is what a file is. Git's tree says so, and never the lines of a diff.
type Kind string

const (
	KindFile      Kind = "file"
	KindLink      Kind = "link"
	KindSubmodule Kind = "submodule"
	// KindPointer is what Git LFS keeps in place of a file.
	KindPointer Kind = "pointer"
)

// assignReaders decides for every file who reads it, or why nobody does. It is
// the only place that decides this. The checks take their files from it, and so
// does the report that names what was not read, so no file falls between them.
//
// A file is for a check when the built in rules or the project's own say so.
// The project's own are those of the base, because a change can write its own.
func assignReaders(files []File, rules *schema.Change) {
	modules := slices.ContainsFunc(files, func(f File) bool {
		return path.Base(f.Path) == ".gitmodules" || path.Base(f.OldPath) == ".gitmodules"
	})
	for i := range files {
		f := &files[i]
		f.For, f.NotRead, f.Hides, f.LeftOut = f.readers(rules), "", false, false
		f.LinksTo, f.Accepted = "", false
		was := readersOf(f.before(), f.WasScript, rules)
		if f.was = nil; f.Status == StatusRenamed {
			f.was = was
		}
		// What the review never read is no loss to it. A file can come to another
		// check with this change, and the review has read it all along.
		if !slices.Contains(was, CodeReview) && f.Status != StatusDeleted {
			f.RemovedLines, f.RemovedCut = nil, false
		}
		// Moved to a folder of tests, it is still the application that loses it.
		f.Aside = len(f.For) > 0 && len(readersByRule(f.Path, rules)) == 0 && len(readersByRule(f.before(), rules)) == 0
		f.MayWait = f.Aside && mayWait(f.Path) && (!slices.Contains(f.was, CodeReview) || mayWait(f.before()))
		// Whoever accepted the path looked at what the base has there, so neither a new
		// file nor one that was moved to it is let go.
		f.MayLack = accepts(rules, f.Path) && f.Status != StatusRenamed && f.Kind == KindFile && f.wasKind == KindFile
		why, anyFile := f.unreadable()
		switch {
		case f.Kind == KindSubmodule && f.Status != StatusDeleted && !f.unseen:
			// One sent to another address is not the one that was accepted.
			f.NotRead = WhyASubmodule(f.Path, modules)
			if named := accepts(rules, f.Path); named && f.wasKind != "" && f.wasKind != KindSubmodule {
				f.NotRead = "it is a submodule, and its files are in another repository" + f.acceptedAnother()
			} else {
				f.Accepted = named && !modules && !f.edited
			}
			f.Hides = !f.Accepted
			if f.edited {
				f.NotRead = "it is a submodule with edits that are not committed, and no check looks into it"
			}
		case why != "" && (anyFile || len(f.For) > 0):
			f.NotRead, f.Hides = why, true
			if f.mayBeAccepted() {
				named := accepts(rules, f.Path)
				same := f.wasKind == f.Kind && (f.Kind != KindFile || f.wasUnreadable)
				f.Accepted, f.Hides = named && same, !named || !same
				if named && !same {
					f.NotRead += f.acceptedAnother()
				} else {
					f.NotRead += HowToAccept(f.Path)
				}
			}
		case len(f.For) == 0:
			f.NotRead = "no check reads a file of this kind"
			f.LeftOut = f.Status != StatusDeleted && (f.Script || isSource(f.Path))
		}
	}
}

// mayWait reports a path that says test or document and nothing else. The first
// rule that matches names a path, so an action of the pipeline in a folder named
// e2e is a test by that. What builds, checks or deploys the application runs all
// the same, whatever its folder is called.
func mayWait(p string) bool {
	own := SurfaceOf(p, nil)
	base := strings.ToLower(path.Base(p))
	return (own == SurfaceTest || own == SurfaceDocs) && !slices.ContainsFunc(pathRules, func(r pathRule) bool {
		return (r.surface == SurfacePipeline || r.surface == SurfaceInfrastructure || r.surface == SurfaceBuild) &&
			r.match(p, base, path.Ext(base))
	})
}

// WhyASubmodule is what a report says about a submodule that moved, with the
// line that accepts it. modules reports that .gitmodules changed as well.
func WhyASubmodule(p string, modules bool) string {
	const why = "it is a submodule, and its files are in another repository"
	if modules {
		return why + ". .gitmodules changed too, so it may come from another address now"
	}
	return why + HowToAccept(p)
}

// HowToAccept is the line with which a project takes p without reading it.
func HowToAccept(p string) string {
	return ". To take it as it comes, add this under change.rules to the antifailure.yaml of the base branch: - {path: " +
		strconv.Quote(p) + ", surface: dependency}"
}

// mayBeAccepted reports a file that a project can keep in git though nobody can
// read it, such as a library that is built elsewhere. Its name does not say what
// it is. Source and a migration say so by their endings, a list of packages by its
// whole name, such as Gemfile or go.sum, and a script by its first line. Those are
// for a check whatever a rule says.
func (f File) mayBeAccepted() bool {
	return !f.unseen && (f.Kind == KindFile || f.Kind == KindLink || f.Kind == KindPointer) &&
		!f.Script && !f.WasScript && !saysWhatItIs(f.Path) && !isPackageList(f.Path)
}

// acceptedAnother says why an accepted path is held all the same. Whoever
// accepted it looked at what was there, and a change can put anything in its place.
func (f File) acceptedAnother() string {
	was, known := map[Kind]string{
		"": "nothing yet", KindFile: "a file", KindLink: "a link", KindPointer: "a pointer of Git LFS", KindSubmodule: "a submodule",
	}[f.wasKind]
	switch {
	case !known:
		was = "something that git could not show"
	case f.wasKind == KindFile && !f.wasUnreadable:
		was = "text that can be read"
	}
	return ". change.rules on the base branch accepts this path only for what is there, and that is " + was
}

// accepts reports that the project takes this path without reading it. A
// pattern is no answer, since whoever wrote it may never have thought of one.
func accepts(rules *schema.Change, p string) bool {
	return rules != nil && slices.ContainsFunc(rules.Rules, func(r schema.ChangeRule) bool {
		return r.Path == p && r.Surface == string(SurfaceDependency)
	})
}

// readersOf adds to the rules what a file is by itself. A rule often goes by the
// folder, and a folder of tests or documents can hold what the application runs.
func readersOf(p string, script bool, rules *schema.Change) []Reader {
	out := readersByRule(p, rules)
	if isPackageList(p) && !slices.Contains(out, DependencyCheck) {
		out = append(out, DependencyCheck)
	}
	if (script || isSource(p)) && !isTestByName(p) && !slices.Contains(out, CodeReview) {
		out = append(out, CodeReview)
	}
	return out
}

// readers are who reads this file. One that was a script stays with them when it
// loses its first line, or becomes a link: whatever runs it still does.
func (f File) readers(rules *schema.Change) []Reader {
	return readersOf(f.Path, f.Script || f.WasScript, rules)
}

// isPackageList reports a list of what is installed, by its name alone. What a
// rule says of its folder does not change what an install does with it. Three of
// them build the application too, and are classified by that.
func isPackageList(p string) bool {
	base := strings.ToLower(path.Base(p))
	if isBase(base, "build.gradle", "build.gradle.kts", "pom.xml") {
		return true
	}
	i := slices.IndexFunc(pathRules, func(r pathRule) bool { return r.surface == SurfaceDependency })
	return pathRules[i].match(p, base, path.Ext(base))
}

func isSource(p string) bool { return hasExt(strings.ToLower(path.Ext(p)), sourceEndings...) }

// isTestByName reports a name that says test by itself, in the way that the
// tools of a language look for one. Such a file is named and not reviewed.
func isTestByName(p string) bool {
	ending := path.Ext(p)
	name := strings.TrimSuffix(path.Base(p), ending)
	lower := strings.ToLower(name)
	for _, last := range []string{"_test", "_spec", ".test", ".spec"} {
		if strings.HasSuffix(lower, last) {
			return true
		}
	}
	switch strings.ToLower(ending) {
	case ".py":
		return strings.HasPrefix(lower, "test_") || lower == "conftest"
	case ".rb":
		return strings.HasPrefix(lower, "test_")
	case ".java", ".kt", ".scala", ".groovy", ".cs", ".php", ".swift":
		for _, last := range []string{"Test", "Tests", "Spec"} {
			if strings.HasSuffix(name, last) {
				return true
			}
		}
	}
	return false
}

func readersByRule(p string, rules *schema.Change) []Reader {
	var out []Reader
	for _, s := range []Surface{SurfaceOf(p, nil), SurfaceOf(p, &schema.Manifest{Change: rules})} {
		r := DependencyCheck
		switch s {
		case SurfaceCode, SurfaceAuth, SurfaceSchema:
			r = CodeReview
		case SurfaceDependency:
		default:
			continue
		}
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// unreadable is why the contents cannot be read, in words for a report. anyFile
// reports a reason that counts for a file of any kind, because what it is or
// holds was not seen at all, or because its name does not say what it is, and it
// can be a program or lead to one. A picture is not read either, or a large table
// of figures, and nobody expects it to be.
func (f File) unreadable() (why string, anyFile bool) {
	switch {
	case f.Status == StatusDeleted:
		return "", false
	case f.unseen:
		return "git did not show what changed in it", true
	case f.TooLarge:
		return "the file is too large", !saysWhatItIs(f.Path)
	case f.Kind == KindLink:
		return "it is a link to another file", !saysWhatItIs(f.Path)
	case f.Kind == KindPointer:
		return "it is only a pointer, and the file itself is stored elsewhere", !saysWhatItIs(f.Path)
	case f.Kind != KindFile:
		return "git could not say what it is", true
	case f.Binary:
		return "it holds bytes that are not text", !saysWhatItIs(f.Path)
	}
	return "", false
}

// saysWhatItIs reports a name that tells by itself what the file is: by an ending
// that the built in rules know, by the ending of data, or because every tool knows
// the whole name and nothing runs it. What stands before the ending does not count,
// since a program can be called test_runner, .helper or x.test.bin, and neither
// does the folder, since a program can lie in any. Of a file that is here the first
// two bytes say whether it is a script. Of one that is not here, or cannot be read,
// only the name is left.
func saysWhatItIs(p string) bool {
	base := strings.ToLower(path.Base(p))
	ending := path.Ext(base)
	return SurfaceOf("a"+ending, nil) != SurfaceUnknown || hasExt(ending, dataEndings...) || isBase(base, inertNames...)
}

// inertNames are files without an ending that are only ever read as text.
var inertNames = []string{"license", "notice", "codeowners", ".gitignore", ".dockerignore", ".editorconfig", ".gitkeep"}

// dataEndings are what people keep in Git LFS and nothing runs.
var dataEndings = []string{
	".csv", ".tsv", ".parquet", ".npy", ".npz", ".h5", ".onnx", ".safetensors",
	".psd", ".ai", ".sketch", ".fig", ".bmp", ".tif", ".tiff", ".heic", ".tga", ".exr", ".hdr",
	".mov", ".avi", ".mkv", ".m4a", ".m4v", ".ogg", ".flac", ".aac", ".aif", ".aiff",
	".sqlite", ".sqlite3", ".db",
	".fbx", ".blend", ".glb", ".gltf", ".stl", ".zip", ".gz", ".tgz", ".tar", ".bz2", ".xz", ".7z", ".zst",
}

// ReadBy reports that r reads this file. For says who would.
func (f File) ReadBy(r Reader) bool { return f.NotRead == "" && slices.Contains(f.For, r) }

// rulesBefore are the rules at the commit that a change starts from.
func rulesBefore(ctx context.Context, dir, base, head string) (*schema.Change, error) {
	from, err := gitOut(ctx, dir, "merge-base", ResolveCommit(ctx, dir, base), ResolveCommit(ctx, dir, head))
	if err != nil {
		return nil, err
	}
	return rulesAt(ctx, dir, strings.TrimSpace(from))
}

// rulesAt is what the project said about its own files at the commit that a
// change starts from. Only this part is read, so a manifest that is wrong
// elsewhere, or written for another version, still gives its rules.
func rulesAt(ctx context.Context, dir, commit string) (*schema.Change, error) {
	prefix, err := gitOut(ctx, dir, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	name := path.Join(strings.TrimSpace(prefix), "antifailure.yaml")
	listed, err := gitOut(ctx, dir, "ls-tree", "--full-tree", "--name-only", "-z", commit, "--", name)
	if err != nil || listed == "" {
		return nil, err
	}
	text, err := gitOut(ctx, dir, "show", "--no-textconv", commit+":"+name)
	if err != nil {
		return nil, err
	}
	var m struct {
		Change *schema.Change `yaml:"change"`
	}
	if yaml.Unmarshal([]byte(text), &m) != nil {
		// A project that never had rules that work. The change may be the one
		// that repairs them, and the built in rules hold meanwhile.
		return nil, nil //nolint:nilerr // see above
	}
	return m.Change, nil
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmd, err := gitIn(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	out, err := cmd.Output()
	return string(out), err
}

type gitEnv struct{}

// gitIn is git in a directory of the project. Files that are in no commit are
// read out of a store of their own, which treeOnDisk puts into the context.
// projectgit takes out the variables that name a store, because whoever starts af
// may have set them, so ours are added after it. Without them git would write to
// the index of the person whose files these are.
func gitIn(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	cmd, err := projectgit.Command(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	if more, ok := ctx.Value(gitEnv{}).([]string); ok {
		cmd.Env = append(cmd.Env, more...)
	}
	return cmd, nil
}

// entry is one changed file as git's trees have it.
type entry struct {
	status, path, oldPath string
	mode, blob, oldBlob   string
	oldMode               string
	// module reports a submodule on either side.
	module bool
}

// parseRaw reads git diff --raw -z --no-abbrev. It ends every name with a zero
// byte, so no name can be mistaken for something else.
func parseRaw(out string) ([]entry, error) {
	var entries []entry
	parts := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for i := 0; i < len(parts) && out != ""; i++ {
		// :<old mode> <mode> <old blob> <blob> <status>
		f := strings.Fields(parts[i])
		if len(f) != 5 || i+1 >= len(parts) {
			return nil, errors.New("git listed the changed files in a form that is not known")
		}
		e := entry{mode: f[1], oldMode: strings.TrimPrefix(f[0], ":"), blob: f[3], oldBlob: f[2], status: f[4][:1], module: f[0] == ":160000" || f[1] == "160000"}
		i++
		e.path = parts[i]
		if e.status == "R" || e.status == "C" {
			if i++; i >= len(parts) {
				return nil, errors.New("git listed a renamed file without its new name")
			}
			e.oldPath, e.path = e.path, parts[i]
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// join puts what the diff shows beside what the trees list. The trees say which
// files there are. The diff has them in the same order, and in two pieces a file
// that became a link or a submodule. When the two do not fit together nothing in
// the diff can be trusted to belong to a file, and none counts as seen.
func join(entries []entry, shown []File) []File {
	pieces := 0
	for _, e := range entries {
		pieces += piecesOf(e)
	}
	files, next := make([]File, 0, len(entries)), 0
	for _, e := range entries {
		f := File{unseen: true}
		if pieces == len(shown) {
			f = shown[next]
			if piecesOf(e) == 2 {
				was := f
				f = shown[next+1]
				f.Removed, f.RemovedLines, f.RemovedCut, f.wasBinary = f.Removed+was.Removed, was.RemovedLines, was.RemovedCut, was.wasBinary
			}
			next += piecesOf(e)
		}
		f.Opaque = e.module
		f.Path, f.OldPath, f.Kind, f.blob, f.oldBlob, f.link = e.path, e.oldPath, "", "", "", ""
		switch e.status {
		case "A", "C":
			f.Status = StatusAdded
		case "D":
			f.Status = StatusDeleted
		case "R":
			f.Status = StatusRenamed
		default:
			f.Status = StatusModified
		}
		// A renamed file comes to a path that had none, whatever it was elsewhere.
		f.wasKind = ""
		if f.Status == StatusModified {
			f.wasKind = kindOf(e.oldMode)
		}
		if f.Status != StatusDeleted {
			if f.Kind = kindOf(e.mode); f.Kind == KindFile {
				// Not before git was asked for the file itself.
				f.Kind, f.blob = "", e.blob
			} else if f.Kind == KindLink {
				// The one line of a link is where it leads, and that is no text.
				f.link, f.AddedLines = e.blob, nil
			}
		}
		if e.status != "A" && e.status != "C" && kindOf(e.oldMode) == KindFile {
			f.oldBlob = e.oldBlob
		}
		files = append(files, f)
	}
	return files
}

func piecesOf(e entry) int {
	if e.status == "T" {
		return 2
	}
	return 1
}

func kindOf(mode string) Kind {
	switch mode {
	case "120000":
		return KindLink
	case "160000":
		return KindSubmodule
	case "100644", "100755", "100664":
		return KindFile
	}
	return ""
}

// askKinds tells the files from the pointers, and finds the scripts by their
// first two bytes, now and before the change. Sizes are asked for first. Nothing
// larger than a pointer can be is kept, and of a larger file without the ending
// of source only those two bytes are. What git cannot answer for stays without a
// kind, and is then not read.
func askKinds(ctx context.Context, dir string, files []File) {
	first := map[string]bool{}
	var blobs []string
	add := func(blob string, needed bool) {
		if blob == "" {
			return
		}
		if _, there := first[blob]; !there {
			blobs = append(blobs, blob)
		}
		first[blob] = first[blob] || needed
	}
	for _, f := range files {
		add(f.blob, !isSource(f.Path))
		add(f.oldBlob, !isSource(f.before()))
	}
	size := map[string]int{}
	catFile(ctx, dir, "--batch-check", blobs, func(blob string, n int, _ *bufio.Reader) error {
		size[blob] = n
		return nil
	})
	var ask []string
	for _, blob := range blobs {
		if n, ok := size[blob]; ok && (n <= pointerLimit || first[blob]) {
			ask = append(ask, blob)
		}
	}
	pointer, script, notText := map[string]bool{}, map[string]bool{}, map[string]bool{}
	catFile(ctx, dir, "--batch", ask, func(blob string, n int, in *bufio.Reader) error {
		text := make([]byte, min(n, 2))
		if n <= pointerLimit {
			text = make([]byte, n)
		}
		if _, err := io.ReadFull(in, text); err != nil {
			return err
		}
		zero := findsZero(bytes.IndexByte(text, 0) >= 0)
		if _, err := io.CopyN(&zero, in, int64(n-len(text))); err != nil {
			return err
		}
		notText[blob] = bool(zero)
		pointer[blob], script[blob] = startsAPointer(string(text)), bytes.HasPrefix(text, []byte("#!"))
		return nil
	})
	kind := func(blob string) (Kind, bool) {
		n, sized := size[blob]
		_, asked := pointer[blob]
		switch {
		case blob == "" || !sized:
		case pointer[blob]:
			return KindPointer, true
		case asked || n > pointerLimit && !first[blob]:
			return KindFile, true
		}
		return "", false
	}
	for i := range files {
		f := &files[i]
		f.Script, f.WasScript = script[f.blob], script[f.oldBlob]
		if k, known := kind(f.blob); known {
			f.Kind = k
		}
		f.wasUnreadable = notText[f.oldBlob] || size[f.oldBlob] > MaxFileBytes
		if f.wasKind == KindFile {
			if k, known := kind(f.oldBlob); known {
				f.wasKind = k
			} else {
				f.wasKind = "not known"
			}
		}
	}
}

// findsZero is true once a zero was written to it, which no text holds.
type findsZero bool

func (z *findsZero) Write(p []byte) (int, error) {
	*z = *z || bytes.IndexByte(p, 0) >= 0
	return len(p), nil
}

// pointerLimit is the size above which Git LFS takes no file for a pointer.
const pointerLimit = 1024

// startsAPointer reports text that begins as every pointer does, under the name
// of today or an older one, with or without empty lines in front.
func startsAPointer(text string) bool {
	text = strings.TrimSpace(text)
	for _, version := range []string{
		"https://git-lfs.github.com/spec/", "https://hawser.github.com/spec/", "http://git-media.io/v/",
	} {
		if strings.HasPrefix(text, "version "+version) {
			return true
		}
	}
	return false
}

// before is the name that a file had.
func (f File) before() string {
	if f.OldPath != "" {
		return f.OldPath
	}
	return f.Path
}

// movedIn reports a file that a check reads now and did not before the change. The
// review may have run out of room for one that waited by its old name, or that was
// accepted there, so one that no longer is counts as well.
func (f File) movedIn(rules *schema.Change) bool {
	was, now := readersOf(f.before(), f.WasScript, rules), f.readers(rules)
	if slices.Contains(now, CodeReview) && mayGoUnread(f.before(), rules) && !mayGoUnread(f.Path, rules) {
		return true
	}
	return slices.ContainsFunc(now, func(r Reader) bool { return !slices.Contains(was, r) })
}

// mayGoUnread reports a name that the review may run out of room for: one that waits, or
// one that the project accepts at that path.
func mayGoUnread(p string, rules *schema.Change) bool {
	return accepts(rules, p) || len(readersByRule(p, rules)) == 0 && mayWait(p)
}

// newEnding reports a file that a rename hands to another program. A name decides
// which bytes are text.
func (f File) newEnding() bool {
	return f.Status == StatusRenamed && !strings.EqualFold(path.Ext(f.OldPath), path.Ext(f.Path))
}

// readMovedIn reads in full the files that come to a check with this change: by
// another name, or by becoming a script. The diff shows only what was edited, and
// no check has read the rest before.
//
// A file that only gets another ending has been read, unless its bytes are no
// text under the new one. A rename alone has no lines in which that would show, so
// the contents are looked at and the lines stay as they are.
func readMovedIn(ctx context.Context, dir string, files []File, rules *schema.Change, perFile, inAll int) {
	wanted := map[string][]int{}
	var blobs []string
	for i, f := range files {
		if f.Status == StatusAdded || f.Status == StatusDeleted || f.Kind != KindFile || f.Binary || f.TooLarge {
			continue
		}
		if !f.movedIn(rules) && (!f.newEnding() || len(f.readers(rules)) == 0 && saysWhatItIs(f.Path)) {
			continue
		}
		// Until its contents arrive.
		files[i].unseen = true
		if wanted[f.blob] == nil {
			blobs = append(blobs, f.blob)
		}
		wanted[f.blob] = append(wanted[f.blob], i)
	}
	lines := 0
	catFile(ctx, dir, "--batch", blobs, func(blob string, n int, in *bufio.Reader) error {
		var text []byte
		if n > perFile || n > inAll {
			if _, err := in.Discard(n); err != nil {
				return err
			}
		} else {
			inAll -= n
			text = make([]byte, n)
			if _, err := io.ReadFull(in, text); err != nil {
				return err
			}
			if n := bytes.Count(text, []byte("\n")); n > MaxFileLines || lines+n > MaxDiffLines {
				text = nil
			} else {
				lines += n
			}
		}
		for _, i := range wanted[blob] {
			f := &files[i]
			f.unseen, f.TooLarge, f.Binary = false, text == nil, bytes.IndexByte(text, 0) >= 0
			if !f.TooLarge && !f.Binary && !f.movedIn(rules) {
				continue
			}
			f.AddedLines = nil
			f.LinesTruncated = f.TooLarge
			if f.Binary || len(text) == 0 {
				continue
			}
			for n, line := range strings.Split(strings.TrimSuffix(string(text), "\n"), "\n") {
				f.AddedLines = append(f.AddedLines, AddedLine{N: n + 1, Text: strings.TrimSuffix(line, "\r")})
			}
		}
		return nil
	})
}

// catFile asks git for each blob and hands the answer to each. An answer that
// does not come is left out, and whoever asked treats it as not known.
func catFile(ctx context.Context, dir, mode string, blobs []string, each func(blob string, size int, in *bufio.Reader) error) {
	if len(blobs) == 0 {
		return
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	cmd, err := gitIn(ctx, dir, "cat-file", mode)
	if err != nil {
		return
	}
	cmd.Stdin = strings.NewReader(strings.Join(blobs, "\n") + "\n")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return
	}
	defer func() { stop(); _ = cmd.Wait() }()
	in := bufio.NewReaderSize(out, 64<<10)
	for range blobs {
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		// <blob> <type> <size>, or <blob> missing
		var blob, kind string
		var size int
		if n, _ := fmt.Sscan(line, &blob, &kind, &size); n != 3 || kind != "blob" {
			if n == 3 {
				return
			}
			continue
		}
		if each(blob, size, in) != nil {
			return
		}
		if mode == "--batch" {
			if _, err := in.Discard(1); err != nil {
				return
			}
		}
	}
}
