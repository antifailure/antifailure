// Package projectgit asks git about the project af checks. Every git process
// that the engine starts in a project goes through it. A test here finds a call
// beside it when the name git is written out: as a string of its own, at the
// start of a command in a call of exec, as a git library, or in the usual calls
// of TypeScript. It does not find a command line that is put together elsewhere.
//
// A clone brings files that somebody else wrote. Git looks for a repository from
// the folder it is asked in, and takes any folder with HEAD, objects and refs in
// it for one, and those can be committed. Such a folder would answer in the
// place of the repository, and its configuration names programs that git starts.
//
// So git is never left to look. The nearest folder that holds a .git, which no
// commit can contain, is found here and handed over as GIT_DIR and
// GIT_WORK_TREE. A question about a folder is still asked in that folder, so
// git's answers do not change. Both are given as git itself spells them. A disk
// that folds names opens a path that was typed in another case, but git compares
// the letters, and would take itself to be outside the project. They are not
// relative, because git moves to the top for some questions, and a fetch that it
// starts from there would look for the remote in the wrong folder.
//
// The .git/config of that repository does not come with a clone. It is trusted
// as git itself trusts it: when it belongs to this user, or safe.directory says
// so. Git does not check that for a repository it was handed, so it is asked
// once. The settings in always are switched off all the same, since no question
// af asks needs what they start.
//
// Two things stay as git does them. A partial clone still gets a missing object
// from its remote, with the transport that the .git/config names, except when
// files are listed for any owner. And git still looks into a submodule that is
// checked out, whose configuration lies in the outer .git and is trusted like
// that one.
package projectgit

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// ErrNoRepository says it in git's own words, because people see them.
var ErrNoRepository = errors.New("fatal: not a git repository (or any of the parent directories): .git")

// always are the options of every call. The command line decides over every
// configuration file, and git hands it on to the processes it starts, such as
// the status of a submodule.
var always = []string{
	"--no-pager",
	"-c", "core.fsmonitor=false",
	"-c", "core.hooksPath=/dev/null",
	// Since 2.54 a configuration can hold hooks as well, and hooksPath does not
	// reach those. These are the events a question here can cause. Git 2.54
	// itself does not know the switches yet and still runs such a hook.
	"-c", "hook.post-checkout.enabled=false",
	"-c", "hook.post-index-change.enabled=false",
	"-c", "hook.reference-transaction.enabled=false",
	"-c", "hook.pre-auto-gc.enabled=false",
	"-c", "submodule.recurse=false",
	"-c", "safe.bareRepository=explicit",
}

// dropped are the variables that point git at another repository or change what
// a question means. A git hook runs with some of them set. What a person sets
// for themselves, such as GIT_SSH_COMMAND or GIT_CONFIG_GLOBAL, is kept.
var dropped = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_PREFIX",
	"GIT_NAMESPACE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_GRAFT_FILE",
	"GIT_SHALLOW_FILE", "GIT_REPLACE_REF_BASE", "GIT_ATTR_SOURCE", "GIT_CONFIG",
	"GIT_LITERAL_PATHSPECS", "GIT_GLOB_PATHSPECS", "GIT_NOGLOB_PATHSPECS", "GIT_ICASE_PATHSPECS",
	"GIT_EXTERNAL_DIFF", "GIT_DIFF_OPTS",
}

