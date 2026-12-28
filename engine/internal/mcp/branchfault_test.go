package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// namesNoBranch are the tools that go on, and why.
var namesNoBranch = map[string]string{
	"describe_model_key":     "asks the model provider",
	"verify_model_key":       "asks the model provider",
	"inspect_agent_incident": "reads an incident from the control plane",
	"replay_agent_incident":  "has environments of its own, which it names itself",
	"recover_agent_replay":   "has environments of its own, which it names itself",
}

// The server is in no repository and GIT_DIR names one. It starts and answers,
// and each tool that would use the environment of a branch says why it does not.
func TestGitDir_TheServerAnswersAndNoToolUsesAnEnvironment(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, shopManifest+gateProbes)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.git")
	plantedrepo.Git(t, root, "init", "-q", "--bare", elsewhere)
	said := func(s *session, name string) string {
		args := asksTheGate[name]
		if args == nil {
			args = map[string]any{}
		}
		doc, _ := s.call(name, args)
		if id := doc["run_id"]; id != nil && doc["status"] == string(StatusQueued) {
			doc = poll(t, s, id)
			require.NotEqual(t, string(VerdictPass), doc["verdict"], name)
		}
		body, err := json.Marshal(doc)
		require.NoError(t, err)
		return string(body)
	}

	t.Setenv("GIT_DIR", elsewhere)
	s := connect(t, "tester", Config{WorkDir: root, AllTools: true,
		CheckChange: func(context.Context, CheckOptions) (report.Run, error) {
			t.Error("the check was started")
			return report.Run{}, nil
		}})
	require.NotEmpty(t, s.list())
	for _, name := range append(namesIn(asksTheGate), "check_change") {
		answer := said(s, name)
		if _, goesOn := namesNoBranch[name]; goesOn {
			assert.NotContains(t, answer, "GIT_DIR", name)
			continue
		}
		assert.Contains(t, answer, "Work in a checkout that has its own .git", name)
		assert.Contains(t, answer, "af then calls every branch of this project default, and they share one app copy", name)
		assert.NotContains(t, answer, "--branch", "%s has no such flag", name)
		assert.NotContains(t, answer, root, name)
		assert.NotContains(t, answer, `"branch":"default"`, name)
	}
	// In place of the causes that a tool lists for its own failures, in an answer
	// and in a stored run.
	for _, name := range []string{"inspect_environments", "start_environment"} {
		require.Contains(t, said(s, name), "This call was refused before it started or removed anything", name)
	}
	doc, _ := s.call("teardown_environment", map[string]any{"branch": "main"})
	require.Contains(t, doc["detail"], "has its own .git", "it does not say that default is open")
	doc, _ = s.call("teardown_environment", map[string]any{"branch": "default"})
	require.Contains(t, doc["detail"], "has its own .git", "and no run is started for default")

	t.Setenv("GIT_DIR", "")
	require.Contains(t, said(s, "describe_environment"), `"default"`, "without GIT_DIR it is default, as before")
}

// The answer gives the reason that is true, and only that one's way out.
func TestBranchNotKnown_AToolNamesTheReason(t *testing.T) {
	root := t.TempDir()
	writeManifest(t, root, shopManifest)
	plantedrepo.Git(t, root, "init", "-q", "-b", "main")
	plantedrepo.Git(t, root, "add", "-A")
	plantedrepo.Git(t, root, "commit", "-qm", "first")
	plantedrepo.Git(t, root, "config", "core.bare", "true")
	s := connect(t, "tester", Config{WorkDir: root, AllTools: true})
	for name, args := range map[string]map[string]any{
		"describe_environment": {}, "inspect_environments": {}, "read_service_logs": {}, "teardown_environment": {"branch": "main"},
	} {
		doc, _ := s.call(name, args)
		body, err := json.Marshal(doc)
		require.NoError(t, err)
		require.Contains(t, string(body), "Set core.bare to false.", name)
		for _, wrong := range []string{"GIT_DIR", "--branch", root} {
			require.NotContains(t, string(body), wrong, name)
		}
	}
}
