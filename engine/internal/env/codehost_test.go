package env

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/codehost"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// What the engine reads of a CI system that is not GitHub Actions.

// gitlabMR is what GitLab sets for a merge request into main.
func gitlabMR() map[string]string {
	return map[string]string{
		"CI": "true", "GITLAB_CI": "true", "CI_PROJECT_PATH": "acme/shop", "CI_PROJECT_ID": "17",
		"CI_COMMIT_REF_NAME": "add-coupons", "CI_JOB_NAME": "antifailure",
		"CI_MERGE_REQUEST_IID": "42", "CI_MERGE_REQUEST_PROJECT_ID": "17",
		"CI_MERGE_REQUEST_SOURCE_PROJECT_ID":  "17",
		"CI_MERGE_REQUEST_SOURCE_BRANCH_NAME": "add-coupons",
		"CI_MERGE_REQUEST_TARGET_BRANCH_NAME": "main",
	}
}

// changed returns kv with what is different in this case.
func changed(kv map[string]string, name, value string) map[string]string {
	out := map[string]string{name: value}
	for k, v := range kv {
		if k != name {
			out[k] = v
		}
	}
	return out
}

// numberedRuns are jobs of the three systems that name no owner of their own: the first
// run of a pull request, a later one, and another job of the first.
var numberedRuns = map[string]struct{ first, later, sibling map[string]string }{
	"Jenkins": {
		map[string]string{"JENKINS_URL": "https://ci.example/", "JOB_NAME": "shop/PR-42", "CHANGE_ID": "42",
			"BUILD_NUMBER": "88", "NODE_NAME": "a1", "WORKSPACE": "/ci/shop"},
		map[string]string{"BUILD_NUMBER": "89"},
		map[string]string{"WORKSPACE": "/ci/shop@2"},
	},
	"Azure Pipelines": {
		map[string]string{"TF_BUILD": "True", "SYSTEM_COLLECTIONURI": "https://dev.azure.com/o/", "SYSTEM_TEAMPROJECT": "Shop",
			"SYSTEM_DEFINITIONID": "12", "SYSTEM_PULLREQUEST_PULLREQUESTID": "42", "BUILD_BUILDID": "88",
			"BUILD_SOURCEBRANCH": "refs/pull/42/merge", "SYSTEM_JOBATTEMPT": "1", "SYSTEM_JOBID": "up"},
		map[string]string{"SYSTEM_JOBATTEMPT": "2"},
		map[string]string{"SYSTEM_JOBID": "down"},
	},
	"Bitbucket Pipelines": {
		map[string]string{"BITBUCKET_BUILD_NUMBER": "88", "BITBUCKET_WORKSPACE": "acme", "BITBUCKET_REPO_SLUG": "shop",
			"BITBUCKET_PR_ID": "42", "BITBUCKET_STEP_RUN_NUMBER": "1", "BITBUCKET_STEP_UUID": "{up}"},
		map[string]string{"BITBUCKET_BUILD_NUMBER": "89"},
		map[string]string{"BITBUCKET_STEP_UUID": "{down}"},
	},
}

func changedBy(kv, by map[string]string) map[string]string {
	for name, value := range by {
		kv = changed(kv, name, value)
	}
	return kv
}

func TestHostedDatabase_ALaterRunLeavesTheOneOfARunThatIsGoing(t *testing.T) {
	for name, run := range numberedRuns {
		for _, otherMachine := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, other machine %v", name, otherMachine), func(t *testing.T) {
				w := newGuardWorld(t)
				isolateGuardRegistry(t)
				first := newGuardFixture(t, w, t.TempDir())
				withCIEnv(first, run.first)
				first.create(t)
				id := first.o.envID
				w.db.plantRow(id, "a row of the run that is going")
				owner, _ := guardIdentity(t, first.root)
				registerCheckout(t, first.root, owner, id)
				holdUpLock(t, first.root, id)
				if otherMachine {
					isolateGuardRegistry(t)
				}

				second := newGuardFixture(t, w, t.TempDir())
				withCIEnv(second, changedBy(run.first, run.later))
				_, _, err := second.o.guardedBranch(t.Context(), second.s, "v1", id, false, nil)
				var refused *aferrors.Error
				require.ErrorAs(t, err, &refused)
				require.Equal(t, aferrors.AFDB051, refused.Code())
				require.True(t, w.db.hasRow(id), "the data of the run that is going is still there")
			})
		}
	}
}

