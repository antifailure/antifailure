package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/workload"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type reportRunner struct {
	workload.Runner
	rep *env.TestReport
}

func (r reportRunner) EnvID() string { return "e" }
func (r reportRunner) Status(context.Context) (*env.Result, error) {
	return &env.Result{URL: "http://127.0.0.1:1"}, nil
}

func (r reportRunner) Test(context.Context, env.TestOptions) (*env.TestReport, error) {
	return r.rep, nil
}

// What the database held and said is for the person on whose machine it runs.
// Everybody else, the log of a CI job included, gets the rule's name, our own words
// and a count.
//
// The reading itself, with a secret, a line break and a mention, is in
// TestWatchedRun_WhatTheDatabaseSaysIsCleanAndStaysHere in internal/env, and
// what an agent sees is in internal/mcp.
func TestInvariantBoundary_RowsAndDatabaseErrorsStayOnThisMachine(t *testing.T) {
	broken := &env.HealedBreak{Rows: 1, Columns: []string{"marker-column"}, Evidence: [][]string{{"marker-cell"}}}
	rep := &env.TestReport{
		Passed: 1, Results: []env.WorkflowResult{{Workflow: "a"}},
		Invariants: []env.InvariantResult{
			{Name: "healed", Description: "marker-description", Held: true, Healed: broken},
			{Name: "never", Healed: broken, Columns: broken.Columns, Rows: broken.Evidence, Note: "It was broken for a while."},
			{Name: "at the end", Columns: broken.Columns, Rows: broken.Evidence, More: true},
			{Name: "polled", TimedOut: true, Attempts: 4, Columns: broken.Columns, Rows: broken.Evidence, Note: "The last 3 checks could not reach the database.", WatchError: "marker-error"},
			{Name: "unwatched", Error: "it is not known if it always did", OwnError: true, WatchError: "marker-error"},
			{Name: "asked in vain", Error: "Key (email)=(marker-error)"},
			{Name: "lost for a while", Held: true, Asked: 5, WatchError: "marker-error-lost"},
		},
		MustHappen: []env.MustHappenResult{
			{Name: "asked", Description: "marker-description", Error: "marker-error"},
			{Name: "done", Happened: true, Columns: []string{"marker-column"}, Rows: [][]string{{"marker-cell"}}},
		},
	}
	rep.Results[0].Outcome.Verdict = "pass"

	policy := report.Configure(&schema.Policy{InvariantHealed: schema.PolicyFail, MustHappen: schema.PolicyFail})
	rep.InvariantFindings = env.InvariantFindings(rep, policy)

	var terminal bytes.Buffer
	e := quietEnv(&terminal)
	printInvariants(e, rep)
	printMustHappen(e, rep)
	local, err := json.Marshal(TestJSON{Invariants: rep.Invariants, MustHappen: rep.MustHappen})
	require.NoError(t, err)
	for _, marker := range []string{"marker-cell", "marker-column", "marker-error", "marker-error-lost"} {
		require.Contains(t, terminal.String(), marker, "the terminal is where it can be read")
		require.Contains(t, string(local), marker)
	}

	run := report.Run{
		Workflows: []report.Workflow{{Name: "a", Verdict: "pass"}}, Declared: 1,
		Invariants: reportInvariants(rep.Invariants), Findings: rep.InvariantFindings,
	}
	faults := report.Chaos{Faults: []report.ChaosFault{{Name: "crash", Invariants: []report.ChaosInvariant{
		{Name: "after a crash", BeforeHeld: true, Columns: broken.Columns, Rows: broken.Evidence},
		{Name: "crash in vain", BeforeError: "marker-error", AfterError: "marker-error"},
	}}}}
	run.Chaos = &faults
	if f := unevaluatedFinding(run, policy); f != nil {
		run.Findings = append(run.Findings, *f)
	}
	var here bytes.Buffer
	mine := quietEnv(&here)
	mine.Getenv = func(string) string { return "" }
	writeReport(mine, run, "", "")
	showData(mine, rep, func(s string) string { return s })
	for _, marker := range []string{"marker-cell", "marker-column", "marker-error", "marker-error-lost", "marker-description"} {
		require.Contains(t, here.String(), marker, "af ci on this machine shows it")
	}
	file, err := json.Marshal(run.ForSharing())
	require.NoError(t, err)

	plan, err := workload.Parse(workload.Request{Kind: "browser_workflow"})
	require.NoError(t, err)
	res, err := workload.Execute(t.Context(), workload.Options{Plan: plan, Runner: reportRunner{rep: rep}, Clock: clock.New(), Branch: "main"})
	require.NoError(t, err)
	hosted, err := json.Marshal(res)
	require.NoError(t, err)
	require.Equal(t, workload.VerdictFail, res.Verdict)

	// The log of a CI job: everything the commands print there.
	var log bytes.Buffer
	ci := quietEnv(&log)
	ci.Getenv = func(k string) string { return map[string]string{"CI": "1"}[k] }
	writeReport(ci, run, "", "")
	before := log.Len()
	showData(ci, rep, func(s string) string { return s })
	require.Equal(t, before, log.Len(), "in CI there is nothing to add to the report")
	tested, _ := redactedTest(ci, rep, &checked{Run: run})
	before = log.Len()
	printInvariants(ci, tested)
	require.Contains(t, strings.Join(strings.Fields(log.String()[before:]), " "), broken.Text()+" "+report.SeeRows, "a break that healed is still named, and where its rows are")
	printMustHappen(ci, tested)
	table, err := json.Marshal(TestJSON{Invariants: tested.Invariants, MustHappen: tested.MustHappen})
	require.NoError(t, err)

	for where, out := range map[string]string{
		"comment": run.Comment(), "report.json": string(file), "hosted payload": string(hosted),
		"log of a CI job": log.String(), "JSON in a CI job": string(table),
	} {
		require.Contains(t, out, "The last 3 checks could not reach the database.", where)
		require.Contains(t, out, "it is not known if it always did", where)
		require.Contains(t, out, "healed", "%s: the rule's name is gone, so this proves nothing", where)
		require.NotContains(t, out, "marker-", where)
	}
	require.Equal(t, "marker-cell", rep.Invariants[0].Healed.Evidence[0][0], "the local copy is untouched")
	require.Equal(t, "marker-error", rep.MustHappen[0].Error, "the local copy is untouched")
	require.Contains(t, log.String(), "broken from", "a break that healed is still named")
	require.Contains(t, log.String(), report.SeeRows)
}

