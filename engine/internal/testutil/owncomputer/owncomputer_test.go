package owncomputer_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/testutil/owncomputer"
)

// The names are asked of the engine, so a CI system that it learns to read and that is
// not hidden fails here.
func TestUse_HidesEverySystemTheEngineReads(t *testing.T) {
	names := map[string]bool{}
	asked := func(name string) string { names[name] = true; return "" }
	env.InCI(asked)
	env.Trigger(asked)
	require.Contains(t, names, "GITLAB_CI")
	// What is asked only after one of those has answered.
	for _, name := range []string{
		"CI_PIPELINE_SOURCE", "CI_PROJECT_PATH", "CI_COMMIT_REF_NAME", "CI_MERGE_REQUEST_TARGET_BRANCH_NAME",
		"BUILDKITE_SOURCE", "BUILDKITE_PULL_REQUEST", "BUILDKITE_PULL_REQUEST_BASE_BRANCH", "CIRCLE_PULL_REQUEST",
		"GITHUB_BASE_REF", "GITHUB_HEAD_REF", "GITHUB_REF", "GITHUB_SHA", "GITHUB_REPOSITORY",
		"GITHUB_OUTPUT", "GITHUB_STEP_SUMMARY", "GITHUB_ACTOR", "RUNNER_NAME",
	} {
		names[name] = true
	}
	for name := range names {
		t.Setenv(name, "of the job")
	}
	t.Setenv("AF_REQUIRE_RUNNER", "1")

	t.Run("a test", func(t *testing.T) {
		owncomputer.Use(t)
		for name := range names {
			_, there := os.LookupEnv(name)
			require.False(t, there, "%s still comes through", name)
		}
		require.False(t, env.InCI(os.Getenv))
		require.Equal(t, env.LocalTrigger, env.Trigger(os.Getenv))
		require.Equal(t, "1", os.Getenv("AF_REQUIRE_RUNNER"), "what is not about the job stays")
	})
	for name := range names {
		require.Equal(t, "of the job", os.Getenv(name), "%s is back for the next test", name)
	}
}

func TestUse_HidesThePullRequestOfAFork(t *testing.T) {
	event := filepath.Join(t.TempDir(), "event.json")
	require.NoError(t, os.WriteFile(event, []byte(`{"action": "opened", "repository": {"full_name": "acme/shop"},
		"pull_request": {"number": 7, "head": {"sha": "abc", "repo": {"full_name": "stranger/shop"}}}}`), 0o600))
	t.Setenv("GITHUB_EVENT_NAME", "pull_request")
	t.Setenv("GITHUB_EVENT_PATH", event)
	pr, err := ghevent.Read(os.Getenv)
	require.NoError(t, err)
	require.True(t, pr.FromFork(), "the control")

	owncomputer.Use(t)
	pr, err = ghevent.Read(os.Getenv)
	require.NoError(t, err)
	require.Nil(t, pr)
	if out, err := exec.Command("env").Output(); err == nil {
		require.NotContains(t, string(out), "GITHUB_", "a program that the test starts")
	}
}
