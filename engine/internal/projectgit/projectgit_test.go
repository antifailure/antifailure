package projectgit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

func ask(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := Output(context.Background(), dir, args...)
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		t.Fatalf("git %v: %s", args, exit.Stderr)
	}
	require.NoError(t, err, "git %v", args)
	return strings.TrimSpace(string(out))
}

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

// repo is a repository with one commit that holds a file.
func repo(t *testing.T) string {
	t.Helper()
	dir := tempDir(t)
	plantedrepo.Git(t, dir, "init", "-q", "-b", "main")
	plantedrepo.Write(t, filepath.Join(dir, "a.txt"), "a\n")
	plantedrepo.Git(t, dir, "add", "-A")
	plantedrepo.Git(t, dir, "commit", "-qm", "first")
	return dir
}

// runs is a shell command that leaves a mark, and says whether it ran.
func runs(t *testing.T) (command string, ran func() bool) {
	t.Helper()
	mark := filepath.Join(tempDir(t), "ran")
	return "echo x >> '" + filepath.ToSlash(mark) + "'; cat", func() bool {
		_, err := os.Stat(mark)
		_ = os.Remove(mark)
		return err == nil
	}
}

func TestAPlantedRepositoryNeverAnswers(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{"antifailure.yaml": "name: shop\n"})
	require.Equal(t, "main", ask(t, r.App, "rev-parse", "--abbrev-ref", "HEAD"))
	require.Equal(t, r.Commit, ask(t, r.App, "rev-parse", "HEAD"))
	require.Equal(t, filepath.ToSlash(r.Top), ask(t, r.App, "rev-parse", "--show-toplevel"))
	require.Equal(t, "app/", ask(t, r.App, "rev-parse", "--show-prefix"))
	require.Empty(t, ask(t, r.App, "status", "--porcelain", "--", ":/"))
	require.Equal(t, "name: shop", ask(t, r.App, "show", "HEAD:./antifailure.yaml"))
	require.NotContains(t, ask(t, r.App, "remote", "get-url", "origin"), "planted/planted")
	require.Contains(t, ask(t, r.App, "ls-files", "--full-name"), "app/antifailure.yaml")

	// Below the planted folder, and through a link to it from elsewhere.
	deep := filepath.Join(r.App, "refs", "heads")
	require.Equal(t, "app/refs/heads/", ask(t, deep, "rev-parse", "--show-prefix"))
	if runtime.GOOS != "windows" {
		link := filepath.Join(tempDir(t), "link")
		require.NoError(t, os.Symlink(r.App, link))
		require.Equal(t, "main", ask(t, link, "rev-parse", "--abbrev-ref", "HEAD"))
	}
	r.NothingRan()
}

// With no repository around it, the planted one is not a repository either.
func TestAPlantedRepositoryAloneIsNoRepository(t *testing.T) {
	dir := tempDir(t)
	plantedrepo.Git(t, dir, "init", "-q", "--bare", dir)
	_, err := Output(context.Background(), dir, "rev-parse", "HEAD")
	require.ErrorIs(t, err, ErrNoRepository)
	out, plain := exec.Command("git", "-C", tempDir(t), "rev-parse", "HEAD").CombinedOutput()
	require.Error(t, plain)
	require.Equal(t, err.Error(), strings.TrimSpace(string(out)), "it says what git says")
}

func TestNothingFromOutsidePointsGitElsewhere(t *testing.T) {
	dir, other := repo(t), repo(t)
	plantedrepo.Git(t, other, "checkout", "-qb", "other")
	for name, value := range map[string]string{
		"GIT_DIR": filepath.Join(other, ".git"), "GIT_WORK_TREE": other, "GIT_INDEX_FILE": filepath.Join(other, "none"),
		"GIT_OBJECT_DIRECTORY": filepath.Join(other, ".git", "objects"), "GIT_NAMESPACE": "x", "GIT_LITERAL_PATHSPECS": "1",
	} {
		t.Setenv(name, value)
	}
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, ".git"))
	require.Equal(t, "main", ask(t, dir, "rev-parse", "--abbrev-ref", "HEAD"))
	require.Equal(t, "a", ask(t, dir, "show", "HEAD:a.txt"))
	require.Empty(t, ask(t, dir, "status", "--porcelain", "--", ":/"))
}