func TestInvariantBoundary_AfInvariantsInCI(t *testing.T) {
	results := []env.InvariantResult{{Name: "broken", Rows: [][]string{{"marker-cell"}}}, {Name: "unasked", Error: "marker-error"}}
	must := []env.MustHappenResult{
		{Name: "refused", Error: "marker-refused"},
		{Name: "there", Description: "marker-description", Happened: true, Columns: []string{"marker-column"}, Rows: [][]string{{"marker-there"}}},
	}
	for _, format := range []Format{FormatText, FormatJSON} {
		for _, marker := range []string{"", "CI"} {
			var out bytes.Buffer
			e := quietEnv(&out)
			e.Out.Format = format
			e.Getenv = func(k string) string { return map[string]string{marker: "1"}[k] }
			require.Error(t, finishInvariants(e, &schema.Manifest{}, results, must))
			for _, name := range []string{"broken", "unasked", "refused", "there"} {
				require.Contains(t, out.String(), name)
			}
			if marker != "" {
				require.NotContains(t, out.String(), "marker-")
				continue
			}
			for _, value := range []string{"marker-cell", "marker-error", "marker-refused", "marker-there"} {
				require.Contains(t, out.String(), value)
			}
		}
	}
}

// Each note this engine writes says something the count does not, so it has to
// arrive as it is.
func TestInvariantBoundary_EveryNoteArrivesWordForWord(t *testing.T) {
	for _, note := range []string{
		"The last 3 checks could not reach the database, so the rows are from the last one that did.",
		"It was first seen broken at 09:00:03 UTC, while the workflows ran.",
		"It was already broken when the workflows started.",
		"It was broken from 09:00:03 UTC and could not be asked again after the workflows.",
		"It was broken from 09:00:03 to 09:00:06 UTC (3s) and holds now. The rule says always, so a break that heals still counts. " +
			"It was already broken when the workflows started. It could not be asked again after the workflows.",
	} {
		in := []env.InvariantResult{{Name: "a", Note: note, Rows: [][]string{{"1"}}}}
		run := report.Run{Invariants: reportInvariants(in)}
		require.Equal(t, note, run.ForSharing().Invariants[0].Note)
		require.Contains(t, run.Comment(), note)
		require.True(t, strings.HasPrefix(env.SharedInvariants(in)[0].Note, note+" The query returned 1 row."))
	}
}

