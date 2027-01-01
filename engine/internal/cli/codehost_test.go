package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The questions the commands ask a CI job, on the systems that are not GitHub.

// mergeRequestEnv is what GitLab sets for a merge request into main whose code comes
// from the project with this number. The pipeline runs in the project that the merge
// request goes to, as it does when a member starts it.
func mergeRequestEnv(source string, labels string) map[string]string {
	return map[string]string{
		"CI": "true", "GITLAB_CI": "true",
		"CI_API_V4_URL": "https://gitlab.example.com/api/v4",
		"CI_PROJECT_ID": "17", "CI_PROJECT_PATH": "acme/shop", "CI_COMMIT_SHA": "c0ffee",
		"CI_MERGE_REQUEST_IID": "7", "CI_MERGE_REQUEST_PROJECT_ID": "17",
		"CI_MERGE_REQUEST_PROJECT_PATH":        "acme/shop",
		"CI_MERGE_REQUEST_SOURCE_PROJECT_ID":   source,
		"CI_MERGE_REQUEST_SOURCE_PROJECT_PATH": map[string]string{"17": "acme/shop"}[source] + map[string]string{"99": "stranger/shop"}[source],
		"CI_MERGE_REQUEST_SOURCE_BRANCH_NAME":  "attack",
		"CI_MERGE_REQUEST_TARGET_BRANCH_NAME":  "main",
		"CI_MERGE_REQUEST_LABELS":              labels,
	}
}

func getenvFrom(kv map[string]string) func(string) string {
	return func(name string) string { return kv[name] }
}

// fetchedForkRepo is forkRepo with the target branch the way a CI system fetches it.
func fetchedForkRepo(t *testing.T, basePolicy, headPolicy string) string {
	t.Helper()
	dir := forkRepo(t, basePolicy, headPolicy)
	gitOut(t, dir, "update-ref", "refs/remotes/origin/main", "refs/heads/main")
	return dir
}

func TestForkGate_StopsAForkOnGitLab(t *testing.T) {
	dir := fetchedForkRepo(t, "label", "always")

	code, said := runUp(t, dir, mergeRequestEnv("99", ""))
	require.Equal(t, 6, code, said)
	require.Contains(t, said, "AF-GH-003")
	require.Contains(t, said, "stranger/shop")
	require.Contains(t, said, "This merge request is from the fork")
	require.NotContains(t, said, "Bringing up")
	require.NotContains(t, said, "Starting ")
}

func TestForkGate_OnGitLabTheBaseBranchDecides(t *testing.T) {
	// The fork's own manifest says always, which must not count.
	dir := fetchedForkRepo(t, "never", "always")
	gate := func(kv map[string]string) forkDecision {
		return forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(kv)})
	}

	d := gate(mergeRequestEnv("99", "antifailure:allow"))
	require.True(t, d.Refused)
	require.Equal(t, schema.ForkNever, d.Policy)
	require.Equal(t, "the base branch main", d.Source)

	require.False(t, gate(mergeRequestEnv("17", "")).Refused, "a branch of the project itself")

	always := fetchedForkRepo(t, "always", "never")
	require.False(t, forkGate(&Env{WorkDir: always, Getenv: getenvFrom(mergeRequestEnv("99", ""))}).Refused)
}

func TestForkGate_ALabelOnGitLabMayBeOlderThanTheCode(t *testing.T) {
	dir := fetchedForkRepo(t, "label", "label")
	d := forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(mergeRequestEnv("99", "bug,antifailure:allow"))})
	require.True(t, d.Refused, "an approval counts for one commit, and GitLab does not say which")
	require.Contains(t, d.Reason, "a branch of your own repository")
}

func TestForkGate_OnGitLabOnlyTheFetchedTargetBranchHasThePolicy(t *testing.T) {
	// A local branch or a tag called main can hold anything.
	dir := forkRepo(t, "always", "always")
	gitOut(t, dir, "tag", "origin/main")
	d := forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(mergeRequestEnv("99", ""))})
	require.True(t, d.Refused)
	require.Equal(t, schema.ForkLabel, d.Policy)
	require.Contains(t, strings.Join(d.Notes, " "), "GIT_DEPTH")
}

