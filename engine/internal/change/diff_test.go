package change_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

func byPath(files []change.File) map[string]change.File {
	out := map[string]change.File{}
	for _, f := range files {
		out[f.Path] = f
	}
	return out
}

func TestParseUnifiedDiff_ReadsStatusPathsAndCounts(t *testing.T) {
	files := load(t, "rename-delete-binary.diff")
	got := byPath(files)
	require.Len(t, got, 5)

	assert.Equal(t, change.StatusAdded, got[".github/workflows/ci.yml"].Status)
	assert.Equal(t, change.StatusDeleted, got["docs/README.md"].Status)

	renamed := got["api/payments.ts"]
	assert.Equal(t, change.StatusRenamed, renamed.Status)
	assert.Equal(t, "api/billing.ts", renamed.OldPath,
		"where a rename came from is the one thing the new path cannot tell you")

	logo := got["assets/logo.png"]
	assert.True(t, logo.Binary)
	assert.Empty(t, logo.AddedLines, "a binary file has no lines to read")
}

// The failure this guards is the classic one for a diff parser. Removing the
// line "-- end" produces "--- end" and adding the line "++ plus" produces
// "+++ plus", both of which are file header prefixes. A parser that matched
// them anywhere would decide the file it was reading had become a different
// file, and would lose the rest of the change without saying so.
func TestParseUnifiedDiff_ContentThatLooksLikeAFileHeaderIsNotOne(t *testing.T) {
	files := load(t, "header-lookalikes.diff")
	got := byPath(files)
	require.Len(t, got, 3, "three files, not one per header lookalike")

	notes := got["notes with space.md"]
	assert.Equal(t, 1, notes.Added, "the added line is '++ plus', which is content")
	assert.Equal(t, 1, notes.Removed, "the removed line is '-- end', which is content")
	require.Len(t, notes.AddedLines, 1)
	assert.Equal(t, "++ plus", notes.AddedLines[0].Text)

	main := got["src/main.go"]
	assert.Equal(t, 4, main.Added)
	assert.Equal(t, 1, main.Removed)
}

// A file is usually changed in more than one place, and every hunk after the
// first carries its own starting line. A parser that read the first hunk
// header and then counted upward would put every later line at the wrong
// number, which is worse than having no number at all: the report would point
// a reviewer confidently at a line that says something else.
func TestParseUnifiedDiff_EveryHunkAfterTheFirstResetsTheLineNumber(t *testing.T) {
	f := byPath(load(t, "multi-hunk.diff"))["api/handler.ts"]
	require.Len(t, f.AddedLines, 5)

	// Hunk one starts at 8, and the two added lines sit either side of a
	// context line, so the second is not simply the first plus one.
	assert.Equal(t, 9, f.AddedLines[0].N, "first added line of the first hunk")
	assert.Equal(t, 11, f.AddedLines[1].N, "a context line sits between them")

	// Hunk two starts at 42, a long way from where hunk one left off. This is
	// the assertion that fails if later hunk headers are ignored.
	assert.Equal(t, 43, f.AddedLines[2].N, "first added line of the second hunk")
	assert.Equal(t, 44, f.AddedLines[3].N)

	// Hunk three, to catch a parser that handles exactly two.
	assert.Equal(t, 104, f.AddedLines[4].N, "first added line of the third hunk")

	// And the line number reaches the fact, because a number the report does
	// not carry is a number nobody benefits from.
	p := change.Analyze(change.Options{
		Manifest: billingManifest(), Files: load(t, "multi-hunk.diff"),
	})
	var host change.Fact
	for _, fact := range p.Facts {
		if fact.Subject == "api.twilio.com" {
			host = fact
		}
	}
	require.NotEmpty(t, host.Rule, "the outbound host in the second hunk was not found")
	assert.Equal(t, 43, host.Line, "the fact points at the line the host is actually on")
}

