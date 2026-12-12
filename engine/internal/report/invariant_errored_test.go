package report

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// An invariant that could not be run has not held. Every workflow passed here,
// so the only thing keeping this run from reading as a pass is the errored
// invariant, and the verdict, headline and held count must all say so.
func erroredInvariantRun() Run {
	return Run{
		Declared:   1,
		Workflows:  []Workflow{{Name: "signup", Verdict: VerdictPass}},
		Invariants: []Invariant{{Name: "no-orphan-orders", Error: "the database refused the connection"}},
	}
}

func TestVerdict_AnErroredInvariantBlocksARunWhoseWorkflowsAllPassed(t *testing.T) {
	require.Equal(t, VerdictBlocked, erroredInvariantRun().Verdict())
}

func TestHeadline_AnErroredInvariantIsNeverSaidToHold(t *testing.T) {
	r := erroredInvariantRun()

	require.NotContains(t, r.Headline(), "held")
	require.Contains(t, r.Headline(), "could not be checked")
	require.NotContains(t, r.passHeadline(), "held", "the pass clause must not count an errored invariant")
}

// The held count beside a checked and held invariant counts only the one that
// was checked. Pins the count, so a change to it cannot quietly count both.
func TestPassHeadline_CountsOnlyTheInvariantsThatHeld(t *testing.T) {
	r := Run{
		Declared:  1,
		Workflows: []Workflow{{Name: "signup", Verdict: VerdictPass}},
		Invariants: []Invariant{
			{Name: "no-orphan-orders", Error: "the database refused the connection", Held: true},
			{Name: "every-order-paid", Held: true},
		},
	}

	require.Contains(t, r.passHeadline(), "and 1 invariant held.")
	require.NotContains(t, r.passHeadline(), "2 invariants")
}

// A violation outranks the error, so a real finding is never softened into
// blocked by an invariant that also could not run.
func TestVerdict_AViolationStillOutranksAnErroredInvariant(t *testing.T) {
	r := erroredInvariantRun()
	r.Invariants = append(r.Invariants, Invariant{Name: "broken", Held: false, Rows: [][]string{{"1"}}, Columns: []string{"id"}})

	require.Equal(t, VerdictFail, r.Verdict())
}
