package main

// THE STEP THAT NAMES THE CONTROL PLANE IMAGE, RUN THE WAY A RUNNER RUNS IT.
//
// control-plane-image.yml works the image tag out once, in its `meta` job, and
// every later job pastes that tag into its own scripts with
// `${{ needs.meta.outputs.tag }}`. The runner substitutes an expression into a
// `run:` block as text, before bash reads the script, so whatever the tag holds
// is parsed as shell wherever it is pasted. Two of the tag's sources are typed
// by a person: the `tag` input of a manual run and the name of a pushed git tag,
// and a git tag may hold `$`, parentheses, quotes and backticks.
//
// The step reads the manual input through the environment, so it is data
// before anything checks it, and it holds every source, the manual input and
// a pushed tag alike, to the characters a registry accepts before the tag
// becomes the step's output.
//
// So these tests do what the runner does: paste each expression into the script
// and the environment as text, run the result under bash, and look at both what
// the step wrote and whether anything in the value ran.

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const imageWorkflow = ".github/workflows/control-plane-image.yml"

// A tag that is safe to paste into a script, an image reference and a build
// argument: what a registry accepts, which has no character a shell reads.
var pasteSafeTag = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var workflowExpression = regexp.MustCompile(`\$\{\{\s*([^}]*?)\s*\}\}`)