// A patch that did not come from git has no "diff --git" line at all: plain
// diff -u writes only the --- and +++ pair. Since --diff takes a file from
// whoever produced it, this input arrives eventually.
//
// Two things have to be true about it, and the second is the point. Nothing
// may be read as a file, because the header this parser trusts is not there
// and guessing from the body is what this parser exists not to do. And the
// result must be the safe answer rather than the quiet one: zero files is
// indistinguishable here from a change that touched nothing, so the fail safe
// fires and every check is selected. A parser that instead read those two
// lines as file metadata would be dereferencing a file it never opened.
func TestParseUnifiedDiff_APatchThatDidNotComeFromGitReadsAsNothingAndSelectsEverything(t *testing.T) {
	body := strings.Join([]string{
		"--- old/config.yaml\t2026-01-01 10:00:00",
		"+++ new/config.yaml\t2026-01-01 10:01:00",
		"@@ -1,2 +1,2 @@",
		"-timeout: 30",
		"+timeout: 1",
		"",
	}, "\n")

	files, truncated, err := change.ParseUnifiedDiff(strings.NewReader(body))
	require.NoError(t, err, "an unrecognised patch is not a parse error; it is a patch with no headers this trusts")
	assert.False(t, truncated)
	assert.Empty(t, files, "nothing here came from a header git wrote, so nothing is claimed as a file")

	p := change.Analyze(change.Options{Manifest: billingManifest(), Files: files})
	assert.True(t, p.Everything,
		"reading no files must select everything: it is not distinguishable from a change that touched nothing")
	assert.Equal(t, change.Checks(), p.Selected())
	assert.Contains(t, strings.Join(p.Blind, "\n"), "does not run the program")
}

// Git quotes a path with unusual bytes in it, using the same escapes a C or Go
// string literal does. A parser that took the quoted form literally would
// report a file nobody can open.
func TestParseUnifiedDiff_UnquotesAPathGitHadToEscape(t *testing.T) {
	files := load(t, "header-lookalikes.diff")
	_, ok := byPath(files)["src/café config.yaml"]
	assert.True(t, ok, "the quoted path was not unescaped; got %v", pathsOf(files))
}

// Line numbers come from the hunk header, not from counting the diff, so a
// fact about a line points at something a reviewer can open.
func TestParseUnifiedDiff_LineNumbersAreTheNewFilesOwn(t *testing.T) {
	files := load(t, "header-lookalikes.diff")
	main := byPath(files)["src/main.go"]
	require.Len(t, main.AddedLines, 4)
	assert.Equal(t, 3, main.AddedLines[0].N)
	assert.Equal(t, 6, main.AddedLines[3].N)

	// A hunk that starts at line 1 would come out right even if the header
	// were ignored and counting started from one, so the same assertion is
	// made against a hunk that starts further down.
	billing := byPath(load(t, "migration-and-billing.diff"))["api/billing.ts"]
	require.Len(t, billing.AddedLines, 6)
	assert.Equal(t, 4, billing.AddedLines[0].N)
	assert.Equal(t, 9, billing.AddedLines[5].N)
}

// git show and git format-patch both put a commit message before the first
// header. None of it is a file.
func TestParseUnifiedDiff_IgnoresAnythingBeforeTheFirstHeader(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "unrecognised.diff"))
	require.NoError(t, err)
	// The preamble is the hostile version on purpose. A commit message that
	// quotes a diff, which is a normal thing to write and a normal thing for
	// git show to print, contains every line a header parser looks for. If
	// anything before the first "diff --git" is read as file metadata, these
	// lines either invent a file or attach themselves to one that follows.
	prefixed := strings.Join([]string{
		"commit 0123456789abcdef",
		"Author: Somebody <s@example.com>",
		"",
		"    a subject line",
		"",
		"    The old code said:",
		"",
		"    --- a/ghost/before.txt",
		"    +++ b/ghost/after.txt",
		"    new file mode 100644",
		"    deleted file mode 100644",
		"    rename from ghost/one.txt",
		"    rename to ghost/two.txt",
		"    Binary files a/ghost.png and b/ghost.png differ",
		"    @@ -1,2 +1,2 @@",
		"    +a line that is not part of any file",
		"",
	}, "\n") + "\n" + string(body)

	files, truncated, err := change.ParseUnifiedDiff(strings.NewReader(prefixed))
	require.NoError(t, err)
	assert.False(t, truncated)
	assert.Equal(t, []string{"pipeline/model.qqq"}, pathsOf(files))
}

