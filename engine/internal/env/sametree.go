package env

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
)

// UnreadFile is a changed file that no check has read, and why.
type UnreadFile struct{ Path, Why string }

// extent is what is known of a change before the interface is inspected.
type extent struct {
	files []string
	// same is proven: the application running here is the base's.
	same bool
	// unread is why the change could not be read, in our own words. It is empty
	// when it was read. A change nobody could read once looked like one without
	// files.
	unread string
	// loose is the first file that is not committed, when such files alone stand
	// between this checkout and the base.
	loose string
	// removed is whether the change deletes or moves a file of any kind, which is
	// the only way it can take a page away that is a file. files has only code,
	// and a page can be written in Markdown.
	removed bool
	// takesHome is why the change could have taken the page at "/" away from each
	// web service, and empty for one where it could not have.
	takesHome map[string]string
	// unreadFiles are the changed files whose contents nobody read.
	unreadFiles []UnreadFile
	// leftOut is source that no check reads on purpose, and accepted the
	// submodules that the base takes as they come.
	leftOut, accepted []string
	// links are those that lead to a file the checks read, with it.
	links []string
}

// ReadChange reads the change once, before anything else runs. A package
// manager that rewrites its lock file, or what the project's own checks leave
// behind, would otherwise make an unchanged checkout look like a change.
//
// It returns the changed files that could not be read, which every check that
// reads a change has missed. head is the commit those checks are handed too.
// onDisk reads the files as they are on disk instead, committed or not.
func (o *Orchestrator) ReadChange(ctx context.Context, head string, onDisk bool) []UnreadFile {
	e := o.readChange(ctx, head, onDisk)
	o.change = &e
	return e.unreadFiles
}

func (o *Orchestrator) extentOfChange(ctx context.Context) extent {
	if o.change != nil {
		return *o.change
	}
	return o.readChange(ctx, "", false)
}

func (o *Orchestrator) readChange(ctx context.Context, head string, onDisk bool) extent {
	head = o.CommitOf(ctx, head)
	opts := ChangeOptions{Head: head, Getenv: o.getenv}
	if onDisk {
		opts = ChangeOptions{WorkingTree: true, Getenv: o.getenv}
	}
	changed, _, _, _, err := change.Read(ctx, o.changeSource(opts))
	if err != nil {
		return extent{unread: o.whyUnread(ctx)}
	}
	var e extent
	for _, f := range change.WithRemoved(changed) {
		if f.LeftOut {
			e.leftOut = append(e.leftOut, f.Path)
		}
		if f.LinksTo != "" {
			e.links = append(e.links, f.Path+" to "+f.LinksTo)
		}
		if f.Accepted {
			e.accepted = append(e.accepted, f.Path)
		}
		if f.Hides {
			e.unreadFiles = append(e.unreadFiles, UnreadFile{Path: f.Path, Why: f.NotRead})
		}
		if slices.Contains(f.For, change.CodeReview) {
			e.files = append(e.files, f.Path)
		}
	}
	if len(changed) == 0 {
		e.same, e.loose = o.noDifference(ctx, head)
	}
	if !e.same {
		e.removed, e.takesHome = o.removesFiles(ctx), o.homesTaken(ctx)
	}
	return e
}

// askGit answers with git's own error, because an empty answer means "clean" to
// some of the questions below and a failure must never read as that.
func (o *Orchestrator) askGit(ctx context.Context, args ...string) (string, error) {
	out, err := projectgit.Output(ctx, o.opts.Root, args...)
	return strings.TrimRight(string(out), "\n"), err
}

// whyUnread never repeats git's words, which can hold a path or an address.
func (o *Orchestrator) whyUnread(ctx context.Context) string {
	shallow, err := o.askGit(ctx, "rev-parse", "--is-shallow-repository")
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return "git is not installed here"
	case err != nil:
		return "git could not read this checkout"
	case shallow == "true":
		return "this checkout holds only part of the history. With actions/checkout, set fetch-depth: 0"
	}
	return "it could not be compared with a base branch in this checkout"
}

