package gate_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestMissedLevel(t *testing.T) {
	full := insights.Full{Skipped: []insights.SkippedMigration{{Path: "migrations/001.sql", Reason: insights.UncheckedFile}, {Path: "migrations/002.sql", Reason: insights.AlreadyApplied}}}
	p := report.Configure(nil)
	findings, m := gate.MigrationFindings(full, p)
	require.Len(t, findings, 2)
	require.Equal(t, report.LevelWarn, findings[0].Level)
	require.Equal(t, report.LevelWarn, findings[1].Level)
	require.Contains(t, findings[1].Fix, "new migration")
	require.Equal(t, 2, m.Skipped)
	require.Equal(t, 1, m.Edited)
	run := report.Run{Migration: m, Findings: findings, Workflows: []report.Workflow{{Name: "test", Verdict: report.VerdictPass}}}
	require.Contains(t, run.Markdown(), "migrations/001.sql")
	require.Equal(t, report.VerdictWarn, run.Verdict())
	for _, level := range []report.Level{report.LevelFail, report.LevelIgnore} {
		p.MigrationLint = level
		findings, _ = gate.MigrationFindings(full, p)
		require.Equal(t, report.LevelWarn, findings[0].Level)
		require.Equal(t, report.LevelWarn, findings[1].Level)
	}
}