func pathsOf(files []change.File) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

// FromGit and ResolveBase are the only parts of this package that touch the
// world, so they are exercised against a real repository rather than a fake
// one. A fake git is a fake answer to the question this package exists to ask.
func TestFromGit_ReadsTheMergeBaseDiffOfARealRepository(t *testing.T) {
	dir := scratchRepo(t)

	base, err := change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	require.NoError(t, err)
	assert.Equal(t, "refs/heads/main", base, "with no remote and no GITHUB_BASE_REF, main is the base")

	files, truncated, err := change.FromGit(context.Background(),
		change.GitOptions{Dir: dir, Base: base, Head: "feature"})
	require.NoError(t, err)
	assert.False(t, truncated)
	assert.Equal(t, []string{"migrations/001.sql", "src/app.go"}, pathsOf(files))

	// The three dot form is what makes this true: main moved on after the
	// branch forked, and the file it moved with is not this change's.
	assert.NotContains(t, pathsOf(files), "unrelated.md")
}

func TestResolveBase_PrefersTheRefTheJobNames(t *testing.T) {
	dir := scratchRepo(t)
	base, err := change.ResolveBase(context.Background(), dir,
		func(k string) string {
			if k == "GITHUB_BASE_REF" {
				return "release"
			}
			return ""
		})
	require.NoError(t, err)
	assert.Equal(t, "refs/heads/release", base)
}

// A checkout cloned one commit deep has no base branch, and the error has to
// say that rather than diffing against nothing and reporting an empty change.
func TestFromGit_SaysSoWhenTheBaseRefIsNotInTheCheckout(t *testing.T) {
	dir := scratchRepo(t)
	_, _, err := change.FromGit(context.Background(),
		change.GitOptions{Dir: dir, Base: "origin/nonexistent", Head: "HEAD"})
	require.Error(t, err)

	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, aferrors.AFDET010, coded.Code())
}

func TestResolveBase_SaysSoWhenNoUsualBaseExists(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, "git", "init", "-q", "-b", "trunk", ".")
	run(t, dir, "git", "config", "user.email", "a@b.c")
	run(t, dir, "git", "config", "user.name", "t")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\n"), 0o644))
	run(t, dir, "git", "add", "-A")
	run(t, dir, "git", "commit", "-qm", "one")

	_, err := change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	require.Error(t, err)
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, aferrors.AFDET010, coded.Code())
}

// A repository whose trunk is develop is not a broken checkout, and the error
// for it has to say which branches are there and that one flag measures
// against them, rather than advising a fetch that would change nothing.
func TestResolveBase_NamesTheBranchesThereAndTheFlagThatPicksOne(t *testing.T) {
	dir := t.TempDir()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	run(t, dir, "git", "init", "-q", "-b", "develop", ".")
	run(t, dir, "git", "config", "user.email", "a@b.c")
	run(t, dir, "git", "config", "user.name", "t")
	run(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "one")
	run(t, dir, "git", "checkout", "-qb", "feature")

	_, err := change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, aferrors.AFDET010, coded.Code())
	assert.Contains(t, coded.Message(), "the branches it has are develop")
	assert.NotContains(t, coded.Message(), "feature",
		"the branch checked out is the change itself, not something to measure it against")
	assert.Contains(t, coded.NextStep(), "af change --base <branch>")
}

