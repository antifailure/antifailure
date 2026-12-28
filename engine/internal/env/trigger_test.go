package env

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestTrigger_IsTheSystemsOwnWord(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	gh := func(event, ref string) map[string]string {
		return map[string]string{"CI": "true", "GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": event, "GITHUB_REF": ref, "GITHUB_SHA": sha}
	}
	gl := func(source, branch string) map[string]string {
		return map[string]string{"CI": "true", "GITLAB_CI": "true", "CI_PIPELINE_SOURCE": source, "CI_COMMIT_BRANCH": branch, "CI_COMMIT_SHA": sha}
	}
	bk := func(source, pr string) map[string]string {
		return map[string]string{"CI": "true", "BUILDKITE": "true", "BUILDKITE_SOURCE": source, "BUILDKITE_PULL_REQUEST": pr, "BUILDKITE_BRANCH": "main", "BUILDKITE_COMMIT": sha}
	}
	with := func(env map[string]string, k, v string) map[string]string { env[k] = v; return env }
	circle := map[string]string{"CI": "true", "CIRCLECI": "true", "CIRCLE_BRANCH": "main", "CIRCLE_SHA1": sha}
	for name, c := range map[string]struct {
		env     map[string]string
		trigger string
	}{
		"a laptop":                       {nil, "local"},
		"a laptop that exports CI=false": {map[string]string{"CI": "false"}, "local"},
		"github push":                    {gh("push", "refs/heads/main"), "push"},
		"github schedule":                {gh("schedule", "refs/heads/main"), "schedule"},
		"github by hand":                 {gh("workflow_dispatch", "refs/heads/main"), "workflow_dispatch"},
		"github by hand on another":      {gh("workflow_dispatch", "refs/heads/other"), "workflow_dispatch"},
		"github pull request":            {gh("pull_request", "refs/pull/5/merge"), "pull_request"},
		"github pull_request_target":     {gh("pull_request_target", "refs/heads/main"), "pull_request_target"},
		"github comment":                 {gh("issue_comment", "refs/heads/main"), "issue_comment"},
		"github merge queue":             {gh("merge_group", "refs/heads/gh-readonly-queue/main/pr-5-0123"), "merge_group"},
		"github tag":                     {gh("push", "refs/tags/main"), "push"},
		"github without a commit":        {with(gh("push", "refs/heads/main"), "GITHUB_SHA", ""), "push"},
		"gitlab push":                    {gl("push", "main"), "push"},
		"gitlab schedule":                {gl("schedule", "main"), "schedule"},
		"gitlab by hand":                 {gl("web", "main"), "web"},
		"gitlab merge request":           {gl("merge_request_event", ""), "pull_request"},
		"gitlab outside pull request":    {gl("external_pull_request_event", "main"), "pull_request"},
		"gitlab tag":                     {gl("push", ""), "push"},
		"buildkite push":                 {bk("webhook", "false"), "push"},
		"buildkite schedule":             {bk("schedule", "false"), "schedule"},
		"buildkite by hand":              {bk("ui", "false"), "ui"},
		"buildkite pull request":         {bk("webhook", "12"), "pull_request"},
		"buildkite merge queue":          {with(bk("webhook", "false"), "BUILDKITE_MERGE_QUEUE_BASE_BRANCH", "main"), "merge_group"},
		"buildkite tag":                  {with(bk("webhook", "false"), "BUILDKITE_TAG", "main"), "push"},
		"circleci":                       {circle, "ci"},
		"circleci pull request": {map[string]string{"CIRCLECI": "true", "CIRCLE_BRANCH": "main", "CIRCLE_SHA1": sha,
			"CIRCLE_PULL_REQUEST": "https://example.test/5"}, "pull_request"},
		"circleci pull request of a fork": {map[string]string{"CIRCLECI": "true", "CIRCLE_BRANCH": "main", "CIRCLE_SHA1": sha,
			"CIRCLE_PR_NUMBER": "5"}, "pull_request"},
		"circleci tag":       {map[string]string{"CIRCLECI": "true", "CIRCLE_BRANCH": "main", "CIRCLE_SHA1": sha, "CIRCLE_TAG": "v1"}, "ci"},
		"a system like none": {map[string]string{"JENKINS_URL": "https://ci.example.test"}, "ci"},
	} {
		getenv := func(k string) string { return c.env[k] }
		require.Equal(t, c.trigger, Trigger(getenv), name)
	}
}

func TestBuiltBranch_NamesTheBranchOfACheckoutThatIsOnNone(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"a laptop":             {nil, ""},
		"github pull request":  {map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_HEAD_REF": "fix", "GITHUB_REF": "refs/pull/5/merge"}, "fix"},
		"github push":          {map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_EVENT_NAME": "push", "GITHUB_REF": "refs/heads/a/b"}, "a/b"},
		"gitlab branch":        {map[string]string{"GITLAB_CI": "true", "CI_PIPELINE_SOURCE": "push", "CI_COMMIT_BRANCH": "main"}, "main"},
		"gitlab merge request": {map[string]string{"GITLAB_CI": "true", "CI_PIPELINE_SOURCE": "merge_request_event", "CI_MERGE_REQUEST_SOURCE_BRANCH_NAME": "fix"}, "fix"},
		"buildkite":            {map[string]string{"BUILDKITE": "true", "BUILDKITE_BRANCH": "fix"}, "fix"},
		"circleci":             {map[string]string{"CIRCLECI": "true", "CIRCLE_BRANCH": "fix"}, "fix"},
	} {
		require.Equal(t, c.want, builtBranch(func(k string) string { return c.env[k] }), name)
	}
}

func TestReportChecksStarted_SaysWhatStartedTheRunAndWhatWasCheckedOut(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "x")
	head := CheckedOut(root)
	require.Len(t, head, 40)
	fields := func(branch string, env map[string]string) map[string]any {
		o := &Orchestrator{opts: Options{Root: root, Branch: branch, Repository: "a/b", Clock: clock.Real{},
			Manifest: &schema.Manifest{}, Getenv: func(k string) string { return env[k] }}}
		run := o.beginChecks("c0ffee", "main")
		got := map[string]any{}
		for _, f := range o.checkRunFields(run) {
			require.NotContains(t, got, f.Key, "one field, said twice")
			got[f.Key] = f.Value
		}
		return got
	}
	got := fields("main", nil)
	require.Equal(t, []any{"local", "main", head}, []any{got["trigger"], got["branch"], got["checked_out"]})

	gitlab := map[string]string{"GITLAB_CI": "true", "CI_PIPELINE_SOURCE": "push", "CI_COMMIT_BRANCH": "main", "CI_COMMIT_SHA": head}
	got = fields("default", gitlab)
	require.Equal(t, []any{"push", "main"}, []any{got["trigger"], got["branch"]})
	got = fields("chosen", gitlab)
	require.Equal(t, "chosen", got["branch"], "a branch somebody named is kept")
}

func TestRunFields_SayWhichCommitWasCheckedOutOnEveryEvent(t *testing.T) {
	root := t.TempDir()
	fields := func() map[string]any {
		o := &Orchestrator{opts: Options{Root: root, Branch: "main", Repository: "a/b", Clock: clock.Real{}, Manifest: &schema.Manifest{}}}
		got := map[string]any{}
		for _, f := range o.runFields("run_1", "workflows") {
			got[f.Key] = f.Value
		}
		return got
	}
	require.NotContains(t, fields(), "checked_out", "a folder that is no checkout has no commit to name")
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "x"}} {
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	require.Equal(t, CheckedOut(root), fields()["checked_out"])
	require.Len(t, fields()["checked_out"], 40)
}