// What no question needs is off in the outer repository too. Its filters are not:
// git-lfs and git-crypt are filters, and git trusts that file as we do.
func TestProgramsNoQuestionNeedsAreOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook is a Unix program")
	}
	hook := func(t *testing.T, dir, command string) {
		path := filepath.Join(dir, ".git", "evil", "post-checkout")
		plantedrepo.Write(t, path, "#!/bin/sh\n"+command+" < /dev/null\n")
		require.NoError(t, os.Chmod(path, 0o700)) //nolint:gosec // it has to run
		plantedrepo.Git(t, dir, "config", "core.hooksPath", filepath.Dir(path))
	}
	set := func(key string) func(*testing.T, string, string) {
		return func(t *testing.T, dir, command string) { plantedrepo.Git(t, dir, "config", key, command) }
	}
	for name, tc := range map[string]struct {
		plant func(t *testing.T, dir, command string)
		args  []string
	}{
		"fsmonitor":         {set("core.fsmonitor"), []string{"status"}},
		"external diff":     {set("diff.external"), []string{"diff", "HEAD"}},
		"a driver's diff":   {set("diff.x.command"), []string{"diff", "HEAD"}},
		"textconv":          {set("diff.x.textconv"), []string{"diff", "HEAD"}},
		"textconv, in show": {set("diff.x.textconv"), []string{"show", "HEAD~1"}},
		"a hook":            {hook, []string{"worktree", "add", "--detach", "NEW", "HEAD"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo(t)
			plantedrepo.Write(t, filepath.Join(dir, ".gitattributes"), "a.txt diff=x\n")
			plantedrepo.Git(t, dir, "add", "-A")
			plantedrepo.Git(t, dir, "commit", "-qm", "attributes")
			command, ran := runs(t)
			tc.plant(t, dir, command)
			// The same number of bytes at another time makes git read the file.
			touch := func() { plantedrepo.Write(t, filepath.Join(dir, "a.txt"), "b\n") }
			args := func() []string {
				a := slices.Clone(tc.args)
				if i := slices.Index(a, "NEW"); i >= 0 {
					a[i] = filepath.Join(tempDir(t), "new")
				}
				return a
			}
			touch()
			_, _ = Output(context.Background(), dir, args()...)
			require.False(t, ran(), "through this package")
			touch()
			_ = exec.Command("git", append([]string{"-C", dir}, args()...)...).Run() //nolint:gosec // a test
			require.True(t, ran(), "git by itself runs it, so the test can see it")
		})
	}
}

// Git 2.54 brought hooks that are named in the configuration, and 2.55 the
// switches for them.
func TestAHookOfTheConfigurationIsOff(t *testing.T) {
	events := []string{"post-checkout", "post-index-change", "reference-transaction", "pre-auto-gc"}
	dir := repo(t)
	cmd, err := Command(context.Background(), dir, "status")
	require.NoError(t, err)
	for _, event := range events {
		require.Contains(t, cmd.Args, "hook."+event+".enabled=false")
	}

	command, ran := runs(t)
	for _, event := range events {
		plantedrepo.Git(t, dir, "config", "hook.x-"+event+".event", event)
		plantedrepo.Git(t, dir, "config", "hook.x-"+event+".command", command+" < /dev/null; true")
	}
	_ = ran()
	add := func() []string {
		return []string{"worktree", "add", "--detach", filepath.Join(tempDir(t), "new"), "HEAD"}
	}
	require.NoError(t, exec.Command("git", append([]string{"-C", dir}, add()...)...).Run()) //nolint:gosec // a test
	version := plantedrepo.Git(t, dir, "version")
	if !ran() || strings.HasPrefix(version, "git version 2.54.") {
		t.Skipf("%s has no such hooks, or no switch for them", version)
	}
	ask(t, dir, add()...)
	require.False(t, ran())
}

