package cli

import (
	"bytes"
	"context"
	"encoding/json"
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

// What the watch read out of the database is for the person at the terminal.
// Everybody else gets the rule's name, our own words and a count.
//
// The reading itself, with a secret, a line break and a mention, is in
// TestWatchedRun_WhatTheDatabaseSaysIsCleanAndStaysHere in internal/env, and
// what an agent sees is in internal/mcp.
func TestInvariantBoundary_RowsAndDatabaseErrorsStayOnThisMachine(t *testing.T) {
	broken := &env.HealedBreak{Rows: 1, Columns: []string{"marker-column"}, Evidence: [][]string{{"marker-cell"}}}
	rep := &env.TestReport{
		Passed: 1, Results: []env.WorkflowResult{{Workflow: "a"}},
		Invariants: []env.InvariantResult{
			{Name: "healed", Held: true, Healed: broken},
			{Name: "never", Healed: broken, Columns: broken.Columns, Rows: broken.Evidence, Note: "It was broken for a while."},
			{Name: "unwatched", Error: "it is not known if it always did", WatchError: "marker-error"},
		},
		MustHappen: []env.MustHappenResult{
			{Name: "asked", Error: "marker-error"},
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
	for _, marker := range []string{"marker-cell", "marker-column", "marker-error"} {
		require.Contains(t, terminal.String(), marker, "the terminal is where it can be read")
		require.Contains(t, string(local), marker)
	}

	run := report.Run{
		Workflows: []report.Workflow{{Name: "a", Verdict: "pass"}}, Declared: 1,
		Invariants: reportInvariants(rep.Invariants), Findings: rep.InvariantFindings,
	}
	if f := unevaluatedFinding(run, policy); f != nil {
		run.Findings = append(run.Findings, *f)
	}
	file, err := json.Marshal(run)
	require.NoError(t, err)

	plan, err := workload.Parse(workload.Request{Kind: "browser_workflow"})
	require.NoError(t, err)
	res, err := workload.Execute(t.Context(), workload.Options{Plan: plan, Runner: reportRunner{rep: rep}, Clock: clock.New(), Branch: "main"})
	require.NoError(t, err)
	hosted, err := json.Marshal(res)
	require.NoError(t, err)
	require.Equal(t, workload.VerdictFail, res.Verdict)

	for where, out := range map[string]string{"comment": run.Comment(), "report.json": string(file), "hosted payload": string(hosted)} {
		require.Contains(t, out, "healed", "%s: the rule's name is gone, so this proves nothing", where)
		require.NotContains(t, out, "marker-", where)
	}
	require.Equal(t, "marker-cell", rep.Invariants[0].Healed.Evidence[0][0], "the local copy is untouched")
}
