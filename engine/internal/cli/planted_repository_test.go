package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

// A folder of a clone can look like a repository to git, with a branch and a
// configuration of its own. Every command answers about the clone, and what the
// configuration names is not run.
func TestCommands_APlantedRepositoryNeitherRunsNorAnswers(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{"antifailure.yaml": onlyChecks})
	for _, args := range [][]string{
		{"ci"}, {"test"}, {"change"}, {"change", "--base", "HEAD"}, {"start"}, {"status"}, {"up"},
		{"down"}, {"explain"}, {"doctor"}, {"init", "--non-interactive", "--force"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var out bytes.Buffer
			Execute(context.Background(), args, Options{Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
				Getenv: func(string) string { return "" }, Clock: clock.New(), WorkDir: r.App})
			require.NotEmpty(t, out.String())
			require.NotContains(t, out.String(), "unknown command")
			require.NotContains(t, out.String(), "unknown flag")
			require.NotContains(t, strings.ReplaceAll(out.String(), r.Top, ""), "planted")
			r.NothingRan()
		})
	}
}

func TestCI_ReportsTheCloneAndNotThePlantedRepository(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{"antifailure.yaml": onlyChecks})
	code, _, run := runCIReport(t, r.App, nil)
	require.Zero(t, code)
	require.Equal(t, "main", run.Branch)
	require.Equal(t, r.Commit, run.Commit)
	r.NothingRan()
}

func TestQuestions_ThePlantedRepositoryIsNotAsked(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{"antifailure.yaml": forkManifest("never"), "Dockerfile": "FROM alpine\n"})
	branch, err := currentBranch(r.App)
	require.NoError(t, err)
	require.Equal(t, "main", branch)
	require.Equal(t, filepath.ToSlash(r.Top), filepath.ToSlash(gitRoot(r.App)))
	require.NotContains(t, currentRepository(&Env{Getenv: func(string) string { return "" }}, r.App), "planted")
	require.Equal(t, r.Commit, commitSHA(&Env{WorkDir: r.App, Getenv: func(string) string { return "" }}))
	require.NotEmpty(t, commitParents(r.App))

	env := prosePR(t, r.Top, r.Commit)
	e := &Env{WorkDir: r.App, Getenv: func(k string) string { return env[k] }}
	require.True(t, checkedOut(e, r.Commit))
	require.Equal(t, r.Commit, pullRequestHead(e))
	merge := plantedrepo.Git(t, r.Top, "commit-tree", "HEAD^{tree}", "-p", "HEAD^", "-p", r.Commit, "-m", "merge")
	plantedrepo.Git(t, r.Top, "checkout", "-q", "--detach", merge)
	env["GITHUB_SHA"] = merge
	require.True(t, checkedOut(e, r.Commit), "GitHub's merge of it")
	plantedrepo.Git(t, r.Top, "checkout", "-q", "main")
	policy, source, notes := baseForkPolicy(e, r.Commit)
	require.Equal(t, "never", string(policy), "%s %v", source, notes)
	touched, err := touchedFiles(context.Background(), e, "")
	require.NoError(t, err)
	require.False(t, touched("README.md"))
	env["GITHUB_SHA"] = r.Commit
	target := prosePR(t, r.Top, plantedrepo.Git(t, r.Top, "rev-parse", "HEAD^"))
	touched, err = touchedSinceTarget(context.Background(), &Env{WorkDir: r.App, Getenv: func(k string) string { return target[k] }})
	require.NoError(t, err)
	require.True(t, touched("app/config"))
	require.False(t, touched("README.md"))

	plantedrepo.Write(t, filepath.Join(r.Top, "README.md"), "# new\n")
	files, ok := changedProse(context.Background(), r.App, r.Commit, true)
	require.True(t, ok)
	require.Equal(t, []string{"README.md"}, files)
	r.NothingRan()
}

// The check reads README.md of the project, and the change is to the one above
// it, so nothing has to run. Seen from the planted folder they are one file.
func TestNothingToCheck_NamesAreThoseOfTheClone(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{
		"antifailure.yaml": onlyChecks + "    inputs: [\"README.md\"]\n", "README.md": "# app\n"})
	plantedrepo.Write(t, filepath.Join(r.Top, "README.md"), "# new\n")
	plantedrepo.Git(t, r.Top, "commit", "-qam", "prose")
	require.Equal(t, nothingButProse, askNothing(r.App, prosePR(t, r.Top, r.Commit)))
	require.Equal(t, nothingButProse, askNothingOnDisk(r.App, map[string]string{}))
	r.NothingRan()
}

// A partial clone has no file contents of the base. They are fetched when they
// are needed, so the answers are those of a full clone.
func TestAPartialClone_GivesTheAnswersOfAFullOne(t *testing.T) {
	origin := t.TempDir()
	plantedrepo.Git(t, origin, "init", "-q", "-b", "main")
	plantedrepo.Git(t, origin, "config", "uploadpack.allowFilter", "true")
	plantedrepo.Git(t, origin, "config", "uploadpack.allowAnySHA1InWant", "true")
	plantedrepo.Write(t, filepath.Join(origin, "Dockerfile"), "FROM alpine\n")
	plantedrepo.Write(t, filepath.Join(origin, "server.js"), "one()\n")
	plantedrepo.Write(t, filepath.Join(origin, "antifailure.yaml"), forkManifest("never"))
	plantedrepo.Git(t, origin, "add", "-A")
	plantedrepo.Git(t, origin, "commit", "-qm", "base")
	base := plantedrepo.Git(t, origin, "rev-parse", "HEAD")
	plantedrepo.Write(t, filepath.Join(origin, "server.js"), "one()\ntwo()\n")
	plantedrepo.Write(t, filepath.Join(origin, "antifailure.yaml"), forkManifest("always"))
	plantedrepo.Git(t, origin, "commit", "-qam", "change")

	answers := func(command string, filter ...string) string {
		dir := filepath.Join(t.TempDir(), "clone")
		plantedrepo.Git(t, origin, append([]string{"clone", "-q", "file://" + filepath.ToSlash(origin), dir}, filter...)...)
		missing := strings.Contains(plantedrepo.Git(t, dir, "rev-list", "--objects", "--missing=print", base), "?")
		require.Equal(t, len(filter) > 0, missing, "only the partial one lacks the base's files")
		none := func(string) string { return "" }
		if command == "policy" {
			policy, source, notes := baseForkPolicy(&Env{WorkDir: dir, Getenv: none}, base)
			require.Equal(t, "never", string(policy), "%s %v", source, notes)
			return string(policy) + source + strings.Join(notes, "")
		}
		var out bytes.Buffer
		code := Execute(context.Background(), []string{"change", "--base", base}, Options{Stdout: &out, Stderr: &out,
			Stdin: strings.NewReader(""), Getenv: none, Clock: clock.New(), WorkDir: dir})
		require.Contains(t, out.String(), "server.js")
		return strconv.Itoa(code) + strings.ReplaceAll(out.String(), dir, "DIR")
	}
	for _, command := range []string{"policy", "change"} {
		require.Equal(t, answers(command), answers(command, "--filter=blob:none"), command)
	}
}
