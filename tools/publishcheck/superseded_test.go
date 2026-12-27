package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The steps are read out of the real workflow and run, with a gh that answers what the
// test says.
type realStep struct {
	Name string `yaml:"name"`
	ID   string `yaml:"id"`
	If   string `yaml:"if"`
	Run  string `yaml:"run"`
	Uses string `yaml:"uses"`
}

type realJob struct {
	If      string            `yaml:"if"`
	Needs   yaml.Node         `yaml:"needs"`
	Outputs map[string]string `yaml:"outputs"`
	Steps   []realStep        `yaml:"steps"`
}

func realJobs(t *testing.T) map[string]realJob {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "publish.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]realJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(source, &wf); err != nil {
		t.Fatal(err)
	}
	return wf.Jobs
}

func (j realJob) step(t *testing.T, name string) realStep {
	t.Helper()
	for _, s := range j.Steps {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("there is no step %q", name)
	return realStep{}
}

// runStep runs a script the way a runner does and returns its exit code, its log, what it
// wrote as outputs and every call it made to gh.
func runStep(t *testing.T, script, gh string, env ...string) (code int, log, outputs, calls string) {
	t.Helper()
	dir := t.TempDir()
	stub := "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >> " + dir + "/calls\n" + gh + "\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(stub), 0o755); err != nil { //nolint:gosec // a stub to run
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-e", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), append(env, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GITHUB_OUTPUT="+filepath.Join(dir, "out"))...)
	said, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(dir, name)); return string(b) }
	return cmd.ProcessState.ExitCode(), string(said), read("out"), read("calls")
}

const stillLets = "GitHub still lets this commit be released"

// On 2026-12-27 the build of ad65f4c16 was made and signed, and then GitHub refused the
// release, because a later commit had changed a workflow file.
func TestACommitWithOlderWorkflowFilesIsNotReleased(t *testing.T) {
	jobs := realJobs(t)
	const answers = `case "$*" in
*/git/trees/abc:.github/workflows*) echo "$OWN" ;;
*/git/trees/main:.github/workflows*) [ -n "$MAIN" ] || exit 1; echo "$MAIN" ;;
*) exit 1 ;;
esac`
	for _, job := range []string{"plan", "publish"} {
		script := jobs[job].step(t, stillLets).Run
		for _, c := range []struct {
			name, own, main, want string
			code                  int
		}{
			{"the same files", "t1", "t1", "superseded=false\n", 0},
			{"others on main", "t1", "t2", "superseded=true\n", 0},
			{"GitHub does not answer", "t1", "", "", 1},
		} {
			code, log, out, _ := runStep(t, script, answers, "REPO=o/r", "SHA=abc", "OWN="+c.own, "MAIN="+c.main)
			if code != c.code || out != c.want {
				t.Errorf("%s, %s: exit %d and output %q, want %d and %q:\n%s", job, c.name, code, out, c.code, c.want, log)
			}
			if strings.Contains(log, "::notice") != (c.main == "t2") {
				t.Errorf("%s, %s: a reader is told the wrong thing:\n%s", job, c.name, log)
			}
		}
		if got := jobs[job].Outputs["superseded"]; got != "${{ steps.superseded.outputs.superseded }}" {
			t.Errorf("%s does not hand on what it found: %q", job, got)
		}
		if id := jobs[job].step(t, stillLets).ID; id != "superseded" {
			t.Errorf("%s: the step's id is %q, so its answer is read by nothing", job, id)
		}
	}

	// Who has to listen. The first answer stops the work, the second one the release.
	const early, late = "needs.plan.outputs.superseded != 'true'", "steps.superseded.outputs.superseded != 'true'"
	for _, job := range []string{"build", "sidecar", "promote"} {
		if !strings.Contains(jobs[job].If, early) {
			t.Errorf("%s runs for a commit that cannot be released: %q", job, jobs[job].If)
		}
	}
	if !strings.Contains(jobs["publish"].If, "needs.build.result == 'success'") {
		t.Errorf("publish does not wait for the builds: %q", jobs["publish"].If)
	}
	if !strings.Contains(jobs["promote"].If, "needs.publish.outputs.superseded != 'true'") {
		t.Errorf("a build that was not released is promoted: %q", jobs["promote"].If)
	}
	asked := false
	for _, s := range jobs["publish"].Steps {
		asked = asked || s.Name == stillLets
		releases := strings.HasPrefix(s.Uses, publisher) || strings.Contains(s.Run, "gh release edit")
		if releases && (!asked || !strings.Contains(s.If, late)) {
			t.Errorf("%q writes a release without that answer: %q", s.Name, s.If)
		}
	}
}

func TestAFailedBuildLeavesOneIssueAndTheNextBuildClosesIt(t *testing.T) {
	tell := realJobs(t)["tell"]
	script := tell.step(t, "Open the issue, or close it").Run
	const answers = `case "$*" in "issue list"*) echo "$OPEN" ;; esac`
	for _, c := range []struct{ name, failed, open, want, not string }{
		{"the first failure", "true", "", "issue create", "issue comment"},
		{"another failure", "true", "7", "issue comment 7", "issue create"},
		{"the next build", "false", "7", "issue close 7", "issue comment"},
		{"a build with nothing open", "false", "", "issue list", "issue c"},
	} {
		code, log, _, calls := runStep(t, script, answers, "FAILED="+c.failed, "OPEN="+c.open, "SHA=abc", "RUN_URL=https://example.test/run")
		if code != 0 || !strings.Contains(calls, c.want) || strings.Contains(calls, c.not) {
			t.Errorf("%s: exit %d, calls:\n%s\n%s", c.name, code, calls, log)
		}
	}
	for _, want := range []string{"always()", "contains(needs.*.result, 'failure')", "needs.plan.outputs.held != 'true'", "needs.plan.outputs.channel == 'live'"} {
		if !strings.Contains(tell.If, want) {
			t.Errorf("the job's condition does not hold %q: %q", want, tell.If)
		}
	}
	var needs []string
	if err := tell.Needs.Decode(&needs); err != nil || strings.Join(needs, " ") != "plan build sidecar publish promote" {
		t.Errorf("a job can fail without anybody being told: %v %v", needs, err)
	}
	hold := realJobs(t)["plan"].step(t, "Publishing hold").Run
	if i := strings.Index(hold, `echo "held=true"`); i < 0 || i > strings.Index(hold, "title=Publishing is on hold") {
		t.Error("a hold does not say that it is one before it ends the run")
	}
}
