package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type workflowFile struct {
	On   yaml.Node              `yaml:"on"`
	Jobs map[string]workflowJob `yaml:"jobs"`
}

type workflowJob struct {
	Name     string `yaml:"name"`
	Uses     string `yaml:"uses"`
	Strategy struct {
		Matrix yaml.Node `yaml:"matrix"`
	} `yaml:"strategy"`
}

var (
	matrixValue = regexp.MustCompile(`\$\{\{\s*matrix\.([\w-]+)\s*\}\}`)
	expression  = regexp.MustCompile(`\$\{\{.*?\}\}`)
)

func readWorkflow(t *testing.T, dir, file string) workflowFile {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		t.Fatal(err)
	}
	var w workflowFile
	if err := yaml.Unmarshal(body, &w); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return w
}

// startsOnAPullRequest reads `on`, which is a word, a list or a mapping.
func (w workflowFile) startsOnAPullRequest() bool {
	for i, n := range append([]*yaml.Node{&w.On}, w.On.Content...) {
		key := w.On.Kind != yaml.MappingNode || i%2 == 1
		if key && (n.Value == "pull_request" || n.Value == "pull_request_target") {
			return true
		}
	}
	return false
}

// names are the names a job can report under, before those of a file it calls. A value
// of the matrix that the file lists is filled in, and any other expression stays.
func (j workflowJob) names(key string) []string {
	if j.Name == "" {
		return []string{key}
	}
	names := []string{j.Name}
	for {
		m := matrixValue.FindStringSubmatch(names[0])
		var values []string
		if m == nil || j.Strategy.Matrix.Kind != yaml.MappingNode {
			return names
		}
		var matrix map[string]yaml.Node
		if j.Strategy.Matrix.Decode(&matrix) != nil {
			return names
		}
		if list := matrix[m[1]]; list.Decode(&values) != nil || len(values) == 0 {
			return names
		}
		var filled []string
		for _, n := range names {
			for _, v := range values {
				filled = append(filled, strings.ReplaceAll(n, m[0], v))
			}
		}
		names = filled
	}
}

// reports is every check that a file can report, with the job it comes from. A job that
// calls another file reports the jobs in there, and its own name when it is skipped. An
// `if` is not looked at, because a skipped job reports too.
func reports(t *testing.T, dir, file, before string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for key, job := range readWorkflow(t, dir, file).Jobs {
		for _, name := range job.names(key) {
			from := file + ": " + key
			out[before+name] = append(out[before+name], from)
			if called, ok := strings.CutPrefix(job.Uses, "./.github/workflows/"); ok {
				for inner, jobs := range reports(t, dir, called, before+name+" / ") {
					for _, j := range jobs {
						out[inner] = append(out[inner], from+" > "+j)
					}
				}
			}
		}
	}
	return out
}

// sources is every job that can report under a name on a pull request.
func sources(t *testing.T, dir, name string) []string {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if ext := filepath.Ext(f.Name()); ext != ".yml" && ext != ".yaml" {
			continue
		}
		if !readWorkflow(t, dir, f.Name()).startsOnAPullRequest() {
			continue
		}
		for reported, jobs := range reports(t, dir, f.Name(), "") {
			// What an expression turns into is not known here, so it can be anything.
			parts := expression.Split(reported, -1)
			for i := range parts {
				parts[i] = regexp.QuoteMeta(parts[i])
			}
			if regexp.MustCompile("^" + strings.Join(parts, ".*") + "$").MatchString(name) {
				out = append(out, jobs...)
			}
		}
	}
	return out
}

// GitHub counts a skipped check as passed. With two jobs under the name of a required
// check, the one that was skipped could answer for the one that failed.
func TestEveryRequiredNameComesFromOneJob(t *testing.T) {
	dir := filepath.Join("..", "..", ".github", "workflows")
	for _, name := range required {
		if from := sources(t, dir, name); len(from) != 1 {
			t.Errorf("%q can come from %d jobs and must come from one: %v", name, len(from), from)
		}
	}
}

// The cases in which a second source is easy to miss.
// A name that is one expression counts twice: it can be this name, called or skipped.
func TestSourcesFindsASecondJobUnderAName(t *testing.T) {
	const start = "on:\n  pull_request:\njobs:\n"
	called := "on:\n  workflow_call:\njobs:\n  a:\n    name: real\n    if: inputs.a\n"
	for i, c := range []struct {
		ci, other string
		want      int
	}{
		{start + "  x:\n    name: up\n    uses: ./.github/workflows/called.yml\n", "", 1},
		{start + "  x:\n    name: up\n    uses: ./.github/workflows/called.yml\n  y:\n    name: up\n    uses: ./.github/workflows/called.yml\n", "", 2},
		{start + "  x:\n    name: up\n    uses: ./.github/workflows/called.yml\n", start + "  y:\n    name: up / real\n", 2},
		{start + "  x:\n    name: up\n    uses: ./.github/workflows/called.yml\n", "on: [push, pull_request]\njobs:\n  y:\n    name: up / real\n", 2},
		{start + "  x:\n    name: up\n    uses: ./.github/workflows/called.yml\n", "on: pull_request\njobs:\n  y:\n    name: up / real\n", 2},
		{start + "  x:\n    name: up\n    uses: ./.github/workflows/called.yml\n", "on:\n  push:\n    branches: [pull_request]\njobs:\n  y:\n    name: up / real\n", 1},
		{start + "  x:\n    name: ${{ inputs.a && 'up' || 'down' }}\n    uses: ./.github/workflows/called.yml\n", "", 2},
		{start + "  x:\n    name: ${{ matrix.p }}\n    strategy:\n      matrix:\n        p: [up, down]\n    uses: ./.github/workflows/called.yml\n", "", 1},
		{start + "  x:\n    name: ${{ matrix.p }}\n    strategy:\n      matrix:\n        p: [left, down]\n    uses: ./.github/workflows/called.yml\n", "", 0},
		{start + "  x:\n    name: ${{ matrix.p }}\n    strategy:\n      matrix: ${{ fromJSON(inputs.m) }}\n    uses: ./.github/workflows/called.yml\n", "", 2},
	} {
		dir := t.TempDir()
		for file, body := range map[string]string{"ci.yml": c.ci, "other.yml": c.other, "called.yml": called} {
			if body == "" {
				continue
			}
			if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got := sources(t, dir, "up / real"); len(got) != c.want {
			t.Errorf("case %d: %v, want %d", i, got, c.want)
		}
	}
}
