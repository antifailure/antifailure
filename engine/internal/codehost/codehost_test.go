package codehost_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func env(kv map[string]string) func(string) string {
	return func(name string) string { return kv[name] }
}

// with returns base and what is changed or added to it. An empty value removes the
// variable, which is how a CI system leaves one out.
func with(base map[string]string, changes map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range changes {
		out[k] = v
	}
	return out
}

// The variables below are the ones each system documents, with the values its own
// documentation shows for a pull request.
var (
	gitlabMergeRequest = map[string]string{
		"CI": "true", "GITLAB_CI": "true",
		"CI_API_V4_URL": "https://gitlab.example.com/api/v4",
		"CI_JOB_URL":    "https://gitlab.example.com/acme/web/shop/-/jobs/9001",
		"CI_PROJECT_ID": "17", "CI_PROJECT_PATH": "acme/web/shop",
		"CI_DEFAULT_BRANCH": "main", "CI_COMMIT_SHA": "1111111111111111111111111111111111111111",
		"CI_COMMIT_REF_NAME":   "add-coupons",
		"CI_MERGE_REQUEST_IID": "42", "CI_MERGE_REQUEST_PROJECT_ID": "17",
		"CI_MERGE_REQUEST_PROJECT_PATH":        "acme/web/shop",
		"CI_MERGE_REQUEST_SOURCE_PROJECT_ID":   "17",
		"CI_MERGE_REQUEST_SOURCE_PROJECT_PATH": "acme/web/shop",
		"CI_MERGE_REQUEST_SOURCE_BRANCH_NAME":  "add-coupons",
		"CI_MERGE_REQUEST_TARGET_BRANCH_NAME":  "release/2",
	}
	gitlabBranch = map[string]string{
		"CI": "true", "GITLAB_CI": "true",
		"CI_API_V4_URL": "https://gitlab.example.com/api/v4",
		"CI_PROJECT_ID": "17", "CI_PROJECT_PATH": "acme/web/shop",
		"CI_DEFAULT_BRANCH": "main", "CI_COMMIT_BRANCH": "add-coupons",
		"CI_COMMIT_SHA": "1111111111111111111111111111111111111111",
	}
	bitbucketPullRequest = map[string]string{
		"CI": "true", "BITBUCKET_BUILD_NUMBER": "88",
		"BITBUCKET_STEP_RUN_NUMBER": "1", "BITBUCKET_STEP_UUID": "{step}",
		"BITBUCKET_WORKSPACE": "acme", "BITBUCKET_REPO_SLUG": "shop",
		"BITBUCKET_PR_ID": "42", "BITBUCKET_PR_DESTINATION_BRANCH": "main",
		"BITBUCKET_BRANCH": "add-coupons",
		"BITBUCKET_COMMIT": "2222222222222222222222222222222222222222",
	}
	azurePullRequest = map[string]string{
		"TF_BUILD":             "True",
		"SYSTEM_COLLECTIONURI": "https://dev.azure.com/acme/", "SYSTEM_TEAMPROJECT": "Web Shop",
		"BUILD_REPOSITORY_PROVIDER": "TfsGit", "BUILD_REPOSITORY_NAME": "shop",
		"BUILD_REPOSITORY_ID": "8f6c", "BUILD_BUILDID": "501",
		"SYSTEM_DEFINITIONID": "12", "SYSTEM_JOBATTEMPT": "1", "SYSTEM_JOBID": "job",
		"BUILD_SOURCEBRANCH": "refs/pull/42/merge", "BUILD_SOURCEVERSION": "merge-commit",
		"SYSTEM_PULLREQUEST_PULLREQUESTID":  "42",
		"SYSTEM_PULLREQUEST_TARGETBRANCH":   "refs/heads/main",
		"SYSTEM_PULLREQUEST_SOURCEBRANCH":   "refs/heads/add-coupons",
		"SYSTEM_PULLREQUEST_SOURCECOMMITID": "3333333333333333333333333333333333333333",
		"SYSTEM_PULLREQUEST_ISFORK":         "False",
	}
	jenkinsChange = map[string]string{
		"JENKINS_URL": "https://ci.example.com/", "BRANCH_NAME": "PR-42",
		"BUILD_URL": "https://ci.example.com/job/shop/job/PR-42/7/",
		"JOB_NAME":  "shop/PR-42", "BUILD_NUMBER": "7", "STAGE_NAME": "Antifailure",
		"NODE_NAME": "agent-1", "WORKSPACE": "/ci/shop_PR-42",
		"CHANGE_ID": "42", "CHANGE_URL": "https://github.com/acme/shop/pull/42",
		"CHANGE_TARGET": "main", "CHANGE_BRANCH": "add-coupons",
	}
	githubPullRequest = map[string]string{
		"CI": "true", "GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "pull_request",
		"GITHUB_REPOSITORY": "acme/shop", "GITHUB_REF": "refs/pull/42/merge",
		"GITHUB_BASE_REF": "main", "GITHUB_HEAD_REF": "add-coupons", "GITHUB_SHA": "merge-commit",
		"GITHUB_API_URL": "https://api.github.com", "GITHUB_SERVER_URL": "https://github.com",
		"GITHUB_RUN_ID": "7001",
	}
)