// Output runs one git command in dir, a folder of the project, and returns what
// it printed. A failure of git is an *exec.ExitError with git's words in Stderr.
func Output(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd, err := Command(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	return cmd.Output()
}

// Command is Output for a caller that wants the process itself. The error is
// ErrNoRepository, or that there is no git, or git's refusal of a repository
// that belongs to somebody else.
func Command(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	at, top, err := find(dir)
	if err != nil {
		return nil, err
	}
	spelled, err := trusted(ctx, top)
	if err != nil {
		return nil, err
	}
	if err := placed(ctx, at, top, spelled); err != nil {
		return nil, err
	}
	return start(ctx, at, spelled, args), nil
}

// ListForAnyOwner lists files of the index, also in a repository of another
// user, which a checkout in a container usually is. Listing runs no filter and
// no program, and here it cannot reach the network either. Nothing else may be
// asked this way. Git makes no check of the owner for a repository it is handed,
// in any version, so no setting is needed for it. The repository is named from
// the folder that is asked in, since git was not asked how it spells it.
func ListForAnyOwner(ctx context.Context, dir string, args ...string) ([]byte, error) {
	at, top, err := find(dir)
	if err != nil {
		return nil, err
	}
	up, err := filepath.Rel(at, top)
	if err != nil {
		return nil, err
	}
	if err := placed(ctx, at, top, up); err != nil {
		return nil, err
	}
	cmd := start(ctx, at, up, append([]string{"ls-files"}, args...))
	cmd.Env = append(cmd.Env, "GIT_LITERAL_PATHSPECS=1", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	return cmd.Output()
}

// Top is the folder that holds the repository dir is in.
func Top(dir string) (string, error) {
	_, top, err := find(dir)
	return top, err
}

// find is dir with its links followed, and the folder that holds its repository.
func find(dir string) (at, top string, err error) {
	if _, err := exec.LookPath("git"); err != nil {
		return "", "", err
	}
	if at, err = filepath.Abs(dir); err != nil {
		return "", "", err
	}
	if real, err := filepath.EvalSymlinks(at); err == nil {
		at = real
	}
	if top = topOf(at); top == "" {
		return "", "", ErrNoRepository
	}
	return at, top, nil
}

// start is git in the folder at, for the repository in tree.
func start(ctx context.Context, at, tree string, args []string) *exec.Cmd {
	if len(args) > 0 && (args[0] == "diff" || args[0] == "show") {
		args = slices.Insert(slices.Clone(args), 1, "--no-ext-diff", "--no-textconv")
	}
	cmd := exec.CommandContext(ctx, "git", slices.Concat(always, []string{"-C", at}, args)...)
	cmd.Env = append(environ(), "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true",
		"GIT_DIR="+filepath.ToSlash(filepath.Join(tree, ".git")), "GIT_WORK_TREE="+filepath.ToSlash(tree))
	return cmd
}

func environ() []string {
	return slices.DeleteFunc(os.Environ(), func(v string) bool {
		key, _, _ := strings.Cut(v, "=")
		return slices.ContainsFunc(dropped, func(d string) bool { return strings.EqualFold(d, key) })
	})
}

// believed are the repositories git has said it trusts, with the name git has for
// each, so that a run asks once.
var believed sync.Map

// trusted lets git itself say whether it takes the repository in top. Git asks
// for the owner only when it looks for the repository, so here it looks, from
// the folder that holds the .git. Its refusal names the remedy. The answer is top
// as git spells it.
func trusted(ctx context.Context, top string) (string, error) {
	if spelled, known := believed.Load(top); known {
		return spelled.(string), nil
	}
	cmd := exec.CommandContext(ctx, "git", slices.Concat(always, []string{"-C", top, "rev-parse", "--show-toplevel"})...)
	cmd.Env = append(environ(), "LC_ALL=C") // a caller looks for words in the refusal
	out, err := cmd.Output()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return "", errors.New(strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return "", err
	}
	answered := filepath.FromSlash(strings.TrimRight(string(out), "\r\n"))
	if !sameFolder(top, answered) {
		return "", fmt.Errorf("%w for %q and not for %q", errElsewhere, answered, top)
	}
	believed.Store(top, answered)
	return answered, nil
}

// inPlace are the folders git has placed in their repository, for the same reason.
var inPlace sync.Map

// placed is an error unless git takes itself to be in the folder it is asked in.
// Git does not fail when it takes itself to be outside: it answers about the
// whole repository. In top there is nothing to mistake. tree is what git is told.
func placed(ctx context.Context, at, top, tree string) error {
	asked := [2]string{at, tree}
	if _, known := inPlace.Load(asked); known || at == top {
		return nil
	}
	out, err := start(ctx, at, tree, []string{"rev-parse", "--show-prefix"}).Output()
	if err != nil {
		return err
	}
	prefix := strings.TrimRight(string(out), "\r\n")
	if !sameFolder(at, filepath.Join(top, filepath.FromSlash(prefix))) {
		return fmt.Errorf("git answers for the folder %q of %q and not for %q", prefix, top, at)
	}
	inPlace.Store(asked, true)
	return nil
}

func sameFolder(a, b string) bool {
	one, err := os.Stat(a)
	if err != nil {
		return false
	}
	two, err := os.Stat(b)
	return err == nil && os.SameFile(one, two)
}

// topOf is the nearest folder at or above at that holds a repository in .git,
// or empty.
func topOf(at string) string {
	for {
		if isRepository(filepath.Join(at, ".git")) {
			return at
		}
		up := filepath.Dir(at)
		if up == at {
			return ""
		}
		at = up
	}
}

// isRepository tells a .git from an empty folder of that name, which a container
// mount leaves and git passes over. In a linked worktree and in a submodule it
// is a file. Whether the repository is a whole one is for git to say.
func isRepository(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		return info.Mode().IsRegular()
	}
	_, err = os.Lstat(filepath.Join(path, "HEAD"))
	return err == nil
}