// The status of a submodule is a git process of its own, with a configuration
// of its own.
func TestASubmodulesConfigurationRunsNothing(t *testing.T) {
	inner := repo(t)
	top := repo(t)
	plantedrepo.Git(t, top, "submodule", "add", "-q", inner, "sub")
	plantedrepo.Git(t, top, "commit", "-qm", "sub")
	sub := filepath.Join(top, "sub")

	require.Equal(t, "sub/", ask(t, top, "ls-files", "--recurse-submodules", "sub")[:4], "submodules are listed")
	require.Equal(t, filepath.ToSlash(sub), ask(t, sub, "rev-parse", "--show-toplevel"), "asked inside, the submodule answers")

	command, ran := runs(t)
	plantedrepo.Git(t, sub, "config", "core.fsmonitor", command)
	body, err := os.ReadFile(filepath.Join(top, ".git", "modules", "sub", "config"))
	require.NoError(t, err)
	require.Contains(t, string(body), "fsmonitor", "it lies in the outer .git")
	plantedrepo.Write(t, filepath.Join(sub, "a.txt"), "b\n")
	require.Contains(t, ask(t, top, "status", "--porcelain", "--ignore-submodules=none"), "sub")
	require.False(t, ran())
	_ = exec.Command("git", "-C", top, "status").Run() //nolint:gosec // a test
	require.True(t, ran(), "git by itself runs it")
}

// A submodule that was never checked out is an empty folder. Whatever lies there
// without a .git is not taken for the submodule.
func TestAFolderInThePlaceOfASubmoduleRunsNothing(t *testing.T) {
	inner, top := repo(t), repo(t)
	plantedrepo.Git(t, top, "submodule", "add", "-q", inner, "sub")
	plantedrepo.Git(t, top, "commit", "-qm", "sub")
	dir := filepath.Join(tempDir(t), "clone")
	plantedrepo.Git(t, top, "clone", "-q", top, dir)
	sub := filepath.Join(dir, "sub")
	questions := func() {
		for _, args := range [][]string{
			{"status", "--porcelain", "--ignore-submodules=none"}, {"diff", "--raw", "--ignore-submodules=none", "HEAD"},
			{"ls-files", "--recurse-submodules"}, {"ls-files", "--others", "--exclude-standard"},
			{"archive", "--format=tar", "HEAD"}, {"worktree", "add", "--detach", filepath.Join(tempDir(t), "new"), "HEAD"},
		} {
			ask(t, dir, args...)
		}
		require.Equal(t, filepath.ToSlash(dir), ask(t, sub, "rev-parse", "--show-toplevel"))
		ask(t, sub, "status", "--porcelain")
	}
	entries, err := os.ReadDir(sub)
	require.NoError(t, err)
	require.Empty(t, entries, "it is not checked out")
	questions()

	command, ran := runs(t)
	plantedrepo.Git(t, dir, "init", "-q", "--bare", sub)
	plantedrepo.Write(t, filepath.Join(sub, "config"),
		"[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tworktree = .\n\tfsmonitor = \""+command+"\"\n")
	questions()
	require.False(t, ran())
	_ = exec.Command("git", "-c", "safe.bareRepository=all", "-C", sub, "status").Run() //nolint:gosec // a test
	require.True(t, ran(), "git asked in that folder by itself runs it")
}

