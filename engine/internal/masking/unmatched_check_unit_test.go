package masking_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// fakeCheckProber is a fake CheckProber for unit tests without a database.
// It simulates the behavior of a real prober but always returns errors
// to simulate "no database connection".
type fakeCheckProber struct{}

func (f *fakeCheckProber) Sample(ctx context.Context, t masking.Table, column masking.ColumnInfo, limit int) ([]*string, error) {
	return nil, &masking.UnprovableError{Reason: "fake prober: no database connection"}
}

func (f *fakeCheckProber) Evaluate(ctx context.Context, t masking.Table, column masking.ColumnInfo, checks []masking.Check, values []*string, wantExample bool) (masking.CheckResult, error) {
	return masking.CheckResult{}, &masking.UnprovableError{Reason: "fake prober: no database connection"}
}

func (f *fakeCheckProber) Admissible(ctx context.Context, t masking.Table, column masking.ColumnInfo, checks []masking.Check, values []*string) ([]*string, error) {
	return nil, &masking.UnprovableError{Reason: "fake prober: no database connection"}
}

// TestUnmatchedCheckNoProber tests that unmatched columns with CHECK constraints
// get a Problem when no prober is available (or prober returns unprovable).
func TestUnmatchedCheckNoProber(t *testing.T) {
	// Table with unmatched NOT NULL text column with non-enumerating check
	table := masking.Table{
		Schema: "public", Name: "fb", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "message", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "fb_message_check", Definition: "CHECK (length(message) BETWEEN 1 AND 2000)", Columns: []string{"message"}},
		},
	}

	// Test with no prober (nil)
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign([]masking.Table{table})

	var msgAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "message" {
			msgAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, msgAssign, "fb.message assignment not found")

	// Without prober: Problem, no transform, not unmatched
	require.Equal(t, "", msgAssign.Transform)
	require.False(t, msgAssign.Unmatched)
	require.NotEmpty(t, msgAssign.Problem)
	require.Contains(t, msgAssign.Problem, "fb_message_check")
	require.Contains(t, msgAssign.Problem, "could not be tested")
	require.Contains(t, msgAssign.Problem, "no database connection")

	// Test with fake prober that returns unprovable
	rs2 := rs.Probing(&fakeCheckProber{})
	assignments2 := rs2.Assign([]masking.Table{table})

	var msgAssign2 *masking.Assignment
	for i := range assignments2 {
		if assignments2[i].Column.Name == "message" {
			msgAssign2 = &assignments2[i]
			break
		}
	}
	require.NotNil(t, msgAssign2, "fb.message assignment not found with fake prober")

	// With fake prober returning unprovable: same Problem
	require.Equal(t, "", msgAssign2.Transform)
	require.False(t, msgAssign2.Unmatched)
	require.NotEmpty(t, msgAssign2.Problem)
	require.Contains(t, msgAssign2.Problem, "fb_message_check")
	require.Contains(t, msgAssign2.Problem, "could not be tested")

	// Verify plan is not runnable
	plan := masking.BuildPlan([]masking.Table{table}, assignments2, "test")
	require.False(t, plan.Runnable())
	require.Len(t, plan.Problems, 1)

	// Verify Undecided lists it
	undecided := masking.Undecided(assignments2)
	require.Len(t, undecided, 1)
	require.Equal(t, "public.fb", undecided[0].Table.String())
	require.Equal(t, "message", undecided[0].Column.Name)

	// Verify DraftRules emits NO rule for it
	draftedRules := masking.DraftRules([]masking.Table{table}, assignments2)
	for _, r := range draftedRules {
		require.NotEqual(t, "public.fb.message", r.Table+"."+r.Column, "drafted file must not contain rule for refused column")
	}
}

// TestUnmatchedCheckNullableWithCheckNoProber tests that an unmatched nullable
// column with a non-enumerating check not mentioning NULL gets nullify
// (the safe default) even without a prober.
func TestUnmatchedCheckNullableWithCheckNoProber(t *testing.T) {
	// Table with unmatched nullable text column with check not mentioning NULL
	table := masking.Table{
		Schema: "public", Name: "bio", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "content", Type: "text", Nullable: true},
		},
		Checks: []masking.Check{
			{Name: "bio_length", Definition: "CHECK (length(content) > 10)", Columns: []string{"content"}},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign([]masking.Table{table})

	var bioAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "content" {
			bioAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, bioAssign, "bio.content assignment not found")

	// Nullable column with check not mentioning NULL -> nullify (safe default)
	require.Equal(t, "nullify", bioAssign.Transform)
	require.True(t, bioAssign.ChecksSatisfied)
	require.Empty(t, bioAssign.Problem)

	// Plan should be runnable
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")
	require.True(t, plan.Runnable())
}

// TestUnmatchedEnumeratedCheckNoProber tests that an unmatched column with
// an enumerated check gets preserve even without a prober.
func TestUnmatchedEnumeratedCheckNoProber(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "cat", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "status", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "cat_status_check", Definition: "CHECK ((status = ANY (ARRAY['a'::text, 'b'::text])))", Columns: []string{"status"}},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign([]masking.Table{table})

	var statusAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "status" {
			statusAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, statusAssign, "cat.status assignment not found")

	// Enumerated check -> preserve
	require.Equal(t, "preserve", statusAssign.Transform)
	require.Empty(t, statusAssign.Problem)

	// Plan should be runnable
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")
	require.True(t, plan.Runnable())
}
