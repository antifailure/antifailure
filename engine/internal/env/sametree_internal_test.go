package env

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type checkout struct {
	t    *testing.T
	root string
	env  map[string]string
}

func (c checkout) git(args ...string) {
	c.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", c.root, "-c", "protocol.file.allow=always", "-c", "commit.gpgsign=false", "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoErrorf(c.t, err, "git %v: %s", args, out)
}

func (c checkout) write(name, body string) {
	c.t.Helper()
	p := filepath.Join(c.root, filepath.FromSlash(name))
	require.NoError(c.t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(c.t, os.WriteFile(p, []byte(body), 0o600))
}

func (c checkout) commit(args ...string) {
	c.t.Helper()
	c.git("add", "-A")
	c.git(append([]string{"commit", "-qm", "x"}, args...)...)
}

func (c checkout) orchestrator() *Orchestrator {
	c.t.Helper()
	o, err := New(Options{Root: c.root, Branch: "work", Manifest: &schema.Manifest{Name: "x"}, Getenv: func(k string) string { return c.env[k] }})
	require.NoError(c.t, err)
	return o
}

func (c checkout) extent() extent { return c.orchestrator().extentOfChange(context.Background()) }

// pullRequest is a clone of a repository, on a branch that is level with main.
func pullRequest(t *testing.T) checkout {
	t.Helper()
	origin := checkout{t: t, root: t.TempDir()}
	origin.git("init", "-q", "-b", "main")
	origin.write("server/app.py", "one\n")
	origin.write(".gitignore", "local.env\n")
	origin.commit()
	origin.write("server/app.py", "two\n")
	origin.commit()
	c := checkout{t: t, root: filepath.Join(t.TempDir(), "clone"), env: map[string]string{}}
	out, err := exec.Command("git", "clone", "-q", origin.root, c.root).CombinedOutput()
	require.NoErrorf(t, err, "%s", out)
	c.git("checkout", "-qb", "work")
	return c
}

func TestAnIdenticalTreeIsProvenAndNothingElseIs(t *testing.T) {
	for name, tc := range map[string]struct {
		do    func(checkout)
		same  bool
		files []string
	}{
		"level with main":                  {func(checkout) {}, true, nil},
		"an empty commit":                  {func(c checkout) { c.commit("--allow-empty") }, true, nil},
		"added and taken away again":       {func(c checkout) { c.write("b.py", "x"); c.commit(); c.git("rm", "-q", "b.py"); c.commit() }, true, nil},
		"our own state directory":          {func(c checkout) { c.write(".antifailure/state.json", "{}") }, true, nil},
		"a file git ignores":               {func(c checkout) { c.write("local.env", "x") }, true, nil},
		"one changed byte":                 {func(c checkout) { c.write("server/app.py", "tw0\n"); c.commit() }, false, []string{"server/app.py"}},
		"a document, which is no code":     {func(c checkout) { c.write("README.md", "x"); c.commit() }, false, nil},
		"an edit that is not committed":    {func(c checkout) { c.write("server/app.py", "three\n") }, false, nil},
		"a new file that is not committed": {func(c checkout) { c.write("new.py", "x") }, false, nil},
		"a new file, kept quiet by a setting": {func(c checkout) {
			c.git("config", "status.showUntrackedFiles", "no")
			c.write("new.py", "x")
		}, false, nil},
		"committed in our state directory": {func(c checkout) { c.write(".antifailure/x.py", "x"); c.commit() }, false, nil},
		"an edit marked assume-unchanged": {func(c checkout) {
			c.git("update-index", "--assume-unchanged", "server/app.py")
			c.write("server/app.py", "three\n")
		}, false, nil},
		"an edit marked skip-worktree": {func(c checkout) {
			c.git("update-index", "--skip-worktree", "server/app.py")
			c.write("server/app.py", "three\n")
		}, false, nil},
		"a file mode": {func(c checkout) {
			c.git("update-index", "--chmod=+x", "server/app.py")
			c.git("commit", "-qm", "x")
			c.git("checkout", "-q", "--", ".")
		}, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			c := pullRequest(t)
			tc.do(c)
			got := c.extent()
			require.Empty(t, got.unread)
			require.Equal(t, tc.same, got.same)
			if tc.files != nil {
				require.Equal(t, tc.files, got.files)
			}
		})
	}
}

