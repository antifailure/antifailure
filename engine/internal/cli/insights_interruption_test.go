package cli

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func interruptedRun(lock bool) insights.Full {
	r := &insights.Rehearsal{Tool: insights.ToolSQLDir, Interrupted: "disk_full", Failed: true, Error: "private-row", Pending: []insights.Migration{{Name: "002.sql"}},
		Records: []insights.RecordChange{{Kind: insights.RecordLoss, Detail: "private-row"}}}
	if lock {
		r.Locks = []insights.LockHold{{Table: "orders", Mode: "AccessExclusiveLock", HeldMS: 30000}}
	}
	return insights.Full{Rehearsal: r, PlanFindings: []insights.PlanFinding{{Table: "private-row"}}}
}

func TestInsightsInterruptedFormats(t *testing.T) {
	for _, tc := range []struct {
		name        string
		format      Format
		brief, lock bool
		exit        aferrors.ExitCode
	}{
		{"text", FormatText, false, false, 7}, {"brief", FormatText, true, false, 7}, {"json", FormatJSON, false, false, 7},
		{"lock text", FormatText, false, true, 8}, {"lock brief", FormatText, true, true, 8}, {"lock json", FormatJSON, false, true, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, out := jsonEnv()
			e.Out.Format = tc.format
			err := showInsights(e, interruptedRun(tc.lock), tc.brief, true)
			require.Equal(t, tc.exit, exitOf(err))
			body := out.String()
			require.Contains(t, body, "ran out of disk space")
			require.Contains(t, body, "Free space on this machine")
			require.NotContains(t, body, "private-row")
			require.NotContains(t, body, "nothing to report")
			require.NotContains(t, body, "did not apply")
			if tc.format == FormatJSON {
				var f insights.Full
				require.NoError(t, json.Unmarshal(out.Bytes(), &f))
				require.Len(t, f.Blocked, 1)
				require.False(t, f.Rehearsal.Broke())
			} else if tc.lock {
				require.Contains(t, body, "Not ready to merge")
			} else {
				require.Contains(t, body, "Could not tell")
			}
		})
	}
}

func TestInterruptedChangeAndSavedAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lock   bool
		answer string
		exit   aferrors.ExitCode
	}{
		{"disk", false, report.MayMergeUnknown, 7}, {"lock", true, report.MayMergeNo, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			makeCopy := func() *fakeCopy {
				f := losing(migrationPath)
				full := interruptedRun(tc.lock)
				f.rehearsal = &full
				return f
			}
			f, local := makeCopy(), makeCopy()
			var printed bytes.Buffer
			e := checkEnv(t, &printed)
			ci, files, err := ciReport(t, e, f)
			text, test, testErr := afTest(t, t.Context(), local, CheckOptions{})
			require.Equal(t, tc.exit, exitOf(err))
			require.Equal(t, tc.exit, exitOf(testErr))
			require.Empty(t, f.recordsAskFor)
			require.Empty(t, local.recordsAskFor)
			saved, err := lastrun.Load(e.WorkDir, ci.Run.Environment)
			require.NoError(t, err)
			for _, r := range []report.Run{ci.Run, reportFor(test), saved.Run} {
				require.Equal(t, tc.answer, r.Answer().MayMerge)
				require.Equal(t, r.Conclusion.Answer, r.Conclude(report.Configure(nil)).Answer)
			}
			files["test"], files["ci"], files["saved"] = text, printed.String(), kept(t, e)
			for where, body := range files {
				require.NotContains(t, body, "private-row", where)
				require.NotContains(t, body, "migration_record_loss", where)
				require.NotContains(t, body, "plan_regression", where)
				if where != "history of the checks" {
					require.Contains(t, body, "ran out of disk space", where)
					require.Contains(t, body, "Free space on this machine", where)
				}
			}
			require.Contains(t, files["comment"], ci.Run.Answer().Says)
		})
	}
}
