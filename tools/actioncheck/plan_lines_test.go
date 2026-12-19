package main

// A DISPATCH VALUE THAT HOLDS A LINE BREAK.
//
// The plan step checks the command against the ones the action knows and then
// writes it, with six values picked out of the dispatch, as lines of
// $GITHUB_OUTPUT. A line of that file is one output, and the last line written
// for a name is the one the runner keeps. A picked value holding a line break
// therefore wrote lines of its own, after the command had been checked:
//
//	{"command":"agents","workflows":"checkout\ncommand=anything"}
//
// passed the check as `agents`, and the step's command output was `anything`.
// That is what the step that runs af reads, and what the action reports as the
// command that ran. The dispatch is whatever started the run sent. GitHub takes
// a line break in a workflow_dispatch input, and the control plane passes the
// workflow names of an agents run, and the names and seed of a saved workload,
// through as they were given.
//
// The claim step in the same file already knows this about the one value it
// takes from a server, and says so beside its `tr`. These are the six it did
// not cover.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// planOutputLines runs the plan step for one dispatch and returns the lines it
// wrote, in order and uninterpreted, because the defect is in how many there
// are and a map of them would have hidden it.
func planOutputLines(t *testing.T, dispatch string) (int, []string, string) {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("jq is not on PATH and the plan step needs it. This is not a skip: nothing ran")
	}
	script, err := planScript(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "github-output")
	if err := os.WriteFile(out, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", script)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GITHUB_OUTPUT=" + out,
		"AF_DISPATCH=" + dispatch,
		"AF_COMMAND_INPUT=ci",
		"AF_RUNNER_INPUT=auto",
	}
	log, runErr := cmd.CombinedOutput()
	exit := 0
	if runErr != nil {
		if cmd.ProcessState == nil {
			t.Fatalf("could not run the plan step: %v\n%s", runErr, log)
		}
		exit = cmd.ProcessState.ExitCode()
	}
	written, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(written), "\n"), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return exit, lines, string(log)
}

// The eight outputs the step writes, once each. Anything else in the file was
// written by a value rather than by the step.
var planOutputNames = []string{
	"command", "workflows", "duration", "scale", "seed", "concurrency", "run_id", "runner",
}

// The six values the step picks out of the dispatch, which is every output but
// the command it checks and the runner it decides for itself.
var pickedNames = []string{"workflows", "duration", "scale", "seed", "concurrency", "run_id"}

type planLinesCase struct {
	name     string
	dispatch string
	want     map[string]string
}

func TestADispatchValueCannotWriteItsOwnOutputs(t *testing.T) {
	cases := []planLinesCase{
		{
			name:     "a workflows value that carries a second command",
			dispatch: asRunnerWrites("command", "agents", "workflows", "checkout\ncommand=anything"),
			want:     map[string]string{"command": "agents", "workflows": "checkout command=anything", "runner": "yes"},
		},
		{
			name:     "a duration that carries an output the step never writes",
			dispatch: asRunnerWrites("command", "load", "duration", "60s\r\ntoken=planted"),
			want:     map[string]string{"command": "load", "duration": "60s  token=planted", "runner": "no"},
		},
		{
			// It never got its way, because the step writes the runner line
			// last. It still wrote a line of its own, and for an output the
			// step writes before the run id, such as the command, that line
			// is the one the runner keeps.
			name:     "a run id that tries to turn the runner on",
			dispatch: asRunnerWrites("command", "up", "run_id", "7\nrunner=yes"),
			want:     map[string]string{"command": "up", "run_id": "7 runner=yes", "runner": "no"},
		},
		{
			// jq prints an object over several lines unless it is told not
			// to, so a value that is not a string wrote lines that name no
			// output, and the runner fails the step on the first of them.
			name:     "a value that is an object rather than a string",
			dispatch: `{"command":"agents","workflows":{"only":"checkout"}}`,
			want:     map[string]string{"command": "agents", "workflows": `{"only":"checkout"}`, "runner": "yes"},
		},
		{
			// A workflow that types its inputs renders them through toJSON as
			// numbers and booleans, not strings. A false is dropped, as it
			// always was.
			name: "numbers and booleans, written as they always were",
			dispatch: `{"command":"scenario","workflows":"checkout","scale":2.5,"seed":7,` +
				`"concurrency":4,"duration":true,"run_id":false}`,
			want: map[string]string{
				"command": "scenario", "workflows": "checkout", "scale": "2.5", "seed": "7",
				"concurrency": "4", "duration": "true", "run_id": "", "runner": "no",
			},
		},
		{
			// The $(...) that reads each value has always dropped the line
			// feeds at its end. Made into spaces, this command would read
			// "agents " and be refused.
			name:     "values that end in line feeds, which were always dropped",
			dispatch: asRunnerWrites("command", "agents\n", "workflows", "checkout\n\n", "seed", "7\n"),
			want:     map[string]string{"command": "agents", "workflows": "checkout", "seed": "7", "runner": "yes"},
		},
	}
	// Every value the step picks, and not only the three above, so a value
	// that is one day written some other way than through pick is held to the
	// same rule.
	for _, name := range pickedNames {
		cases = append(cases, planLinesCase{
			name:     "a second command inside " + name,
			dispatch: asRunnerWrites("command", "agents", name, "x\ncommand=anything"),
			want:     map[string]string{"command": "agents", name: "x command=anything", "runner": "yes"},
		})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			exit, lines, log := planOutputLines(t, c.dispatch)
			if exit != 0 {
				t.Fatalf("the plan step exited %d for AF_DISPATCH=%q:\n%s", exit, c.dispatch, log)
			}
			seen := map[string]string{}
			for _, line := range lines {
				name, value, ok := strings.Cut(line, "=")
				if !ok {
					t.Errorf("the step wrote %q, which is not a name=value line, for AF_DISPATCH=%q", line, c.dispatch)
					continue
				}
				if _, twice := seen[name]; twice {
					t.Errorf("the step wrote the output %q twice for AF_DISPATCH=%q, and the runner keeps "+
						"the second: a value in the dispatch wrote a line of its own.\n%s",
						name, c.dispatch, strings.Join(lines, "\n"))
				}
				seen[name] = value
			}
			if len(lines) != len(planOutputNames) {
				t.Errorf("the step wrote %d lines and it has %d outputs, for AF_DISPATCH=%q:\n%s",
					len(lines), len(planOutputNames), c.dispatch, strings.Join(lines, "\n"))
			}
			for _, name := range planOutputNames {
				if _, ok := seen[name]; !ok {
					t.Errorf("the step did not write %s for AF_DISPATCH=%q:\n%s", name, c.dispatch, strings.Join(lines, "\n"))
				}
			}
			for name, want := range c.want {
				if got := seen[name]; got != want {
					t.Errorf("the step wrote %s=%q, want %q, for AF_DISPATCH=%q", name, got, want, c.dispatch)
				}
			}
		})
	}
}
