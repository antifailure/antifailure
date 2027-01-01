package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type callingJob struct {
	Name  string         `yaml:"name"`
	Needs yaml.Node      `yaml:"needs"`
	If    string         `yaml:"if"`
	Uses  string         `yaml:"uses"`
	Steps []workflowStep `yaml:"steps"`
}

func (j callingJob) waitsFor(t *testing.T) []string {
	t.Helper()
	if j.Needs.Kind == yaml.ScalarNode {
		return []string{j.Needs.Value}
	}
	var out []string
	if err := j.Needs.Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func jobsOf(t *testing.T, file string) map[string]callingJob {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", file))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]callingJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &workflow); err != nil {
		t.Fatal(err)
	}
	return workflow.Jobs
}

// The suites are the longest job, and a commit that is red anyway must not start
// them. A job that blocks a change and is not waited for here could be red already.
// Only dogfood is left out, because waiting for it costs more than it saves.
func TestOurOwnSuitesStartAfterTheOtherBlockingJobs(t *testing.T) {
	jobs := jobsOf(t, "ci.yml")
	suites, main, lane := jobs["own-suites"], jobs["own-suites-on-main"], jobs["blocking-lane"]
	waits, judges := suites.waitsFor(t), lane.waitsFor(t)
	for _, name := range judges {
		want := name != "own-suites" && name != "own-suites-on-main" && name != "dogfood"
		if slices.Contains(waits, name) != want {
			t.Errorf("own-suites waits for %s: %t, want %t", name, !want, want)
		}
	}
	for _, name := range []string{"own-suites", "own-suites-on-main"} {
		if !slices.Contains(judges, name) {
			t.Errorf("blocking lane does not read %s, so a run that never started it is green", name)
		}
	}
	for _, want := range []string{
		"!cancelled()", "github.event_name == 'pull_request'", "!github.event.pull_request.draft",
		"!contains(needs.*.result, 'failure')", "!contains(needs.*.result, 'cancelled')", "!contains(needs.*.result, 'skipped')",
	} {
		if !strings.Contains(suites.If, want) {
			t.Errorf("own-suites starts without asking for %s: %s", want, suites.If)
		}
	}
	if strings.Contains(suites.If, "||") {
		t.Errorf("one of the conditions of own-suites is enough by itself: %s", suites.If)
	}
	if main.If != "github.event_name == 'push'" || !slices.Equal(main.waitsFor(t), []string{"machine"}) {
		t.Errorf("on main the suites do not start at once: %s, after %v", main.If, main.waitsFor(t))
	}
	for _, j := range []callingJob{suites, main} {
		if j.Uses != "./.github/workflows/dogfood-suites.yml" || j.Name != "dogfood" {
			t.Errorf("the check has one name on a pull request and another on main: %s, %s", j.Name, j.Uses)
		}
	}
}

// GitHub counts a skipped check as passed, so nothing in this file may be skipped.
func TestTheSuitesAreTheOnlyJobOfTheirFile(t *testing.T) {
	jobs := jobsOf(t, "dogfood-suites.yml")
	if job := jobs["suites"]; len(jobs) != 1 || job.If != "" || job.Name != "dogfood, our own test suites" {
		t.Errorf("%d jobs, the suites are called %q and run if %q", len(jobs), job.Name, job.If)
	}
	if job := jobsOf(t, "dogfood-proof.yml")["planted-in-a-suite"]; job.Uses != "./.github/workflows/dogfood-suites.yml" {
		t.Errorf("the bugs planted for the suites run in %s", job.Uses)
	}
}

// A job that did not start is no pass, except the one that belongs to the other event.
func TestTheBlockingLaneReadsWhatOurOwnSuitesDid(t *testing.T) {
	steps := jobsOf(t, "ci.yml")["blocking-lane"].Steps
	if len(steps) != 1 {
		t.Fatalf("the lane has %d steps and this test runs one", len(steps))
	}
	for _, c := range []struct {
		event, dogfood, suites, main string
		green                        bool
	}{
		{"pull_request", "success", "success", "skipped", true},
		{"pull_request", "success", "skipped", "skipped", false},
		{"pull_request", "success", "cancelled", "skipped", false},
		{"pull_request", "success", "failure", "skipped", false},
		{"pull_request", "failure", "skipped", "skipped", false},
		{"pull_request", "success", "success", "failure", false},
		{"push", "success", "skipped", "success", true},
		{"push", "success", "skipped", "skipped", false},
		{"push", "success", "skipped", "failure", false},
		{"push", "success", "skipped", "cancelled", false},
		{"push", "success", "failure", "success", false},
		{"push", "skipped", "skipped", "success", false},
	} {
		needs, err := json.Marshal(map[string]map[string]string{
			"dogfood": {"result": c.dogfood}, "own-suites": {"result": c.suites}, "own-suites-on-main": {"result": c.main},
		})
		if err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr, _ := runScript(t, steps[0].Run, map[string]string{"EVENT": c.event, "NEEDS": string(needs)})
		if (code == 0) != c.green {
			t.Errorf("%+v: exit %d\n%s%s", c, code, stdout, stderr)
		}
	}
}
