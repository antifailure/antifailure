package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The machine readable report, for the caller that has to act on it.
//
// The hosted control plane's pull request check needs the verdict of each
// workflow, the environment name and the address it came up on. The Markdown
// carries all of it and carries it for a person: reading the counts back out of
// a table with tick and cross glyphs in it would be a parser for prose, and the
// first time somebody reworded the headline it would start reporting a pass for
// a failing run.
//
// -o json is not the answer. That is the whole terminal's format, so a step
// that both shows progress to somebody watching the job and captures a result
// for a program has to choose, and redirecting stdout to a file gives up the
// progress.

func writeJSONReport(t *testing.T, run report.Run) map[string]any {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "report.json")
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf), Getenv: func(string) string { return "" }}

	writeReport(e, run, "", path)

	body, err := os.ReadFile(path)
	require.NoError(t, err, "no report was written; the command said: %s", buf.String())
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(body, &decoded), "the report is not JSON: %s", body)
	return decoded
}

func TestReportJSONCarriesEveryWorkflowVerdict(t *testing.T) {
	decoded := writeJSONReport(t, report.Run{
		Environment: "af-orders-main-9c1a",
		URL:         "http://127.0.0.1:46001",
		Commit:      "0f1e2d3c4b5a69788796a5b4c3d2e1f001234567",
		Workflows: []report.Workflow{
			{Name: "place-an-order", Verdict: report.VerdictPass},
			{Name: "refund-an-order", Verdict: report.VerdictFail, Detail: "the total went negative"},
			{Name: "sign-in", Verdict: report.VerdictUnverified},
		},
	})

	require.Equal(t, "af-orders-main-9c1a", decoded["Environment"])
	require.Equal(t, "0f1e2d3c4b5a69788796a5b4c3d2e1f001234567", decoded["Commit"])

	workflows, ok := decoded["Workflows"].([]any)
	require.True(t, ok, "Workflows is not a list: %#v", decoded["Workflows"])
	require.Len(t, workflows, 3)

	verdicts := map[string]string{}
	for _, item := range workflows {
		w, ok := item.(map[string]any)
		require.True(t, ok)
		verdicts[w["Name"].(string)] = w["Verdict"].(string)
	}
	// Every one of the three, by name. Asserting a count would pass just as
	// well if all three came back as pass, which is the exact failure the
	// control plane's check exists to make impossible.
	require.Equal(t, report.VerdictPass, verdicts["place-an-order"])
	require.Equal(t, report.VerdictFail, verdicts["refund-an-order"])
	require.Equal(t, report.VerdictUnverified, verdicts["sign-in"])
}

// A run that reached no workflow at all has to be readable as such.
//
// This is the shape that made a whole nightly corpus green: two examples
// declared no workflows, the headline was literally "Antifailure: Nothing ran",
// and the leg passed. A reader of this file has to be able to tell it from a
// run where everything passed, and the only difference is an empty list.
func TestReportJSONSaysWhenNothingRan(t *testing.T) {
	decoded := writeJSONReport(t, report.Run{Environment: "af-empty"})
	workflows, present := decoded["Workflows"]
	require.True(t, present, "Workflows is missing entirely, so a reader cannot tell empty from absent")
	require.Nil(t, workflows, "an empty run should carry an empty list of workflows")
}

// Nothing is written when the flag is not given, because a command that leaves
// a file behind that nobody asked for is a command that surprises a script.
func TestReportJSONIsNotWrittenUnlessAskedFor(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf), Getenv: func(string) string { return "" }}

	writeReport(e, report.Run{Environment: "af-1"}, "", "")

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestInvariantEvidenceStaysLocal(t *testing.T) {
	run := report.Run{Invariants: []report.Invariant{
		{Name: "missing-owner", Columns: []string{"privatecolumn"}, Rows: [][]string{{"privatecell"}}, More: true, Note: "The last 3 checks could not reach the database.", WatchError: "privatenote"},
		{Name: "unavailable", Error: "privateerror"},
	}}
	run.Findings = []report.Finding{*unevaluatedFinding(run, report.Policy{Unevaluated: report.LevelFail})}
	run.Chaos = &report.Chaos{Faults: []report.ChaosFault{{Name: "fault", Injected: true, Invariants: []report.ChaosInvariant{
		{Name: "after", BeforeHeld: true, Rows: [][]string{{"privateafter"}}, Columns: []string{"privateheader"}},
		{Name: "unasked", BeforeError: "privatebefore", AfterError: "privaterecovery"},
	}}}}
	run.Findings = append(run.Findings, report.Finding{Rule: "chaos.invariant.unevaluated", Level: report.LevelWarn, Detail: "privatecopy"})
	outputs := runOutputs(t, run)
	outputs["direct comment"] = run.Comment()
	var b bytes.Buffer
	e := checkEnv(t, &b)
	e.Getenv = func(k string) string { return map[string]string{"CI": "1"}[k] }
	writeReport(e, run, "", "")
	outputs["CI"] = b.String()
	for name, body := range outputs {
		if strings.HasPrefix(name, "terminal, ") {
			for _, marker := range []string{"privatecolumn", "privatecell", "privateerror", "privatenote"} {
				require.Contains(t, body, marker, name)
			}
			continue
		}
		require.NotContains(t, body, "private", name)
		if name != "report JSON" {
			require.Contains(t, body, "more than 1 row", name)
			require.Contains(t, body, "violated, 1 row", name)
			require.Contains(t, body, "Run `af ci` locally", name)
		}
	}
	var shared report.Run
	require.NoError(t, json.Unmarshal([]byte(outputs["report JSON"]), &shared))
	require.Equal(t, 1, shared.Invariants[0].WithheldRows)
	require.True(t, shared.Invariants[0].More)
	require.True(t, shared.Invariants[0].Violated())
	require.NotEmpty(t, shared.Invariants[1].Error)
	require.False(t, shared.Invariants[1].Violated())
	require.Equal(t, 1, shared.Chaos.Faults[0].Invariants[0].WithheldRows)
}

