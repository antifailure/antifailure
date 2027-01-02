package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// countedDocker is a Docker that fails every request and counts them.
func countedDocker(t *testing.T) *atomic.Int64 {
	t.Helper()
	var asked atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		http.Error(w, `{"message":"this Docker does nothing"}`, http.StatusInternalServerError)
	}))
	t.Cleanup(s.Close)
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(s.URL, "http://"))
	return &asked
}

func afIn(dir string, args ...string) (code int, said string) {
	var out bytes.Buffer
	code = Execute(context.Background(), args, Options{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
		Getenv: func(string) string { return "" }, Clock: clock.New(), WorkDir: dir})
	return code, strings.Join(strings.Fields(out.String()), " ")
}

const shopWithAService = "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"

// repositoryElsewhere is a project in no repository, and one with two branches
// that only GIT_DIR would name.
func repositoryElsewhere(t *testing.T, manifest string) (app, gitDir string) {
	t.Helper()
	app, gitDir = t.TempDir(), filepath.Join(t.TempDir(), "elsewhere.git")
	plantedrepo.Write(t, filepath.Join(app, "antifailure.yaml"), manifest)
	plantedrepo.Git(t, app, "init", "-q", "--bare", "-b", "main", gitDir)
	plantedrepo.Git(t, app, "--git-dir="+gitDir, "--work-tree="+app, "add", "-A")
	plantedrepo.Git(t, app, "--git-dir="+gitDir, "--work-tree="+app, "commit", "-qm", "first")
	plantedrepo.Git(t, app, "--git-dir="+gitDir, "branch", "feature")
	return app, gitDir
}

// Two branches would share one environment, and af down on one would remove the
// other's. So nothing is made and nothing is removed until the branch is known.
func TestGitDir_NoEnvironmentIsUsedWhenTheBranchIsNotKnown(t *testing.T) {
	const refused = "GIT_DIR is set, and af does not follow it"
	asked := countedDocker(t)
	for _, command := range []string{"up", "down", "status", "logs", "test"} {
		t.Run(command, func(t *testing.T) {
			app, gitDir := repositoryElsewhere(t, shopWithAService)
			for _, branch := range []string{"main", "feature"} {
				plantedrepo.Git(t, app, "--git-dir="+gitDir, "symbolic-ref", "HEAD", "refs/heads/"+branch)
				t.Setenv("GIT_DIR", gitDir)
				before := asked.Load()
				code, said := afIn(app, command)
				require.NotZero(t, code)
				require.Contains(t, said, refused)
				require.Contains(t, said, "Name the branch with --branch")
				require.Contains(t, said, "af then calls every branch of this project default, and they share one app copy")
				require.Equal(t, before, asked.Load(), "Docker was not asked")
				require.NoDirExists(t, filepath.Join(app, ".antifailure"), "and nothing was written")

				// The way out that the message names, and it is this branch's.
				_, said = afIn(app, command, "--branch", branch)
				require.NotContains(t, said, refused)
				require.Greater(t, asked.Load(), before, said)
				if command == "up" || command == "down" {
					require.Contains(t, said, env.LocalEnvID(app, "shop", branch))
				}

				// Nothing changes for a project that is in no repository at all.
				t.Setenv("GIT_DIR", "")
				before = asked.Load()
				_, said = afIn(app, command)
				require.NotContains(t, said, refused)
				require.Greater(t, asked.Load(), before, said)
				if command == "up" || command == "down" {
					require.Contains(t, said, env.LocalEnvID(app, "shop", "default"))
				}
				app, gitDir = repositoryElsewhere(t, shopWithAService)
			}
		})
	}
}

