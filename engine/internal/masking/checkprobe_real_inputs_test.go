package masking_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// TestCheckProbe_BuiltInRuleUsesTheColumnsRealValues tests that a BUILT IN
// rule's probe uses the column's real values. Mutation testing showed nothing
// proves this: replacing the Sample call in proveChecks by "no rows" still
// passes every test, because the synthetic fallback usually works.
func TestCheckProbe_BuiltInRuleUsesTheColumnsRealValues(t *testing.T) {
	// NOT NULL text column named body (built in free_text) under
	// CHECK ((length(btrim(body)) > 0))
	table := masking.Table{
		Schema: "public", Name: "posts", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_nonempty", Definition: "CHECK ((length(btrim(body)) > 0))", Columns: []string{"body"}, Expr: "(length(btrim(body)) > 0)"},
		},
	}

	// Two distinct real looking values that satisfy the check.
	real1 := "This is a real post body with some content."
	real2 := "Another genuine article body that is definitely not empty."

	evaluateOutputs := []*string{}
	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{&real1, &real2}, nil
		},
		admissible: func(values []*string) ([]*string, error) {
			// Two real values are below the 64 distinct minimum, so the probe
			// asks for a synthetic top up. Failing it here proves an Admissible
			// error is not fatal: the real inputs are still used.
			return nil, errors.New("admissible failed for the top up")
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			evaluateOutputs = append(evaluateOutputs, values...)
			return masking.CheckResult{OK: true}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body column

	// The assignment should be free_text with ChecksProven true and no Problem.
	require.Equal(t, "free_text", a.Transform)
	require.True(t, a.ChecksProven, "checks should be proven using real values")
	require.Empty(t, a.Problem, "should have no problem")

	// Sample should have been called once with limit 200.
	require.Equal(t, 1, fake.sampleCall, "Sample should be called exactly once")

	// Two distinct real values are fewer than 64, so Admissible is called once
	// for the top up. Its error is not fatal, so the real values were kept.
	require.Equal(t, 1, fake.admissibleCall, "Admissible should be called once to top up fewer than 64 real values")

	// Evaluate should have received outputs that are not equal to either real
	// input and none of which contains either real input as a substring.
	require.Greater(t, len(evaluateOutputs), 0, "Evaluate should have been called with some outputs")
	for _, out := range evaluateOutputs {
		if out == nil {
			continue
		}
		require.NotEqual(t, real1, *out, "output should not equal first real input")
		require.NotEqual(t, real2, *out, "output should not equal second real input")
		require.NotContains(t, *out, real1, "output should not contain first real input as substring")
		require.NotContains(t, *out, real2, "output should not contain second real input as substring")
	}

	// The Problem or Why text must contain neither real input.
	require.NotContains(t, a.Problem, real1)
	require.NotContains(t, a.Problem, real2)
	require.NotContains(t, a.Why, real1)
	require.NotContains(t, a.Why, real2)
}

// TestCheckProbe_EmptySampleFallsBackToAdmissible tests that when Sample
// returns an empty slice, the probe falls back to Admissible for synthetic
// inputs.
func TestCheckProbe_EmptySampleFallsBackToAdmissible(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "posts", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_nonempty", Definition: "CHECK ((length(btrim(body)) > 0))", Columns: []string{"body"}, Expr: "(length(btrim(body)) > 0)"},
		},
	}

	fake := &fakeProber{
		sample: func() ([]*string, error) {
			// Empty table - Sample returns empty slice, no error.
			return []*string{}, nil
		},
		admissible: func(values []*string) ([]*string, error) {
			// Return two synthetic values that satisfy the check.
			s1 := "synthetic one"
			s2 := "synthetic two"
			return []*string{&s1, &s2}, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: true}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body column

	// The column should be proven with free_text.
	require.Equal(t, "free_text", a.Transform)
	require.True(t, a.ChecksProven, "checks should be proven via Admissible fallback")
	require.True(t, a.ChecksSatisfied)
	require.Empty(t, a.Problem)

	// Sample should have been called once.
	require.Equal(t, 1, fake.sampleCall, "Sample should be called once")

	// Admissible should have been called EXACTLY ONCE.
	require.Equal(t, 1, fake.admissibleCall, "Admissible should be called exactly once when Sample returns empty")
}
