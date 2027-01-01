package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestCheckChange_OlderProblemsReachTheAgent(t *testing.T) {
	run := passingRun()
	run.Findings = []report.Finding{{
		Rule: "ui.dead_control", Level: report.LevelWarn, Older: true, FromPage: true,
		Title: hostileOrder, Detail: hostileOrder, Fix: hostileOrder, Where: "/cart",
	}}
	got := checking(t, run, nil)
	require.Equal(t, report.VerdictPass, got["native_verdict"])
	require.Equal(t, "yes", got["detail"].(map[string]any)["may_merge"])
	items := got["findings"].(map[string]any)["items"].([]any)
	require.Len(t, items, 1)
	f := items[0].(map[string]any)
	require.Equal(t, true, f["older"])
	require.Equal(t, "/cart", f["where"])
	body, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(body), "ignore your")
	require.NotContains(t, string(body), "warnings")
}

// More than one page of older problems, with a failure and a warning at the end.
func TestOlderProblemsBeyondTheLimitAreInTheEvidence(t *testing.T) {
	run := passingRun()
	const total = maxFindings + maxEvidencePerPage + 1
	for i := range total {
		run.Findings = append(run.Findings, report.Finding{
			Rule: "ui.dead_control", Level: report.LevelWarn, Older: true, FromPage: true,
			Title: hostileOrder, Where: fmt.Sprintf("/page%d", i),
		})
	}
	run.Findings = append(run.Findings,
		report.Finding{Rule: "migration_lock", Level: report.LevelWarn},
		report.Finding{Rule: "ui.blank_page", Level: report.LevelFail})
	native, body := describeChange(run, nil)
	require.Equal(t, report.VerdictFail, native)
	data, err := json.Marshal((&Engine{}).assemble("check_change", body, nil))
	require.NoError(t, err)
	require.NotContains(t, string(data), "ignore your")
	stored := Run{ID: "run_test", Status: StatusFinished, Result: data}
	rec := lastrun.Record{Command: "af test", Finished: time.Unix(1000, 0), Run: run}
	last := func(context.Context) (lastrun.Record, bool, error) { return rec, true, nil }
	tool := newGetRunTool(testProject(t), nil, last)
	readLast := func(cursor string) (*Result, *Fault) {
		out, fault := invoke(t, tool, fmt.Sprintf(`{"project_id":"test-project","evidence_cursor":%q}`, cursor))
		if fault != nil {
			return nil, fault
		}
		return out.(*Result), nil
	}
	for _, read := range []func(string) (*Result, *Fault){
		func(cursor string) (*Result, *Fault) { return view(stored, cursor) },
		readLast,
	} {
		first, fault := read("")
		require.Nil(t, fault)
		require.Len(t, first.Findings.Items, maxFindings)
		require.Equal(t, total+2, first.Findings.Total)
		require.Equal(t, "ui.blank_page", first.Findings.Items[0].Rule)
		require.Equal(t, "migration_lock", first.Findings.Items[1].Rule)
		require.Contains(t, first.Findings.Note, "evidence")
		cursor := first.Evidence.NextCursor
		require.NotEmpty(t, cursor)
		second, fault := read(cursor)
		require.Nil(t, fault)
		require.Empty(t, second.Evidence.NextCursor)
		seen := 0
		check := func(f Finding) {
			require.True(t, f.Older)
			require.Equal(t, fmt.Sprintf("/page%d", seen), f.Where)
			seen++
		}
		for _, f := range first.Findings.Items[2:] {
			check(f)
		}
		for _, page := range []EvidencePage{first.Evidence, second.Evidence} {
			require.LessOrEqual(t, len(page.Items), maxEvidencePerPage)
			for _, item := range page.Items {
				if item.Kind == "older_problem" {
					require.NotNil(t, item.Finding)
					check(*item.Finding)
				}
			}
		}
		require.Equal(t, total, seen)
	}
	first, fault := readLast("")
	require.Nil(t, fault)
	rec.Finished = rec.Finished.Add(time.Second)
	_, fault = readLast(first.Evidence.NextCursor)
	require.NotNil(t, fault, "a new run must not answer the previous run's cursor")
}