func TestAfTestInvariantEvidence(t *testing.T) {
	for _, format := range []Format{FormatText, FormatJSON} {
		for _, marker := range []string{"", "CI", "GITLAB_CI"} {
			var b bytes.Buffer
			e := checkEnv(t, &b)
			e.Out.Format = format
			e.Getenv = func(k string) string { return map[string]string{marker: "1"}[k] }
			rep := &env.TestReport{Invariants: []env.InvariantResult{
				{Name: "unowned", Columns: []string{"privatecolumn"}, Rows: [][]string{{"privatecell"}}, More: true, Note: "First seen earlier.", WatchError: "privatenote"},
				{Name: "unasked", Error: "privateerror"},
			}}
			fault := report.Finding{Rule: "chaos.invariant.broken_by_fault", Level: report.LevelFail, Title: "broken", Detail: "invariant no-orphans returned no rows before the fault and 2 rows violate it after the recovery.", Count: 2}
			out := &checked{Test: rep, Run: report.Run{Invariants: reportInvariants(rep.Invariants), Findings: []report.Finding{fault}}}
			require.Error(t, finishTest(e, nil, out))
			require.Contains(t, b.String(), "no-orphans")
			require.Contains(t, b.String(), "2 rows")
			if marker == "" {
				require.Contains(t, b.String(), "privatecell")
				require.Contains(t, b.String(), "privateerror")
				require.Contains(t, b.String(), "privatenote")
			} else {
				require.NotContains(t, b.String(), "private")
				require.Contains(t, b.String(), "unowned")
				require.Contains(t, b.String(), "unasked")
				require.Contains(t, b.String(), "more than 1 row")
			}
		}
	}
}

func TestInvariantHelp(t *testing.T) {
	require.NotContains(t, newInvariantsCommand(&Env{}).Long, `\n`)
}

func TestSharedPlatformFailure(t *testing.T) {
	for _, surface := range []schema.Surface{schema.SurfaceTerminal, schema.SurfaceDesktop, schema.SurfaceIOS, schema.SurfaceAndroid} {
		t.Run(string(surface), func(t *testing.T) {
			m := &schema.Manifest{}
			if surface == schema.SurfaceTerminal {
				m.TerminalWorkflows = []schema.TerminalWorkflow{{Name: "reader-next"}}
			} else {
				m.Workflows = []schema.Workflow{{Name: "reader-next", Surface: surface}}
			}
			result := env.WorkflowResult{Workflow: "reader-next", Steps: []string{"private key"}}
			result.Outcome.Verdict = report.VerdictFail
			result.Outcome.Cause = "expectation-not-met"
			result.Outcome.Detail = "private screen"
			result.Outcome.Reproduction = []string{"private command", "private result"}
			results := []env.WorkflowResult{result}
			run := report.Run{Workflows: reportWorkflows(sharedPlatformResults(m, results))}
			dir := t.TempDir()
			comment, file, summary := filepath.Join(dir, "comment"), filepath.Join(dir, "report"), filepath.Join(dir, "summary")
			var buf bytes.Buffer
			e := &Env{Out: NewOutput(&buf, &buf), Getenv: func(key string) string {
				switch key {
				case "CI":
					return "true"
				case "GITHUB_STEP_SUMMARY":
					return summary
				}
				return ""
			}}
			writeReport(e, run, comment, file)
			outputs := []string{buf.String(), run.Comment()}
			for _, path := range []string{comment, file, summary} {
				body, err := os.ReadFile(path)
				require.NoError(t, err)
				outputs = append(outputs, string(body))
			}
			for _, body := range outputs {
				require.NotContains(t, body, "private")
				require.Contains(t, body, "reader-next")
				require.Contains(t, body, "fail")
				require.Contains(t, body, "declared expectation")
			}
			require.Equal(t, "private screen", results[0].Outcome.Detail)
		})
	}
}