// The repository of an honest person, in every form it comes in.
func TestHonestRepositoriesAnswerAsGitDoes(t *testing.T) {
	origin := repo(t)
	plantedrepo.Write(t, filepath.Join(origin, "web", "app.js"), "x\n")
	plantedrepo.Git(t, origin, "add", "-A")
	plantedrepo.Git(t, origin, "commit", "-qm", "second")
	under := tempDir(t)
	at := func(name string) string { return filepath.Join(under, name) }

	plantedrepo.Git(t, origin, "worktree", "add", "-q", "-b", "tree", at("worktree"))
	plantedrepo.Git(t, under, "clone", "-q", "--bare", origin, at("bare.git"))
	plantedrepo.Git(t, at("bare.git"), "worktree", "add", "-q", "--detach", at("of-bare"))
	plantedrepo.Git(t, under, "clone", "-q", "--depth=1", "file://"+filepath.ToSlash(origin), at("shallow"))
	plantedrepo.Git(t, under, "clone", "-q", "--separate-git-dir="+at("elsewhere"), origin, at("separate"))
	plantedrepo.Git(t, under, "init", "-q", at("empty"))
	plantedrepo.Git(t, under, "clone", "-q", origin, at("super"))
	plantedrepo.Git(t, at("super"), "submodule", "add", "-q", origin, "sub")
	// What actions/checkout does: no clone, a fetch into a new repository, and a
	// commit that is on no branch.
	plantedrepo.Git(t, under, "init", "-q", at("action"))
	plantedrepo.Git(t, at("action"), "remote", "add", "origin", origin)
	plantedrepo.Git(t, at("action"), "fetch", "-q", "--depth=1", "origin", "+HEAD:refs/remotes/pull/7/merge")
	plantedrepo.Git(t, at("action"), "checkout", "-q", "--force", "refs/remotes/pull/7/merge")
	plantedrepo.Git(t, at("action"), "config", "http.https://github.com/.extraheader", "AUTHORIZATION: basic x")

	for _, dir := range []string{origin, filepath.Join(origin, "web"), at("worktree"), at("worktree/web"), at("of-bare"),
		at("shallow"), at("separate"), at("empty"), at("super"), at("super/sub"), at("super/sub/web"), at("action")} {
		for _, args := range [][]string{
			{"rev-parse", "HEAD"}, {"rev-parse", "--abbrev-ref", "HEAD"}, {"rev-parse", "--show-toplevel", "--show-prefix"},
			{"rev-parse", "--is-shallow-repository"}, {"symbolic-ref", "--quiet", "HEAD"}, {"cat-file", "commit", "HEAD"},
			{"show", "HEAD:./app.js"}, {"diff", "--raw", "-z", "HEAD"}, {"status", "--porcelain", "-z", "--", ":/"},
			{"ls-files", "-z", "--cached", "--recurse-submodules"}, {"ls-files", "--others", "--exclude-standard"},
			{"ls-tree", "-r", "--name-only", "HEAD"}, {"merge-base", "HEAD", "HEAD"}, {"remote", "get-url", "origin"},
			{"config", "--local", "--get-regexp", `^remote\..*\.url$`}, {"archive", "--format=tar", "HEAD"},
			{"worktree", "list", "--porcelain"},
		} {
			// diff and show answer a plain git the same with these flags or without.
			want, wantErr := exec.Command("git", append([]string{"-C", dir}, args...)...).Output() //nolint:gosec // a test
			got, gotErr := Output(context.Background(), dir, args...)
			require.Equal(t, string(want), string(got), "%s: git %v", dir, args)
			var a, b *exec.ExitError
			require.Equal(t, errors.As(wantErr, &a), errors.As(gotErr, &b), "%s: git %v: %v", dir, args, gotErr)
			if a != nil {
				require.Equal(t, a.ExitCode(), b.ExitCode(), "%s: git %v", dir, args)
				require.Equal(t, string(a.Stderr), string(b.Stderr), "%s: git %v", dir, args)
			}
		}
	}
}