// noDifference reports that nothing at all differs from the base, and is false
// whenever that is not proven. The commits are compared as whole trees, which
// covers a file mode and a submodule. What is not committed counts as well,
// because the application is built from the files as they lie here. A file that
// git ignores is not part of any change and is not looked at. loose is the first
// file in the way when only files that are not committed are.
func (o *Orchestrator) noDifference(ctx context.Context, head string) (same bool, loose string) {
	base, err := change.ResolveBase(ctx, o.opts.Root, o.getenv)
	if err != nil || !o.isTheTarget(base) {
		return false, ""
	}
	// One merge base. With several, being equal to one of them says nothing about
	// what the merge brings in from the others.
	from, err := o.askGit(ctx, "merge-base", "--all", head, base)
	if err != nil || from == "" || strings.Contains(from, "\n") || o.onTheBase(ctx, base, from) {
		return false, ""
	}
	was, err := o.askGit(ctx, "rev-parse", "--verify", from+"^{tree}")
	if err != nil || was == "" {
		return false, ""
	}
	is, err := o.askGit(ctx, "rev-parse", "--verify", head+"^{tree}")
	if err != nil || is != was {
		return false, ""
	}
	// The settings are spelled out, since a repository can carry its own that
	// keep quiet about a submodule or a new file. The state directory is this
	// run's own, and what a change commits there is in its tree.
	open, err := o.askGit(ctx, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none",
		"--", ":/", ":(exclude)"+StateDir)
	if err != nil {
		return false, ""
	}
	if open != "" {
		first, _, _ := strings.Cut(open, "\n")
		return false, first[3:]
	}
	// A file marked assume-unchanged or skip-worktree is left out of the status.
	files, err := o.askGit(ctx, "ls-files", "-v", "--full-name", ":/")
	if err != nil {
		return false, ""
	}
	for _, line := range strings.Split(files, "\n") {
		if line != "" && !strings.HasPrefix(line, "H ") {
			return false, ""
		}
	}
	// What lies here was compared with the commit checked out now.
	return o.headCommit(ctx) == head, ""
}

// isTheTarget reports that base is where this change is going. ResolveBase takes
// the main branch when it cannot find the one a pull request names, and one
// from main into a release would then look like no change at all. A pipeline that
// does not name the target leaves only a guess, which is no proof.
func (o *Orchestrator) isTheTarget(base string) bool {
	if target := o.getenv("GITHUB_BASE_REF"); target != "" {
		return base == change.FullBranch(target) || base == change.FullBranch("origin/"+target)
	}
	return !InCI(o.getenv)
}

// onTheBase reports a branch compared with itself, which proves nothing: on the
// main branch every run is identical to its base, and would never fail again.
// The names are the full ones. With a tag called main, git's short name for the
// branch is heads/main, which is no longer equal to anything.
func (o *Orchestrator) onTheBase(ctx context.Context, branch, from string) bool {
	full, err := o.askGit(ctx, "rev-parse", "--symbolic-full-name", branch)
	// An origin/HEAD that holds a commit and not the name of a branch says
	// nothing about which branch this is.
	if err != nil || full == "" || strings.HasSuffix(full, "/HEAD") {
		return true
	}
	name := strings.TrimPrefix(strings.TrimPrefix(full, "refs/remotes/origin/"), "refs/heads/")
	if here, err := o.askGit(ctx, "symbolic-ref", "--quiet", "HEAD"); err == nil {
		return strings.TrimPrefix(here, "refs/heads/") == name
	}
	// A commit and not a branch. A pull request always has one of its own, even
	// when it is empty. The variable that names the target is not asked: somebody
	// may set it for every pipeline, the ones on main too.
	head, err := o.askGit(ctx, "rev-parse", "HEAD")
	return err != nil || head == from
}
