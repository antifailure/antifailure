package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// GitHub counts a required check that was skipped as passed, and it skips a job
// when a job it needs failed. So a required check that waits for `machine`, the
// job that picks where the others run, would pass without running on the day
// `machine` breaks. "no credentials in the tree" would be green with nobody
// having looked.
func TestNoRequiredCheckCanBeSkipped(t *testing.T) {
	required := requiredChecks(t)
	files, _ := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	found := map[string]bool{}
	for _, file := range files {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		problems, seen := skippable(t, body, required)
		for _, problem := range problems {
			t.Errorf("%s: %s", filepath.Base(file), problem)
		}
		for _, name := range seen {
			found[name] = true
		}
	}
	for _, name := range required {
		if !found[name] {
			t.Errorf("no workflow has a job named %q, so nothing was checked for it", name)
		}
	}
}

func TestARequiredCheckThatCouldBeSkippedIsReported(t *testing.T) {
	const adds = `
    steps:
      - run: echo "$NEEDS" | jq -e 'to_entries | all(.value.result == "success")'
        env: { NEEDS: '${{ toJSON(needs) }}' }`
	const small = `
    steps: [{ run: ./look }]`
	cases := []struct {
		name, job, want string
	}{
		{"waits and always runs", `
    needs: machine
    if: ${{ !cancelled() }}
    runs-on: ${{ needs.machine.outputs.light || 'ubuntu-latest' }}` + small, ""},
		{"waits for nobody", `
    runs-on: ubuntu-latest` + small, ""},
		{"adds up results", `
    needs: [machine, part]
    if: always()
    runs-on: ${{ needs.machine.outputs.light || 'ubuntu-latest' }}` + adds, ""},
		{"the if was taken out", `
    needs: machine
    runs-on: ${{ needs.machine.outputs.light || 'ubuntu-latest' }}` + small, "would be skipped"},
		{"an if that can be false", `
    runs-on: ubuntu-latest
    if: github.event_name == 'push'` + small, "would be skipped"},
		{"an if that can be false beside a good one", `
    needs: machine
    if: ${{ !cancelled() && needs.machine.result == 'success' }}
    runs-on: ubuntu-latest` + small, "would be skipped"},
		{"no machine to go to", `
    needs: machine
    if: ${{ !cancelled() }}
    runs-on: ${{ needs.machine.outputs.light }}` + small, "nowhere to run"},
		{"adds up results and does not read them", `
    needs: [machine, part]
    if: always()
    runs-on: ubuntu-latest` + small, "does not fail"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, seen := skippable(t, []byte("jobs:\n  it:\n    name: engine"+c.job+"\n  other:\n    needs: machine\n    runs-on: x\n"), []string{"engine"})
			if len(seen) != 1 {
				t.Fatalf("the required job was not found: %v", seen)
			}
			if c.want == "" && len(got) != 0 || c.want != "" && (len(got) != 1 || !strings.Contains(got[0], c.want)) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// skippable names what lets a required check in this workflow pass without
// having run, and the required checks it found.
func skippable(t *testing.T, body []byte, required []string) (problems, seen []string) {
	t.Helper()
	var parsed struct {
		Jobs map[string]struct {
			Name   string    `yaml:"name"`
			Needs  yaml.Node `yaml:"needs"`
			If     string    `yaml:"if"`
			RunsOn yaml.Node `yaml:"runs-on"`
			Steps  []struct {
				Run string            `yaml:"run"`
				Env map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("not valid YAML: %v", err)
	}
	for id, job := range parsed.Jobs {
		name := job.Name
		if name == "" {
			name = id
		}
		if !slices.Contains(required, name) {
			continue
		}
		seen = append(seen, name)

		var needs []string
		switch job.Needs.Kind {
		case yaml.ScalarNode:
			needs = []string{job.Needs.Value}
		case yaml.SequenceNode:
			for _, n := range job.Needs.Content {
				needs = append(needs, n.Value)
			}
		}
		condition := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(job.If), "${{"), "}}"))
		if (len(needs) > 0 || condition != "") && condition != "always()" && condition != "!cancelled()" {
			problems = append(problems, fmt.Sprintf("%q would be skipped when a job it needs fails or its `if` is false, and GitHub "+
				"counts a skipped required check as passed. Give it `if: ${{ !cancelled() }}`, or `if: always()` when it adds up results", name))
		}
		where := job.RunsOn.Value
		if strings.Contains(where, "needs.") && !strings.HasSuffix(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(where), "}}")), "|| 'ubuntu-latest'") {
			problems = append(problems, fmt.Sprintf("%q has nowhere to run when the job that picks its machine gave no answer. End its runs-on with || 'ubuntu-latest'", name))
		}
		// A job that needs more than the choice of a machine adds up results, and
		// it runs after a failed part, so it has to say no itself.
		if slices.ContainsFunc(needs, func(n string) bool { return n != "machine" }) {
			reads := false
			for _, step := range job.Steps {
				if strings.Contains(step.Run, `all(.value.result == "success")`) && strings.Contains(step.Env["NEEDS"], "toJSON(needs)") {
					reads = true
				}
			}
			if !reads {
				problems = append(problems, fmt.Sprintf("%q runs after a failed or cancelled part and does not fail because of it", name))
			}
		}
	}
	sort.Strings(problems)
	return problems, seen
}

// requiredChecks is the list `just merge` holds a pull request to, read from
// tools/prmerge, which refuses to merge when it differs from branch protection.
func requiredChecks(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "prmerge", "main.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || spec.Names[0].Name != "required" || len(spec.Values) != 1 {
			return true
		}
		list, ok := spec.Values[0].(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, item := range list.Elts {
			if lit, ok := item.(*ast.BasicLit); ok {
				if name, err := strconv.Unquote(lit.Value); err == nil {
					names = append(names, name)
				}
			}
		}
		return false
	})
	if len(names) < 11 {
		t.Fatalf("read %d required checks from tools/prmerge, so this is looking in the wrong place", len(names))
	}
	return names
}