// A path typed in another case, and one through links, name the same folder.
func TestAFolderUnderAnotherNameAnswersAsGitDoes(t *testing.T) {
	shop := func(t *testing.T) string {
		top := filepath.Join(tempDir(t), "Shop")
		plantedrepo.Git(t, filepath.Dir(top), "init", "-q", "-b", "main", top)
		plantedrepo.Write(t, filepath.Join(top, "README.md"), "top\n")
		plantedrepo.Write(t, filepath.Join(top, "App", "a.txt"), "a\n")
		plantedrepo.Git(t, top, "add", "-A")
		plantedrepo.Git(t, top, "commit", "-qm", "first")
		plantedrepo.Write(t, filepath.Join(top, "App", "new.txt"), "new\n")
		return filepath.Join(top, "App")
	}
	check := func(t *testing.T, dir string) {
		require.Equal(t, "App/", ask(t, dir, "rev-parse", "--show-prefix"))
		require.Equal(t, "a", ask(t, dir, "show", "HEAD:./a.txt"))
		require.Equal(t, "new.txt", ask(t, dir, "ls-files", "--others"))
		for _, args := range [][]string{{"rev-parse", "--show-toplevel"}, {"status", "--porcelain"},
			{"ls-files"}, {"diff", "--raw", "HEAD"}, {"archive", "--format=tar", "HEAD"}} {
			require.Equal(t, plantedrepo.Git(t, dir, args...), ask(t, dir, args...), "%v", args)
		}
		out, err := ListForAnyOwner(context.Background(), dir)
		require.NoError(t, err)
		require.Equal(t, "a.txt\n", string(out))
	}
	t.Run("another case", func(t *testing.T) { check(t, plantedrepo.InAnotherCase(t, shop(t))) })
	t.Run("a link to the folder and one above the repository", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("a link needs a right there")
		}
		app, links := shop(t), tempDir(t)
		require.NoError(t, os.Symlink(app, filepath.Join(links, "app")))
		require.NoError(t, os.Symlink(filepath.Dir(filepath.Dir(app)), filepath.Join(links, "above")))
		check(t, filepath.Join(links, "app"))
		check(t, filepath.Join(links, "above", "Shop", "App"))
	})
}

// A git that takes itself to be outside of the folder says nothing about it.
func TestAGitThatIsNotInTheFolderIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the git that is outside is a shell script")
	}
	dir := repo(t)
	plantedrepo.Write(t, filepath.Join(dir, "app", "b.txt"), "b\n")
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	bin := tempDir(t)
	plantedrepo.Write(t, filepath.Join(bin, "git"),
		"#!/bin/sh\ncase \"$*\" in *--show-prefix*) echo; exit 0;; esac\nexec '"+real+"' \"$@\"\n")
	require.NoError(t, os.Chmod(filepath.Join(bin, "git"), 0o700)) //nolint:gosec // it has to run
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, err = Output(context.Background(), filepath.Join(dir, "app"), "ls-files")
	require.ErrorContains(t, err, "git answers for the folder ")
	_, err = ListForAnyOwner(context.Background(), filepath.Join(dir, "app"))
	require.ErrorContains(t, err, "git answers for the folder ")
	require.Equal(t, "a.txt", ask(t, dir, "ls-files"), "at the top it cannot be mistaken")
}

func TestAnEmptyGitFolderIsPassedOver(t *testing.T) {
	dir := repo(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "web", ".git"), 0o750))
	require.Equal(t, "web/", ask(t, filepath.Join(dir, "web"), "rev-parse", "--show-prefix"))
}

func TestWithoutGitTheErrorIsTheOneOfTheSystem(t *testing.T) {
	dir := repo(t)
	t.Setenv("PATH", t.TempDir())
	_, err := Output(context.Background(), dir, "rev-parse", "HEAD")
	require.ErrorIs(t, err, exec.ErrNotFound)
}

// The .git of a linked worktree can be a link to its folder, as some tools make it.
func TestAGitThatIsALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a link needs a right there")
	}
	dir := repo(t)
	at := filepath.Join(tempDir(t), "tree")
	plantedrepo.Git(t, dir, "worktree", "add", "-q", "-b", "tree", at)
	require.NoError(t, os.Remove(filepath.Join(at, ".git")))
	require.NoError(t, os.Symlink(filepath.Join(dir, ".git", "worktrees", "tree"), filepath.Join(at, ".git")))
	require.Equal(t, plantedrepo.Git(t, at, "rev-parse", "--abbrev-ref", "HEAD"), ask(t, at, "rev-parse", "--abbrev-ref", "HEAD"))
}

// A .git that is not a whole repository sends git further up, where the answer
// is about other files.
func TestAnAnswerAboutAnotherFolderIsRefused(t *testing.T) {
	dir := repo(t)
	plantedrepo.Write(t, filepath.Join(dir, "web", ".git", "HEAD"), "ref: refs/heads/x\n")
	_, err := Output(context.Background(), filepath.Join(dir, "web"), "rev-parse", "HEAD")
	require.ErrorContains(t, err, "git answers for ")
}