func TestASubmoduleThatMovedIsADifferenceEvenWhenItIsHidden(t *testing.T) {
	c := pullRequest(t)
	part := checkout{t: t, root: t.TempDir()}
	part.git("init", "-q", "-b", "main")
	part.write("lib.py", "one\n")
	part.commit()
	c.git("submodule", "add", "-q", part.root, "part")
	c.git("config", "-f", ".gitmodules", "submodule.part.ignore", "all")
	c.commit()
	c.git("push", "-q", "origin", "HEAD:refs/heads/next")
	c.git("remote", "set-head", "origin", "next")
	require.True(t, c.extent().same, "the control: the submodule is as it was")
	c.write("part/lib.py", "two\n")
	require.False(t, c.extent().same)
}

func TestTheBaseBranchComparedWithItselfProvesNothing(t *testing.T) {
	onMain := func(t *testing.T) checkout {
		c := pullRequest(t)
		c.git("checkout", "-q", "main")
		return c
	}
	t.Run("on the branch", func(t *testing.T) { require.False(t, onMain(t).extent().same) })
	t.Run("on the branch, beside tags of the same name", func(t *testing.T) {
		c := onMain(t)
		c.git("tag", "main")
		c.git("tag", "origin/main")
		require.False(t, c.extent().same)
		c.git("checkout", "-q", "work")
		require.True(t, c.extent().same, "the control: another branch, beside the same tags")
	})
	t.Run("on its commit, with nobody naming a branch", func(t *testing.T) {
		c := onMain(t)
		c.git("checkout", "-q", "--detach")
		require.False(t, c.extent().same)
	})
	t.Run("on its commit, in a pipeline that names main as the target every time", func(t *testing.T) {
		c := onMain(t)
		c.git("checkout", "-q", "--detach")
		c.env["CI"], c.env["GITHUB_BASE_REF"] = "true", "main"
		require.False(t, c.extent().same)
	})
	t.Run("on a tag of it", func(t *testing.T) {
		c := onMain(t)
		c.git("tag", "v1.2.0")
		c.git("checkout", "-q", "v1.2.0")
		c.env["CI"], c.env["GITHUB_REF_NAME"], c.env["GITHUB_REF_TYPE"] = "true", "v1.2.0", "tag"
		require.False(t, c.extent().same)
	})
	t.Run("the control: a pull request with an empty commit of its own", func(t *testing.T) {
		c := pullRequest(t)
		c.commit("--allow-empty")
		c.git("checkout", "-q", "--detach")
		c.env["CI"], c.env["GITHUB_REF_NAME"], c.env["GITHUB_BASE_REF"] = "true", "12/merge", "main"
		require.True(t, c.extent().same)
	})
	t.Run("a default branch that is found through origin/HEAD", func(t *testing.T) {
		c := pullRequest(t)
		c.git("push", "-q", "origin", "HEAD:refs/heads/trunk")
		c.git("remote", "set-head", "origin", "trunk")
		require.True(t, c.extent().same, "the control: work is not trunk")
		c.git("checkout", "-qb", "trunk")
		require.False(t, c.extent().same)
		c.git("update-ref", "--no-deref", "refs/remotes/origin/HEAD", "HEAD")
		require.False(t, c.extent().same, "origin/HEAD holds a commit, which names no branch")
	})
}

