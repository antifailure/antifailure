package change

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/codehost"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Limits on how much of a diff is kept. The whole of it is always read, so a
// large file cannot push the ones behind it out of the list. What is dropped is
// the contents of the file that is too large, and that file says so.
const (
	// MaxFileBytes is how much one file may add before it counts as unread.
	MaxFileBytes = 16 << 20
	// MaxDiffBytes is the same for all files together that a check reads, and once
	// more for all the others, so that a table of figures takes no room from code.
	MaxDiffBytes = 64 << 20
	// MaxFileLines and MaxDiffLines bound the same by lines. An empty line is one
	// byte in the file and forty in memory.
	MaxFileLines = 1 << 20
	MaxDiffLines = 4 << 20
)

// AddedLine is one line a diff adds, with the line number it will have in the
// new file. The number is carried so that a fact about a line points at
// something a reviewer can open, rather than at an offset into a list.
type AddedLine struct {
	N    int
	Text string
}

// RemovedLine is one line a diff takes away. At is the line of the new file that
// it stood in front of, and one more than the last line when it stood at the end.
type RemovedLine struct {
	At   int
	Text string
}

// ParseUnifiedDiff reads the output of git diff.
//
// It reads the headers rather than inferring from the body, because the body
// is ambiguous: a removed line and a new file's "--- /dev/null" both begin
// with a minus, and a file whose contents are a diff would defeat any parser
// that guessed. Everything this returns comes from a line git wrote to say
// what it was about to do.
func ParseUnifiedDiff(r io.Reader) ([]File, bool, error) {
	return parseDiff(r, MaxFileBytes, MaxDiffBytes, nil)
}

