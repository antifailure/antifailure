package cli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
	"github.com/antifailure/antifailure/engine/internal/env"
)

// These tests read the terminal lines a person reads for each way a polled
// invariant can end. The plain line is the one that must not change: a manifest
// that never sets a timeout prints exactly what it printed before polling.

func printedInvariants(t *testing.T, results ...env.InvariantResult) string {
	t.Helper()
	out := cli.PrintInvariantsForTest(results)
	t.Log("\n" + out)
	require.NotContains(t, out, "\u2014", "an em dash reached the terminal")
	return out
}

func TestPrintInvariants_APlainHeldInvariantKeepsItsOldLine(t *testing.T) {
	out := printedInvariants(t, env.InvariantResult{Name: "no-orphan-orders", Held: true, DurationMs: 12})
	require.Contains(t, out, "no-orphan-orders")
	require.Contains(t, out, "held in 12ms")
	require.NotContains(t, out, "after", "a check made once must not claim it waited")
}

func TestPrintInvariants_APolledInvariantThatHeldSaysChecksAndTime(t *testing.T) {
	out := printedInvariants(t, env.InvariantResult{
		Name: "jobs-finish", Held: true, DurationMs: 4, Attempts: 3, WaitedMs: 2430,
	})
	require.Contains(t, out, "jobs-finish")
	require.Contains(t, out, "held after 3 checks in 2.4s")
	require.NotContains(t, out, "held in")
}

func TestPrintInvariants_APolledInvariantThatHeldOnItsFirstCheckReadsAsAPlainHold(t *testing.T) {
	out := printedInvariants(t, env.InvariantResult{
		Name: "jobs-finish", Held: true, DurationMs: 12, Attempts: 1,
	})
	require.Contains(t, out, "held in 12ms")
	require.NotContains(t, out, "checks")
}

func TestPrintInvariants_ANeverHeldInvariantSaysItWasAskedForTheTimeoutAndHowOften(t *testing.T) {
	out := printedInvariants(t, env.InvariantResult{
		Name: "jobs-finish", Description: "Every job reaches done.",
		Columns: []string{"id", "state"}, Rows: [][]string{{"7", "queued"}},
		Attempts: 31, WaitedMs: 30000, TimedOut: true,
	})
	require.Contains(t, out, "jobs-finish")
	require.Contains(t, out, "does not hold after 30s (31 checks)")
	require.Contains(t, out, "Every job reaches done.")
	require.Contains(t, out, "7  queued", "the last poll's rows are the evidence")
}

func TestPrintInvariants_AViolatedInvariantWithoutPollingIsUnchanged(t *testing.T) {
	out := printedInvariants(t, env.InvariantResult{
		Name: "no-orphan-orders", Columns: []string{"order_id"}, Rows: [][]string{{"900"}},
	})
	require.Contains(t, out, "does not hold")
	require.NotContains(t, out, "after")
	require.NotContains(t, out, "checks")
}

func TestPrintInvariants_AnErrorDuringPollingSaysHowManyChecksWereMade(t *testing.T) {
	out := printedInvariants(t, env.InvariantResult{
		Name: "jobs-finish", Error: "AF-AGT-011 Invariant jobs-finish is not read only.", Attempts: 4,
	})
	require.Contains(t, out, "could not be checked (after 4 checks)")
	require.Contains(t, out, "AF-AGT-011")
}

func TestPrintInvariants_AnErrorWithoutPollingIsUnchanged(t *testing.T) {
	out := printedInvariants(t, env.InvariantResult{Name: "x", Error: "the database did not answer"})
	require.Contains(t, out, "could not be checked")
	require.NotContains(t, out, "after")
	require.True(t, strings.Contains(out, "the database did not answer"))
}