func TestAChangeThatCouldNotBeReadSaysSoAndProvesNothing(t *testing.T) {
	t.Run("no base branch", func(t *testing.T) {
		c := checkout{t: t, root: t.TempDir()}
		c.git("init", "-q", "-b", "work")
		c.write("a.py", "x")
		c.commit()
		require.Equal(t, extent{unread: "it could not be compared with a base branch in this checkout"}, c.extent())
	})
	t.Run("a shallow clone", func(t *testing.T) {
		from := pullRequest(t)
		from.write("server/app.py", "three\n")
		from.commit()
		c := checkout{t: t, root: filepath.Join(t.TempDir(), "shallow")}
		out, err := exec.Command("git", "clone", "-q", "--depth", "1", "--no-single-branch", "file://"+from.root, c.root).CombinedOutput()
		require.NoErrorf(t, err, "%s", out)
		c.git("remote", "set-head", "origin", "main")
		got := c.extent()
		require.Contains(t, got.unread, "fetch-depth: 0")
		require.False(t, got.same)
		require.Empty(t, got.files)
	})
	t.Run("no git", func(t *testing.T) {
		c := pullRequest(t)
		t.Setenv("PATH", t.TempDir())
		require.Equal(t, extent{unread: "git is not installed here"}, c.extent())
	})
}

func TestOnlyTheBranchAChangeGoesToCanProveItIdentical(t *testing.T) {
	c := pullRequest(t)
	c.env["CI"] = "true"
	require.False(t, c.extent().same, "a pipeline that names no target")
	c.env["GITHUB_BASE_REF"] = "main"
	require.True(t, c.extent().same, "the control: it goes to main")
	c.env["GITHUB_BASE_REF"] = "release"
	require.False(t, c.extent().same, "it goes to a branch that is not here, and is level with main")
}

func TestATagCannotStandInForTheBaseBranch(t *testing.T) {
	c := pullRequest(t)
	c.env["CI"], c.env["GITHUB_BASE_REF"] = "true", "main"
	c.write("server/app.py", "three\n")
	c.commit()
	c.git("tag", "origin/main")
	require.False(t, c.extent().same)
}

func TestATagLikeTheBaseBranchDoesNotTurnAnUnchangedPullRequestRed(t *testing.T) {
	c := pullRequest(t)
	c.commit("--allow-empty")
	c.git("tag", "origin/main", "HEAD~2")
	c.env["CI"], c.env["GITHUB_BASE_REF"] = "true", "main"
	same, _ := c.orchestrator().noDifference(context.Background())
	require.True(t, same)
}

func TestSeveralMergeBasesProveNothing(t *testing.T) {
	c := pullRequest(t)
	c.commit("--allow-empty")
	c.git("branch", "mine")
	c.git("checkout", "-q", "main")
	c.commit("--allow-empty", "-m", "theirs")
	c.git("branch", "theirs")
	c.git("merge", "-q", "--no-ff", "-m", "x", "mine")
	c.git("push", "-q", "origin", "HEAD:refs/heads/next")
	c.git("remote", "set-head", "origin", "next")
	c.git("checkout", "-q", "work")
	c.git("merge", "-q", "--no-ff", "-m", "x", "theirs")
	require.False(t, c.extent().same)
}

func TestAHiddenEditAboveTheProjectIsADifference(t *testing.T) {
	c := pullRequest(t)
	above := c.root
	c.root = filepath.Join(above, "server")
	require.True(t, c.extent().same, "the control")
	top := checkout{t: t, root: above}
	top.git("update-index", "--assume-unchanged", ".gitignore")
	top.write(".gitignore", "other\n")
	require.False(t, c.extent().same)
}

func TestTheChangeIsReadBeforeTheRunLeavesFilesBehind(t *testing.T) {
	c := pullRequest(t)
	o := c.orchestrator()
	o.ReadChange(context.Background(), false)
	side, err := o.interfaceOrchestrator("golden")
	require.NoError(t, err)
	c.write("package-lock.json", "{}")
	require.True(t, o.extentOfChange(context.Background()).same)
	require.True(t, side.extentOfChange(context.Background()).same, "the environment of the inspection is told the same")
	late := c.extent()
	require.False(t, late.same, "the control: read now it would be a change")
	require.Equal(t, "package-lock.json", late.loose)
	c.write("server/app.py", "three\n")
	c.commit()
	require.Empty(t, c.extent().loose, "with a commit in it, they are not all that differs")
}