// More branches than fit in a sentence are counted rather than listed.
func TestResolveBase_CountsTheBranchesItDoesNotName(t *testing.T) {
	dir := t.TempDir()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	run(t, dir, "git", "init", "-q", "-b", "trunk", ".")
	run(t, dir, "git", "config", "user.email", "a@b.c")
	run(t, dir, "git", "config", "user.name", "t")
	run(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "one")
	for _, b := range []string{"b1", "b2", "b3", "b4", "b5", "b6", "b7"} {
		run(t, dir, "git", "branch", b)
	}

	_, err := change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Contains(t, coded.Message(), "the branches it has are b1, b2, b3, b4, b5 and 2 more")
	assert.NotContains(t, coded.Message(), "trunk", "trunk is checked out")
}

// The sentence can be posted to a pull request, so a branch name that would
// mention somebody or render as markdown is counted, never quoted.
func TestResolveBase_NeverQuotesABranchNameMarkdownCouldActOn(t *testing.T) {
	dir := t.TempDir()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	run(t, dir, "git", "init", "-q", "-b", "feature", ".")
	run(t, dir, "git", "config", "user.email", "a@b.c")
	run(t, dir, "git", "config", "user.name", "t")
	run(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "one")
	run(t, dir, "git", "branch", "@alice/fix")
	// Written into the packed list, because a branch made by git is a file of its name
	// first, and Windows has no file with an angle bracket in its name.
	head, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "packed-refs"),
		[]byte(strings.TrimSpace(string(head))+" refs/heads/x<img>`code`\n"), 0o600))

	_, err = change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.NotContains(t, coded.Message(), "@alice")
	assert.NotContains(t, coded.Message(), "<img>")
	assert.Contains(t, coded.Message(), "it has 2 other branches, with names this message does not repeat")

	run(t, dir, "git", "branch", "develop")
	_, err = change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	require.ErrorAs(t, err, &coded)
	assert.Contains(t, coded.Message(), "the branches it has are develop and 2 more")
}

// The checked-out branch's copy on a remote is the same change, so it is not
// offered as something to measure against.
func TestResolveBase_LeavesOutTheRemoteCopyOfTheBranchCheckedOut(t *testing.T) {
	dir := t.TempDir()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	run(t, dir, "git", "init", "-q", "-b", "develop", ".")
	run(t, dir, "git", "config", "user.email", "a@b.c")
	run(t, dir, "git", "config", "user.name", "t")
	run(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "one")
	run(t, dir, "git", "checkout", "-qb", "feature")
	// A remote-tracking ref, written directly: no remote is reachable here.
	run(t, dir, "git", "update-ref", "refs/remotes/upstream/feature", "HEAD")
	run(t, dir, "git", "update-ref", "refs/remotes/upstream/develop", "HEAD")

	_, err := change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Contains(t, coded.Message(), "the branches it has are develop, upstream/develop")
	assert.NotContains(t, coded.Message(), "upstream/feature")
}

// A directory that is not a repository at all has no base branch to fetch,
// and saying so is the only advice that applies.
func TestResolveBase_SaysSoOutsideARepository(t *testing.T) {
	dir := outsideAnyRepository(t)

	_, err := change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, aferrors.AFDET012, coded.Code())
	assert.Contains(t, coded.Message(), "is not inside a Git repository")
	assert.Contains(t, coded.NextStep(), "af change --diff <file>")
}

func TestFromGit_SaysSoOutsideARepository(t *testing.T) {
	dir := outsideAnyRepository(t)

	_, _, err := change.FromGit(context.Background(), change.GitOptions{Dir: dir, Base: "main"})
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, aferrors.AFDET012, coded.Code())
}

// A mistyped --base used to come back as git's usage text about separating
// paths from revisions. It names the ref and the branches that do exist.
func TestFromGit_NamesARefTheCheckoutDoesNotHave(t *testing.T) {
	dir := scratchRepo(t)

	_, _, err := change.FromGit(context.Background(),
		change.GitOptions{Dir: dir, Base: "nosuch", Head: "HEAD"})
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, aferrors.AFDET010, coded.Code())
	assert.Contains(t, coded.Message(), "nosuch is not a branch, tag or commit in this checkout")
	assert.Contains(t, coded.Message(), "the branches it has are main, release")
	assert.NotContains(t, coded.Message(), "ambiguous argument")
	assert.NotContains(t, coded.Message(), "Use '--'")

	_, _, err = change.FromGit(context.Background(),
		change.GitOptions{Dir: dir, Base: "main", Head: "nohead"})
	require.ErrorAs(t, err, &coded)
	assert.Contains(t, coded.Message(), "nohead is not a branch, tag or commit in this checkout")
}

