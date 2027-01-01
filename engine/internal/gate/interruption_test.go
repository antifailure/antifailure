package gate_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestInterruptedMigrationGate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason insights.Interruption
		lock   bool
		level  report.Level
		answer string
	}{
		{"disk", "disk_full", false, report.LevelFail, report.MayMergeUnknown},
		{"warn", "disk_full", false, report.LevelWarn, report.MayMergeUnknown},
		{"ignored", "disk_full", false, report.LevelIgnore, report.MayMergeUnknown},
		{"unknown", "other", false, report.LevelFail, report.MayMergeUnknown},
		{"measured wait", "disk_full", true, report.LevelFail, report.MayMergeNo},
		{"measured lock", "disk_full", true, report.LevelFail, report.MayMergeNo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := report.Configure(nil)
			p.Unevaluated = tc.level
			r := &insights.Rehearsal{Tool: insights.ToolSQLDir, Interrupted: tc.reason, Failed: true, Error: "private-row",
				Records: []insights.RecordChange{{Kind: insights.RecordLoss, Detail: "private-row"}}, RecordsCompared: 1}
			if tc.lock {
				r.Locks = []insights.LockHold{{Table: "orders", Mode: "AccessExclusiveLock", HeldMS: 30000}}
			}
			if tc.name == "measured wait" {
				r.Waits = []insights.Wait{{Table: "orders", MS: 30000, HeldMS: 30000, Stops: insights.StopsWrites}}
			}
			full := insights.Full{Rehearsal: r, PlanFindings: []insights.PlanFinding{{Table: "private-row"}}, Rolling: &insights.Rolling{Verdict: insights.RollingFail}}
			found, m := gate.MigrationFindings(full, p)
			require.True(t, m.Interrupted)
			require.False(t, m.RecordsCompared)
			run := report.Run{Migration: m, Findings: found, Workflows: []report.Workflow{{Name: "buy", Verdict: "pass"}}}
			require.Equal(t, tc.answer, run.Answer().MayMerge)
			gap := found[len(found)-1]
			require.True(t, gap.NotChecked)
			require.Equal(t, gate.RuleMigrationNotChecked, gap.Rule)
			require.Contains(t, run.Comment(), gap.Fix)
			require.NotContains(t, run.Comment(), "private-row")
			require.NotContains(t, run.Comment(), "nothing pending")
			h := run.History(report.HistoryOptions{Policy: p})
			require.NotContains(t, h.Looked, "migration:migration_failed")
			if tc.lock {
				require.Len(t, found, 2)
				require.Equal(t, gate.RuleMigrationLock, found[0].Rule)
				require.Len(t, h.Checks, 2)
				require.Equal(t, gate.RuleMigrationLock, h.Checks[1].Name)
			} else {
				require.Len(t, found, 1)
				require.Len(t, h.Checks, 1)
				require.Equal(t, "buy", h.Checks[0].Name)
			}
		})
	}
}

func TestProjectTimeoutFinding(t *testing.T) {
	for _, setting := range []string{"statement_timeout", "lock_timeout"} {
		full := insights.Full{Rehearsal: &insights.Rehearsal{Failed: true, OwnTimeout: setting}}
		found, _ := gate.MigrationFindings(full, report.Configure(nil))
		require.Len(t, found, 1)
		require.Equal(t, gate.RuleMigrationFailed, found[0].Rule)
		require.Contains(t, found[0].Title, setting)
		require.Contains(t, found[0].Fix, "limit")
	}
}

func TestInterruptedPolicy(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		reason                  insights.Interruption
		skipped                 bool
		failed, unchecked, want report.Level
	}{
		{"unconfirmed", insights.UnconfirmedResource, false, "fail", "warn", "fail"},
		{"strict unanswered", insights.UnconfirmedResource, false, "warn", "fail", "fail"},
		{"both warn", insights.UnconfirmedResource, false, "warn", "warn", "warn"},
		{"confirmed", "disk_full", false, "fail", "warn", "warn"},
		{"partial", "connection_lost", true, "fail", "ignore", "fail"},
		{"partial warn", "connection_lost", true, "warn", "warn", "warn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := report.Configure(nil)
			p.MigrationFailed, p.Unevaluated = tc.failed, tc.unchecked
			full := insights.Full{Rehearsal: &insights.Rehearsal{Interrupted: tc.reason, RecordsSkipped: tc.skipped}}
			found, m := gate.MigrationFindings(full, p)
			require.Len(t, found, 1)
			require.Equal(t, tc.want, found[0].Level)
			run := report.Run{Findings: found, Migration: m}
			require.Equal(t, report.MayMergeUnknown, run.Answer().MayMerge)
			if tc.skipped {
				require.Contains(t, run.Comment(), "Records were not compared")
			}
			if tc.skipped || tc.reason == insights.UnconfirmedResource {
				require.Contains(t, run.Comment(), "stricter")
			}
		})
	}
}
