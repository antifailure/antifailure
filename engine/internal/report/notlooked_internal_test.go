package report

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A form that takes a wrong sign in code is a defect somebody saw. Its name ends
// like a rule that means nobody looked.
func TestAnInterfaceDefectIsNeverToldAsACheckThatDidNotRun(t *testing.T) {
	f := Finding{Rule: "ui.code_not_checked", Level: LevelFail, Title: "Code not checked on /login"}
	require.False(t, couldNotLook(f))
	run := Run{Declared: 1, Workflows: []Workflow{{Name: "sign-in", Verdict: VerdictPass}}, Findings: []Finding{f}}
	require.Contains(t, run.Markdown(), "Not ready to merge")

	require.True(t, couldNotLook(Finding{Rule: "ui.unverified"}))
	require.True(t, couldNotLook(Finding{Rule: "ui.anything", NotChecked: true}))
	require.True(t, couldNotLook(Finding{Rule: "security.secret_exposure.not_checked"}))
}