func TestForkGate_AnAfInsideACheckIsNotAskedAgain(t *testing.T) {
	// The engine hands these two to its checks and nothing else of the CI system,
	// so the gate sees no job there. The run around it already passed the gate.
	dir := forkRepo(t, "never", "never")
	d := forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(map[string]string{
		"AF_BRANCH": "pr:7", "AF_BRANCH_CHECKOUT": dir,
	})})
	require.False(t, d.Refused)
}

func TestForkGate_AzureAndJenkinsSayWhatAMaintainerCanDoThere(t *testing.T) {
	dir := forkRepo(t, "label", "label")
	for name, kv := range map[string]map[string]string{
		"Azure Pipelines": {
			"TF_BUILD": "True", "SYSTEM_PULLREQUEST_PULLREQUESTID": "7", "SYSTEM_PULLREQUEST_ISFORK": "True",
			"SYSTEM_PULLREQUEST_TARGETBRANCH": "refs/heads/main", "BUILD_REPOSITORY_PROVIDER": "TfsGit",
		},
		"Jenkins": {
			"JENKINS_URL": "https://ci.example.com/", "CHANGE_ID": "7", "CHANGE_TARGET": "main",
			"CHANGE_FORK": "stranger", "CHANGE_URL": "https://github.com/acme/shop/pull/7",
		},
	} {
		d := forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(kv)})
		require.True(t, d.Refused, name)
		require.Contains(t, d.Reason, name+" does not tell a job which commit")
	}
}

func TestForkGate_AsksEverySystemWhoseVariablesAreThere(t *testing.T) {
	dir := forkRepo(t, "never", "always")
	github := map[string]string{
		"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": forkEvent(t, dir, "stranger/shop"),
	}
	gate := func(vars ...map[string]string) forkDecision {
		all := map[string]string{}
		for _, kv := range vars {
			for name, value := range kv {
				all[name] = value
			}
		}
		return forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(all)})
	}
	alone := gate(github)
	require.True(t, alone.Refused, "the control")
	for _, marker := range []string{"JENKINS_URL", "TF_BUILD", "GITLAB_CI", "BITBUCKET_BUILD_NUMBER"} {
		require.Equal(t, alone, gate(github, map[string]string{marker: "1"}), marker)
	}

	ours := map[string]string{
		"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": forkEvent(t, dir, "acme/shop"),
	}
	require.False(t, gate(ours).Refused, "the control")
	require.True(t, gate(ours, mergeRequestEnv("99", "")).Refused, "the other system says it is a fork")
	require.False(t, gate(ours, mergeRequestEnv("17", "")).Refused)
	require.False(t, gate(ours, mergeRequestEnv("99", ""), map[string]string{"GITHUB_ACTIONS": "true"}).Refused,
		"a job of GitHub Actions is asked as it always was")
}

func TestForkGate_AnAzureRunByHandOfAPullRequestCountsAsAFork(t *testing.T) {
	dir := fetchedForkRepo(t, "label", "always")
	byHand := map[string]string{
		"TF_BUILD": "True", "BUILD_REASON": "Manual", "BUILD_SOURCEBRANCH": "refs/pull/7/merge",
		"BUILD_REPOSITORY_PROVIDER": "GitHub", "SYSTEM_PULLREQUEST_ISFORK": "False",
	}
	d := forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(byHand)})
	require.True(t, d.Refused)
	require.Contains(t, d.Reason, "Azure Pipelines did not say whether the code")
	require.Equal(t, 7, currentPullRequest(&Env{Getenv: getenvFrom(byHand)}))

	for _, ref := range []string{"refs/heads/main", "refs/tags/v1", "refs/pull/x/merge"} {
		d := forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(changedVars(byHand, "BUILD_SOURCEBRANCH", ref))})
		require.False(t, d.Refused, ref)
	}
}

