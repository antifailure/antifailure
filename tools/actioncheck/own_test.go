package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// dispatched runs the step of our own workflow that does what the console asked
// for, with a stand-in for af, and returns the calls af got.
func dispatched(t *testing.T, env ...string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", ownFile))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	script := ""
	for _, s := range w.Jobs["dispatched"].Steps {
		if s.Name == "Run what the console asked for" {
			script = s.Run
		}
	}
	if script == "" {
		t.Fatalf("%s has no step that runs what the console asked for, so nothing was tested", ownFile)
	}

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/sh\necho \"$*\" >> calls\n"
	if err := os.WriteFile(filepath.Join(dir, "bin", "af"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", script)
	cmd.Dir = dir
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"), "AF_WORKFLOWS=", "AF_DURATION=", "AF_SCALE=",
		"AF_SEED=", "AF_CONCURRENCY=", "AF_RUN_ID=",
	}, env...)
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the step failed: %v\n%s", err, log)
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(calls)), "\n")
}

// The machine of a dispatch is new. A run that a person starts needs an
// environment first, and a run of the timer starts its own.
func TestOurOwnWorkflowStartsAnEnvironmentOnce(t *testing.T) {
	for _, c := range []struct {
		name, command, runID string
		up                   bool
	}{
		{"agents, from the button", "agents", "", true},
		{"load, from the button", "load", "", true},
		{"agents, for a saved run", "agents", "7f0c1b9e", true},
		{"agents, from the timer", "agents", "scheduled-7f0c1b9e", false},
		{"load, from the timer", "load", "scheduled-7f0c1b9e", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := dispatched(t, "AF_COMMAND="+c.command, "AF_RUN_ID="+c.runID)
			if c.up {
				if calls[0] != "-C . up" {
					t.Fatalf("nothing started an environment before the work: %q", calls)
				}
				calls = calls[1:]
			}
			if len(calls) != 1 || !strings.HasPrefix(calls[0], "-C . workload run --kind "+c.command+" ") {
				t.Fatalf("want one workload run and nothing else, got %q", calls)
			}
			if !strings.Contains(calls[0], " --teardown ") {
				t.Fatalf("the environment is left behind: %q", calls[0])
			}
			if !strings.Contains(calls[0], "--run-id "+c.runID+" ") {
				t.Fatalf("the run is not named: %q", calls[0])
			}
		})
	}
}

func TestOurOwnWorkflowOnlyStartsWhenAskedTo(t *testing.T) {
	if calls := dispatched(t, "AF_COMMAND=up"); len(calls) != 1 || calls[0] != "-C . up" {
		t.Fatalf("got %q", calls)
	}
}
