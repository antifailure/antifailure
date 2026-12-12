package masking_test

import (
	"bytes"
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// failCountPattern matches the counts proveChecks writes into a tried entry.
var failCountPattern = regexp.MustCompile(`fails: (\d+) of (\d+) sampled values rejected`)

// requireFailCountsFromSample asserts that every "fails: R of T sampled values
// rejected" count in text has R == T and T >= minSample. The counts must come
// from the probe's sample, so T is at least the number of real values.
func requireFailCountsFromSample(t *testing.T, text string, minSample int) {
	t.Helper()
	matches := failCountPattern.FindAllStringSubmatch(text, -1)
	require.NotEmpty(t, matches, "the text should carry a fails count")
	for _, m := range matches {
		rejected, err := strconv.Atoi(m[1])
		require.NoError(t, err)
		total, err := strconv.Atoi(m[2])
		require.NoError(t, err)
		require.Equal(t, total, rejected, "every sampled value was rejected: %s", m[0])
		require.GreaterOrEqual(t, total, minSample, "the count should come from the probe's sample: %s", m[0])
	}
}

// topUpAssignment is a NOT NULL text column with a CHECK that does not
// enumerate values, assigned free_text, so proveChecks has candidates to try.
func topUpAssignment() (masking.Assignment, masking.ColumnInfo, []masking.Check) {
	col := masking.ColumnInfo{Name: "body", Type: "text", Nullable: false}
	checks := []masking.Check{
		{Name: "body_check", Definition: "CHECK (body <> 'x')", Columns: []string{"body"}, Expr: "body <> 'x'"},
	}
	table := masking.Table{
		Schema: "public", Name: "notes", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{{Name: "id", Type: "integer"}, col},
		Checks:  checks,
	}
	return masking.Assignment{Table: table, Column: col, Transform: "free_text"}, col, checks
}

// topUpRealValues are three distinct real values, fewer than the 64 that
// trigger the synthetic top up.
func topUpRealValues() []*string {
	a := "alpha one"
	b := "beta two"
	c := "gamma three"
	return []*string{&a, &b, &c}
}

// topUpKey is a fixed probe key for the tests; the key is not under test.
func topUpKey(t *testing.T) *masking.Key {
	t.Helper()
	k, err := masking.NewKeyFromBytes(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	return k
}

// TestTopUp_CandidatePassingOnlyTheRealValuesIsRejected: a candidate that
// passes on the three real values and fails on the synthetic ones must not be
// proved. Without the top up the three real outputs pass and free_text wins.
func TestTopUp_CandidatePassingOnlyTheRealValuesIsRejected(t *testing.T) {
	a, cc, checks := topUpAssignment()
	real := topUpRealValues()
	fake := &fakeProber{
		sample: func() ([]*string, error) { return real, nil },
		// Passes only when it is asked about the three real values.
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			if len(values) <= len(real) {
				return masking.CheckResult{OK: true, Total: len(values)}, nil
			}
			return masking.CheckResult{OK: false, Rejected: len(values), Total: len(values)}, nil
		},
	}

	winner, tried, err := masking.ProveChecks(context.Background(), fake, a, cc, checks, topUpKey(t))
	require.NoError(t, err)
	require.Empty(t, winner, "free_text passed only on the three real values and must be rejected")
	require.Equal(t, 1, fake.sampleCall)
	require.Equal(t, 1, fake.admissibleCall, "the synthetic top up should run for three real values")

	// The free_text entry reports a count from the larger sample.
	var freeText string
	for _, entry := range tried {
		if strings.HasPrefix(entry, "free_text (") {
			freeText = entry
		}
	}
	require.NotEmpty(t, freeText, "free_text should be in the tried list")
	requireFailCountsFromSample(t, freeText, 4)

	// No real value appears in what the probe reports.
	for _, entry := range tried {
		for _, v := range real {
			require.NotContains(t, entry, *v)
		}
	}
}

// TestTopUp_CandidatePassingEverythingIsEvaluatedOnAtLeast64Outputs: a
// candidate that passes is accepted, and it was evaluated on at least 64
// distinct outputs, which the top up provides for three real values.
func TestTopUp_CandidatePassingEverythingIsEvaluatedOnAtLeast64Outputs(t *testing.T) {
	a, cc, checks := topUpAssignment()
	real := topUpRealValues()
	var evaluated []int
	fake := &fakeProber{
		sample: func() ([]*string, error) { return real, nil },
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			evaluated = append(evaluated, len(values))
			return masking.CheckResult{OK: true, Total: len(values)}, nil
		},
	}

	winner, tried, err := masking.ProveChecks(context.Background(), fake, a, cc, checks, topUpKey(t))
	require.NoError(t, err)
	require.Equal(t, "free_text", winner)
	require.Empty(t, tried)
	require.Len(t, evaluated, 1, "the first candidate that passes is the only one evaluated")
	require.GreaterOrEqual(t, evaluated[0], 64, "the candidate should be evaluated on at least 64 outputs")
}

// TestTopUp_NoTopUpAtTheRealMinimum: 64 distinct real values need no
// synthetic inputs, so Admissible is not called.
func TestTopUp_NoTopUpAtTheRealMinimum(t *testing.T) {
	a, cc, checks := topUpAssignment()
	var real []*string
	for i := 0; i < 64; i++ {
		s := "real value " + strconv.Itoa(i)
		real = append(real, &s)
	}
	fake := &fakeProber{
		sample: func() ([]*string, error) { return real, nil },
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: true, Total: len(values)}, nil
		},
	}

	winner, _, err := masking.ProveChecks(context.Background(), fake, a, cc, checks, topUpKey(t))
	require.NoError(t, err)
	require.Equal(t, "free_text", winner)
	require.Equal(t, 0, fake.admissibleCall, "64 distinct real values need no synthetic top up")
}