func TestRead_APullRequestOnEveryHost(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		env  map[string]string
		want codehost.Job
	}{
		"github": {githubPullRequest, codehost.Job{
			System: codehost.GitHubActions, Host: codehost.GitHub, Number: 42,
			Base: "main", Head: "add-coupons", Commit: "merge-commit",
			Repository: "acme/shop", Project: "acme/shop", API: "https://api.github.com",
			RunURL: "https://github.com/acme/shop/actions/runs/7001",
		}},
		"gitlab": {gitlabMergeRequest, codehost.Job{
			System: codehost.GitLabCI, Host: codehost.GitLab, Number: 42,
			Base: "release/2", Head: "add-coupons", Commit: "1111111111111111111111111111111111111111",
			Repository: "acme/web/shop", HeadRepository: "acme/web/shop", Origin: codehost.SameRepository,
			InTarget: true, LabelsKnown: true, API: "https://gitlab.example.com/api/v4", Project: "17",
			RunURL: "https://gitlab.example.com/acme/web/shop/-/jobs/9001",
		}},
		"bitbucket": {bitbucketPullRequest, codehost.Job{
			System: codehost.BitbucketPipelines, Host: codehost.Bitbucket, Number: 42,
			Base: "main", Head: "add-coupons", Commit: "2222222222222222222222222222222222222222",
			Repository: "acme/shop", Project: "acme/shop", Origin: codehost.SameRepository, InTarget: true,
			API:    "https://api.bitbucket.org/2.0",
			RunURL: "https://bitbucket.org/acme/shop/pipelines/results/88",
			Run:    codehost.Run{ID: 88, Attempt: 1},
		}},
		"azure": {azurePullRequest, codehost.Job{
			System: codehost.AzurePipelines, Host: codehost.AzureRepos, Number: 42,
			Base: "main", Head: "add-coupons", Commit: "3333333333333333333333333333333333333333",
			Repository: "Web Shop/shop", Project: "8f6c", Origin: codehost.SameRepository, InTarget: true,
			API:    "https://dev.azure.com/acme/Web%20Shop/_apis",
			RunURL: "https://dev.azure.com/acme/Web%20Shop/_build/results?buildId=501",
			Run:    codehost.Run{ID: 501, Attempt: 1},
		}},
		"jenkins with GitHub": {jenkinsChange, codehost.Job{
			System: codehost.Jenkins, Host: codehost.GitHub, Number: 42,
			Base: "main", Head: "add-coupons", Repository: "acme/shop", Project: "acme/shop",
			Origin: codehost.SameRepository, API: "https://api.github.com",
			RunURL: "https://ci.example.com/job/shop/job/PR-42/7",
			Run:    codehost.Run{ID: 7},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := codehost.Read(env(c.env))
			require.Equal(t, c.want, got)
			require.True(t, got.Known())
			require.True(t, got.ForPullRequest())
			if got.System == codehost.GitHubActions {
				return // See TestEnvironmentBranch_OnGitHubIsWhatGitSays.
			}
			require.False(t, got.MayBeFork())
			require.Equal(t, "pr:42", got.EnvironmentBranch(codehost.NoBranch))
			require.Equal(t, "pr:42", got.EnvironmentBranch("add-coupons"),
				"the number names the environment, even where git knows the branch")
		})
	}
}

