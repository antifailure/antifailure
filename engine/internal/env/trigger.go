package env

import (
	"context"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
)

// What started a run, in a word for whoever reads the history of its checks.
//
// Nothing is decided by it. Whether a run is a run of main, which is what every
// pull request is compared with, is read by the control plane from the token
// that GitHub signed for the job.

// LocalTrigger is a run that no CI system started.
const LocalTrigger = "local"

// Trigger names what started this run, in the CI system's own word: "push",
// "schedule", "pull_request". It is "ci" for a system that does not say, and
// LocalTrigger outside CI.
func Trigger(getenv func(string) string) string {
	switch {
	case getenv("GITHUB_ACTIONS") != "":
		return orCI(getenv("GITHUB_EVENT_NAME"))
	case getenv("GITLAB_CI") != "":
		switch source := getenv("CI_PIPELINE_SOURCE"); source {
		case "merge_request_event", "external_pull_request_event":
			return "pull_request"
		default:
			return orCI(source)
		}
	case getenv("BUILDKITE") != "":
		switch source := getenv("BUILDKITE_SOURCE"); {
		case getenv("BUILDKITE_MERGE_QUEUE_BASE_BRANCH") != "":
			return "merge_group"
		case buildkitePullRequest(getenv):
			return "pull_request"
		case source == "webhook":
			return "push"
		default:
			return orCI(source)
		}
	case getenv("CIRCLECI") != "":
		if circlePullRequest(getenv) {
			return "pull_request"
		}
		return "ci"
	case otherSystem(getenv) && codehost.Read(getenv).Number > 0:
		return "pull_request"
	case InCI(getenv):
		return "ci"
	}
	return LocalTrigger
}

// otherSystem is a CI system that has no word of its own for what started a run,
// or none that is read here.
func otherSystem(getenv func(string) string) bool {
	switch codehost.Read(getenv).System {
	case codehost.BitbucketPipelines, codehost.AzurePipelines, codehost.Jenkins:
		return true
	}
	return false
}

func orCI(name string) string {
	if name == "" {
		return "ci"
	}
	return name
}

func buildkitePullRequest(getenv func(string) string) bool {
	n := getenv("BUILDKITE_PULL_REQUEST")
	return n != "" && n != "false"
}

func circlePullRequest(getenv func(string) string) bool {
	return getenv("CIRCLE_PULL_REQUEST") != "" || getenv("CIRCLE_PR_NUMBER") != ""
}

// builtBranch is the name of the branch in a checkout that is on none. A CI
// system checks out a commit, and git then has no branch to name.
func builtBranch(getenv func(string) string) string {
	for _, name := range []string{
		"GITHUB_HEAD_REF", "CI_MERGE_REQUEST_SOURCE_BRANCH_NAME", "BUILDKITE_BRANCH", "CIRCLE_BRANCH",
	} {
		if branch := getenv(name); branch != "" {
			return branch
		}
	}
	if branch, ok := strings.CutPrefix(getenv("GITHUB_REF"), "refs/heads/"); ok {
		return branch
	}
	if branch := getenv("CI_COMMIT_BRANCH"); branch != "" {
		return branch
	}
	return codehost.Read(getenv).Head
}

// CheckedOut is the commit in the working tree. A step can have checked out
// something else than the commit the job was started for.
func CheckedOut(root string) string {
	out, err := projectgit.Output(context.Background(), root, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
