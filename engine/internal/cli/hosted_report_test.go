package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

var updateHosted = flag.Bool("update-hosted", false,
	"write the reports that the control plane's tests read")

// hostedReports is read by web/apps/api/test/report-agrees.test.ts, which asks
// that the check on a pull request is never green under a comment that does not
// say ready. Both suites would pass alone with a field the other one spells in
// another way, so the bytes between them come from here.
const hostedReports = "../../../web/apps/api/test/fixtures/engine-reports/conclusions.json"

type hostedReport struct {
	Name string `json:"name"`
	// Heading is the first line of the comment, without its marker.
	Heading string          `json:"heading"`
	Fails   bool            `json:"fails"`
	Report  json.RawMessage `json:"report"`
}

func workflow(verdict string) report.Run {
	return report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "buy", Verdict: verdict, Detail: "why"}}}
}

func hostedRuns() map[string]report.Run {
	pass := report.Check{Name: "unit", Verdict: report.VerdictPass}
	fail := report.Check{Name: "lint", Verdict: report.VerdictFail, ExitCode: 1}
	blocked := report.Check{Name: "types", Verdict: report.VerdictBlocked, Detail: "no such program"}
	held := report.Invariant{Name: "paid", Held: true}
	broken := report.Invariant{Name: "paid", Rows: [][]string{{"1"}}}
	unasked := report.Invariant{Name: "paid", Error: "no such table"}
	with := func(r report.Run, change func(*report.Run)) report.Run { change(&r); return r }
	checks := func(c ...report.Check) report.Run { return report.Run{Checks: c} }

	runs := map[string]report.Run{
		"checks: passed":                      checks(pass),
		"checks: one failed":                  checks(pass, fail),
		"checks: only a failed one":           checks(fail),
		"checks: one could not start":         checks(pass, blocked),
		"checks: none could start":            checks(blocked),
		"checks: one failed and one blocked":  checks(pass, fail, blocked),
		"checks: the runner of checks died":   {Unfinished: []report.Unfinished{{Check: "The checks did not run"}}},
		"nothing at all":                      {},
		"only prose changed":                  {NothingToCheck: "why"},
		"refused":                             {Skipped: "a fork"},
		"a leaked key beside a passing check": {Checks: []report.Check{pass}, Findings: []report.Finding{{Rule: "leaked_key", Level: report.LevelFail}}},
		"a leaked key in a prose change":      {NothingToCheck: "why", Findings: []report.Finding{{Rule: "leaked_key", Level: report.LevelFail}}},
		"refused, only prose":                 {Skipped: "a fork", NothingToCheck: "why"},
		"interface inspected":                 {InterfaceInspected: true},
		"interface has a defect":              {InterfaceInspected: true, Findings: []report.Finding{{Rule: "ui.blank_page", Level: report.LevelFail}}},
		"interface has a defect nobody compared": {InterfaceInspected: true,
			Unfinished: []report.Unfinished{{Check: report.ComparisonNotMade, Reason: "the change touches the manifest"}},
			Findings:   []report.Finding{{Rule: "ui.blank_page", Level: report.LevelFail, NotChecked: true}}},
		"stopped":                         {Declared: 1, Stopped: "the migration failed"},
		"stopped after the checks passed": {Declared: 1, Stopped: "the migration failed", Checks: []report.Check{pass}},
		"declared and never ran":          {Declared: 2, Checks: []report.Check{pass}},
		"one of two never ran":            with(workflow(report.VerdictPass), func(r *report.Run) { r.Declared = 2 }),
		"flaky beside a pass": with(workflow(report.VerdictPass), func(r *report.Run) {
			r.Declared, r.Workflows = 2, append(r.Workflows, report.Workflow{Name: "pay", Verdict: report.VerdictFlaky})
		}),
		"blocked beside a pass": with(workflow(report.VerdictPass), func(r *report.Run) {
			r.Declared, r.Workflows = 2, append(r.Workflows, report.Workflow{Name: "pay", Verdict: report.VerdictBlocked})
		}),
		"a note that a check did not run": with(workflow(report.VerdictPass), func(r *report.Run) { r.Notes = []string{"the plan could not be read"} }),
		"a note a healthy run has":        with(workflow(report.VerdictPass), func(r *report.Run) { r.Notes = []string{"turned off in the manifest: load"} }),
		"load was cut off":                with(workflow(report.VerdictPass), func(r *report.Run) { r.Load = &report.Load{Sent: 4, Unavailable: "stopped"} }),
		"load sent nothing":               with(workflow(report.VerdictPass), func(r *report.Run) { r.Load = &report.Load{} }),
		"exploration did not finish":      with(workflow(report.VerdictPass), func(r *report.Run) { r.Exploration = &report.Exploration{Declared: []string{"look"}} }),
		"masking was not read":            with(workflow(report.VerdictPass), func(r *report.Run) { r.Verification = &report.Verification{Unavailable: "no connection"} }),
		"security: found":                 {Declared: 0, Findings: []report.Finding{{Rule: "security.authz.read", Level: report.LevelFail}}},
		"security: only a warning":        {Declared: 0, Findings: []report.Finding{{Rule: "security.authz.read", Level: report.LevelWarn}}},
		"security: could not look": with(workflow(report.VerdictPass), func(r *report.Run) {
			r.Findings = []report.Finding{{Rule: "security.authz.unverified", Level: report.LevelWarn}}
		}),
	}
	for name, i := range map[string]report.Invariant{"held": held, "broken": broken, "not asked": unasked} {
		runs["invariants alone: "+name] = report.Run{Invariants: []report.Invariant{i}}
		runs["invariants and a workflow: "+name] = with(workflow(report.VerdictPass), func(r *report.Run) { r.Invariants = []report.Invariant{i} })
	}
	for _, v := range []string{report.VerdictPass, report.VerdictFail, report.VerdictFlaky, report.VerdictBlocked, report.VerdictUnverified} {
		runs["terminal workflows alone: "+v] = workflow(v)
		runs["a workflow and a passing check: "+v] = with(workflow(v), func(r *report.Run) { r.Checks = []report.Check{pass} })
	}
	return runs
}