func TestForkGate_AJenkinsPullRequestWithoutAForkIsOurOwn(t *testing.T) {
	// What docs/guides/github says: Jenkins names a fork and is silent about the rest.
	dir := fetchedForkRepo(t, "label", "label")
	change := map[string]string{"JENKINS_URL": "https://ci.example.com/", "CHANGE_ID": "7", "CHANGE_TARGET": "main"}
	require.False(t, forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(change)}).Refused)
	require.True(t, forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(changedVars(change, "CHANGE_FORK", "stranger"))}).Refused)
}

func TestForkGate_ThePolicyComesFromTheRepositoryThePullRequestGoesTo(t *testing.T) {
	// The checkout is one of the fork, whose own main says always.
	dir := fetchedForkRepo(t, "always", "always")
	inTheFork := changedVars(mergeRequestEnv("99", ""), "CI_PROJECT_ID", "99")
	d := forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(inTheFork)})
	require.True(t, d.Refused)
	require.Equal(t, schema.ForkLabel, d.Policy)
	require.Contains(t, strings.Join(d.Notes, " "), "this checkout is not of the repository that the merge request goes to")
	require.False(t, forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(mergeRequestEnv("99", ""))}).Refused,
		"the control: the same pipeline in the project itself")

	// Jenkins has no variable for it, so the address of the remote is compared.
	jenkins := map[string]string{
		"JENKINS_URL": "https://ci.example.com/", "CHANGE_ID": "7", "CHANGE_TARGET": "main", "CHANGE_FORK": "stranger",
		"CHANGE_URL": "https://bitbucket.org/acme/shop/pull-requests/7",
	}
	gitOut(t, dir, "remote", "add", "origin", "https://bitbucket.org/stranger/shop.git")
	for remote, refused := range map[string]bool{
		"https://bitbucket.org/stranger/shop.git":     true,
		"https://bitbucket.org/evil/acme/shop.git":    true,
		"https://bitbucket.org/acme/shop.git":         false,
		"https://me@bitbucket.org/Acme/shop":          false,
		"git@bitbucket.org:acme/shop.git":             false,
		"ssh://git@bitbucket.org:7999/acme/shop.git/": false,
	} {
		gitOut(t, dir, "remote", "set-url", "origin", remote)
		require.Equal(t, refused, forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(jenkins)}).Refused, remote)
	}

	// Only Bitbucket Data Center has a folder scm that is no part of the name.
	// Everywhere else scm can be somebody's group.
	const onGitLab, onDataCenter = "https://gl.example.com/acme/shop/-/merge_requests/7", "https://bb.example.com/projects/ACME/repos/shop/pull-requests/7"
	for _, c := range []struct {
		change, remote string
		refused        bool
	}{
		{onGitLab, "https://gl.example.com/acme/shop.git", false},
		{onGitLab, "https://gl.example.com/scm/acme/shop.git", true},
		{onGitLab, "git@gl.example.com:scm/acme/shop.git", true},
		{onDataCenter, "https://bb.example.com/scm/acme/shop.git", false},
		{onDataCenter, "https://bb.example.com/bitbucket/scm/acme/shop.git", false},
		{onDataCenter, "ssh://git@bb.example.com:7999/acme/shop.git", false},
		{onDataCenter, "https://bb.example.com/scm/evil/shop.git", true},
		{onDataCenter, "https://bb.example.com/scm/~acme/shop.git", true},
		{onDataCenter, "https://bb.example.com/scm/evil/scm/acme/shop.git", true},
		{"https://bb.example.com/users/nadia/repos/shop/pull-requests/7", "https://bb.example.com/scm/~nadia/shop.git", false},
		{"https://bb.example.com/users/nadia/repos/shop/pull-requests/7", "https://bb.example.com/scm/nadia/shop.git", true},
	} {
		gitOut(t, dir, "remote", "set-url", "origin", c.remote)
		vars := changedVars(jenkins, "CHANGE_URL", c.change)
		require.Equal(t, c.refused, forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(vars)}).Refused, "%s from %s", c.change, c.remote)
	}
}

