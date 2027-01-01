// Package owncomputer lets a test run af as on somebody's own computer, also when a
// CI job runs the test. Only tests import it.
package owncomputer

import (
	"os"
	"strings"
	"testing"
)

// prefixes begin the names of the variables in which a CI system tells a job about
// itself. A name that is no prefix of another one stands here whole.
var prefixes = []string{
	"GITHUB_", "RUNNER_", "CI_", "GITLAB_", "BUILDKITE", "CIRCLE", "TF_BUILD", "JENKINS_",
	"TEAMCITY_", "BITBUCKET_", "APPVEYOR", "DRONE", "CODEBUILD_",
	// What somebody tells af where it cannot read the system, and what af tells the checks
	// it runs. The second one is also the beginning of AF_BRANCH_CHECKOUT.
	"AF_BASE_BRANCH", "AF_BRANCH",
}

// Use hides what the CI job says about itself, from this process and from every
// program it starts, until the test ends. The small repository of such a test has
// nothing to do with that job. With the job's variables af takes it for the pull
// request of the job, and refuses it when that one comes from a fork.
//
// It changes the environment of the process, because parts of the engine read that
// one and not the Getenv they were given. So it cannot be used in a parallel test.
// A test that is about CI sets its own variables after this.
func Use(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !fromTheJob(name) {
			continue
		}
		// Setenv puts the value back when the test ends, and cannot remove one.
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func fromTheJob(name string) bool {
	if name == "CI" {
		return true
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