// inspected is what an inspection reports of the change, with a runner that
// always finds one defect.
func inspected(t *testing.T, o *Orchestrator) *uiinspect.Report {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		require.False(t, inCI(os.Getenv), "node is missing, and in CI that is no reason to skip")
		t.Skip("node is not installed")
	}
	runner := filepath.Join(t.TempDir(), "runner.ts")
	require.NoError(t, os.WriteFile(runner, []byte(`console.log(JSON.stringify({ ui: { verdict: "fail", findings: [{ kind: "text_clipped", severity: "defect", url: "/a" }] } }))`), 0o600))
	rep, err := o.inspectUI(context.Background(), runner, jobDocument{Artifacts: t.TempDir()}, "", nil)
	require.NoError(t, err)
	return rep
}

// The interface is inspected in an environment of its own, or in place after
// the project's checks. Both have to go by what was read at the start.
func TestBothWaysOfInspectingGoByWhatWasReadAtTheStart(t *testing.T) {
	ways := func(o *Orchestrator) map[string]*Orchestrator {
		side, err := o.interfaceOrchestrator("golden")
		require.NoError(t, err)
		return map[string]*Orchestrator{"in place": o, "in an environment of its own": side}
	}
	t.Run("a file written during the run", func(t *testing.T) {
		c := pullRequest(t)
		o := c.orchestrator()
		o.ReadChange(context.Background(), false)
		c.write("package-lock.json", "{}")
		for name, way := range ways(o) {
			require.True(t, inspected(t, way).NoChange, name)
		}
	})
	t.Run("an edit that was there before", func(t *testing.T) {
		c := pullRequest(t)
		c.write("server/app.py", "three\n")
		o := c.orchestrator()
		o.ReadChange(context.Background(), false)
		c.git("checkout", "-q", "--", ".")
		for name, way := range ways(o) {
			rep := inspected(t, way)
			require.False(t, rep.NoChange, name)
			require.Equal(t, "server/app.py", rep.Loose, name)
		}
	})
}

// af test never reads the change at the start, so it reads it when it inspects,
// and a file left behind by then counts against it.
func TestWithoutAReadingAtTheStartTheInspectionReadsForItself(t *testing.T) {
	c := pullRequest(t)
	require.True(t, inspected(t, c.orchestrator()).NoChange)
	c.write("left-behind", "x")
	require.False(t, inspected(t, c.orchestrator()).NoChange)
}

// What is known of the change has to arrive in the report, or everything above
// is true and nothing comes of it.
func TestTheReportOfAnInspectionCarriesWhatIsKnownOfTheChange(t *testing.T) {
	level := func(c checkout) (*uiinspect.Report, report.Level) {
		rep := inspected(t, c.orchestrator())
		return rep, uiinspect.Findings(rep, nil, report.Configure(nil))[0].Level
	}

	c := pullRequest(t)
	rep, got := level(c)
	require.True(t, rep.NoChange)
	require.Equal(t, report.LevelWarn, got)

	c.write("left-behind", "x")
	rep, got = level(c)
	require.Equal(t, "left-behind", rep.Loose)
	require.Equal(t, report.LevelFail, got)

	c.write("server/app.py", "three\n")
	c.commit()
	rep, got = level(c)
	require.False(t, rep.NoChange)
	require.Equal(t, report.LevelFail, got)

	c.git("remote", "remove", "origin")
	c.git("branch", "-D", "main")
	rep, got = level(c)
	require.NotEmpty(t, rep.Unread)
	require.Equal(t, report.LevelFail, got)
}
