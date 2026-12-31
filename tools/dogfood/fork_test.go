package main

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// A project of ours that names no policy refuses every pull request from a fork,
// because the default waits for a label and ci.yml does not start on one. Its job was
// then red whatever the pull request changed.
func TestOurOwnSuitesTreatAForkAsTheRootDoes(t *testing.T) {
	policy := func(path string) string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			GitHub struct {
				ForkPolicy string `yaml:"fork_policy"`
			} `yaml:"github"`
		}
		if err := yaml.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return m.GitHub.ForkPolicy
	}
	root := policy(filepath.Join("..", "..", "antifailure.yaml"))
	if root == "" {
		t.Fatal("the manifest at the root names no fork_policy, so there is nothing to compare with")
	}
	found, err := filepath.Glob(filepath.Join("*", "antifailure.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) < 2 {
		t.Fatalf("found %v, and the engine's tests and our own suites have a manifest each", found)
	}
	for _, path := range found {
		if got := policy(path); got != root {
			t.Errorf("%s says fork_policy %q and the root says %q", path, got, root)
		}
	}
}