// parseDiff takes the limits, so that a test can meet them with a small diff.
// isRead says whether a check reads the file, which is the nth in the diff. With
// nil they all count together.
func parseDiff(r io.Reader, perFile, inAll int, isRead func(n int, f *File) bool) ([]File, bool, error) {
	in := bufio.NewReaderSize(r, 64<<10)

	var (
		files     []File
		cur       *File
		kept      = map[bool]int{}
		lines     = map[bool]int{}
		gone      int
		goneLines int
		outOfFile int
		asked     bool
		read      bool
		inFile    int
		mine      int
		mode      string
		truncated bool
		newLine   int
	)
	// The first line that a file adds or loses is when it is known what it is.
	ask := func() {
		if !asked && isRead != nil {
			read = isRead(len(files), cur)
		}
		asked = true
	}
	flush := func() {
		if cur == nil {
			return
		}
		// All there is when a diff comes without its repository. FromGit asks
		// the trees instead.
		if cur.Kind = kindOf(mode); mode == "" {
			cur.Kind = KindFile
		}
		if cur.Binary {
			// Of a picture nothing is read, however large it is.
			cur.Added, cur.Removed, cur.AddedLines, cur.TooLarge = 0, 0, nil, false
		}
		cur.LinesTruncated = cur.TooLarge
		truncated = truncated || cur.TooLarge
		files = append(files, *cur)
		cur = nil
	}
	for {
		line, cut, err := readLine(in, perFile)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, truncated, err
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			a, b := splitDiffHeader(strings.TrimPrefix(line, "diff --git "))
			cur = &File{Path: b, Status: StatusModified}
			if b == "" {
				cur.Path = a
			}
			newLine, inFile, mine, outOfFile, mode, read, asked = 0, 0, 0, 0, "", false, false
		case cur == nil:
			// Anything before the first header, such as a commit message when
			// somebody pipes git show, is not part of a file.
			continue

		// Everything below is split on whether a hunk has started, and that is
		// not tidiness. Removing the line "-- end" produces the diff line
		// "--- end", and adding the line "++ x" produces "+++ x", so inside a
		// hunk the header prefixes are content. A parser that matched them
		// anywhere would read a file's own text as a new file header, which is
		// the classic way a diff parser silently loses half a change.
		case newLine == 0:
			switch {
			case strings.HasPrefix(line, "new file mode "):
				cur.Status, mode = StatusAdded, line[len("new file mode "):]
			case strings.HasPrefix(line, "new mode "):
				mode = line[len("new mode "):]
			case strings.HasPrefix(line, "index "):
				// The mode is at the end when it did not change.
				if f := strings.Fields(line); len(f) == 3 {
					mode = f[2]
				}
			case strings.HasPrefix(line, "deleted file mode "):
				cur.Status = StatusDeleted
			case strings.HasPrefix(line, "rename from "):
				cur.Status = StatusRenamed
				cur.OldPath = dequote(strings.TrimPrefix(line, "rename from "))
			case strings.HasPrefix(line, "rename to "):
				cur.Status = StatusRenamed
				cur.Path = dequote(strings.TrimPrefix(line, "rename to "))
			case strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "GIT binary patch"):
				cur.Binary = true
			case strings.HasPrefix(line, "--- "):
				if p := trimSide(line[4:]); p != "" && cur.Status == StatusDeleted {
					cur.Path = p
				}
			case strings.HasPrefix(line, "+++ "):
				if p := trimSide(line[4:]); p != "" {
					cur.Path = p
				}
			case strings.HasPrefix(line, "@@"):
				newLine = hunkStart(line)
			}

		case strings.HasPrefix(line, "@@"):
			newLine = hunkStart(line)
		case strings.HasPrefix(line, "+"):
			cur.Added++
			if newLine == 1 && strings.HasPrefix(line, "+#!") {
				cur.Script = true
			}
			ask()
			// The bytes say what is text. An attribute of git's would say it as
			// well, and the change can bring its own.
			if strings.ContainsRune(line, 0) {
				kept[read] -= mine
				lines[read] -= len(cur.AddedLines)
				cur.AddedLines = nil
				cur.Binary, mine = true, 0
			}
			inFile += len(line)
			switch {
			case cur.Binary:
			case cut || inFile > perFile || kept[read]+len(line) > inAll,
				cur.Added > MaxFileLines, lines[read] >= MaxDiffLines:
				cur.TooLarge = true
			default:
				kept[read] += len(line)
				lines[read]++
				mine += len(line)
				cur.AddedLines = append(cur.AddedLines, AddedLine{N: newLine, Text: line[1:]})
			}
			newLine++
		case strings.HasPrefix(line, "-"):
			cur.Removed++
			if ask(); !read && isRead != nil {
				continue
			}
			// They have limits of their own, so that a large file that is deleted
			// takes no room from what is added.
			if strings.ContainsRune(line, 0) {
				cur.wasBinary = true
			}
			outOfFile += len(line)
			if cut || cur.wasBinary || outOfFile > perFile || gone+len(line) > inAll ||
				cur.Removed > MaxFileLines || goneLines >= MaxDiffLines {
				cur.RemovedCut = true
				continue
			}
			gone += len(line)
			goneLines++
			cur.RemovedLines = append(cur.RemovedLines, RemovedLine{At: newLine, Text: line[1:]})
		case strings.HasPrefix(line, "\\"):
			// "\ No newline at end of file" belongs to the line before it.
			continue
		default:
			// A context line, which only appears when the diff was produced
			// with context. It advances the new file's line number.
			newLine++
		}
	}
	flush()
	return files, truncated, nil
}

// readLine is one line without its end. Of a line longer than limit it returns
// the beginning and reads past the rest, because one minified file must not make
// the whole diff unreadable.
func readLine(in *bufio.Reader, limit int) (line string, cut bool, err error) {
	var out []byte
	for {
		part, err := in.ReadSlice('\n')
		if room := limit - len(out); len(part) > room {
			part, cut = part[:max(room, 0)], true
		}
		out = append(out, part...)
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(out) > 0:
			return string(out), cut, nil
		case err != nil:
			return "", cut, err
		}
		return strings.TrimSuffix(strings.TrimSuffix(string(out), "\n"), "\r"), cut, nil
	}
}

