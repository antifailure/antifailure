package change

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// MaxDiffBytes bounds how much of a diff is read. Above it the profile is
// truncated, which selects every check: a diff this size has parts nobody
// classified and pretending otherwise is how coverage disappears quietly.
const MaxDiffBytes = 32 << 20

// AddedLine is one line a diff adds, with the line number it will have in the
// new file. The number is carried so that a fact about a line points at
// something a reviewer can open, rather than at an offset into a list.
type AddedLine struct {
	N    int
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
	sc := bufio.NewScanner(io.LimitReader(r, MaxDiffBytes+1))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)

	var (
		files     []File
		cur       *File
		read      int64
		truncated bool
		newLine   int
	)
	flush := func() {
		if cur != nil {
			files = append(files, *cur)
			cur = nil
		}
	}
	for sc.Scan() {
		line := sc.Text()
		read += int64(len(line)) + 1
		if read > MaxDiffBytes {
			truncated = true
			break
		}
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			a, b := splitDiffHeader(strings.TrimPrefix(line, "diff --git "))
			cur = &File{Path: b, Status: StatusModified}
			if b == "" {
				cur.Path = a
			}
			newLine = 0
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
				cur.Status = StatusAdded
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
			if len(cur.AddedLines) < MaxAddedLines {
				cur.AddedLines = append(cur.AddedLines, AddedLine{N: newLine, Text: line[1:]})
			} else {
				cur.LinesTruncated = true
			}
			newLine++
		case strings.HasPrefix(line, "-"):
			cur.Removed++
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
	if err := sc.Err(); err != nil {
		return nil, truncated, err
	}
	return files, truncated, nil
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

// hunkStart reads the new file's starting line from a hunk header. A header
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
		if !refExists(ctx, opts.Dir, ref) {
			return nil, false, aferrors.Coded(aferrors.AFDET010,
				"base", opts.Base, "head", head,
				"detail", ref+" is not a branch, tag or commit in this checkout"+
					branchesSuffix(ctx, opts.Dir))
		}
	}
	args := []string{
		"-C", opts.Dir, "diff", "--no-color", "--no-ext-diff", "--find-renames",
		"--unified=0", opts.Base + "..." + head,
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, false, aferrors.Coded(aferrors.AFDET010,
			"base", opts.Base, "head", head, "detail", gitError(err))
	}
	return ParseUnifiedDiff(strings.NewReader(string(out)))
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
	if ref == "" {
		ref = "HEAD"
	}
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "show", ref+":"+path)
	out, err := cmd.Output()
	if err != nil {
		// git exits non zero when the path is absent at that ref, which is an
		// ordinary absence for a deleted or renamed file, not a failure of the
		// review. The reviewer treats a missing context the same as a diff that
		// had none: it reads the added lines on their own.
		return "", false, nil
	}
	return string(out), true, nil
}

// ResolveBase picks the ref a change is measured against.
//
// The order is the order the answer is most likely to be right in, and every
// candidate is verified to exist in this checkout before it is returned. A
// base that does not resolve is the common failure here: a CI job that clones
// one commit deep has no base branch at all, and the error says so rather
// than diffing against nothing.
func ResolveBase(ctx context.Context, dir string, getenv func(string) string) (string, error) {
	var candidates []string
	if getenv != nil {
		if ref := getenv("GITHUB_BASE_REF"); ref != "" {
			candidates = append(candidates, "origin/"+ref, ref)
		}
	}
	candidates = append(candidates,
		"origin/HEAD", "origin/main", "origin/master", "main", "master")
	if err := requireRepository(ctx, dir, strings.Join(candidates, ", "), "HEAD"); err != nil {
		return "", err
	}
	for _, c := range candidates {
		if refExists(ctx, dir, c) {
			return c, nil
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
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--git-dir")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	_, err := cmd.Output()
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
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "for-each-ref",
		"--format=%(HEAD) %(objectname) %(refname)", "refs/heads", "refs/remotes")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	lines := strings.Split(string(out), "\n")
	// A detached HEAD, which is how a CI job checks out a pull request, has no
	// branch to match by name, so a ref that points at the commit checked out
	// is taken for the change itself.
	headCommit := ""
	if rev, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--verify", "--quiet", "HEAD").Output(); err == nil {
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

func refExists(ctx context.Context, dir, ref string) bool {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return cmd.Run() == nil
}

// gitError returns what git wrote to stderr, which is the only part of an
// exec failure worth showing somebody.
func gitError(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		return strings.TrimSpace(string(ee.Stderr))
	}
	return err.Error()
}
