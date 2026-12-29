package mcp

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestMigrationInterruptionForAgents(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lock    bool
		verdict Verdict
		answer  string
	}{
		{"disk", false, VerdictInconclusive, "could_not_tell"},
		{"prior lock", true, VerdictFail, "no"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &insights.Rehearsal{Interrupted: "disk_full", Error: "private-row", Tool: insights.ToolSQLDir, Failed: true}
			if tc.lock {
				r.Locks = []insights.LockHold{{Table: "orders", Mode: "AccessExclusiveLock", HeldMS: 30000}}
			}
			full := insights.Full{Rehearsal: r, Blocked: []string{"private-row"}}
			found, m := gate.MigrationFindings(full, report.Configure(nil))
			native := nativeVerdict(full, found)
			require.Equal(t, tc.verdict, verdictFor(native))
			page, withheld := safeFindings(found, m)
			summary := migrationSummary(full, m, found, native, withheld, nil, "")
			require.Contains(t, summary, "Free space on this machine")
			require.NotContains(t, summary, "Nothing stops")
			require.NotContains(t, summary, "private-row")
			if tc.lock {
				require.Contains(t, summary, "30000ms")
			} else {
				require.Contains(t, summary, "Could not tell")
			}
			run := passingRun()
			run.Migration, run.Findings = m, found
			native, body := describeChange(run, nil)
			require.Equal(t, tc.verdict, verdictFor(native))
			require.Equal(t, tc.answer, body.Detail.(changeAnswer).MayMerge)
			if !tc.lock {
				require.Contains(t, body.Summary, "Free space on this machine")
			}
			last, fault := lastCheckResult(t.Context(), func(context.Context) (lastrun.Record, bool, error) {
				return lastrun.Record{Run: run, Command: "af ci"}, true, nil
			}, "")
			require.Nil(t, fault)
			require.Equal(t, tc.verdict, last.Verdict)
			for _, results := range []FindingPage{page, body.Findings, last.Findings} {
				data, err := json.Marshal(results)
				require.NoError(t, err)
				require.Contains(t, string(data), "ran out of disk space")
				require.Contains(t, string(data), "Free space on this machine")
				require.NotContains(t, string(data), "private-row")
				require.NotContains(t, string(data), "Move the statement")
			}
		})
	}
}

func TestInterruptionEvidenceForAgents(t *testing.T) {
	for _, tc := range []struct {
		name               string
		reason             insights.Interruption
		skipped, committed bool
		verdict            Verdict
		words              string
	}{
		{"partial", "connection_lost", true, false, VerdictInconclusive, "Records were not compared"},
		{"committed", "connection_lost", false, true, VerdictFail, "measured problem"},
		{"unverified", insights.UnconfirmedResource, false, false, VerdictInconclusive, "stricter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &insights.Rehearsal{Tool: insights.ToolSQLDir, Interrupted: tc.reason, RecordsSkipped: tc.skipped, Records: []insights.RecordChange{{Kind: insights.RecordLoss, Table: "orders", Detail: "private-row"}}}
			if tc.committed {
				r.CommittedFiles = 1
			}
			full := insights.Full{Rehearsal: r}
			found, m := gate.MigrationFindings(full, report.Configure(nil))
			native := nativeVerdict(full, found)
			require.Equal(t, tc.verdict, verdictFor(native))
			summary := migrationSummary(full, m, found, native, 0, nil, "")
			require.Contains(t, summary, tc.words)
			run := passingRun()
			run.Migration, run.Findings = m, found
			result, body := describeChange(run, nil)
			require.Equal(t, tc.verdict, verdictFor(result))
			data, err := json.Marshal(body)
			require.NoError(t, err)
			require.NotContains(t, string(data), "private-row")
			if !tc.committed {
				require.Contains(t, string(data), tc.words)
			}
		})
	}
}