// splitDiffHeader splits "a/x b/y" into the two paths, coping with the case
// git makes hard: a path containing a space. Git quotes such a path, so the
// quoted form is unambiguous; the unquoted form is split on the "b/" that
// begins the second half.
func splitDiffHeader(s string) (string, string) {
	if strings.HasPrefix(s, `"`) {
		a, rest := scanQuoted(s)
		rest = strings.TrimSpace(rest)
		b, _ := scanQuoted(rest)
		if b == "" {
			b = rest
		}
		return trimSide(a), trimSide(b)
	}
	// Unless the file was renamed both halves are one name, and a name can hold
	// " b/" itself.
	if n := (len(s) - 1) / 2; len(s)%2 == 1 && s[n] == ' ' && trimSide(s[:n]) == trimSide(s[n+1:]) {
		return trimSide(s[:n]), trimSide(s[n+1:])
	}
	if i := strings.Index(s, " b/"); i > 0 {
		return trimSide(s[:i]), trimSide(s[i+1:])
	}
	if i := strings.LastIndex(s, " "); i > 0 {
		return trimSide(s[:i]), trimSide(s[i+1:])
	}
	return trimSide(s), ""
}

func scanQuoted(s string) (string, string) {
	if !strings.HasPrefix(s, `"`) {
		if i := strings.IndexByte(s, ' '); i >= 0 {
			return s[:i], s[i:]
		}
		return s, ""
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '"' {
			return dequote(s[:i+1]), s[i+1:]
		}
	}
	return dequote(s), ""
}

// trimSide removes the a/ or b/ prefix git puts on a path, and returns empty
// for /dev/null.
func trimSide(s string) string {
	s = dequote(strings.TrimSpace(s))
	// A tab separates the path from a timestamp in some diff dialects.
	if i := strings.IndexByte(s, '\t'); i >= 0 {
		s = s[:i]
	}
	if s == "/dev/null" {
		return ""
	}
	if len(s) > 2 && (s[0] == 'a' || s[0] == 'b') && s[1] == '/' {
		return s[2:]
	}
	return s
}

// dequote undoes git's C style quoting of a path with unusual bytes in it.
func dequote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return s
	}
	if out, err := strconv.Unquote(s); err == nil {
		return out
	}
	return s[1 : len(s)-1]
}

