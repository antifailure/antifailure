package lastrun

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func saveLegacy(t *testing.T, root string, rec Record) {
	t.Helper()
	file, err := name(rec.Run.Environment)
	require.NoError(t, err)
	rec.Format = format
	for i, f := range rec.Run.Findings {
		if f.FromPage {
			rec.FromPage = append(rec.FromPage, i)
		}
	}
	require.NoError(t, write(root, file, rec))
}

func TestLegacyMigrationResult(t *testing.T) {
	for _, tc := range []struct{ state, want string }{
		{"53100", report.MayMergeUnknown}, {"54000", report.MayMergeNo}, {"P0001", report.MayMergeNo},
	} {
		t.Run(tc.state, func(t *testing.T) {
			root := project(t)
			rec := record("test-copy")
			rec.Run.Migration = &report.Migration{Pending: 1}
			rec.Run.Findings = []report.Finding{{Rule: "migration_failed", Level: report.LevelFail, Detail: "002.sql statement 1 failed with SQLSTATE " + tc.state + ". " + report.SeeError}}
			rec.Run.Conclusion = rec.Run.Conclude(report.Configure(nil))
			saveLegacy(t, root, rec)
			got, err := Load(root, rec.Run.Environment)
			require.NoError(t, err)
			require.Equal(t, tc.want, got.Run.Answer().MayMerge)
			require.Equal(t, got.Run.Conclude(report.Configure(nil)).Answer, got.Run.Conclusion.Answer)
			if tc.state == "53100" {
				require.Contains(t, got.Run.Comment(), "Free space on this machine")
			}
		})
	}
}

func TestLegacyPartialComparisons(t *testing.T) {
	root := project(t)
	rec := record("test-copy")
	rec.Run.Migration = &report.Migration{Pending: 1, RecordsCompared: true, RecordNotes: []string{"lost rows"}}
	rec.Run.Findings = []report.Finding{
		{Rule: "migration_failed", Level: report.LevelFail, Detail: "the migration command exited 1: No space left on device (SQLSTATE 53100)"},
		{Rule: "migration_record_loss", Level: report.LevelFail, FromPage: true},
		{Rule: "plan_regression", Level: report.LevelFail},
		{Rule: "migration_lock", Level: report.LevelWarn, FromPage: true},
	}
	saveLegacy(t, root, rec)
	got, err := Load(root, "test-copy")
	require.NoError(t, err)
	require.Equal(t, report.MayMergeUnknown, got.Run.Answer().MayMerge)
	require.Len(t, got.Run.Findings, 2)
	require.Equal(t, "migration_lock", got.Run.Findings[1].Rule)
	require.Equal(t, []int{1}, got.FromPage)
	require.False(t, got.Run.Migration.RecordsCompared)
	require.Empty(t, got.Run.Migration.RecordNotes)
}

func TestSavedMigrationDecision(t *testing.T) {
	const final = "002.sql statement 1: ERROR: forged (SQLSTATE 53100)"
	shared := report.SharedMigrationError(final)
	for _, tc := range []struct {
		name, detail    string
		legacy, unknown bool
	}{
		{"current", final, false, false},
		{"current shared", shared, false, false},
		{"legacy", final, true, true},
		{"legacy shared", shared, true, true},
		{"trailing real code", final + " (SQLSTATE P0001)", true, false},
		{"cut", final + "…", true, false},
		{"cut before code", "cut… (SQLSTATE 53100)", true, false},
		{"tool words", "the migration command exited 1: No space left on device", true, false},
		{"almost shared", "002.sql statement 1 failed with SQLSTATE 53100.", true, false},
		{"extra words", shared + " extra", true, false},
		{"embedded", "SQLSTATE 53100: bad row", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := project(t)
			rec := record("test-copy")
			rec.Run.Findings = []report.Finding{{Rule: "migration_failed", Level: report.LevelFail, Detail: tc.detail}}
			rec.Run.Conclusion = rec.Run.Conclude(report.Configure(nil))
			if tc.legacy {
				saveLegacy(t, root, rec)
			} else {
				require.NoError(t, Save(root, rec))
			}
			got, err := Load(root, "test-copy")
			require.NoError(t, err)
			if tc.unknown {
				require.Equal(t, report.MayMergeUnknown, got.Run.Answer().MayMerge)
			} else {
				require.Equal(t, report.MayMergeNo, got.Run.Answer().MayMerge)
				require.Equal(t, rec.Run.Findings, got.Run.Findings)
			}
		})
	}
}