func TestHostedDatabase_AnotherJobInTheSameFolderRemovesIt(t *testing.T) {
	for name, run := range numberedRuns {
		for which, by := range map[string]map[string]string{"another job": run.sibling, "a later run": run.later} {
			t.Run(name+", "+which, func(t *testing.T) {
				isolateGuardRegistry(t)
				w := newGuardWorld(t)
				f := newGuardFixture(t, w, t.TempDir())
				withCIEnv(f, run.first)
				f.create(t)
				id := f.o.envID
				w.db.plantRow(id, "row")

				withCIEnv(f, changedBy(run.first, by))
				require.NoError(t, f.o.guardedDestroy(t.Context(), f.s, id, "branch-"+id, destroyBranch(w, id)))
				require.False(t, w.db.hasRow(id), "af down says it removed the database, so it has to be gone")
			})
		}
	}
}

func TestOwner_TwoRepositoriesInOneJobEnvironmentAreTwoOwners(t *testing.T) {
	isolateGuardRegistry(t)
	w := newGuardWorld(t)
	for name, run := range numberedRuns {
		one, two := newGuardFixture(t, w, t.TempDir()), newGuardFixture(t, w, t.TempDir())
		withCIEnv(one, run.first)
		withCIEnv(two, run.first)
		require.NotEqual(t, one.o.Owner().Hash, two.o.Owner().Hash, name)
		a, _, _, _, _, _, err := one.o.branchIdentity()
		require.NoError(t, err)
		b, _, _, _, _, _, err := two.o.branchIdentity()
		require.NoError(t, err)
		require.NotEqual(t, a.OwnerHash, b.OwnerHash, name)
		require.Empty(t, a.Family, "%s: runs are put in no order, so none takes over from another", name)
	}
}

func TestReportChecks_AreRecordedUnderTheBranchAndNotTheEnvironment(t *testing.T) {
	branch := func(name string, vars map[string]string) string {
		o, err := New(Options{Root: t.TempDir(), Manifest: checksFixture(), Branch: name, Clock: clock.Real{}, Getenv: envMap(vars)})
		require.NoError(t, err)
		return o.beginChecks("c0ffee", "main").branch
	}
	jenkins := map[string]string{"JENKINS_URL": "https://ci.example/", "CHANGE_ID": "42", "CHANGE_BRANCH": "fix"}
	require.Equal(t, "add-coupons", branch("pr:42", gitlabMR()))
	require.Equal(t, "fix", branch("pr:42", jenkins))
	require.Equal(t, "pr:41", branch("pr:41", jenkins), "a name somebody gave is kept")
	require.Equal(t, "pr-42", branch("pr-42", jenkins), "and so is a branch that is called like a number")
}

func TestTrigger_IsAPullRequestOnTheOtherHostsToo(t *testing.T) {
	for want, all := range map[string][]map[string]string{
		"pull_request": {
			{"BITBUCKET_BUILD_NUMBER": "1", "BITBUCKET_PR_ID": "42"},
			{"TF_BUILD": "True", "SYSTEM_PULLREQUEST_PULLREQUESTID": "42"},
			{"JENKINS_URL": "https://ci.example/", "CHANGE_ID": "42"},
		},
		"ci":    {{"TF_BUILD": "True"}, {"BITBUCKET_BUILD_NUMBER": "1"}},
		"local": {{"AF_BASE_BRANCH": "main"}},
	} {
		for _, vars := range all {
			require.Equal(t, want, Trigger(envMap(vars)), "%v", vars)
		}
	}
}

func TestCacheReads_AreOffInAPullRequestOfEveryHost(t *testing.T) {
	// Without the marker CI, so that only the pull request can turn them off.
	mr := gitlabMR()
	delete(mr, "CI")
	require.False(t, cacheReadsEnabled(envMap(mr)))
	require.False(t, cacheReadsEnabled(envMap(map[string]string{codehost.BaseBranchEnv: "main"})),
		"a base somebody named is a pull request too")
}