// hunkStart reads the new file's starting line from a hunk header. A hunk that
// adds nothing names the line before it, and what it removes stood after that. A header
// that cannot be read returns 1, which keeps the parser going with line
// numbers that are wrong rather than dropping the hunk's added lines.
func hunkStart(line string) int {
	i := strings.IndexByte(line, '+')
	if i < 0 {
		return 1
	}
	rest := line[i+1:]
	end := strings.IndexAny(rest, ", @")
	if end < 0 {
		end = len(rest)
	}
	n, err := strconv.Atoi(rest[:end])
	if err == nil && strings.HasPrefix(rest[end:], ",0 ") {
		n++
	}
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// GitOptions are the inputs to reading a diff out of a checkout.
type GitOptions struct {
	// Dir is the repository.
	Dir string
	// Base is the ref this change is measured against, and Head is the ref
	// being measured.
	Base, Head string
	// Rules are what the project says about its files, for the limits.
	Rules *schema.Change
}

// FromGit returns the diff between two refs.
//
// The three dot form is deliberate. Two dots would compare the tips, so every
// commit landed on the base branch since this one forked would appear in the
// profile as though this change made it. Three dots compares against the
// merge base, which is the set of files this change is actually responsible
// for, and is what a pull request shows.
func FromGit(ctx context.Context, opts GitOptions) ([]File, bool, error) {
	head := opts.Head
	if head == "" {
		head = "HEAD"
	}
	if err := requireRepository(ctx, opts.Dir, opts.Base, head); err != nil {
		return nil, false, err
	}
	// A ref this checkout does not have is the likeliest mistake here, a
	// mistyped --base or a branch never fetched, and git answers it with its
	// own usage text about separating paths from revisions. Each ref is checked
	// first so the error names the one that is missing, and the branches that
	// are there.
	for _, ref := range []string{opts.Base, head} {
		if !refExists(ctx, opts.Dir, ResolveCommit(ctx, opts.Dir, ref)) {
			return nil, false, aferrors.Coded(aferrors.AFDET010,
				"base", ShortBranch(opts.Base), "head", head,
				"detail", ref+" is not a branch, tag or commit in this checkout"+
					branchesSuffix(ctx, opts.Dir))
		}
	}
	// Two questions about one change, so the names are asked for once.
	between := ResolveCommit(ctx, opts.Dir, opts.Base) + "..." + ResolveCommit(ctx, opts.Dir, head)
	files, truncated, err := compare(ctx, opts.Dir, opts.Rules, between)
	if err != nil {
		return nil, false, aferrors.Coded(aferrors.AFDET010,
			"base", ShortBranch(opts.Base), "head", head, "detail", err.Error())
	}
	return files, truncated, nil
}

// compare is what differs in a range or between two trees.
func compare(ctx context.Context, dir string, rules *schema.Change, refs ...string) ([]File, bool, error) {
	var entries []entry
	err := diffOut(ctx, dir, refs, func(out io.Reader) error {
		raw, err := io.ReadAll(out)
		if err == nil {
			entries, err = parseRaw(string(raw))
		}
		return err
	}, "--raw", "-z", "--no-abbrev")
	if err != nil {
		return nil, false, err
	}
	// What each file is, before the diff is read, since a script says so by its
	// first line only.
	files := join(entries, nil)
	askKinds(ctx, dir, files)
	var isRead []bool
	for i, e := range entries {
		for range piecesOf(e) {
			isRead = append(isRead, len(files[i].readers(rules)) > 0)
		}
	}
	var (
		shown     []File
		truncated bool
	)
	// Read as it comes. A diff has no upper size, and this keeps little of it.
	err = diffOut(ctx, dir, refs, func(out io.Reader) (err error) {
		shown, truncated, err = parseDiff(out, MaxFileBytes, MaxDiffBytes, func(n int, _ *File) bool {
			return n < len(isRead) && isRead[n]
		})
		return err
	}, "--patch", "--text", "--unified=0")
	if err != nil {
		return nil, false, err
	}
	asked := files
	files = join(entries, shown)
	for i, f := range asked {
		files[i].Kind, files[i].Script, files[i].WasScript = f.Kind, f.Script, f.WasScript
		files[i].wasKind, files[i].wasUnreadable = f.wasKind, f.wasUnreadable
	}
	return files, truncated, nil
}

// diffOut runs git diff and hands over what it prints.
// Nothing here may depend on what the change itself can set, which is
// .gitattributes and .gitmodules, or on this machine's settings.
func diffOut(ctx context.Context, dir string, refs []string, read func(io.Reader) error, form ...string) error {
	cmd, err := gitIn(ctx, dir, append(append(slices.Concat(diffArgs, form), refs...), "--")...)
	if err != nil {
		return err
	}
	var complaint bytes.Buffer
	cmd.Stderr = &complaint
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	readErr := read(out)
	if readErr != nil {
		_, _ = io.Copy(io.Discard, out)
	}
	if err := cmd.Wait(); err != nil {
		if said := strings.TrimSpace(complaint.String()); said != "" {
			return errors.New(said)
		}
		return err
	}
	return readErr
}

// ResolveCommit is the commit that a name stands for, so that whoever reads the
// change later reads the same one. Empty means HEAD.
//
// A branch is taken before anything else that bears the name. Git would take a
// tag first, and whoever opens a pull request may push one. A name that stands
// for nothing is returned as it is, for git to say so where it is used.
func ResolveCommit(ctx context.Context, dir, name string) string {
	names := []string{FullBranch(name), name}
	if name == "" || name == "HEAD" {
		names = []string{"HEAD"}
	} else if isCommitID(name) || strings.HasPrefix(name, "refs/") {
		names = []string{name}
	}
	for _, n := range names {
		out, err := gitOut(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", n+"^{commit}")
		if err == nil {
			return strings.TrimSpace(out)
		}
	}
	return name
}

func isCommitID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}

// FileAtRef returns the contents of path as of ref, which is the whole new side
// of a changed file. The static code reviewer shows it to the model as context
// around the lines a diff added, so a finding on an added line can be decided
// against the unchanged code above and below it rather than the added line in
// isolation.
//
// A path that does not exist at that ref is not an error and does not fail the
// review: a file the change deletes, or a ref with no such path, returns
// ok=false, and the caller falls back to showing the added lines alone. ref
// defaults to HEAD, and the returned content is the head side of the same three
// dot comparison FromGit reads, so a line number the diff carried indexes the
// same line here.
func FileAtRef(ctx context.Context, dir, ref, path string) (string, bool, error) {
	out, err := projectgit.Output(ctx, dir, "show", ResolveCommit(ctx, dir, ref)+":"+path)
	if err != nil {
		// git exits non zero when the path is absent at that ref, which is an
		// ordinary absence for a deleted or renamed file, not a failure of the
		// review. The reviewer treats a missing context the same as a diff that
		// had none: it reads the added lines on their own.
		return "", false, nil
	}
	if text, ok := TextOf(path, out); ok {
		return text, true, nil
	}
	return string(out), true, nil
}

// ResolveBase picks the branch a change is measured against, by its full name.
//
// The order is the order the answer is most likely to be right in, and every
// candidate is verified to exist in this checkout before it is returned. A
// base that does not resolve is the common failure here: a CI job that clones
// one commit deep has no base branch at all, and the error says so rather
// than diffing against nothing.
func ResolveBase(ctx context.Context, dir string, getenv func(string) string) (string, error) {
	var candidates []string
	if getenv != nil {
		if ref := codehost.Read(getenv).Base; ref != "" {
			candidates = append(candidates, "origin/"+ref, ref)
		}
	}
	candidates = append(candidates,
		"origin/HEAD", "origin/main", "origin/master", "main", "master")
	if err := requireRepository(ctx, dir, strings.Join(candidates, ", "), "HEAD"); err != nil {
		return "", err
	}
	for _, c := range candidates {
		if full := FullBranch(c); refExists(ctx, dir, full) {
			return full, nil
		}
	}
	return "", aferrors.Coded(aferrors.AFDET010,
		"base", strings.Join(candidates, ", "), "head", "HEAD",
		"detail", "none of the usual base refs exist in this checkout"+branchesSuffix(ctx, dir))
}

// requireRepository refuses a directory git does not recognise as a
// repository, which otherwise reads as a missing base branch and earns advice
// about fetching one. Git's own sentence is read in the C locale so that a
// translated git still says it in words this can match. Any other failure,
// git missing from PATH or a repository git declines to open, is reported in
// git's own words, which for a repository owned by another user name the
// setting that opens it, rather than as a ref the checkout does not have.
func requireRepository(ctx context.Context, dir, base, head string) error {
	cmd, err := projectgit.Command(ctx, dir, "rev-parse", "--git-dir")
	if err == nil {
		cmd.Env = append(cmd.Env, "LC_ALL=C")
		_, err = cmd.Output()
	}
	if err == nil {
		return nil
	}
	if strings.Contains(strings.ToLower(gitError(err)), "not a git repository") {
		return aferrors.Coded(aferrors.AFDET012, "dir", dir)
	}
	return aferrors.Coded(aferrors.AFDET010, "base", base, "head", head, "detail", gitError(err))
}

// maxBranchesNamed is how many branches an error lists before it counts the
// rest. Enough to show a trunk named develop or trunk, few enough to read.
const maxBranchesNamed = 5

// branchesSuffix names the branches this checkout does have, for an error
// that could not find the one it wanted. A repository whose trunk is develop
// is the case it is for: the answer is one flag away, and seeing the name is
// what makes that obvious. The branch checked out is left out, since a change
// cannot be measured against itself.
func branchesSuffix(ctx context.Context, dir string) string {
	out, err := projectgit.Output(ctx, dir, "for-each-ref",
		"--format=%(HEAD) %(objectname) %(refname)", "refs/heads", "refs/remotes")
	if err != nil {
		return ""
	}
	lines := strings.Split(string(out), "\n")
	// A detached HEAD, which is how a CI job checks out a pull request, has no
	// branch to match by name, so a ref that points at the commit checked out
	// is taken for the change itself.
	headCommit := ""
	if rev, err := projectgit.Output(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		headCommit = strings.TrimSpace(string(rev))
	}
	// The branch checked out is the change itself, and so is its copy on a
	// remote, origin/feature for feature: measuring against either measures
	// nothing.
	current := ""
	for _, line := range lines {
		if strings.HasPrefix(line, "*") {
			_, ref, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(line, "*")), " ")
			current = strings.TrimPrefix(ref, "refs/heads/")
		}
	}
	var names []string
	unnamed := 0
	for _, line := range lines {
		if strings.HasPrefix(line, "*") {
			continue
		}
		// The full name is read and trimmed here rather than asking git for
		// the short one, because git shortens refs/remotes/origin/HEAD to a
		// bare "origin", which is not a ref anybody would type.
		object, ref, _ := strings.Cut(strings.TrimSpace(line), " ")
		name := strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/")
		// origin/HEAD points at another remote branch, which is listed in
		// its own right.
		if name == "" || name == ref || strings.HasSuffix(ref, "/HEAD") {
			continue
		}
		// A pull request's own refs are the change, never a base for it.
		if strings.HasPrefix(ref, "refs/remotes/pull/") {
			continue
		}
		if current == "" && headCommit != "" && object == headCommit {
			continue
		}
		if strings.HasPrefix(ref, "refs/remotes/") && current != "" {
			if _, branch, ok := strings.Cut(name, "/"); ok && branch == current {
				continue
			}
		}
		// This sentence can end up in a pull request comment, where a branch
		// named @someone/fix would notify a person and one holding markdown
		// would render as something else. A name made of anything beyond the
		// characters branch names are usually written in is counted, not
		// quoted.
		if !plainBranchName(name) {
			unnamed++
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 && unnamed == 0 {
		return ", and it has no other branch to measure against"
	}
	if len(names) == 0 {
		return "; it has " + plural(unnamed, "other branch", "other branches") +
			", with names this message does not repeat"
	}
	shown := names
	if len(shown) > maxBranchesNamed {
		shown = shown[:maxBranchesNamed]
	}
	suffix := "; the branches it has are " + strings.Join(shown, ", ")
	if rest := len(names) - len(shown) + unnamed; rest > 0 {
		suffix += " and " + strconv.Itoa(rest) + " more"
	}
	return suffix
}

// plainBranchName reports whether a branch name holds only letters, digits
// and . _ - /, which is how nearly every branch is named and nothing that
// markdown or a mention can act on. A name starting with www. is left out as
// well, since a pull request comment renders that as a link.
func plainBranchName(name string) bool {
	if strings.HasPrefix(strings.ToLower(name), "www.") {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-', r == '/':
		default:
			return false
		}
	}
	return name != ""
}

// FullBranch is the name git takes for nothing else. Of main or origin/main it
// takes a tag before the branch, and whoever opens a pull request may push one.
func FullBranch(short string) string {
	if strings.HasPrefix(short, "origin/") {
		return "refs/remotes/" + short
	}
	return "refs/heads/" + short
}

// ShortBranch is the name to show to a person. It is never handed to git.
func ShortBranch(full string) string {
	return strings.TrimPrefix(strings.TrimPrefix(full, "refs/remotes/"), "refs/heads/")
}

func refExists(ctx context.Context, dir, ref string) bool {
	_, err := projectgit.Output(ctx, dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}
