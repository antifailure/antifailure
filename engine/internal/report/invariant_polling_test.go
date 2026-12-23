package report_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func runWithInvariants(invs ...report.Invariant) report.Run {
	return report.Run{
		Workflows:  []report.Workflow{{Name: "checkout", Verdict: "pass"}},
		Invariants: invs,
	}
}

// A check made once, held, is the line the report has always printed. The
// polling fields must not change a byte of it.
func TestMarkdown_APlainHeldInvariantIsOneUnchangedLine(t *testing.T) {
	md := runWithInvariants(report.Invariant{Name: "no-orphan-orders", Held: true}).Markdown()
	require.Contains(t, md, "Invariants: 1 invariant held.\n\n")
	require.NotContains(t, md, "after")
}

// Held on the first check with a timeout set is still a plain hold: there was
// nothing to wait for, so there is nothing to say about waiting.
func TestMarkdown_APolledInvariantThatHeldOnItsFirstCheckIsPlain(t *testing.T) {
	md := runWithInvariants(report.Invariant{Name: "jobs-finish", Held: true, Attempts: 1}).Markdown()
	require.Contains(t, md, "Invariants: 1 invariant held.\n\n")
	require.NotContains(t, md, "checks")
}

// Held after polling keeps the one line and adds a sentence that names the
// invariant and the time, so a reader sees the check was given time to pass.
func TestMarkdown_APolledInvariantThatHeldNamesTheChecksAndTheTime(t *testing.T) {
	md := runWithInvariants(report.Invariant{
		Name: "jobs-finish", Held: true, Attempts: 3, Waited: 2430 * time.Millisecond,
	}).Markdown()
	require.Contains(t, md, "Invariants: 1 invariant held.\n\n"+
		"Invariant `jobs-finish` held after 3 checks in 2.4s.\n\n")
}

// Never held names the timeout it was given and how many times it was read,
// then shows the rows the last read found.
func TestMarkdown_ANeverHeldInvariantSaysItWasGivenTheTimeoutAndHowOftenItWasRead(t *testing.T) {
	md := runWithInvariants(report.Invariant{
		Name: "jobs-finish", Description: "Every job reaches done.",
		Columns: []string{"id"}, Rows: [][]string{{"7"}},
		Attempts: 31, Waited: 30*time.Second + 4*time.Millisecond, TimedOut: true,
	}).Markdown()
	require.Contains(t, md, "**Invariant `jobs-finish` does not hold after 30s (31 checks).** Every job reaches done.")
	require.Contains(t, md, "| id |")
	require.Contains(t, md, "| 7 |")
	require.NotContains(t, md, "Invariants: ")
}

// An invariant that could not be checked after several polls says how many were
// made, and keeps the statement of which policy key decides whether it counts.
func TestMarkdown_AnErrorDuringPollingSaysHowManyChecksWereMade(t *testing.T) {
	md := runWithInvariants(report.Invariant{
		Name: "jobs-finish", Error: "AF-AGT-010 Invariant jobs-finish did not finish.", Attempts: 4,
	}).Markdown()
	require.Contains(t, md, "Invariant `jobs-finish` could not be checked (after 4 checks): AF-AGT-010")
	require.Contains(t, md, "The policy.unevaluated setting in antifailure.yaml decides whether this fails the check.")
}

// A violation without polling keeps its old heading exactly.
func TestMarkdown_AViolationWithoutPollingKeepsItsOldHeading(t *testing.T) {
	md := runWithInvariants(report.Invariant{
		Name: "no-orphan-orders", Description: "Every order belongs to a user.",
		Columns: []string{"order_id"}, Rows: [][]string{{"900"}},
	}).Markdown()
	require.Contains(t, md, "**Invariant `no-orphan-orders` does not hold.** Every order belongs to a user.")
	require.NotContains(t, md, "after")
}

// The duration text is read by people, so it is tenths of a second above one
// second and milliseconds below it, never a raw nanosecond count.
func TestFormatWait_ReadsAsAPersonWouldSayIt(t *testing.T) {
	cases := map[time.Duration]string{
		0:                                   "0s",
		500 * time.Millisecond:              "500ms",
		2430 * time.Millisecond:             "2.4s",
		2450 * time.Millisecond:             "2.5s",
		30 * time.Second:                    "30s",
		30*time.Second + 4*time.Millisecond: "30s",
		time.Minute:                         "1m0s",
	}
	for in, want := range cases {
		require.Equal(t, want, report.FormatWait(in), in.String())
	}
}