func TestRead_OutsideACIJobThereIsNothingToSay(t *testing.T) {
	t.Parallel()
	for name, kv := range map[string]map[string]string{
		"a workstation":                      {"HOME": "/home/me", "PATH": "/usr/bin"},
		"CI and nothing else":                {"CI": "true"},
		"a CHANGE_ID that is not of Jenkins": {"CHANGE_ID": "42"},
	} {
		j := codehost.Read(env(kv))
		require.Equal(t, codehost.Job{}, j, name)
		require.False(t, j.Known(), name)
		require.False(t, j.ForPullRequest(), name)
		require.Equal(t, "my-branch", j.EnvironmentBranch("my-branch"), name)
		require.Equal(t, codehost.NoBranch, j.EnvironmentBranch(codehost.NoBranch), name)
	}
	require.Equal(t, codehost.Job{}, codehost.Read(nil))
}

func TestRead_GitHubAnswersFromOneVariableAlone(t *testing.T) {
	t.Parallel()
	// The engine read these one by one before this package, without asking whether
	// the job was a GitHub one, and other runners that imitate GitHub's rely on it.
	require.Equal(t, "develop", codehost.Read(env(map[string]string{"GITHUB_BASE_REF": "develop"})).Base)
	require.Equal(t, 7, codehost.Read(env(map[string]string{"GITHUB_REF": "refs/pull/7/merge"})).Number)
	require.Equal(t, "acme/shop", codehost.Read(env(map[string]string{"GITHUB_REPOSITORY": "acme/shop"})).Repository)
	push := codehost.Read(env(map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/heads/main"}))
	require.False(t, push.ForPullRequest())
	require.Equal(t, "main", push.Head)
	tag := codehost.Read(env(map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/tags/v1"}))
	require.Empty(t, tag.Head, "a tag is not a branch")
}

func TestRead_AVariableOfGitHubDoesNotTurnAnotherSystemIntoIt(t *testing.T) {
	t.Parallel()
	// A project that mirrors to GitHub sets this for its own scripts.
	j := codehost.Read(env(with(gitlabMergeRequest, map[string]string{"GITHUB_REPOSITORY": "acme/mirror"})))
	require.Equal(t, codehost.GitLab, j.Host)
	require.Equal(t, "acme/web/shop", j.Repository)
}

func TestRead_GitLabSaysWhoseCodeItIs(t *testing.T) {
	t.Parallel()
	fork := codehost.Read(env(with(gitlabMergeRequest, map[string]string{
		// The pipeline of a fork's merge request runs in the fork.
		"CI_PROJECT_ID": "99", "CI_PROJECT_PATH": "stranger/shop",
		"CI_MERGE_REQUEST_SOURCE_PROJECT_ID":   "99",
		"CI_MERGE_REQUEST_SOURCE_PROJECT_PATH": "stranger/shop",
		"CI_MERGE_REQUEST_LABELS":              "bug, antifailure:allow",
	})))
	require.Equal(t, codehost.Fork, fork.Origin)
	require.Equal(t, "stranger/shop", fork.HeadRepository)
	require.Equal(t, "17", fork.Project, "the merge request is in the project it goes to")
	require.Equal(t, "acme/web/shop", fork.Repository)
	require.Equal(t, []string{"bug", "antifailure:allow"}, fork.Labels)

	unsaid := codehost.Read(env(with(gitlabMergeRequest, map[string]string{"CI_MERGE_REQUEST_SOURCE_PROJECT_ID": ""})))
	require.Equal(t, codehost.OriginUnknown, unsaid.Origin, "a missing project number is not the same project")
}

func TestRead_GitLabTestsAMergeOfTheChange(t *testing.T) {
	t.Parallel()
	j := codehost.Read(env(with(gitlabMergeRequest, map[string]string{
		"CI_COMMIT_SHA":                      "merge-commit",
		"CI_MERGE_REQUEST_EVENT_TYPE":        "merged_result",
		"CI_MERGE_REQUEST_SOURCE_BRANCH_SHA": "4444444444444444444444444444444444444444",
	})))
	require.Equal(t, "4444444444444444444444444444444444444444", j.Commit)
}

func TestRead_AGitLabBranchPipelineIsComparedWithTheDefaultBranch(t *testing.T) {
	t.Parallel()
	alone := codehost.Read(env(gitlabBranch))
	require.Equal(t, "main", alone.Base)
	require.True(t, alone.BaseAssumed)
	require.False(t, alone.ForPullRequest(), "no merge request is open")
	require.Equal(t, "add-coupons", alone.EnvironmentBranch(codehost.NoBranch))

	open := codehost.Read(env(with(gitlabBranch, map[string]string{
		"CI_OPEN_MERGE_REQUESTS": "upstream/shop!11,Acme/web/shop!333",
	})))
	require.Equal(t, 333, open.Number, "the merge request in this project and not the upstream's")
	require.True(t, open.ForPullRequest())
	require.Equal(t, codehost.SameRepository, open.Origin)
	require.False(t, open.LabelsKnown)
	require.Equal(t, "add-coupons", open.EnvironmentBranch(codehost.NoBranch),
		"a merge request opened between two jobs does not hide what the first one started")

	upstream := codehost.Read(env(with(gitlabBranch, map[string]string{"CI_OPEN_MERGE_REQUESTS": "upstream/shop!11"})))
	require.Zero(t, upstream.Number)

	home := codehost.Read(env(with(gitlabBranch, map[string]string{"CI_COMMIT_BRANCH": "main"})))
	require.Empty(t, home.Base, "the default branch is not compared with itself")
	tag := codehost.Read(env(with(gitlabBranch, map[string]string{"CI_COMMIT_BRANCH": "", "CI_COMMIT_TAG": "v1"})))
	require.Empty(t, tag.Base)
}

func TestRead_AzurePipelinesServesOtherHosts(t *testing.T) {
	t.Parallel()
	gh := codehost.Read(env(with(azurePullRequest, map[string]string{
		"BUILD_REPOSITORY_PROVIDER": "GitHub", "BUILD_REPOSITORY_NAME": "acme/shop",
		// For GitHub the ID is not the number, and the branch has no prefix.
		"SYSTEM_PULLREQUEST_PULLREQUESTID":     "1905551234",
		"SYSTEM_PULLREQUEST_PULLREQUESTNUMBER": "42",
		"SYSTEM_PULLREQUEST_TARGETBRANCH":      "main",
		"SYSTEM_PULLREQUEST_ISFORK":            "True",
	})))
	require.Equal(t, codehost.GitHub, gh.Host)
	require.Equal(t, 42, gh.Number)
	require.Equal(t, "main", gh.Base)
	require.Equal(t, codehost.Fork, gh.Origin)
	require.Equal(t, "acme/shop", gh.Project)

	bb := codehost.Read(env(with(azurePullRequest, map[string]string{
		"BUILD_REPOSITORY_PROVIDER": "Bitbucket", "BUILD_REPOSITORY_NAME": "acme/shop",
	})))
	require.Equal(t, codehost.Bitbucket, bb.Host)
	require.Equal(t, 42, bb.Number)

	other := codehost.Read(env(with(azurePullRequest, map[string]string{"BUILD_REPOSITORY_PROVIDER": "Git"})))
	require.Empty(t, other.Host)
	require.Equal(t, "main", other.Base, "the comparison still works")

	unsaid := codehost.Read(env(with(azurePullRequest, map[string]string{"SYSTEM_PULLREQUEST_ISFORK": ""})))
	require.Equal(t, codehost.OriginUnknown, unsaid.Origin)

	push := codehost.Read(env(map[string]string{
		"TF_BUILD": "True", "BUILD_SOURCEBRANCH": "refs/heads/main", "BUILD_SOURCEVERSION": "abc",
	}))
	require.False(t, push.ForPullRequest())
	require.Equal(t, "main", push.Head)
	require.Equal(t, "abc", push.Commit)
}

func TestRead_AzureLeavesTheNameOfAVariableNobodyDefined(t *testing.T) {
	t.Parallel()
	j := codehost.Read(env(with(azurePullRequest, map[string]string{
		"SYSTEM_PULLREQUEST_TARGETBRANCH": "$(System.PullRequest.TargetBranch)",
	})))
	require.Empty(t, j.Base)
}

func TestRead_JenkinsNamesTheForkAndNotTheLabels(t *testing.T) {
	t.Parallel()
	j := codehost.Read(env(with(jenkinsChange, map[string]string{"CHANGE_FORK": "stranger"})))
	require.Equal(t, codehost.Fork, j.Origin)
	require.Equal(t, "stranger", j.HeadRepository)
	require.False(t, j.LabelsKnown)

	branch := codehost.Read(env(map[string]string{"JENKINS_URL": "https://ci.example.com/", "BRANCH_NAME": "main"}))
	require.False(t, branch.ForPullRequest())
	require.Equal(t, "main", branch.Head)
}

func TestRead_SomebodyCanNameTheBaseBranch(t *testing.T) {
	t.Parallel()
	named := map[string]string{codehost.BaseBranchEnv: "develop"}

	other := codehost.Read(env(with(map[string]string{"CI": "true", "CIRCLECI": "true"}, named)))
	require.Equal(t, "develop", other.Base)
	require.True(t, other.ForPullRequest(), "a base that was named is not assumed")

	require.Equal(t, "develop", codehost.Read(env(with(gitlabBranch, named))).Base, "better than the default branch")
	require.Equal(t, "release/2", codehost.Read(env(with(gitlabMergeRequest, named))).Base,
		"the merge request says where it goes")
	require.Equal(t, "main", codehost.Read(env(with(githubPullRequest, named))).Base)
}

func TestRead_ABaseSetForEveryPipelineIsNoPullRequest(t *testing.T) {
	t.Parallel()
	push := map[string]string{"TF_BUILD": "True", "BUILD_SOURCEBRANCH": "refs/heads/main"}
	for _, name := range []string{codehost.BaseBranchEnv, "GITHUB_BASE_REF"} {
		j := codehost.Read(env(with(push, map[string]string{name: "main"})))
		require.Equal(t, codehost.AzurePipelines, j.System)
		require.Equal(t, "main", j.Base, "%s is what the documentation tells people to set", name)
		require.False(t, j.BaseAssumed)
		require.False(t, j.MayBeFork(), name)
		require.Empty(t, j.Refusal(schema.ForkNever), "%s does not stop a push", name)
	}
	unsaid := with(azurePullRequest, map[string]string{"SYSTEM_PULLREQUEST_ISFORK": "", "GITHUB_BASE_REF": "main"})
	require.True(t, codehost.Read(env(unsaid)).MayBeFork(), "and does not let a pull request through")
}

func TestEnvironmentBranch_OnGitHubIsWhatGitSays(t *testing.T) {
	t.Parallel()
	// One workflow starts an environment and another removes it. Only the first is
	// told the number.
	opened := codehost.Read(env(githubPullRequest))
	closed := codehost.Read(env(with(githubPullRequest, map[string]string{
		"GITHUB_EVENT_NAME": "pull_request_target", "GITHUB_REF": "refs/heads/main",
	})))
	for _, git := range []string{codehost.NoBranch, "add-coupons"} {
		require.Equal(t, git, opened.EnvironmentBranch(git))
		require.Equal(t, git, closed.EnvironmentBranch(git))
	}
	require.Equal(t, codehost.NoBranch, opened.EnvironmentBranch(""))
}

func TestRead_TheRunsOfOnePullRequestAreInOrder(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		job          map[string]string
		later, again map[string]string
	}{
		"bitbucket": {bitbucketPullRequest,
			map[string]string{"BITBUCKET_BUILD_NUMBER": "89"}, map[string]string{"BITBUCKET_STEP_RUN_NUMBER": "2"}},
		"azure": {azurePullRequest,
			map[string]string{"BUILD_BUILDID": "502"}, map[string]string{"SYSTEM_JOBATTEMPT": "2"}},
		"jenkins": {jenkinsChange, map[string]string{"BUILD_NUMBER": "8"}, nil},
	} {
		first := codehost.Read(env(c.job)).Run
		require.Greater(t, codehost.Read(env(with(c.job, c.later))).Run.ID, first.ID, name)
		if c.again != nil {
			again := codehost.Read(env(with(c.job, c.again))).Run
			require.Equal(t, first.ID, again.ID, name)
			require.Greater(t, again.Attempt, first.Attempt, name)
		}
	}
}

func TestRead_AnAzureRunByHandHasTheNumberAndNotWhoseCodeItIs(t *testing.T) {
	t.Parallel()
	byHand := map[string]string{
		"TF_BUILD": "True", "BUILD_REPOSITORY_PROVIDER": "GitHub", "BUILD_SOURCEBRANCH": "refs/pull/42/merge",
	}
	for fork, want := range map[string]codehost.Origin{
		"": codehost.OriginUnknown, "False": codehost.OriginUnknown, "True": codehost.Fork,
	} {
		j := codehost.Read(env(with(byHand, map[string]string{"SYSTEM_PULLREQUEST_ISFORK": fork})))
		require.Equal(t, 42, j.Number)
		require.Equal(t, want, j.Origin, "IsFork %q", fork)
		require.True(t, j.MayBeFork())
	}
}

func TestRead_GitLabSaysWhetherTheJobRunsInTheFork(t *testing.T) {
	t.Parallel()
	require.True(t, codehost.Read(env(gitlabMergeRequest)).InTarget)
	for _, project := range []string{"99", ""} {
		j := codehost.Read(env(with(gitlabMergeRequest, map[string]string{"CI_PROJECT_ID": project})))
		require.False(t, j.InTarget, "project %q", project)
	}
}

func TestReadIn_ANameForOneCheckoutCountsOnlyThere(t *testing.T) {
	t.Parallel()
	here, elsewhere := t.TempDir(), t.TempDir()
	scoped := env(map[string]string{codehost.BranchEnv: "pr:7", codehost.BranchCheckoutEnv: codehost.Checkout(here)})
	require.Equal(t, "pr:7", codehost.ReadIn(scoped, here).EnvironmentBranch("fix"))
	require.Equal(t, "fix", codehost.ReadIn(scoped, elsewhere).EnvironmentBranch("fix"))
	require.Equal(t, "fix", codehost.Read(scoped).EnvironmentBranch("fix"), "who does not say where, does not get it")

	plain := env(map[string]string{codehost.BranchEnv: "mine"})
	require.Equal(t, "mine", codehost.ReadIn(plain, elsewhere).EnvironmentBranch("fix"), "a name that somebody set is for every project")
}

func TestRead_SomebodyCanNameTheEnvironment(t *testing.T) {
	t.Parallel()
	named := map[string]string{codehost.BranchEnv: "mine"}
	require.Equal(t, "mine", codehost.Read(env(named)).EnvironmentBranch("add-coupons"))
	require.Equal(t, "mine", codehost.Read(env(with(gitlabMergeRequest, named))).EnvironmentBranch(codehost.NoBranch))
	require.False(t, codehost.Read(env(named)).Known(), "a name does not make it a CI job")
	require.False(t, codehost.Read(env(named)).ForPullRequest())
}

func TestJob_TheForkPolicyOnHostsThatAreNotGitHub(t *testing.T) {
	t.Parallel()
	gitlabFork := with(gitlabMergeRequest, map[string]string{
		"CI_MERGE_REQUEST_SOURCE_PROJECT_ID": "99", "CI_MERGE_REQUEST_SOURCE_PROJECT_PATH": "stranger/shop",
	})
	approved := with(gitlabFork, map[string]string{"CI_MERGE_REQUEST_LABELS": "bug,Antifailure:Allow"})
	azureFork := with(azurePullRequest, map[string]string{"SYSTEM_PULLREQUEST_ISFORK": "True"})
	azureUnsaid := with(azurePullRequest, map[string]string{"SYSTEM_PULLREQUEST_ISFORK": ""})
	for name, c := range map[string]struct {
		env    map[string]string
		policy schema.ForkPolicy
		says   []string
	}{
		"somebody who can push is never stopped":  {gitlabMergeRequest, schema.ForkNever, nil},
		"nor is a branch without a merge request": {gitlabBranch, schema.ForkNever, nil},
		"nor is a workstation":                    {nil, schema.ForkNever, nil},
		"always lets a fork through":              {gitlabFork, schema.ForkAlways, nil},
		"a label can be older than the code":      {approved, schema.ForkLabel, []string{"GitLab CI does not tell a job which commit", "can't approve it here"}},
		"never says so":                           {approved, schema.ForkNever, []string{"the fork stranger/shop", "fork_policy: never"}},
		"it waits for a maintainer":               {gitlabFork, schema.ForkLabel, []string{"merge request", "pushes its commits to a branch of your own repository"}},
		"a policy nobody set is the careful one":  {gitlabFork, "", []string{"can't approve it here"}},
		"Azure Pipelines is the same":             {azureFork, schema.ForkLabel, []string{"Azure Pipelines does not tell a job which commit"}},
		"what was not said counts as a fork":      {azureUnsaid, schema.ForkLabel, []string{"did not say whether", "treated as if it did"}},
	} {
		got := codehost.Read(env(c.env)).Refusal(c.policy)
		if c.says == nil {
			require.Empty(t, got, name)
			continue
		}
		for _, want := range c.says {
			require.Contains(t, got, want, name)
		}
	}
}

func TestJob_FullHistoryIsInTheWordsOfTheSystem(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, kv := range []map[string]string{
		githubPullRequest, gitlabMergeRequest, bitbucketPullRequest, azurePullRequest, jenkinsChange,
	} {
		says := codehost.Read(env(kv)).FullHistory()
		require.NotEmpty(t, says)
		require.False(t, seen[says], "%q is said for two systems", says)
		seen[says] = true
	}
	require.Equal(t, "`fetch-depth: 0`", codehost.Read(env(githubPullRequest)).FullHistory())
}

func TestRead_ANameGitWouldTakeAsAnOptionIsDropped(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"--upload-pack=touch /tmp/x", "-x", "a b", "a..b", "a~1", "a^{commit}", "a:b", "main\nx", "main@{1}",
	} {
		require.Empty(t, codehost.Read(env(map[string]string{"GITHUB_BASE_REF": bad})).Base, "%q", bad)
	}
	require.Equal(t, "feature/#12-ünïcode", codehost.Read(env(map[string]string{"GITHUB_BASE_REF": "feature/#12-ünïcode"})).Base)
}

func TestFromAddress(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]codehost.Job{
		"https://github.com/acme/shop/pull/42": {
			Host: codehost.GitHub, Number: 42, Repository: "acme/shop", Project: "acme/shop", API: "https://api.github.com"},
		"https://git.example.com/acme/shop/pull/42": {
			Host: codehost.GitHub, Number: 42, Repository: "acme/shop", Project: "acme/shop",
			API: "https://git.example.com/api/v3"},
		"https://gitlab.com/acme/web/shop/-/merge_requests/42": {
			Host: codehost.GitLab, Number: 42, Repository: "acme/web/shop", Project: "acme%2Fweb%2Fshop",
			API: "https://gitlab.com/api/v4"},
		"https://gitlab.example.com:8443/acme/shop/merge_requests/42": {
			Host: codehost.GitLab, Number: 42, Repository: "acme/shop", Project: "acme%2Fshop",
			API: "https://gitlab.example.com:8443/api/v4"},
		"https://bitbucket.org/acme/shop/pull-requests/42": {
			Host: codehost.Bitbucket, Number: 42, Repository: "acme/shop", Project: "acme/shop",
			API: "https://api.bitbucket.org/2.0"},
		"https://bb.example.com/projects/SHOP/repos/web/pull-requests/42/overview": {
			Host: codehost.BitbucketDataCenter, Number: 42, Repository: "SHOP/web"},
		"https://bb.example.com/users/nadia/repos/web/pull-requests/42": {
			Host: codehost.BitbucketDataCenter, Number: 42, Repository: "~nadia/web"},
		"https://dev.azure.com/acme/Web%20Shop/_git/shop/pullrequest/42": {
			Host: codehost.AzureRepos, Number: 42, Repository: "Web Shop/shop", Project: "shop",
			API: "https://dev.azure.com/acme/Web%20Shop/_apis"},
	} {
		require.Equal(t, want, codehost.FromAddress(raw), raw)
	}
	for _, raw := range []string{
		"", "acme/shop#42", "https://github.com/acme/shop", "https://github.com/acme/shop/pull/0",
		"https://github.com/acme/shop/pull/x", "https://github.com/pull/42", "https://github.com/a/b/c/pull/42",
		"ftp://github.com/acme/shop/pull/42", "https://user:secret@github.com/acme/shop/pull/42",
		"https://github.com/acme/../pull/42", "https://gitlab.com/-/merge_requests/42",
		"https://bitbucket.org/acme/shop/extra/pull-requests/42", "https://dev.azure.com/_git/shop/pullrequest/42",
	} {
		require.Equal(t, codehost.Job{}, codehost.FromAddress(raw), "%q", raw)
	}
}

func TestJob_WordsOfTheHost(t *testing.T) {
	t.Parallel()
	gl := codehost.Job{Host: codehost.GitLab, Number: 42}
	require.Equal(t, "merge request", gl.Noun())
	require.Equal(t, "!42", gl.Ref())
	gh := codehost.Job{Host: codehost.GitHub, Number: 42}
	require.Equal(t, "pull request", gh.Noun())
	require.Equal(t, "#42", gh.Ref())
	require.Empty(t, codehost.Job{Host: codehost.GitLab}.Ref())
}

// FuzzFromAddress holds what the comment relies on: a token goes to API, so that
// address is always on the host of the pull request or one of the two known ones,
// and never carries a user name.
func FuzzFromAddress(f *testing.F) {
	for _, raw := range []string{
		"https://github.com/acme/shop/pull/42", "https://gitlab.com/a/b/-/merge_requests/1",
		"https://bitbucket.org/a/b/pull-requests/1", "https://dev.azure.com/o/p/_git/r/pullrequest/1",
		"https://x.example/projects/P/repos/r/pull-requests/1", "https://a@b/c/d/pull/1", "http://[::1]/a/b/pull/1",
	} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		j := codehost.FromAddress(raw)
		if j.Host == "" {
			require.Equal(t, codehost.Job{}, j)
			return
		}
		require.Positive(t, j.Number)
		if j.API == "" {
			require.Equal(t, codehost.BitbucketDataCenter, j.Host)
			return
		}
		api, err := url.Parse(j.API)
		require.NoError(t, err)
		require.Nil(t, api.User)
		from, err := url.Parse(strings.TrimSpace(raw))
		require.NoError(t, err)
		if j.API != "https://api.github.com" && j.API != "https://api.bitbucket.org/2.0" {
			require.Equal(t, from.Host, api.Host)
		}
		require.NotContains(t, j.Project, "..")
	})
}