// written is the pair of files that af ci leaves for the action. They come from
// writeReport itself, so an answer that it does not write is missing here too.
func written(t *testing.T, run report.Run) (string, json.RawMessage) {
	t.Helper()
	md, js := filepath.Join(t.TempDir(), "report.md"), filepath.Join(t.TempDir(), "report.json")
	writeReport(&Env{Clock: clock.New(), Getenv: func(string) string { return "" },
		Out: NewOutput(&strings.Builder{}, &strings.Builder{})}, run, md, js)
	comment, err := os.ReadFile(md)
	require.NoError(t, err)
	var compact bytes.Buffer
	encoded, err := os.ReadFile(js)
	require.NoError(t, err)
	require.NoError(t, json.Compact(&compact, encoded))
	require.Contains(t, compact.String(), `"conclusion":{"answer":`)
	return string(comment), compact.Bytes()
}

func TestHostedReports_AreWhatTheControlPlaneTests(t *testing.T) {
	var rows []hostedReport
	runs := hostedRuns()
	for _, level := range []schema.PolicyLevel{"fail", "warn", "ignore"} {
		gate := report.Configure(&schema.Policy{CheckFailed: level, Unevaluated: level})
		for _, name := range slices.Sorted(maps.Keys(runs)) {
			run := runs[name]
			// The findings finish adds, which is where a policy turns into a level.
			if run.Skipped == "" && run.NothingToCheck == "" {
				for _, f := range []*report.Finding{workflowsUnverifiedFinding(run, gate), unevaluatedFinding(run, gate)} {
					if f != nil {
						run.Findings = append(run.Findings, *f)
					}
				}
				run.Findings = append(run.Findings, checkFindings(run, gate)...)
				run.Conclusion = run.Conclude(gate)
			}
			comment, encoded := written(t, run)
			_, rest, ok := strings.Cut(comment, "### Antifailure: ")
			require.True(t, ok)
			heading, _, _ := strings.Cut(rest, "\n")
			rows = append(rows, hostedReport{Name: string(level) + ", " + name, Heading: heading, Fails: ciExit(run) != nil, Report: encoded})
		}
	}
	got, err := json.MarshalIndent(rows, "", " ")
	require.NoError(t, err)
	got = append(got, '\n')
	if *updateHosted {
		require.NoError(t, os.WriteFile(filepath.FromSlash(hostedReports), got, 0o644))
	}
	want, err := os.ReadFile(filepath.FromSlash(hostedReports))
	require.NoError(t, err)
	require.Equal(t, strings.ReplaceAll(string(want), "\r\n", "\n"), string(got),
		"Regenerate with: go test ./internal/cli -run TestHostedReports -update-hosted, and run the tests of web/apps/api")
}