// A pull request checked out the way CI does it, on a detached HEAD, has no
// branch to leave out by name, and its own refs are not offered as a base.
func TestResolveBase_LeavesOutThePullRequestOnADetachedCheckout(t *testing.T) {
	dir := t.TempDir()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	run(t, dir, "git", "init", "-q", "-b", "develop", ".")
	run(t, dir, "git", "config", "user.email", "a@b.c")
	run(t, dir, "git", "config", "user.name", "t")
	run(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "one")
	run(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "two")
	run(t, dir, "git", "update-ref", "refs/remotes/pull/42/merge", "HEAD")
	run(t, dir, "git", "update-ref", "refs/remotes/upstream/feature", "HEAD")
	run(t, dir, "git", "update-ref", "refs/remotes/upstream/develop", "HEAD~1")
	run(t, dir, "git", "checkout", "-q", "--detach", "HEAD")
	run(t, dir, "git", "branch", "-q", "-D", "develop")

	_, err := change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Contains(t, coded.Message(), "the branches it has are upstream/develop")
	assert.NotContains(t, coded.Message(), "pull/42")
	assert.NotContains(t, coded.Message(), "upstream/feature")
}

// A branch name that a pull request comment renders as a link is counted,
// not quoted, like any other name markdown can act on.
func TestResolveBase_NeverQuotesABranchNameThatRendersAsALink(t *testing.T) {
	dir := t.TempDir()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	run(t, dir, "git", "init", "-q", "-b", "feature", ".")
	run(t, dir, "git", "config", "user.email", "a@b.c")
	run(t, dir, "git", "config", "user.name", "t")
	run(t, dir, "git", "commit", "-q", "--allow-empty", "-m", "one")
	run(t, dir, "git", "branch", "WWW.example.test")

	_, err := change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.NotContains(t, strings.ToLower(coded.Message()), "www.")
	assert.Contains(t, coded.Message(), "it has 1 other branch, with names this message does not repeat")
}

// A checkout git declines to open is reported in git's own words, which name
// the setting that opens it, and not as a ref the checkout does not have.
func TestFromGit_ACheckoutGitWillNotOpenIsReportedInGitsWords(t *testing.T) {
	dir := scratchRepo(t)
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	if out, err := exec.Command("git", "-C", dir, "rev-parse", "--git-dir").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "safe.directory") {
		t.Skip("this git does not refuse a repository owned by another user")
	}

	_, _, err := change.FromGit(context.Background(), change.GitOptions{Dir: dir, Base: "main"})
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, aferrors.AFDET010, coded.Code())
	assert.Contains(t, coded.Message(), "safe.directory")
	assert.NotContains(t, coded.Message(), "is not a branch, tag or commit")

	_, err = change.ResolveBase(context.Background(), dir, func(string) string { return "" })
	require.ErrorAs(t, err, &coded)
	assert.Contains(t, coded.Message(), "safe.directory")
	assert.NotContains(t, coded.Message(), "none of the usual base refs")
}

// outsideAnyRepository returns a directory git does not place inside a
// repository, and skips when the temporary directory happens to sit in one.
func outsideAnyRepository(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	dir := t.TempDir()
	if exec.Command("git", "-C", dir, "rev-parse", "--git-dir").Run() == nil {
		t.Skip("the temporary directory is inside a Git repository")
	}
	return dir
}