// af start takes no branch and makes nothing. It names what stops af up.
func TestGitDir_StartNamesItAsTheNextThingToFix(t *testing.T) {
	countedDocker(t)
	app, gitDir := repositoryElsewhere(t, shopWithAService)
	e := &Env{WorkDir: app, Getenv: func(string) string { return "" }, Clock: clock.New()}
	m, _, _ := manifestState(e)
	probe := startProbe{environments: func(context.Context, *Env) ([]environment, error) {
		return []environment{{ID: env.LocalEnvID(app, "shop", "default"), Running: 1}}, nil
	}, status: func(context.Context, *Env) (*env.Result, error) {
		res := &env.Result{}
		for _, s := range m.Services {
			res.Services = append(res.Services, provider.RunningService{Name: s.Name, State: "running"})
		}
		return res, nil
	}}
	require.Equal(t, StageDone, environmentState(t.Context(), e, m, app, probe).state, "without GIT_DIR, as before")

	t.Setenv("GIT_DIR", gitDir)
	s := environmentState(t.Context(), e, m, app, probe)
	require.Equal(t, StageBlocked, s.state, "the running one may be another branch's")
	require.Equal(t, "af up --branch <name>", s.command)
	require.Contains(t, s.prose, "af then calls every branch of this project default, and they share one app copy")
	require.Contains(t, s.prose, "GIT_DIR is set, and af does not follow it")
	code, said := afIn(app, "start")
	require.Equal(t, int(aferrors.ExitConfiguration), code, said)
	require.Contains(t, said, "af cannot tell which branch this is")
	require.NoDirExists(t, filepath.Join(app, ".antifailure"))
}