func imageTagStep(t *testing.T) actionStep {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", imageWorkflow))
	if err != nil {
		t.Fatalf("could not read the workflow: %v", err)
	}
	var parsed struct {
		Jobs map[string]struct {
			Outputs map[string]string `yaml:"outputs"`
			Steps   []actionStep      `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("could not parse the workflow: %v", err)
	}
	// Found by the output every other job reads rather than by a name, so
	// renaming the job or the step does not quietly turn these tests off.
	for _, job := range parsed.Jobs {
		source, ok := job.Outputs["tag"]
		if !ok {
			continue
		}
		for _, s := range job.Steps {
			if s.ID != "" && strings.Contains(source, "steps."+s.ID+".outputs.tag") {
				return s
			}
		}
	}
	t.Fatalf("no job in %s has a `tag` output written by one of its own steps, so nothing here "+
		"found the step that names the image", imageWorkflow)
	return actionStep{}
}

// paste is the runner's substitution: every expression replaced by its value,
// as text. An expression this file does not know is a failure rather than an
// empty string, because a new expression in the step is a new way in and a test
// that rendered it as nothing would pass without having looked at it.
func paste(t *testing.T, text string, values map[string]string) string {
	t.Helper()
	return workflowExpression.ReplaceAllStringFunc(text, func(m string) string {
		name := workflowExpression.FindStringSubmatch(m)[1]
		v, ok := values[name]
		if !ok {
			t.Fatalf("the step that names the image reads ${{ %s }}, which this test does not "+
				"know how to render. Say what a runner would put there", name)
		}
		return v
	})
}

type imageTagRun struct {
	exit    int
	tag     string
	wrote   bool
	log     string
	planted bool
}

// runImageTagStep runs the step for one event. canary is a path the hostile
// values try to create, so "did anything in the value run" is a file that
// exists or does not, rather than a reading of the log.
func runImageTagStep(t *testing.T, ref, requested, number string) imageTagRun {
	t.Helper()
	step := imageTagStep(t)
	dir := t.TempDir()
	canary := filepath.Join(dir, "ran")
	values := map[string]string{
		"inputs.tag":          strings.ReplaceAll(requested, "CANARY", canary),
		"github.event.number": number,
	}
	ref = strings.ReplaceAll(ref, "CANARY", canary)

	// The step asks git which commit it is building. A stand in, so the test
	// neither needs a repository in its working directory nor reads this one.
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	git := "#!/bin/sh\ncase \"$*\" in *--short*) echo 0123abc ;; *) echo 0123abc0123abc0123abc0123abc0123abc0123ab ;; esac\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(git), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "github-output")
	if err := os.WriteFile(out, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "-c", paste(t, step.Run, values))
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + bin + ":/usr/bin:/bin",
		"GITHUB_REF=" + ref,
		"GITHUB_OUTPUT=" + out,
	}
	for k, v := range step.Env {
		cmd.Env = append(cmd.Env, k+"="+paste(t, v, values))
	}
	log, err := cmd.CombinedOutput()
	run := imageTagRun{log: string(log)}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("could not run the step's script: %v\n%s", err, log)
		}
		run.exit = exit.ExitCode()
	}
	written, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	run.tag, run.wrote = actionOutput(string(written), "tag")
	if _, err := os.Stat(canary); err == nil {
		run.planted = true
	}
	return run
}

func TestTheImageTagStepNamesEveryOrdinaryBuild(t *testing.T) {
	for _, c := range []struct {
		name, ref, requested, number, want string
	}{
		{name: "a manual run that names a released tag", ref: "refs/heads/main", requested: "v0.1.1", want: "v0.1.1"},
		{name: "a pushed version tag", ref: "refs/tags/v1.8.1", want: "v1.8.1"},
		{name: "a pushed prerelease tag", ref: "refs/tags/v2.0.0-rc.1", want: "v2.0.0-rc.1"},
		{name: "a manual tag using every separator and both cases", ref: "refs/heads/main", requested: "V1.2_rc-3", want: "V1.2_rc-3"},
		// 128 characters, the most a registry takes in a tag.
		{name: "a pushed tag as long as a registry allows", ref: "refs/tags/v" + strings.Repeat("1", 127), want: "v" + strings.Repeat("1", 127)},
		{name: "a push to main", ref: "refs/heads/main", want: "main-0123abc"},
		{name: "a pull request", ref: "refs/pull/781/merge", number: "781", want: "pr-781"},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := runImageTagStep(t, c.ref, c.requested, c.number)
			if run.exit != 0 {
				t.Fatalf("the step exited %d for %s, so no image is built at all:\n%s", run.exit, c.name, run.log)
			}
			if run.tag != c.want {
				t.Errorf("the step named the image %q for %s, want %q:\n%s", run.tag, c.name, c.want, run.log)
			}
		})
	}
}

func TestTheImageTagStepRunsNothingATagHolds(t *testing.T) {
	for _, c := range []struct {
		name, ref, requested string
	}{
		{
			name: "a manual tag holding a command substitution",
			ref:  "refs/heads/main", requested: `v1$(touch CANARY)`,
		},
		{
			name: "a manual tag that closes the quote it is pasted into",
			ref:  "refs/heads/main", requested: `v1"; touch CANARY; echo "`,
		},
		{
			name: "a manual tag holding backticks",
			ref:  "refs/heads/main", requested: "v1`touch CANARY`",
		},
		{
			// Every character here is one git accepts in a tag name.
			name: "a pushed git tag holding a command substitution",
			ref:  `refs/tags/v1$(touch${IFS}CANARY)`,
		},
		{
			name: "a pushed git tag holding a quote and a semicolon",
			ref:  `refs/tags/v1";touch${IFS}CANARY;"`,
		},
		// Every case above ends in a character no registry accepts, so a check
		// that only looked at how a tag ENDS would refuse them too. These end
		// in ordinary characters and carry the command in the middle, which a
		// check anchored at one end only lets through.
		{
			name: "a manual tag with a command in the middle",
			ref:  "refs/heads/main", requested: `v1$(touch CANARY)rc1`,
		},
		{
			name: "a pushed git tag with a command in the middle",
			ref:  `refs/tags/v1$(touch${IFS}CANARY)rc1`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := runImageTagStep(t, c.ref, c.requested, "")
			if run.planted {
				t.Errorf("the step RAN what the tag held, for %s. A tag is a name, and this one "+
					"was read as a script:\n%s", c.name, run.log)
			}
			if run.exit == 0 {
				t.Errorf("the step exited 0 for %s, so the workflow goes on to build and publish "+
					"under a tag no registry accepts:\n%s", c.name, run.log)
			}
			// The output is what the later jobs paste into their own scripts,
			// so whatever the step writes there is a tag that is safe to paste.
			if run.wrote && !pasteSafeTag.MatchString(run.tag) {
				t.Errorf("the step wrote tag=%q for %s. Every later job pastes that into a script "+
					"with ${{ needs.meta.outputs.tag }}, where it is read as shell", run.tag, c.name)
			}
		})
	}
}

// A tag with nothing in it a shell would run, which no registry takes either.
// Before the check covered every source, a pushed tag like this reached both
// build legs and failed there, inside `docker build`, on a reference it could
// not parse. The step stops it first, says so in an annotation, and writes no
// output for a later job to read.
func TestTheImageTagStepRefusesATagNoRegistryAccepts(t *testing.T) {
	for _, c := range []struct {
		name, ref, requested string
	}{
		{name: "a manual tag that starts with a dash", ref: "refs/heads/main", requested: "-v1"},
		{name: "a manual tag that starts with a dot", ref: "refs/heads/main", requested: ".v1"},
		{name: "a manual tag holding a space", ref: "refs/heads/main", requested: "v1 rc"},
		{name: "a manual tag one character longer than a registry allows", ref: "refs/heads/main", requested: "v" + strings.Repeat("1", 128)},
		// git accepts a plus sign in a tag name, and a registry does not.
		{name: "a pushed tag carrying build metadata", ref: "refs/tags/v1.0.0+build.5"},
		{name: "a pushed tag one character longer than a registry allows", ref: "refs/tags/v" + strings.Repeat("1", 128)},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := runImageTagStep(t, c.ref, c.requested, "")
			if run.exit == 0 {
				t.Errorf("the step exited 0 for %s, so both editions are built under a tag the "+
					"registry refuses:\n%s", c.name, run.log)
			}
			if run.wrote {
				t.Errorf("the step wrote tag=%q for %s and then refused it. Nothing it refuses "+
					"should reach a later job", run.tag, c.name)
			}
			if !strings.Contains(run.log, "::error::") {
				t.Errorf("the step refused %s without an error annotation, so the run fails with "+
					"nothing on its summary saying why:\n%s", c.name, run.log)
			}
		})
	}
}

// Every merge has to end in an image, because publish.yml tags the image of the
// commit it releases. Two runs in one group can lose one of them: the older is
// cancelled, or it is replaced while it waits.
func TestNothingCancelsAnImageRunThatPublishes(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", imageWorkflow))
	if err != nil {
		t.Fatalf("could not read the workflow: %v", err)
	}
	var parsed struct {
		Concurrency struct {
			Group  string `yaml:"group"`
			Cancel string `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
	}
	if err := yaml.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("could not parse the workflow: %v", err)
	}
	// What a runner puts there for one run. The comparisons are worked out here
	// from the event, and an expression that is not in the list fails in paste.
	render := func(event, ref, runID string) (group, cancel string) {
		pull, own := "false", runID
		if event == "pull_request" {
			pull, own = "true", "newest"
		}
		values := map[string]string{
			"github.workflow": "control-plane-image",
			"github.ref":      ref,
			"github.event_name != 'pull_request' && github.run_id || 'newest'": own,
			"github.event_name == 'pull_request'":                              pull,
		}
		return paste(t, parsed.Concurrency.Group, values), paste(t, parsed.Concurrency.Cancel, values)
	}
	for _, c := range []struct{ name, event, ref string }{
		{"a merge to main", "push", "refs/heads/main"},
		{"a pushed version tag", "push", "refs/tags/v1.8.1"},
		{"a manual run", "workflow_dispatch", "refs/heads/main"},
	} {
		first, cancel := render(c.event, c.ref, "1")
		second, _ := render(c.event, c.ref, "2")
		if first == second {
			t.Errorf("two runs for %s share the group %q, so the older one can end without an image", c.name, first)
		}
		if cancel != "false" {
			t.Errorf("a run for %s can be cancelled: cancel-in-progress is %q", c.name, cancel)
		}
	}
	first, cancel := render("pull_request", "refs/pull/7/merge", "1")
	second, _ := render("pull_request", "refs/pull/7/merge", "2")
	if first != second || cancel != "true" {
		t.Errorf("a newer push to a pull request no longer cancels the run before it: groups %q and %q, cancel %q",
			first, second, cancel)
	}
}
