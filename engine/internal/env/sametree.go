package env

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
)

// extent is what is known of a change before the interface is inspected.
type extent struct {
	files []string
	// same is proven: the application running here is the base's.
	same bool
	// unread is why the change could not be read, in our own words. It is empty
	// when it was read. A change nobody could read once looked like one without
	// files.
	unread string
}

func (o *Orchestrator) extentOfChange(ctx context.Context) extent {
	changed, err := o.CodeFiles(ctx, ChangeOptions{Getenv: o.getenv})
	if err != nil {
		return extent{unread: o.whyUnread(ctx)}
	}
	var e extent
	for _, f := range changed {
		e.files = append(e.files, f.Path)
	}
	e.same = len(e.files) == 0 && o.noDifference(ctx)
	return e
}

// askGit answers with git's own error, because an empty answer means "clean" to
// some of the questions below and a failure must never read as that.
func (o *Orchestrator) askGit(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", o.opts.Root}, args...)...).Output()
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
// git ignores is not part of any change and is not looked at.
func (o *Orchestrator) noDifference(ctx context.Context) bool {
	base, err := change.ResolveBase(ctx, o.opts.Root, o.getenv)
	if err != nil {
		return false
	}
	from, err := o.askGit(ctx, "merge-base", "HEAD", base)
	if err != nil || from == "" || o.onTheBase(ctx, base, from) {
		return false
	}
	was, err := o.askGit(ctx, "rev-parse", "--verify", from+"^{tree}")
	if err != nil || was == "" {
		return false
	}
	is, err := o.askGit(ctx, "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil || is != was {
		return false
	}
	// The settings are spelled out, since a repository can carry its own that
	// keep quiet about a submodule or a new file. The state directory is this
	// run's own, and what a change commits there is in its tree.
	open, err := o.askGit(ctx, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none",
		"--", ":/", ":(exclude)"+StateDir)
	if err != nil || open != "" {
		return false
	}
	// A file marked assume-unchanged or skip-worktree is left out of the status.
	files, err := o.askGit(ctx, "ls-files", "-v")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(files, "\n") {
		if line != "" && !strings.HasPrefix(line, "H ") {
			return false
		}
	}
	return true
}

// onTheBase reports a branch compared with itself, which proves nothing: on the
// main branch every run is identical to its base, and would never fail again.
func (o *Orchestrator) onTheBase(ctx context.Context, base, from string) bool {
	name := base
	if full, err := o.askGit(ctx, "rev-parse", "--abbrev-ref", base); err == nil && full != "" {
		name = full
	}
	name = strings.TrimPrefix(name, "origin/")
	if here, err := o.askGit(ctx, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		return here == name
	}
	// A pipeline checks out a commit and not a branch.
	if ref := o.getenv("GITHUB_REF_NAME"); ref != "" {
		return ref == name
	}
	head, err := o.askGit(ctx, "rev-parse", "HEAD")
	return err != nil || head == from
}