// A run that was refused does not call its branch default.
func TestGitDir_TheOtherReadersOfTheBranchDoNotGuessIt(t *testing.T) {
	countedDocker(t)
	app, gitDir := repositoryElsewhere(t, shopWithAService)
	t.Setenv("GIT_DIR", gitDir)
	code, said, run := runCIReport(t, app, nil)
	require.NotZero(t, code)
	require.Equal(t, "unknown", run.Branch)
	require.Contains(t, strings.ReplaceAll(said, `\`, ""), "GIT_DIR is set, and af does not follow it")

	e := &Env{WorkDir: app, Getenv: func(string) string { return "" }, Clock: clock.New()}
	e.Out = NewOutput(&bytes.Buffer{}, &bytes.Buffer{})
	_, _, err := proseOnly(t.Context(), e, "only words changed")
	unknown := (*projectgit.BranchError)(nil)
	require.ErrorAs(t, err, &unknown)

	// af change without a manifest drafts one, and the draft names a branch too.
	drafted := t.TempDir()
	plantedrepo.Write(t, filepath.Join(drafted, "package.json"), `{"name":"shop","scripts":{"start":"node index.js"}}`)
	plantedrepo.Write(t, filepath.Join(drafted, "index.js"), "require('http').createServer().listen(3000)\n")
	e.WorkDir = drafted
	_, err = draftManifest(t.Context(), e, drafted)
	require.NoError(t, err, "there is a draft to run on")
	_, _, _, err = changeProfile(t.Context(), e, "", env.ChangeOptions{Getenv: e.Getenv})
	require.ErrorAs(t, err, &unknown)
}

// These are about every environment on the machine and use none of a branch.
func TestGitDir_CommandsAboutTheWholeMachineGoOn(t *testing.T) {
	asked := countedDocker(t)
	app, gitDir := repositoryElsewhere(t, shopWithAService)
	t.Setenv("GIT_DIR", gitDir)
	for _, args := range [][]string{{"env", "list"}, {"env", "prune"}, {"env", "reap"}, {"env", "extend", "shop-x"}} {
		before := asked.Load()
		_, said := afIn(app, args...)
		require.NotContains(t, said, "GIT_DIR", args)
		require.Greater(t, asked.Load(), before, "%v: %s", args, said)
	}
	// The environments of a project on a cluster are not looked for on this machine.
	plantedrepo.Write(t, filepath.Join(app, "antifailure.yaml"), shopWithAService+"runtime:\n  provider: kubernetes\n  domain: preview.example.com\n")
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "none"))
	e := &Env{WorkDir: app, Getenv: func(string) string { return "" }, Clock: clock.New()}
	e.Out = NewOutput(&bytes.Buffer{}, &bytes.Buffer{})
	rt, err := inventoryRuntime(t.Context(), e)
	require.NotContains(t, fmt.Sprintf("%T", rt), "local", "%v", err)
}

// git sets GIT_DIR for a hook. The project has its repository then, and a linked
// worktree and a submodule have theirs.
func TestGitDir_IsNoReasonToRefuseWhereTheProjectHasARepository(t *testing.T) {
	countedDocker(t)
	top := t.TempDir()
	git := func(dir string, args ...string) { t.Helper(); plantedrepo.Git(t, dir, args...) }
	plantedrepo.Write(t, filepath.Join(top, "antifailure.yaml"), onlyChecks)
	plantedrepo.Write(t, filepath.Join(top, "app", "antifailure.yaml"), onlyChecks)
	git(top, "init", "-q", "-b", "main")
	git(top, "add", "-A")
	git(top, "commit", "-qm", "first")
	linked := filepath.Join(t.TempDir(), "linked")
	git(top, "worktree", "add", "-q", "-b", "other", linked)
	outer := t.TempDir()
	git(outer, "init", "-q")
	git(outer, "submodule", "--quiet", "add", top, "sub")
	for name, c := range map[string]struct{ dir, gitDir, branch string }{
		"a hook":                {top, ".git", "main"},
		"a hook, in a folder":   {filepath.Join(top, "app"), ".git", "main"},
		"a linked worktree":     {linked, filepath.Join(top, ".git", "worktrees", "linked"), "other"},
		"a submodule":           {filepath.Join(outer, "sub"), filepath.Join(outer, ".git", "modules", "sub"), "main"},
		"another one's GIT_DIR": {top, filepath.Join(outer, ".git"), "main"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GIT_DIR", c.gitDir)
			_, said := afIn(c.dir, "down")
			require.NotContains(t, said, "GIT_DIR")
			require.Contains(t, said, env.LocalEnvID(c.dir, "lib", c.branch))
		})
	}
	// A shell asks for completions while somebody types.
	app, gitDir := repositoryElsewhere(t, onlyChecks)
	t.Setenv("GIT_DIR", gitDir)
	_, said := afIn(app, "__complete", "status", "")
	require.NotContains(t, said, "GIT_DIR")
}

// The other reasons are in projectgit. core.bare needs no GIT_DIR, and a person
// is told about the setting and not about that variable.
func TestBranchNotKnown_IsRefusedWithTheWayOutThatFits(t *testing.T) {
	asked := countedDocker(t)
	app := t.TempDir()
	plantedrepo.Write(t, filepath.Join(app, "antifailure.yaml"), shopWithAService)
	plantedrepo.Git(t, app, "init", "-q", "-b", "main")
	plantedrepo.Git(t, app, "add", "-A")
	plantedrepo.Git(t, app, "commit", "-qm", "first")
	plantedrepo.Git(t, app, "config", "core.bare", "true")
	for _, command := range []string{"up", "down", "status"} {
		code, said := afIn(app, command)
		require.NotZero(t, code)
		require.Contains(t, said, "Name the branch with --branch if the command takes it. To need no flag: Set core.bare to false")
		require.NotContains(t, said, "GIT_DIR")
	}
	require.Zero(t, asked.Load(), "Docker was not asked")
	require.NoDirExists(t, filepath.Join(app, ".antifailure"))
	_, said := afIn(app, "down", "--branch", "main")
	require.Contains(t, said, env.LocalEnvID(app, "shop", "main"))
	e := &Env{WorkDir: app, Getenv: func(string) string { return "" }, Clock: clock.New()}
	m, _, _ := manifestState(e)
	next := environmentState(t.Context(), e, m, app, startProbe{})
	require.Equal(t, StageBlocked, next.state)
	require.Equal(t, "af up --branch <name>", next.command)
	require.Contains(t, next.prose, "Set core.bare to false")
}