// The log of a CI job is read by the build service, and it obeys what it finds there:
// GitHub Actions "::name::" at the start of a line after its spaces and "##[name]"
// anywhere in one (ActionCommand.cs in actions/runner), Azure Pipelines "##vso[name]"
// anywhere. A row is somebody else's text.
func TestNothingFromTheDatabaseIsAnInstructionToGitHub(t *testing.T) {
	// Also with what a log viewer drops from the middle of it.
	obeyed := regexp.MustCompile(`(?i)##[\p{Cf}\p{Cc}]*(v[\p{Cf}\p{Cc}]*s[\p{Cf}\p{Cc}]*o[\p{Cf}\p{Cc}]*)?\[`)
	broken := func(text string) *env.HealedBreak {
		return &env.HealedBreak{Rows: 1, Columns: []string{text, "b"}, Evidence: [][]string{{text, text}}}
	}
	places := map[string]func(*Env, string){
		"a broken rule": func(e *Env, text string) {
			printInvariants(e, &env.TestReport{Invariants: []env.InvariantResult{{
				Name: "a", WatchError: text, Columns: []string{text}, Rows: [][]string{{text, "x"}},
			}}})
		},
		"a break that healed": func(e *Env, text string) {
			printInvariants(e, &env.TestReport{Invariants: []env.InvariantResult{{Name: "a", Held: true, Healed: broken(text)}}})
		},
		"why a rule was not asked": func(e *Env, text string) {
			printInvariants(e, &env.TestReport{Invariants: []env.InvariantResult{{Name: "a", Error: text}}})
		},
		"why a rule was not watched": func(e *Env, text string) {
			printInvariants(e, &env.TestReport{Invariants: []env.InvariantResult{{Name: "a", Error: "x", WatchError: text}}})
		},
		"what had to happen": func(e *Env, text string) {
			printMustHappen(e, &env.TestReport{MustHappen: []env.MustHappenResult{{Name: "a", Error: text}}})
		},
		"what is there now": func(e *Env, text string) {
			printThereNow(e, []env.MustHappenResult{{Name: "a", Error: text}, {Name: "b", Happened: true, Columns: []string{text}, Rows: [][]string{{text}}}})
		},
		"a rule after a fault": func(e *Env, text string) {
			printChaosInvariants(e, report.ChaosFault{Invariants: []report.ChaosInvariant{{Name: "a", BeforeError: text, AfterError: text}}})
		},
	}
	for place, show := range places {
		t.Run(place, func(t *testing.T) {
			for _, command := range []string{"::error::owned", "::set-output name=x::y", "##[error]owned", "###[error]owned",
				"##vso[task.setvariable variable=x]y", "##VsO[task.complete]x", "##\u200b[error]owned", "a ##v\u200bso\x1b[x]"} {
				// Every length before it, so that a wrap puts it first on a line as well.
				for before := range 120 {
					for _, text := range []string{
						strings.Repeat("a", before) + " " + command,
						strings.Repeat("a ", before) + command + " and more of it",
						strings.Repeat("a", before) + "\n" + command,
						strings.Repeat("a", before) + "\r" + command,
					} {
						var out bytes.Buffer
						show(quietEnv(&out), strings.TrimLeft(text, " \r\n"))
						if before < 10 { // A long reason is cut short after a fault.
							// The sentences after a fault are Markdown too, with its marks escaped.
							require.Contains(t, strings.ReplaceAll(out.String(), `\`, ""), command[len(command)-3:], "it is shown, not left out")
						}
						for _, line := range strings.FieldsFunc(out.String(), func(r rune) bool { return r == '\n' || r == '\r' }) {
							require.False(t, strings.HasPrefix(strings.TrimSpace(line), "::"), "%q", line)
							require.False(t, obeyed.MatchString(line), "%q", line)
						}
					}
				}
			}
		})
	}
}

// The JSON output holds the same rows, and a CI job prints it into the same log.
func TestNoValueInTheJSONIsAnInstructionToABuildService(t *testing.T) {
	in := []string{"##[error]a", "##vso[task.complete]b", "##VSO[x]", `\##[b]`, "###[", "a[0] # [1] ##", "::error::c"}
	var out bytes.Buffer
	e := quietEnv(&out)
	e.Out.Format = FormatJSON
	require.NoError(t, e.Out.JSON(in))
	require.NotRegexp(t, `(?i)##(vso)?\[`, out.String())
	for _, line := range strings.Split(out.String(), "\n") {
		require.False(t, strings.HasPrefix(strings.TrimSpace(line), "::"), "%q", line)
	}
	var back []string
	require.NoError(t, json.Unmarshal(out.Bytes(), &back))
	require.Equal(t, in, back, "the same values")
}