// scratchRepo builds a repository with a branch that forked before main moved
// on, which is the shape every pull request has and the shape a two dot diff
// gets wrong.
func scratchRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}

	run(t, dir, "git", "init", "-q", "-b", "main", ".")
	run(t, dir, "git", "config", "user.email", "a@b.c")
	run(t, dir, "git", "config", "user.name", "t")
	write("src/app.go", "package main\n")
	run(t, dir, "git", "add", "-A")
	run(t, dir, "git", "commit", "-qm", "base")
	run(t, dir, "git", "branch", "release")

	run(t, dir, "git", "checkout", "-qb", "feature")
	write("src/app.go", "package main\n\nfunc handler() {}\n")
	write("migrations/001.sql", "ALTER TABLE t ADD COLUMN c text;\n")
	run(t, dir, "git", "add", "-A")
	run(t, dir, "git", "commit", "-qm", "feature")

	run(t, dir, "git", "checkout", "-q", "main")
	write("unrelated.md", "moved on\n")
	run(t, dir, "git", "add", "-A")
	run(t, dir, "git", "commit", "-qm", "unrelated")
	run(t, dir, "git", "checkout", "-q", "feature")
	return dir
}

// TestFileAtRef_ReadsTheHeadSideAndReportsAnAbsentPath proves the whole file
// context the static reviewer feeds the model actually comes back from git: the
// head side content of a changed file at a ref, and a clean ok=false, not an
// error, for a path that ref does not carry. It is the real capability behind
// the reviewer's FileReader, so it is proven against a real repository rather
// than assumed.
func TestFileAtRef_ReadsTheHeadSideAndReportsAnAbsentPath(t *testing.T) {
	dir := scratchRepo(t)

	content, ok, err := change.FileAtRef(context.Background(), dir, "feature", "src/app.go")
	require.NoError(t, err)
	require.True(t, ok, "a file present at the ref is read")
	assert.Equal(t, "package main\n\nfunc handler() {}\n", content,
		"the head side content is the file as of that ref, the side the added lines came from")

	// unrelated.md exists on main but not on feature, so at the feature ref it is
	// an absence, which is ok=false with no error rather than a failure.
	_, ok, err = change.FileAtRef(context.Background(), dir, "feature", "unrelated.md")
	require.NoError(t, err, "a path absent at the ref is not an error")
	assert.False(t, ok, "an absent path reports ok=false so the reviewer falls back to the added lines")

	// An empty ref defaults to HEAD, which the checkout leaves on feature.
	content, ok, err = change.FileAtRef(context.Background(), dir, "", "src/app.go")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "package main\n\nfunc handler() {}\n", content, "an empty ref reads HEAD")
}

func run(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "%s %s: %s", name, strings.Join(args, " "), out)
}

// Git takes a tag before a branch of the same name, and whoever opens a pull
// request may push a tag. One called like the base, on the changed commit, made
// the diff empty.
func TestATagCannotStandInForTheBase(t *testing.T) {
	for name, tc := range map[string]struct {
		env     map[string]string
		tag     string
		prepare func(dir string)
	}{
		"a local main":                      {tag: "main"},
		"the remote's main":                 {tag: "origin/main", prepare: func(dir string) { run(t, dir, "git", "update-ref", "refs/remotes/origin/main", "main") }},
		"the named target":                  {tag: "release", env: map[string]string{"GITHUB_BASE_REF": "release"}},
		"only the tag is so":                {tag: "origin/main"},
		"a named target that is only a tag": {tag: "origin/later", env: map[string]string{"GITHUB_BASE_REF": "later"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := scratchRepo(t)
			run(t, dir, "git", "checkout", "-q", "feature")
			if tc.prepare != nil {
				tc.prepare(dir)
			}
			run(t, dir, "git", "tag", tc.tag, "feature")
			files, base, _, _, err := change.Read(context.Background(), change.Source{Root: dir, Getenv: func(k string) string { return tc.env[k] }})
			require.NoError(t, err)
			assert.NotEmpty(t, files, "measured against %s", base)
			assert.NotContains(t, base, "refs/", "people are shown the short name")
		})
	}
}