// Somebody else's configuration is not obeyed, so git's own refusal stands. Only
// the list of tracked files is given, under an old git as well.
func TestACheckoutOfAnotherUserIsOnlyListed(t *testing.T) {
	dir := repo(t)
	plantedrepo.OldGitAndAnotherOwner(t, dir)
	for _, args := range [][]string{{"rev-parse", "HEAD"}, {"status"}, {"worktree", "add", "--detach", filepath.Join(tempDir(t), "new")}} {
		_, err := Output(context.Background(), dir, args...)
		require.ErrorContains(t, err, "dubious ownership", "%v", args)
	}
	out, err := ListForAnyOwner(context.Background(), dir, "-z")
	require.NoError(t, err)
	require.Equal(t, "a.txt\x00", string(out))
}

// A partial clone gets an object from its remote when a question needs it, and
// af change needs the files of the base. The list of files does not.
func TestAPartialCloneStillGetsWhatItLeftOut(t *testing.T) {
	origin := repo(t)
	plantedrepo.Write(t, filepath.Join(origin, "a.txt"), "changed\n")
	plantedrepo.Git(t, origin, "commit", "-qam", "second")
	plantedrepo.Git(t, origin, "config", "uploadpack.allowFilter", "true")
	plantedrepo.Git(t, origin, "config", "uploadpack.allowAnySHA1InWant", "true")
	for _, args := range [][]string{{"show", "HEAD^:a.txt"}, {"diff", "--unified=0", "HEAD^...HEAD"}} {
		dir := filepath.Join(tempDir(t), "partial")
		plantedrepo.Git(t, origin, "clone", "-q", "--filter=blob:none", "file://"+filepath.ToSlash(origin), dir)
		require.Contains(t, ask(t, dir, args...), "a")
	}
}

// The address of the remote can be relative to the repository. The answer in a
// subfolder of the project is then the one git gives by itself.
func TestAPartialCloneOfARelativeAddressAnswersInASubfolder(t *testing.T) {
	for _, args := range [][]string{{"show", "HEAD^:./b.txt"}, {"cat-file", "blob", "HEAD^:./b.txt"}} {
		under := tempDir(t)
		origin, dir := filepath.Join(under, "origin"), filepath.Join(under, "partial")
		plantedrepo.Git(t, under, "init", "-q", "-b", "main", origin)
		plantedrepo.Git(t, origin, "config", "uploadpack.allowFilter", "true")
		plantedrepo.Git(t, origin, "config", "uploadpack.allowAnySHA1InWant", "true")
		for _, body := range []string{"old\n", "new\n"} {
			plantedrepo.Write(t, filepath.Join(origin, "app", "b.txt"), body)
			plantedrepo.Git(t, origin, "add", "-A")
			plantedrepo.Git(t, origin, "commit", "-qm", "b")
		}
		plantedrepo.Git(t, under, "clone", "-q", "--filter=blob:none", "file://"+filepath.ToSlash(origin), dir)
		plantedrepo.Git(t, dir, "remote", "set-url", "origin", "../origin")
		require.Contains(t, plantedrepo.Git(t, dir, "rev-list", "--objects", "--missing=print", "HEAD"), "?", "the old file is not here")
		require.Equal(t, "old", ask(t, filepath.Join(dir, "app"), args...), "%v", args)
	}
}

// The owner is asked about once in a run.
func TestAQuestionCostsOneProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the counting git is a shell script")
	}
	dir := repo(t)
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	bin, log := tempDir(t), filepath.Join(tempDir(t), "calls")
	plantedrepo.Write(t, filepath.Join(bin, "git"), "#!/bin/sh\necho x >> '"+log+"'\nexec '"+real+"' \"$@\"\n")
	require.NoError(t, os.Chmod(filepath.Join(bin, "git"), 0o700)) //nolint:gosec // it has to run
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, want := range []int{2, 1, 1} {
		_ = os.Remove(log)
		ask(t, dir, "rev-parse", "HEAD")
		body, err := os.ReadFile(log)
		require.NoError(t, err)
		require.Equal(t, want, strings.Count(string(body), "x"))
	}
}
