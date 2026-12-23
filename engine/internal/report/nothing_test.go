package report

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A change that needed no check is ready, and the field excuses nothing else: a
// finding, a refusal, a stop or a gap decides whenever there is one.
func TestNothingToCheck_IsReadyOnlyWhenNothingElseWasRecorded(t *testing.T) {
	const why = "Nothing was run, because this change touches only documentation, which no check reads."
	for name, c := range map[string]struct {
		run     Run
		answer  readiness
		verdict string
	}{
		"alone":              {Run{}, ready, VerdictPass},
		"a failing finding":  {Run{Findings: []Finding{{Rule: "leaked_key", Level: LevelFail, Title: "A key."}}}, notReady, VerdictFail},
		"a file nobody read": {Run{Findings: []Finding{{Rule: "keys.unreadable", Level: LevelWarn, NotChecked: true, Title: "A file."}}}, couldNotTell, VerdictWarn},
		"a check unfinished": {Run{Unfinished: []Unfinished{{Check: "The key scan"}}}, couldNotTell, VerdictPass},
		"refused":            {Run{Skipped: "A fork."}, couldNotTell, VerdictBlocked},
		"stopped":            {Run{Stopped: "No golden."}, couldNotTell, VerdictBlocked},
		"workflows declared": {Run{Declared: 1}, couldNotTell, VerdictBlocked},
	} {
		t.Run(name, func(t *testing.T) {
			c.run.NothingToCheck = why
			require.Equal(t, c.answer, c.run.readiness())
			require.Equal(t, c.verdict, c.run.Verdict())
			if c.answer == ready {
				require.Contains(t, c.run.Markdown(), "Ready to merge\n\n"+why+"\n\n**Checked:** which files changed.")
			}
		})
	}
	require.Equal(t, couldNotTell, Run{}.readiness(), "without the field, a run of nothing is still no answer")
}