func TestForkGate_CIOnGitLabWritesAReportThatIsNoPass(t *testing.T) {
	dir := fetchedForkRepo(t, "label", "label")
	code, said, run := runCIReport(t, dir, mergeRequestEnv("99", ""))
	require.Equal(t, 9, code, "nothing was checked, as on GitHub")
	require.Contains(t, said, "Nothing ran. This is not a pass.")
	require.Contains(t, said, "This merge request is from the fork stranger/shop")
	require.NotContains(t, said, "passed")
	require.NotContains(t, said, "adds the `antifailure:allow` label", "no label helps there")
	require.Equal(t, "attack", run.Branch)

	code, _, run = runCIReport(t, fetchedForkRepo(t, "never", "never"), mergeRequestEnv("99", ""))
	require.Zero(t, code)
	require.Contains(t, run.Skipped, "Nothing in this pull request was tested.")
}

func TestForkGate_ABaseSetForEveryAzurePipelineStopsNoPush(t *testing.T) {
	dir := forkRepo(t, "never", "never")
	d := forkGate(&Env{WorkDir: dir, Getenv: getenvFrom(map[string]string{
		"TF_BUILD": "True", "BUILD_SOURCEBRANCH": "refs/heads/main", "GITHUB_BASE_REF": "main",
	})})
	require.False(t, d.Refused, "the documentation told people to set it")
}

func TestEnvironmentBranch_EveryPullRequestHasItsOwn(t *testing.T) {
	// A checkout the way a CI system makes one: a commit, and no branch.
	dir := forkRepo(t, "label", "label")
	detach := exec.Command("git", "-C", dir, "checkout", "-q", "--detach")
	out, err := detach.CombinedOutput()
	require.NoError(t, err, "%s", out)
	name := func(kv map[string]string) string {
		branch, err := environmentBranch(&Env{WorkDir: dir, Getenv: getenvFrom(kv)}, dir)
		require.NoError(t, err)
		return branch
	}
	require.Equal(t, "pr:7", name(mergeRequestEnv("17", "")))
	require.Equal(t, "pr:8", name(map[string]string{"JENKINS_URL": "https://ci.example.com/", "CHANGE_ID": "8"}))
	require.Equal(t, "default", name(map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/pull/7/merge"}),
		"on GitHub the name is what it was, or a workflow of today would not find what it started")
	require.Equal(t, "add-coupons", name(map[string]string{
		"GITLAB_CI": "true", "CI_COMMIT_BRANCH": "add-coupons", "CI_DEFAULT_BRANCH": "main",
	}), "a branch pipeline checks out a commit too")
	require.Equal(t, "default", name(nil))
}

func TestCommitSHA_IsTheChangesOwnCommitWhenThatIsWhatIsHere(t *testing.T) {
	dir := forkRepo(t, "label", "label")
	head := gitOut(t, dir, "rev-parse", "HEAD")
	said := func(sha string) string {
		vars := changedVars(mergeRequestEnv("17", ""), "CI_COMMIT_SHA", sha)
		return commitSHA(&Env{WorkDir: dir, Getenv: getenvFrom(vars)})
	}
	require.Equal(t, head, said(head))
	require.Equal(t, head, said(strings.Repeat("c", 40)), "another commit is not the code that was checked")

	merge := gitOut(t, dir, "commit-tree", "-p", head, "-p", head, "-m", "merge", head+"^{tree}")
	gitOut(t, dir, "update-ref", "HEAD", merge)
	require.Equal(t, head, said(head), "a merge with the target is on no branch, so the change's commit is named")
}

func changedVars(kv map[string]string, name, value string) map[string]string {
	kv[name] = value
	return kv
}

func TestCurrentRepository_KeepsTheNameThatEarlierRunsHave(t *testing.T) {
	dir := forkRepo(t, "label", "label")
	gitOut(t, dir, "remote", "add", "origin", "https://gitlab.example.com/acme/web/shop.git")
	vars := changedVars(mergeRequestEnv("17", ""), "CI_MERGE_REQUEST_PROJECT_PATH", "acme/web/shop")
	require.Equal(t, "web/shop", currentRepository(&Env{Getenv: getenvFrom(vars)}, dir))
	vars["GITHUB_REPOSITORY"] = "acme/mirror"
	require.Equal(t, "acme/mirror", currentRepository(&Env{Getenv: getenvFrom(vars)}, dir))
}

func TestCurrentRepository_EveryHostNamesItsOwn(t *testing.T) {
	require.Equal(t, "acme/shop", currentRepository(&Env{Getenv: getenvFrom(mergeRequestEnv("99", ""))}, t.TempDir()),
		"the project the merge request goes to, and not the fork")
	require.Equal(t, 7, currentPullRequest(&Env{Getenv: getenvFrom(mergeRequestEnv("99", ""))}))
}

func TestComment_FalseCountsOnGitLabToo(t *testing.T) {
	on, off := forkRepo(t, "label", "label"), forkRepo(t, "label", "label")
	require.NoError(t, os.WriteFile(filepath.Join(off, "antifailure.yaml"),
		[]byte(strings.Replace(forkManifest("label"), "  mode: actions\n", "  mode: actions\n  comment: false\n", 1)), 0o644))
	require.True(t, commentEnabled(&Env{WorkDir: on, Getenv: getenvFrom(mergeRequestEnv("17", ""))}))
	require.False(t, commentEnabled(&Env{WorkDir: off, Getenv: getenvFrom(mergeRequestEnv("17", ""))}))
	require.True(t, commentEnabled(&Env{WorkDir: off, Getenv: getenvFrom(nil)}), "a workstation asks with a flag")
}

// detached puts a checkout on its commit and on no branch, as a CI system does.
func detached(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "checkout", "-q", "--detach").CombinedOutput()
	require.NoError(t, err, "%s", out)
	return dir
}

