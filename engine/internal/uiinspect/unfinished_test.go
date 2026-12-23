package uiinspect

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnfinishedIsWhatWasPlannedAndHasNoAnswer(t *testing.T) {
	require.Empty(t, Unfinished(nil))
	require.Empty(t, Unfinished(&Report{Verdict: "pass", Detail: "0 defects", LeftOut: "The time left over did not reach 3 of 40 further checks.", Missing: []string{
		`Did not press "Sign out" on /: it looks like it destroys state`,
	}}), "a limit of a finished inspection")

	// A defect keeps the verdict at fail, and then nothing else says it stopped.
	require.Equal(t, []string{"The inspection of the interface did not get to: using /plan, /plan on phone"},
		Unfinished(&Report{Verdict: "fail", Unfinished: []string{"using /plan", "/plan on phone"}}))
	require.Contains(t, Unfinished(&Report{Unfinished: []string{"a", "b", "c", "d", "e", "f", "g"}})[0], "e, and 2 more")
}

// The runner fills these fields, so a new name there has to fail here.
func TestTheRunnerStillFillsTheFieldsUnfinishedReads(t *testing.T) {
	src, err := os.ReadFile("../../../runner/src/ui/inspect.ts")
	require.NoError(t, err)
	require.Contains(t, string(src), "unfinished: skipped ? [] : unfinished.map(say), leftOut: say(leftOut)")
}