func TestCheckEnv_NamesTheEnvironmentForThisCheckoutAlone(t *testing.T) {
	given := func(branch string, vars map[string]string) (string, []string) {
		root := t.TempDir()
		o, err := New(Options{Root: root, Manifest: checksFixture(), Branch: branch, Getenv: envMap(vars)})
		require.NoError(t, err)
		root, err = filepath.EvalSymlinks(root)
		require.NoError(t, err)
		return root, o.checkRunner().Env
	}
	name := codehost.Read(envMap(gitlabMR())).EnvironmentBranch(codehost.NoBranch)
	root, env := given(name, gitlabMR())
	require.Equal(t, []string{"AF_BRANCH=" + name, "AF_BRANCH_CHECKOUT=" + root}, env,
		"the name with the checkout it is for, and no base branch, which nothing ties to a checkout")

	github := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "pull_request", "GITHUB_REF": "refs/pull/7/merge",
		"GITHUB_BASE_REF": "develop", "GITHUB_HEAD_REF": "fix",
	}
	for what, c := range map[string]struct {
		branch string
		vars   map[string]string
	}{
		"GitHub Actions":                  {"default", github},
		"GitHub Actions with --branch":    {"other", github},
		"a workstation":                   {"default", nil},
		"a workstation with --branch":     {"add-coupons", nil},
		"a CI system with --branch":       {"other", gitlabMR()},
		"a base branch that somebody set": {"default", map[string]string{"AF_BASE_BRANCH": "main"}},
	} {
		_, env := given(c.branch, c.vars)
		require.Empty(t, env, what)
	}
}

func TestBaseReason_NamesTheSettingOfTheSystemThatRan(t *testing.T) {
	gitlab := baseReasonFor(codehost.Read(envMap(gitlabMR())), baseNotFoundReason)
	require.Contains(t, gitlab, "GIT_DEPTH")
	require.NotContains(t, gitlab, "fetch-depth")

	github := baseReasonFor(codehost.Read(envMap(map[string]string{"GITHUB_BASE_REF": "main"})), baseNotFoundReason)
	require.Equal(t, baseNotFoundReason, github)
}

// The rule that a pull request cannot take a name off the list of secrets by
// editing the manifest.
func TestBaseSecretNames_ProtectAMergeRequestToo(t *testing.T) {
	skipWithoutSh(t)
	marker := filepath.Join(t.TempDir(), "ran")
	o, err := New(Options{
		Root: t.TempDir(), Manifest: envCheckManifest(marker), Branch: "pr:42", Getenv: envMap(gitlabMR()),
	})
	require.NoError(t, err)

	names, blocked := o.baseSecretNames(t.Context(), nil)
	require.Empty(t, names)
	require.Contains(t, blocked, "GIT_DEPTH", "a base that is not in the checkout stops the check and says what to set")
	require.NoFileExists(t, marker)
}

func TestBaseSecretNames_AJobForABranchRunsItsChecksWithoutTheDefaultBranch(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "release"},
		{"-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "--allow-empty", "-m", "x"},
	} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	blocked := func(vars map[string]string) string {
		o, err := New(Options{Root: root, Manifest: checksFixture(), Branch: "release", Getenv: envMap(vars)})
		require.NoError(t, err)
		_, blocked := o.baseSecretNames(t.Context(), nil)
		return blocked
	}
	branch := map[string]string{
		"CI": "true", "GITLAB_CI": "true", "CI_PROJECT_PATH": "acme/shop", "CI_COMMIT_BRANCH": "release", "CI_DEFAULT_BRANCH": "main",
	}
	require.Empty(t, blocked(branch))
	require.Empty(t, blocked(changed(branch, "CI_OPEN_MERGE_REQUESTS", "acme/shop!42")), "the job is still for the branch")
	require.NotEmpty(t, blocked(gitlabMR()), "the control: a merge request needs its target")
	require.NotEmpty(t, blocked(map[string]string{"GITHUB_BASE_REF": "-main"}),
		"a base with a name that is not used is still a pull request")
}

func TestReportChecks_OnGitHubABranchKeepsItsName(t *testing.T) {
	o, err := New(Options{Root: t.TempDir(), Manifest: checksFixture(), Branch: "pr-42", Clock: clock.Real{}, Getenv: envMap(map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_REF": "refs/pull/42/merge", "GITHUB_HEAD_REF": "add-coupons",
	})})
	require.NoError(t, err)
	require.Equal(t, "pr-42", o.beginChecks("c0ffee", "main").branch)
}
