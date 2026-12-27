package uiinspect

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnfinishedIsWhatWasPlannedAndHasNoAnswer(t *testing.T) {
	require.Empty(t, Unfinished(nil))
	require.Empty(t, Unfinished(&Report{Verdict: "pass", Detail: "0 defects", Missing: []string{
		`Did not press "Sign out" on /: it looks like it destroys state`,
	}}), "a limit of a finished inspection")
	walked := &Report{Verdict: "pass", Detail: "0 defects"}
	walked.Walks.Taken, walked.Walks.Ended = 160, "budget"
	require.Empty(t, Unfinished(walked), "longer walks that were ended leave nothing without an answer")

	late := "The time ran out before 3 of 40 checks, starting with zoom."
	broke := "Did not finish the walk through /plan: the page closed"
	require.Equal(t, []string{late, broke}, Unfinished(&Report{Verdict: "pass", Missing: []string{late, broke}}))

	// A tab that never opened, by the words of the runner's test ui_opening.
	unseen := "Did not finish every check, because the browser did not finish opening a tab within 15 seconds, 2 times."
	require.Equal(t, []string{unseen}, Unfinished(&Report{Verdict: "pass", Missing: []string{
		`Could not take "Prices" on /: the browser did not finish opening a tab within 15 seconds`, unseen,
	}}))

	// A defect keeps the verdict at fail, and then nothing else says it stopped.
	require.Len(t, Unfinished(&Report{Verdict: "fail", Detail: "The inspection stopped: the browser closed 1 defect"}), 1)
}

// The runner writes these sentences, so a new wording there has to fail here.
func TestTheRunnerStillWritesTheSentencesUnfinishedReads(t *testing.T) {
	src, err := os.ReadFile("../../../runner/src/ui/inspect.ts")
	require.NoError(t, err)
	for _, s := range append([]string{inspectionStopped}, cutShort...) {
		require.Contains(t, string(src), "`"+s)
	}
}