func TestEnvironmentBranch_ABranchCalledLikeANumberIsNotThePullRequest(t *testing.T) {
	dir := detached(t, forkRepo(t, "label", "label"))
	id := func(kv map[string]string) string {
		branch, err := environmentBranch(&Env{WorkDir: dir, Getenv: getenvFrom(kv)}, dir)
		require.NoError(t, err)
		return env.EnvID("shop", branch)
	}
	pr := id(mergeRequestEnv("17", ""))
	branch := func(name string) string {
		return id(map[string]string{"GITLAB_CI": "true", "CI_COMMIT_BRANCH": name, "CI_DEFAULT_BRANCH": "main"})
	}
	require.NotEqual(t, pr, branch("pr-7"))
	require.NotEqual(t, pr, branch("pr/7"))
	name, err := environmentBranch(&Env{WorkDir: dir, Getenv: getenvFrom(mergeRequestEnv("17", ""))}, dir)
	require.NoError(t, err)
	require.Error(t, exec.Command("git", "check-ref-format", "--branch", name).Run(), "git takes no branch of that name")
}

func TestEnvironmentBranch_TheNameACheckGetsIsForItsOwnCheckout(t *testing.T) {
	dir, other := detached(t, forkRepo(t, "label", "label")), forkRepo(t, "label", "label")
	in := func(root string) string {
		branch, err := environmentBranch(&Env{WorkDir: root, Getenv: getenvFrom(map[string]string{
			"AF_BRANCH": "pr:7", "AF_BRANCH_CHECKOUT": dir,
		})}, root)
		require.NoError(t, err)
		return branch
	}
	require.Equal(t, "pr:7", in(dir))
	second := filepath.Join(dir, "services", "api")
	require.NoError(t, os.MkdirAll(second, 0o755))
	require.Equal(t, "pr:7", in(second), "a second project of one checkout")
	require.Equal(t, "main", in(other), "an af in a repository of its own goes by that repository")

	nested := filepath.Join(dir, "testdata", "repo")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	gitOut(t, nested, "init", "-q", "-b", "trunk")
	gitOut(t, nested, "commit", "-q", "--allow-empty", "-m", "x")
	require.Equal(t, "trunk", in(nested), "also when it lies inside the checkout")
}

