package projectgit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ownCheckout does not send anybody to unset GIT_DIR alone. That ends the refusal,
// and every branch is then default without a word about it.
const ownCheckout = "Work in a checkout that has its own .git, which git clone and git worktree add make. " +
	"Do not only unset GIT_DIR: af then calls every branch of this project default, and they share one app copy"

// BranchError is a branch that af cannot tell. Why and Do are af's own words and
// name no folder. A caller that takes a branch adds that as another way out.
type BranchError struct {
	Why, Do string
	dir     string
	cause   error
}

func (e *BranchError) Error() string {
	said := fmt.Sprintf("af cannot tell which branch %s is on: %s", e.dir, e.Why)
	if e.cause != nil {
		said += " (" + e.cause.Error() + ")"
	}
	return said
}

func (e *BranchError) Unwrap() error { return e.cause }

var errElsewhere = errors.New("git answers")

// Branch is the branch that is checked out for dir, or default. An environment
// is found by its branch, so two branches that are both called default share one.
// Default is therefore only for these cases, in which git has no branch to tell
// either. Everything else is a *BranchError.
//
//   - There is no git, or no repository.
//   - The commit is checked out without a branch, or there is no commit yet.
//   - Git does not use the repository because of its owner, or because it is
//     broken.
//
// GIT_DIR takes the place of the last two and of a missing repository for git and
// not for af, so with it they are no such case.
func Branch(dir string) (string, error) {
	out, err := Output(context.Background(), dir, "rev-parse", "--abbrev-ref", "HEAD")
	branch, set := strings.TrimSpace(string(out)), os.Getenv("GIT_DIR") != ""
	refuse := func(why, do string, cause error) (string, error) {
		return "", &BranchError{Why: why, Do: do, dir: dir, cause: cause}
	}
	says := func(words string) bool { return err != nil && strings.Contains(err.Error(), words) }
	// trusted has these words from git in English. The second are those of 2.35.
	owner := says("detected dubious ownership in repository") || says("fatal: unsafe repository")
	switch {
	case err == nil && branch != "" && branch != "HEAD":
		return branch, nil
	case errors.Is(err, exec.ErrNotFound):
		return "default", nil
	case errors.Is(err, ErrNoRepository) && set:
		return refuse("GIT_DIR is set, and af does not follow it: there is no .git in the project's folder or above it", ownCheckout, nil)
	case errors.Is(err, ErrNoRepository), !set && (owner || says("fatal: not a git repository")):
		return "default", nil
	case err == nil && branch == "HEAD", unborn(dir, err):
		if set && namesAnother(dir) {
			return refuse("the project's own repository is on no branch, and af does not follow GIT_DIR, which names another one",
				"Check out a branch that has a commit in the project's own repository, with GIT_DIR unset for that because git follows it", nil)
		}
		return "default", nil
	case owner:
		return refuse("the repository belongs to another user, so git does not use it", "Add it to git's safe.directory if you trust it", err)
	case errors.Is(err, errElsewhere):
		return refuse("git does not take the nearest .git for the repository of its folder: its core.worktree names another folder, or it is broken",
			"Correct core.worktree or repair that .git", err)
	case isBare(dir):
		return refuse("core.bare is true in the configuration of the repository, so git sees no checkout in it", "Set core.bare to false", err)
	}
	return refuse("git gave no answer that af knows", "Run git status in the project's folder and repair what it says", err)
}

// unborn says whether err comes from a branch that has no commit yet. What git
// says about it is in the language of the user, so git is asked for the parts.
func unborn(dir string, err error) bool {
	if exit := (*exec.ExitError)(nil); !errors.As(err, &exit) {
		return false
	}
	ref, err := Output(context.Background(), dir, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return false
	}
	_, err = Output(context.Background(), dir, "show-ref", "--verify", "--quiet", strings.TrimSpace(string(ref)))
	exit := (*exec.ExitError)(nil)
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

// namesAnother says whether GIT_DIR is a repository other than the one of dir. A
// hook has it set to its own. Git takes it from the folder it is asked in.
func namesAnother(dir string) bool {
	named := os.Getenv("GIT_DIR")
	if !filepath.IsAbs(named) {
		named = filepath.Join(dir, named)
	}
	if _, err := os.Stat(named); err != nil {
		return false
	}
	own, err := Output(context.Background(), dir, "rev-parse", "--absolute-git-dir")
	if err == nil && sameFolder(named, strings.TrimRight(string(own), "\r\n")) {
		return false
	}
	top, err := Top(dir)
	return err != nil || !sameFolder(named, filepath.Join(top, ".git"))
}

// isBare asks for the setting that makes git see no checkout. trusted has failed
// then, so git looks for the repository in its folder, as it does there.
func isBare(dir string) bool {
	top, err := Top(dir)
	if err != nil {
		return false
	}
	cmd := exec.Command("git", append(append([]string{}, always...), "-C", top, "rev-parse", "--is-bare-repository")...) //nolint:gosec // fixed arguments
	cmd.Env = environ()
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}