func TestConclusion_SaysWhatTheCommentSays(t *testing.T) {
	words := map[string]string{
		"Ready to merge": "ready", "Not ready to merge": "not_ready",
		"Could not tell if this is ready to merge": "could_not_tell",
	}
	for name, run := range hostedRuns() {
		_, rest, _ := strings.Cut(run.Comment(), "### Antifailure: ")
		heading, _, _ := strings.Cut(rest, "\n")
		require.Equal(t, words[heading], run.Conclude(report.Policy{}).Answer, name)
	}
}

// Through the real command, for a project that declares only checks: whether
// each kind of change runs them, the exit code, and the answer that the control
// plane reads. A required check that did not run once merged a broken test.
func TestCI_AProjectWithOnlyChecks(t *testing.T) {
	manifest := func(command, more string) string {
		return "version: 1\nname: lib\nchecks:\n  - name: unit\n    command: \"" + command + "\"\n" + more
	}
	const pass, fail, missing = "true", "false", "no-such-program-here"
	policy := func(key, level string) string { return "policy:\n  " + key + ": " + level + "\n" }
	second := "  - name: types\n    command: \"" + missing + "\"\n"
	code, prose := map[string]*string{"lib.js": to("y\n")}, map[string]*string{"README.md": to("# s\n")}
	const isReady, isNot, unknown = "ready", "not_ready", "could_not_tell"
	for name, c := range map[string]struct {
		manifest string
		after    map[string]*string
		fork     bool
		exit     int
		answer   string
		accepted bool
		ran      int
	}{
		"code, passes":                         {manifest(pass, ""), code, false, 0, isReady, false, 1},
		"code, fails":                          {manifest(fail, ""), code, false, 8, isNot, false, 1},
		"code, cannot start":                   {manifest(missing, ""), code, false, 9, unknown, false, 1},
		"code, one cannot start":               {manifest(pass, second), code, false, 9, unknown, false, 2},
		"code, one cannot start, warn":         {manifest(pass, second+policy("unevaluated", "warn")), code, false, 0, unknown, true, 2},
		"code, one cannot start, ignore":       {manifest(pass, second+policy("unevaluated", "ignore")), code, false, 0, unknown, true, 2},
		"code, fails, warn":                    {manifest(fail, policy("check_failed", "warn")), code, false, 0, isReady, false, 1},
		"code, fails, ignore":                  {manifest(fail, policy("check_failed", "ignore")), code, false, 0, isReady, false, 1},
		"prose that the check may read, fails": {manifest(fail, ""), prose, false, 8, isNot, false, 1},
		"prose that no check reads":            {manifest(fail, "    inputs: [\"*.js\"]\n"), prose, false, 0, isReady, false, 0},
		"requirements.txt, fails":              {manifest(fail, "    inputs: [\"*.js\", \"*.txt\"]\n"), map[string]*string{"requirements.txt": to("a\n")}, false, 8, isNot, false, 1},
		"a fork without the label":             {manifest(pass, "github:\n  fork_policy: label\n"), code, true, 9, unknown, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			dir := changedRepo(t, map[string]string{"antifailure.yaml": c.manifest, "lib.js": "x\n", "README.md": "# r\n"}, c.after)
			env := prosePR(t, dir, gitOut(t, dir, "rev-parse", "main"))
			if c.fork {
				env = prEnv(forkEvent(t, dir, "stranger/shop"))
			}
			env["PATH"] = os.Getenv("PATH")
			exit, said, run := runCIReport(t, dir, env)
			require.Equal(t, c.exit, exit, said)
			require.Len(t, run.Checks, c.ran, said)
			require.NotNil(t, run.Conclusion)
			require.Equal(t, c.answer, run.Conclusion.Answer, said)
			require.Equal(t, c.accepted, run.Conclusion.GapsAccepted, said)
		})
	}
}

// Every check is missing from the report then, so an entry has to say that they
// were meant to run. The control plane counts entries, and never reads a note.
func TestAfCI_ChecksThatNeverBeganAreUnfinished(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Checks, f.checksErr = []schema.Check{{Name: "unit"}}, errors.New("checks: the repository root cannot be read")
	out, err := afCI(t, t.Context(), f)
	require.NoError(t, err)
	require.Empty(t, out.Run.Checks)
	require.Contains(t, out.Run.Unfinished,
		report.Unfinished{Check: "The checks did not run", Reason: "checks: the repository root cannot be read"})
	require.Contains(t, out.Run.Comment(), "The checks did not run: checks: the repository root cannot be read")
	require.Equal(t, "could_not_tell", out.Run.Conclusion.Answer)
}