func TestAfTest_NamesTheEnvironmentThatAfUpStarts(t *testing.T) {
	dir := detached(t, forkRepo(t, "label", "label"))
	for name, kv := range map[string]map[string]string{
		"a merge request": mergeRequestEnv("17", ""),
		"AF_BRANCH":       {"AF_BRANCH": "mine"},
		"GitHub Actions":  {"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/pull/7/merge"},
	} {
		e := &Env{WorkDir: dir, Getenv: getenvFrom(kv), Out: NewOutput(&strings.Builder{}, &strings.Builder{}), Clock: clock.New()}
		got, _, err := proseOnly(t.Context(), e, "only prose")
		require.NoError(t, err)
		o, _, err := orchestratorWithManifest2(e, lifecycleOptions{silent: true})
		require.NoError(t, err)
		require.Equal(t, o.EnvID(), got.Run.Environment, name)
	}
}

func TestBranchName_OnGitHubWithoutAPullRequestIsWhatGitSays(t *testing.T) {
	dir := detached(t, forkRepo(t, "label", "label"))
	name := func(kv map[string]string) string { return branchName(&Env{WorkDir: dir, Getenv: getenvFrom(kv)}, "") }
	for _, event := range []string{"schedule", "workflow_run", "merge_group", "push"} {
		require.Equal(t, "default", name(map[string]string{
			"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": event, "GITHUB_REF": "refs/heads/main",
		}), event)
	}
	require.Equal(t, "fix", name(map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_HEAD_REF": "fix"}))
	require.Equal(t, "attack", name(mergeRequestEnv("17", "")))
	require.Equal(t, "fix", name(map[string]string{"GITLAB_CI": "true", "CI_COMMIT_BRANCH": "fix", "CI_DEFAULT_BRANCH": "main"}))
}

func TestNothingToCheckOnDisk_ProseIntoABranchOfOnesOwnIsNoPass(t *testing.T) {
	// Code on a branch, and a merge request with prose into that branch. The result
	// stays with the commit, which can be pointed at main afterwards.
	dir := changedRepo(t, map[string]string{
		"antifailure.yaml": servedFrom("src", "src"), "src/app.js": "1\n", "src/Dockerfile": "FROM alpine\n", "Dockerfile": "FROM alpine\n",
	}, map[string]*string{"src/app.js": to("2\n")})
	gitOut(t, dir, "update-ref", "refs/remotes/origin/main", "refs/heads/main")
	gitOut(t, dir, "update-ref", "refs/remotes/origin/attack", "HEAD")
	gitOut(t, dir, "checkout", "-q", "-b", "prose")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("words\n"), 0o644))
	gitOut(t, dir, "add", "-A")
	gitOut(t, dir, "commit", "-qm", "prose")

	into := func(target string) map[string]string {
		return changedVars(mergeRequestEnv("17", ""), "CI_MERGE_REQUEST_TARGET_BRANCH_NAME", target)
	}
	require.Empty(t, askNothingOnDisk(dir, into("attack")))
	require.Empty(t, askNothingOnDisk(dir, map[string]string{"BUILDKITE": "true", "AF_BASE_BRANCH": "attack"}),
		"a system that is not read, where somebody names the target")
	require.Empty(t, askNothingOnDisk(dir, into("main")))
	gitOut(t, dir, "update-ref", "refs/remotes/origin/main", "refs/remotes/origin/attack")
	require.Equal(t, nothingButProse, askNothingOnDisk(dir, into("main")), "the control: plain prose into main")
}
