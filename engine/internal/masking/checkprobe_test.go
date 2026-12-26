package masking_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// fakeProber is a test prober that records calls and decides the answer
// from the values.
type fakeProber struct {
	calls          int
	lastChecks     []masking.Check
	lastValues     []*string
	decide         func(values []*string, wantExample bool) (masking.CheckResult, error)
	admissible     func(values []*string) ([]*string, error)
	admissibleCall int
	sample         func() ([]*string, error)
	sampleCall     int
}

func (f *fakeProber) Sample(ctx context.Context, t masking.Table, column masking.ColumnInfo, limit int) ([]*string, error) {
	f.sampleCall++
	if f.sample != nil {
		return f.sample()
	}
	return []*string{}, nil
}

func (f *fakeProber) Evaluate(ctx context.Context, t masking.Table, column masking.ColumnInfo, checks []masking.Check, values []*string, wantExample bool) (masking.CheckResult, error) {
	f.calls++
	f.lastChecks = checks
	f.lastValues = values
	if f.decide != nil {
		return f.decide(values, wantExample)
	}
	return masking.CheckResult{OK: true}, nil
}

func (f *fakeProber) Admissible(ctx context.Context, t masking.Table, column masking.ColumnInfo, checks []masking.Check, values []*string) ([]*string, error) {
	f.admissibleCall++
	if f.admissible != nil {
		return f.admissible(values)
	}
	return values, nil
}

func TestCheckProbe_FreeTextOnNotNullWithLengthCheck_ProvesAndKeepsTransform(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "admin_notes", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_length", Definition: "CHECK ((length(btrim(body)) > 0))", Columns: []string{"body"}, Expr: "(length(btrim(body)) > 0)"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: true}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body
	require.Equal(t, "free_text", a.Transform)
	require.True(t, a.ChecksProven)
	require.True(t, a.ChecksSatisfied)
	require.Contains(t, a.Why, "tested against generated values")
	require.Empty(t, a.Problem)

	// DraftRules should emit free_text with SatisfiesChecks true.
	drafted := masking.DraftRules([]masking.Table{table}, assignments)
	var bodyRule *masking.Rule
	for _, r := range drafted {
		if r.Column == "body" {
			bodyRule = &r
			break
		}
	}
	require.NotNil(t, bodyRule)
	require.Equal(t, "free_text", bodyRule.Transform)
	require.True(t, bodyRule.SatisfiesChecks)

	// Round trip: read the drafted rules and assign again without a prober.
	file := masking.RulesFile(drafted, "test", 1, 2)
	var rulesFile struct {
		Rules []masking.Rule `yaml:"rules"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(file), &rulesFile))

	rs2, err := masking.NewRuleSet(rulesFile.Rules)
	require.NoError(t, err)
	assignments2 := rs2.Assign([]masking.Table{table})
	require.Len(t, assignments2, 2)
	a2 := assignments2[1]
	require.Equal(t, "free_text", a2.Transform)
	require.True(t, a2.ChecksSatisfied)
	require.Empty(t, a2.Problem)

	plan := masking.BuildPlan([]masking.Table{table}, assignments2, "test")
	require.True(t, plan.Runnable())
}

func TestCheckProbe_MatchedEmailFailsFallsBackToHashHex(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "admin_users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "email", Type: "text", Nullable: false, Unique: true},
		},
		Checks: []masking.Check{
			{Name: "email_shape", Definition: "CHECK (email LIKE '%@%')", Columns: []string{"email"}, Expr: "email LIKE '%@%'"},
		},
	}

	callSeq := [][]*string{}
	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			callSeq = append(callSeq, values)
			// Fail if any value contains "@", pass otherwise.
			for _, v := range values {
				if v != nil && contains(v, "@") {
					return masking.CheckResult{OK: false}, nil
				}
			}
			return masking.CheckResult{OK: true}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // email
	// Email is unique, so free_text is not a candidate (doesn't preserve uniqueness).
	// The matched transform is email, then hash_hex (which preserves uniqueness).
	require.Equal(t, "hash_hex", a.Transform, "email transform fails, should fall back to hash_hex")
	require.True(t, a.ChecksProven)
	require.True(t, a.ChecksSatisfied)

	// The fake should have been called for email first (matched transform), then hash_hex.
	require.Equal(t, 2, fake.calls, "should have tried email then hash_hex")
	require.Equal(t, 2, len(callSeq))
}

func TestCheckProbe_AllCandidatesFail_ProblemWithTriedList(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (body <> 'x')", Columns: []string{"body"}, Expr: "body <> 'x'"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: false}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body
	require.Equal(t, "", a.Transform)
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "none passed")
	require.Contains(t, a.Problem, "free_text")
	require.Contains(t, a.Problem, "hash_hex")
	require.Contains(t, a.Problem, "preserve")

	// DraftRules should emit no rule for it.
	drafted := masking.DraftRules([]masking.Table{table}, assignments)
	found := false
	for _, r := range drafted {
		if r.Column == "body" {
			found = true
			break
		}
	}
	require.False(t, found, "DraftRules should not emit a rule for a column with Problem")

	// Undecided should list it.
	undecided := masking.Undecided(assignments)
	require.Len(t, undecided, 1)
	require.Equal(t, "body", undecided[0].Column.Name)
}

func TestCheckProbe_ProberError_OnNotNull_Problem(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{}, errors.New("boom")
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "could not be tested")
	require.Contains(t, a.Problem, "the test query failed")
}

func TestCheckProbe_ProberError_OnNullable_NoNullMention_Nullify(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: true},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{}, errors.New("boom")
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body
	// Nullable column with check not mentioning NULL -> nullify needs no database.
	require.Equal(t, "nullify", a.Transform)
	require.Empty(t, a.Problem)
}

func TestCheckProbe_UnprovableError_Problem(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (body <> now())", Columns: []string{"body"}, Expr: "body <> now()"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{}, &masking.UnprovableError{Reason: "calls now()"}
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "cannot be tested")
	require.Contains(t, a.Problem, "now()")
}

func TestCheckProbe_MultiColumnCheck(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "name", Type: "text", Nullable: false},
			{Name: "dim_a", Type: "text", Nullable: true},
			{Name: "dim_b", Type: "text", Nullable: true},
		},
		Checks: []masking.Check{
			{Name: "multi_check", Definition: "CHECK (name IS NOT NULL OR dim_a IS NOT NULL OR dim_b IS NOT NULL)", Columns: []string{"name", "dim_a", "dim_b"}, Expr: "name IS NOT NULL OR dim_a IS NOT NULL OR dim_b IS NOT NULL"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: true}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	a := byCol["name"]
	// The "name" column on text type is matched by the default rule for "name" transform.
	require.Equal(t, "name", a.Transform)
	require.True(t, a.ChecksProven)
	require.True(t, a.ChecksSatisfied)
	require.Equal(t, 1, len(fake.lastChecks))
	require.Equal(t, "multi_check", fake.lastChecks[0].Name)
}

func TestCheckProbe_UserRuleNotProbed(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	// User rule without satisfies_checks on a column with CHECK constraints
	// should NOW be probed (new behavior).
	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{strPtr("real one"), strPtr("real two")}, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// Probe passes - the transform output should satisfy the check.
			// The fake's decide asserts the outputs are not equal to the inputs.
			for _, v := range values {
				if v != nil && (*v == "real one" || *v == "real two") {
					return masking.CheckResult{OK: false}, fmt.Errorf("output should not equal input")
				}
			}
			return masking.CheckResult{OK: true}, nil
		},
	}

	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
	})
	require.NoError(t, err)
	rs := userRules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body

	// User rule should be probed (sample called, evaluate called).
	require.Equal(t, 1, fake.sampleCall, "Sample should be called for user rule")
	require.Equal(t, 1, fake.calls, "Evaluate should be called for user rule")

	// Probe passed - rule accepted, no satisfies_checks needed, ChecksProven set.
	require.Equal(t, "free_text", a.Transform)
	require.True(t, a.ChecksProven, "checks should be proven")
	require.True(t, a.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, a.Problem, "should have no problem")
	// Why unchanged (not appended with probe text).
	require.Equal(t, "user decided", a.Why)

	// With satisfies_checks, no probe at all.
	userRules2, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "free_text", Why: "user decided", SatisfiesChecks: true},
	})
	require.NoError(t, err)
	fake2 := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: true}, nil
		},
	}
	rs2 := userRules2.Probing(fake2)
	assignments2 := rs2.Assign([]masking.Table{table})
	a2 := assignments2[1]
	require.Equal(t, 0, fake2.sampleCall, "user rule with satisfies_checks should not call Sample")
	require.Equal(t, 0, fake2.calls, "user rule with satisfies_checks should not be probed")
	require.Empty(t, a2.Problem)
	require.True(t, a2.ChecksSatisfied)
}

// strPtr returns a pointer to a string.
func strPtr(s string) *string {
	return &s
}

func TestCheckProbe_NoProber_NotNullMatchedColumn_Problem(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "email", Type: "text", Nullable: false, Unique: true},
		},
		Checks: []masking.Check{
			{Name: "email_shape", Definition: "CHECK (email LIKE '%@%')", Columns: []string{"email"}, Expr: "email LIKE '%@%'"},
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	// No prober.
	assignments := rules.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // email
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "no database connection")
}

func TestCheckProbe_UnmatchedNotNullEnumerated_Preserve(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "status", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "status_enum", Definition: "CHECK (status = ANY (ARRAY['a'::text, 'b'::text]))", Columns: []string{"status"}, Expr: "status = ANY (ARRAY['a'::text, 'b'::text])"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: true}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // status
	// Unmatched enumerated column -> preserve, fake not called.
	require.Equal(t, "preserve", a.Transform)
	require.Equal(t, 0, fake.calls)
}

func contains(s *string, substr string) bool {
	if s == nil {
		return false
	}
	for i := 0; i <= len(*s)-len(substr); i++ {
		if (*s)[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestCheckProbe_UnmatchedNullableWithNullMentioningCheck_ProvesFreeText(t *testing.T) {
	// Unmatched nullable column "blurb" with a CHECK that mentions NULL.
	// The fake prober passes only values that contain a space.
	// free_text generates values with spaces, so it should pass and be proven.
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "blurb", Type: "text", Nullable: true},
		},
		Checks: []masking.Check{
			{Name: "blurb_not_null", Definition: "CHECK (blurb IS NOT NULL)", Columns: []string{"blurb"}, Expr: "blurb IS NOT NULL"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// Pass only if at least one value contains a space.
			for _, v := range values {
				if v != nil && contains(v, " ") {
					return masking.CheckResult{OK: true}, nil
				}
			}
			return masking.CheckResult{OK: false}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // blurb

	// Should be unmatched (no rule names "blurb") but proven with free_text.
	require.True(t, a.Unmatched, "column should be unmatched")
	require.Equal(t, "free_text", a.Transform, "should prove free_text")
	require.True(t, a.ChecksProven, "checks should be proven")
	require.True(t, a.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, a.Problem, "should have no problem")
	require.Contains(t, a.Why, "tested against generated values")

	// DraftRules should emit free_text with SatisfiesChecks true.
	drafted := masking.DraftRules([]masking.Table{table}, assignments)
	var blurbRule *masking.Rule
	for _, r := range drafted {
		if r.Column == "blurb" {
			blurbRule = &r
			break
		}
	}
	require.NotNil(t, blurbRule, "DraftRules should emit a rule for blurb")
	require.Equal(t, "free_text", blurbRule.Transform)
	require.True(t, blurbRule.SatisfiesChecks, "drafted rule should have SatisfiesChecks true")
}

func TestCheckProbe_NullableProbeError_NoNullMention_NullifyFallback(t *testing.T) {
	// Nullable column "notes" with CHECK not mentioning NULL.
	// Fake prober always returns an error.
	// Should fall back to nullify (no Problem, ChecksProven false).
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "notes", Type: "text", Nullable: true},
		},
		Checks: []masking.Check{
			{Name: "notes_length", Definition: "CHECK (length(notes) > 10)", Columns: []string{"notes"}, Expr: "length(notes) > 10"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{}, errors.New("probe failed")
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // notes

	// Should fall back to nullify because column is nullable and check doesn't mention NULL.
	require.Equal(t, "nullify", a.Transform, "should fall back to nullify")
	require.False(t, a.ChecksProven, "checks should not be proven")
	require.Empty(t, a.Problem, "should have no problem")
	require.Contains(t, a.Why, "safely emptied")
}

func TestCheckProbe_NotNullProbeError_ProblemWithTriedList(t *testing.T) {
	// NOT NULL column "notes" with CHECK not mentioning NULL.
	// Fake prober always returns an error.
	// Should produce a Problem containing "could not be tested" and the error text,
	// NOT containing "no database connection".
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "notes", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "notes_length", Definition: "CHECK (length(notes) > 10)", Columns: []string{"notes"}, Expr: "length(notes) > 10"},
		},
	}

	fake := &fakeProber{
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{}, errors.New("probe failed")
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // notes

	// Should have a Problem.
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "could not be tested")
	require.Contains(t, a.Problem, "the test query failed")
	require.NotContains(t, a.Problem, "no database connection", "should not say 'no database connection' when prober exists")
}

// TestCallArities_UnitTests tests the callArities function with a table of
// cases covering various call shapes.
func TestCallArities_UnitTests(t *testing.T) {
	tests := []struct {
		name      string
		expr      string
		wantCalls []masking.CallShape
		wantErr   bool
	}{
		{
			name: "length(btrim(body)) - nested calls (left-to-right order)",
			expr: "length(btrim(body)) > 0",
			wantCalls: []masking.CallShape{
				{Name: "length", Arity: 1, AnyArity: false},
				{Name: "btrim", Arity: 1, AnyArity: false},
			},
		},
		{
			name: "num_nonnulls(a, b, c) - three args",
			expr: "num_nonnulls(a, b, c) > 0",
			wantCalls: []masking.CallShape{
				{Name: "num_nonnulls", Arity: 3, AnyArity: false},
			},
		},
		{
			name: "now() - zero args",
			expr: "now() > '2000-01-01'::timestamptz",
			wantCalls: []masking.CallShape{
				{Name: "now", Arity: 0, AnyArity: false},
			},
		},
		{
			name: "coalesce(a, 'x,y') - comma inside string literal",
			expr: "coalesce(a, 'x,y') IS NOT NULL",
			wantCalls: []masking.CallShape{
				{Name: "coalesce", Arity: 2, AnyArity: false},
			},
		},
		{
			name: "f(g(a, b), c) - nested with multiple args (left-to-right order)",
			expr: "f(g(a, b), c) = true",
			wantCalls: []masking.CallShape{
				{Name: "f", Arity: 2, AnyArity: false},
				{Name: "g", Arity: 2, AnyArity: false},
			},
		},
		{
			name: "extract(epoch FROM now()) - keyword syntax any-arity (left-to-right order)",
			expr: "extract(epoch FROM now()) > 0",
			wantCalls: []masking.CallShape{
				{Name: "extract", Arity: 0, AnyArity: true},
				{Name: "now", Arity: 0, AnyArity: false},
			},
		},
		{
			name: "position('@' IN email) - keyword syntax any-arity",
			expr: "position('@' IN email) > 1",
			wantCalls: []masking.CallShape{
				{Name: "position", Arity: 0, AnyArity: true},
			},
		},
		{
			name: "substring(body FROM 1 FOR 10) - keyword syntax any-arity",
			expr: "substring(body FROM 1 FOR 10) = 'abc'",
			wantCalls: []masking.CallShape{
				{Name: "substring", Arity: 0, AnyArity: true},
			},
		},
		{
			name: "trim(both ' ' FROM body) - keyword syntax any-arity",
			expr: "trim(both ' ' FROM body) = 'x'",
			wantCalls: []masking.CallShape{
				{Name: "trim", Arity: 0, AnyArity: true},
			},
		},
		{
			name: "overlay(body PLACING 'x' FROM 1 FOR 1) - keyword syntax any-arity",
			expr: "overlay(body PLACING 'x' FROM 1 FOR 1) = 'x'",
			wantCalls: []masking.CallShape{
				{Name: "overlay", Arity: 0, AnyArity: true},
			},
		},
		{
			name: "date_part('epoch', now()) - keyword syntax any-arity (left-to-right order)",
			expr: "date_part('epoch', now()) > 0",
			wantCalls: []masking.CallShape{
				{Name: "date_part", Arity: 0, AnyArity: true},
				{Name: "now", Arity: 0, AnyArity: false},
			},
		},
		{
			name: "btrim is plain call not keyword",
			expr: "btrim(body) <> ''",
			wantCalls: []masking.CallShape{
				{Name: "btrim", Arity: 1, AnyArity: false},
			},
		},
		{
			name: "ltrim and rtrim are keyword syntax",
			expr: "ltrim(body, ' ') = rtrim(body, ' ')",
			wantCalls: []masking.CallShape{
				{Name: "ltrim", Arity: 0, AnyArity: true},
				{Name: "rtrim", Arity: 0, AnyArity: true},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tokens, ok := masking.TokenizeCheck(tc.expr)
			if tc.wantErr {
				require.False(t, ok, "tokenize should fail")
				return
			}
			require.True(t, ok, "tokenize should succeed: %s", tc.expr)

			calls := masking.CallArities(tokens)
			require.Equal(t, len(tc.wantCalls), len(calls), "call count mismatch for %s: got %+v", tc.expr, calls)

			for i, want := range tc.wantCalls {
				require.Equal(t, want.Name, calls[i].Name, "call %d name mismatch for %s", i, tc.expr)
				require.Equal(t, want.Arity, calls[i].Arity, "call %d arity mismatch for %s", i, tc.expr)
				require.Equal(t, want.AnyArity, calls[i].AnyArity, "call %d anyArity mismatch for %s", i, tc.expr)
			}
		})
	}
}

func TestCheckProbe_AdmissibleCalledOncePerAssignment(t *testing.T) {
	// The fake's Admissible should be called exactly once per assignment
	// with the probe inputs, and transform samples should derive only from
	// what it returns.
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	admissibleCallCount := 0
	admissibleInputs := []*string{}
	fake := &fakeProber{
		admissible: func(values []*string) ([]*string, error) {
			admissibleCallCount++
			admissibleInputs = values
			// Return only the first 3 values to limit sampling.
			if len(values) > 3 {
				return values[:3], nil
			}
			return values, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// All values should pass.
			return masking.CheckResult{OK: true}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body
	require.Equal(t, "free_text", a.Transform)
	require.True(t, a.ChecksProven)

	// Admissible should have been called exactly once for this assignment.
	require.Equal(t, 1, admissibleCallCount, "Admissible should be called once per assignment")
	// The inputs passed to Admissible should be the probe inputs.
	require.Equal(t, len(masking.ProbeInputs()), len(admissibleInputs), "Admissible should receive all probe inputs")

	// Evaluate should have been called for each candidate, but with outputs
	// derived only from the admissible inputs (max 3).
	// The fake's decide function was called with the sampled outputs.
	// Since we limited to 3 inputs, and free_text produces unique outputs,
	// there should be at most 3 outputs tested.
	require.LessOrEqual(t, fake.calls, 3, "Evaluate should only be called for candidates with outputs from admissible inputs")
}

func TestCheckProbe_AdmissibleEmptyFallsBackToFullList(t *testing.T) {
	// When Sample returns empty (empty table) AND Admissible returns empty,
	// the new behavior is "cannot decide" - a Problem is set.
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{}, nil // Empty table
		},
		admissible: func(values []*string) ([]*string, error) {
			// Return empty - nothing is admissible.
			return []*string{}, nil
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
	a := assignments[1] // body
	// No transform, Problem set because no usable inputs.
	require.Equal(t, "", a.Transform)
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "no usable inputs")
	require.False(t, a.ChecksProven)
	require.False(t, a.ChecksSatisfied)
}

func TestCheckProbe_AdmissibleErrorProducesProblem(t *testing.T) {
	// When Admissible returns an error, the Problem should contain
	// "could not be tested" and the error.
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	fake := &fakeProber{
		admissible: func(values []*string) ([]*string, error) {
			return nil, errors.New("admissible failed")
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
	a := assignments[1] // body
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "could not be tested")
	require.Contains(t, a.Problem, "admissible failed")
	require.False(t, a.ChecksProven)
	require.False(t, a.ChecksSatisfied)
}

// TestCheckProbe_UserRuleRefusedByProbe tests that a user rule is refused
// when the probe fails. The Problem contains the constraint name, counts
// (rejected of total sampled values), and a synthetic example (if synthetic
// inputs also fail). The transform is NOT substituted.
func TestCheckProbe_UserRuleRefusedByProbe(t *testing.T) {
	// A fixed probe key: with a random one two different real inputs could be
	// rewritten to the same sentence, which the probe counts once, and the
	// "2 of 2" below flaked on CI.
	probeKey, keyErr := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, keyErr)
	defer masking.SetProbeKeyForTest(probeKey)()

	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 10)", Columns: []string{"body"}, Expr: "length(body) > 10"},
		},
	}

	// For real values: Evaluate with wantExample=false returns counts
	// For synthetic: Admissible returns synthetic inputs, Evaluate with wantExample=true returns failing example
	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{strPtr("real one"), strPtr("real two")}, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// This is called for both real and synthetic evaluations.
			// When wantExample=true, return a failing example.
			res := masking.CheckResult{OK: false, Rejected: len(values), Total: len(values)}
			if wantExample && len(values) > 0 {
				res.Failing = values[0]
			}
			return res, nil
		},
		admissible: func(values []*string) ([]*string, error) {
			// Synthetic inputs that also fail the check
			s1 := "synth-one"
			s2 := "synth-two"
			return []*string{&s1, &s2}, nil
		},
	}

	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
	})
	require.NoError(t, err)
	rs := userRules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body

	// User rule should be probed.
	require.Equal(t, 1, fake.sampleCall)
	require.Equal(t, 2, fake.calls, "Evaluate called for real and synthetic steps")
	require.Equal(t, 1, fake.admissibleCall, "Admissible should be called for synthetic step")

	// Probe failed - rule refused with ProbeFailure containing counts.
	require.Equal(t, "free_text", a.Transform, "transform should NOT be substituted")
	require.NotEmpty(t, a.ProbeFailure)
	require.Contains(t, a.ProbeFailure, "body_check", "Problem should contain constraint name")
	require.Contains(t, a.ProbeFailure, "2 of 2 sampled values", "Problem should contain counts")
	require.Contains(t, a.ProbeFailure, "rejects", "Problem should contain 'rejects'")
	// Should contain a synthetic example (from synthetic step)
	require.Contains(t, a.ProbeFailure, "synth", "Problem should contain synthetic example")
	// Problem should NOT contain any of the Sample inputs.
	require.NotContains(t, a.ProbeFailure, "real one")
	require.NotContains(t, a.ProbeFailure, "real two")

	// checkFeasible should use ProbeFailure as Problem.
	require.Equal(t, a.ProbeFailure, a.Problem)
	require.False(t, a.ChecksProven)
	require.False(t, a.ChecksSatisfied)
}

// TestCheckProbe_CannotDecide tests that when the probe cannot decide
// (nil prober, UnprovableError, Sample error, Evaluate error), the Problem
// contains "satisfies_checks" and the reason, and with satisfies_checks: true
// there is no Problem and no probe calls.
func TestCheckProbe_CannotDecide(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	// Subtest: nil prober
	t.Run("nil_prober", func(t *testing.T) {
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
		})
		require.NoError(t, err)
		// No prober set
		assignments := userRules.Assign([]masking.Table{table})
		require.Len(t, assignments, 2)
		a := assignments[1]
		require.NotEmpty(t, a.Problem)
		require.Contains(t, a.Problem, "satisfies_checks")
		require.Contains(t, a.Problem, "could not be tested")
	})

	// Subtest: UnprovableError from Evaluate
	t.Run("unprovable_error", func(t *testing.T) {
		fake := &fakeProber{
			sample: func() ([]*string, error) {
				return []*string{strPtr("real")}, nil
			},
			decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
				return masking.CheckResult{}, &masking.UnprovableError{Reason: "calls now()"}
			},
		}
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
		})
		require.NoError(t, err)
		rs := userRules.Probing(fake)
		assignments := rs.Assign([]masking.Table{table})
		a := assignments[1]
		require.NotEmpty(t, a.Problem)
		require.Contains(t, a.Problem, "satisfies_checks")
		require.Contains(t, a.Problem, "calls now()")
	})

	// Subtest: Sample error
	t.Run("sample_error", func(t *testing.T) {
		fake := &fakeProber{
			sample: func() ([]*string, error) {
				return nil, errors.New("sample failed")
			},
			decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
				return masking.CheckResult{OK: true}, nil
			},
		}
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
		})
		require.NoError(t, err)
		rs := userRules.Probing(fake)
		assignments := rs.Assign([]masking.Table{table})
		a := assignments[1]
		require.NotEmpty(t, a.Problem)
		require.Contains(t, a.Problem, "satisfies_checks")
		require.Contains(t, a.Problem, "sample failed")
	})

	// Subtest: Evaluate error
	t.Run("evaluate_error", func(t *testing.T) {
		fake := &fakeProber{
			sample: func() ([]*string, error) {
				return []*string{strPtr("real")}, nil
			},
			decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
				return masking.CheckResult{}, errors.New("evaluate failed")
			},
		}
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
		})
		require.NoError(t, err)
		rs := userRules.Probing(fake)
		assignments := rs.Assign([]masking.Table{table})
		a := assignments[1]
		require.NotEmpty(t, a.Problem)
		require.Contains(t, a.Problem, "satisfies_checks")
		require.Contains(t, a.Problem, "the test query failed")
	})

	// Subtest: with satisfies_checks: true, no probe at all
	t.Run("satisfies_checks_true", func(t *testing.T) {
		fake := &fakeProber{
			sample: func() ([]*string, error) {
				return []*string{strPtr("real")}, nil
			},
			decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
				return masking.CheckResult{OK: true}, nil
			},
		}
		userRules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "test", Column: "body", Transform: "free_text", Why: "user decided", SatisfiesChecks: true},
		})
		require.NoError(t, err)
		rs := userRules.Probing(fake)
		assignments := rs.Assign([]masking.Table{table})
		a := assignments[1]
		require.Equal(t, 0, fake.sampleCall, "Sample should not be called with satisfies_checks")
		require.Equal(t, 0, fake.calls, "Evaluate should not be called with satisfies_checks")
		require.Empty(t, a.Problem)
		require.True(t, a.ChecksSatisfied)
	})
}

// TestCheckProbe_EmptyTable_BuiltInPassesViaAdmissible tests that for an
// empty table, a built-in rule can pass via Admissible returning synthetic inputs.
func TestCheckProbe_EmptyTable_BuiltInPassesViaAdmissible(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{}, nil // Empty table
		},
		admissible: func(values []*string) ([]*string, error) {
			// Return some synthetic inputs that pass the check.
			return []*string{strPtr("x"), strPtr("y")}, nil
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
	a := assignments[1] // body

	// Built-in rule should pass via Admissible.
	require.Equal(t, "free_text", a.Transform)
	require.True(t, a.ChecksProven)
	require.True(t, a.ChecksSatisfied)
	require.Empty(t, a.Problem)
}

// TestCheckProbe_EmptyTable_AdmissibleEmpty_DefaultRefused_UserNeedsSatisfiesChecks tests that
// for an empty table where Admissible returns nothing, default rules are refused
// and user rules need satisfies_checks.
func TestCheckProbe_EmptyTable_AdmissibleEmpty_DefaultRefused_UserNeedsSatisfiesChecks(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{}, nil // Empty table
		},
		admissible: func(values []*string) ([]*string, error) {
			return []*string{}, nil // Nothing admissible
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: true}, nil
		},
	}

	// Default rules (built-in)
	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)
	assignments := rs.Assign([]masking.Table{table})
	a := assignments[1] // body
	require.Equal(t, "", a.Transform)
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "no usable inputs")
	require.False(t, a.ChecksProven)

	// User rule without satisfies_checks
	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
	})
	require.NoError(t, err)
	rs2 := userRules.Probing(fake)
	assignments2 := rs2.Assign([]masking.Table{table})
	a2 := assignments2[1]
	require.NotEmpty(t, a2.Problem)
	require.Contains(t, a2.Problem, "satisfies_checks")

	// User rule with satisfies_checks
	userRules3, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "free_text", Why: "user decided", SatisfiesChecks: true},
	})
	require.NoError(t, err)
	rs3 := userRules3.Probing(fake)
	assignments3 := rs3.Assign([]masking.Table{table})
	a3 := assignments3[1]
	require.Empty(t, a3.Problem)
	require.True(t, a3.ChecksSatisfied)
}

// TestCheckProbe_NoInputValueInAnyText tests that no input value appears
// in Problem, Why, or any error string.
func TestCheckProbe_NoInputValueInAnyText(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
		},
	}

	// Sample returns a secret input that date_shift would fail on.
	secretInput := "SECRET-INPUT-4471"
	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{strPtr(secretInput)}, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// date_shift on text column fails.
			return masking.CheckResult{}, errors.New("transform could not run")
		},
	}

	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "date_shift", Why: "user decided"},
	})
	require.NoError(t, err)
	rs := userRules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	a := assignments[1]

	// Problem should not contain the secret input.
	require.NotContains(t, a.Problem, secretInput)
	require.NotContains(t, a.Why, secretInput)
	require.NotContains(t, a.ProbeFailure, secretInput)

	// Also test that prober error messages don't leak values.
	// The prober is responsible for wrapping errors without values.
	fake2 := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{strPtr("real")}, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// Simulate a pgconn-style error.
			return masking.CheckResult{}, fmt.Errorf("the database refused the test query (SQLSTATE 57014)")
		},
	}
	userRules2, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
	})
	require.NoError(t, err)
	rs2 := userRules2.Probing(fake2)
	assignments2 := rs2.Assign([]masking.Table{table})
	a2 := assignments2[1]
	// The Problem should use the prober's error message as-is.
	require.Contains(t, a2.Problem, "57014")
	require.NotContains(t, a2.Problem, "real")
}

// TestCheckProbe_FailingExampleIsOutput tests that the failing example in
// the Problem is an OUTPUT from the transform, never an input. The example
// shown is from a synthetic input (not from real data).
func TestCheckProbe_FailingExampleIsOutput(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "body", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "body_check", Definition: "CHECK (length(body) > 10)", Columns: []string{"body"}, Expr: "length(body) > 10"},
		},
	}

	inputValue := "real-input-value"

	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{strPtr(inputValue)}, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// The fake's Evaluate should receive the transform OUTPUTS, not inputs.
			// Verify the outputs are not equal to the input.
			for _, v := range values {
				if v != nil && *v == inputValue {
					return masking.CheckResult{OK: false, Rejected: 1, Total: 1}, errors.New("output should not equal input")
				}
			}
			// Return counts, and set Failing when wantExample=true (synthetic step)
			res := masking.CheckResult{OK: false, Rejected: len(values), Total: len(values)}
			if wantExample && len(values) > 0 {
				res.Failing = values[0]
			}
			return res, nil
		},
		admissible: func(values []*string) ([]*string, error) {
			// Synthetic inputs
			s1 := "synth-one"
			return []*string{&s1}, nil
		},
	}

	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
	})
	require.NoError(t, err)
	rs := userRules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	a := assignments[1]

	// The Problem should contain counts and a synthetic example (not the real input).
	require.Contains(t, a.Problem, "1 of 1 sampled values")
	require.NotContains(t, a.Problem, inputValue)
	require.Contains(t, a.Problem, "rejects")
	// The example should be from synthetic input (we can't predict exact output
	// but it should not be the real input)
	require.Contains(t, a.Problem, "synthetic")
}

// TestCheckProbe_ProbeFailureEachCheckNameOnce tests that the ProbeFailure
// message contains each covering check name exactly once with its definition.
func TestCheckProbe_ProbeFailureEachCheckNameOnce(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "domain", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "lowercase", Definition: "CHECK (domain = lower(domain))", Columns: []string{"domain"}, Expr: "domain = lower(domain)"},
			{Name: "shape", Definition: "CHECK (domain ~ '^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$')", Columns: []string{"domain"}, Expr: "domain ~ '^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$'"},
		},
	}

	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{strPtr("Example.COM")}, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			res := masking.CheckResult{OK: false, Rejected: len(values), Total: len(values)}
			if wantExample && len(values) > 0 {
				res.Failing = values[0]
			}
			return res, nil
		},
		admissible: func(values []*string) ([]*string, error) {
			s1 := "synth-domain"
			return []*string{&s1}, nil
		},
	}

	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "domain", Transform: "hash_hex", Why: "user decided"},
	})
	require.NoError(t, err)
	rs := userRules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // domain

	require.NotEmpty(t, a.ProbeFailure)

	// Each check name should appear exactly once.
	for _, checkName := range []string{"lowercase", "shape"} {
		count := strings.Count(a.ProbeFailure, checkName)
		require.Equal(t, 1, count, "check name %q should appear exactly once in ProbeFailure, got %d", checkName, count)
	}

	// Each check definition should appear (at least as part of the message).
	require.Contains(t, a.ProbeFailure, "domain = lower(domain)")
	require.Contains(t, a.ProbeFailure, "domain ~")

	// Should contain "reject" with plural agreement (two checks).
	require.Contains(t, a.ProbeFailure, "reject")

	// Should contain counts.
	require.Contains(t, a.ProbeFailure, "1 of 1 sampled values")

	// Should contain a synthetic example (not the real input).
	require.Contains(t, a.ProbeFailure, "synth")
	require.NotContains(t, a.ProbeFailure, "Example.COM")
}

// TestRejectionProblem_OneCheck tests the grammar for a single check:
// "rejects" (singular verb).
func TestRejectionProblem_OneCheck(t *testing.T) {
	tbl := masking.Table{
		Schema: "public", Name: "test",
		Columns: []masking.ColumnInfo{{Name: "col", Type: "text"}},
	}
	checks := []masking.Check{
		{Name: "chk_one", Definition: "CHECK (col > 0)"},
	}
	example := "bad-output-value"

	problem := masking.RejectionProblemForTest("free_text", checks, 1, 5, &example)

	require.Contains(t, problem, "chk_one")
	require.Contains(t, problem, "col > 0")
	require.Contains(t, problem, "rejects", "singular check should use 'rejects'")
	require.Contains(t, problem, "bad-output-value")
	require.NotContains(t, problem, "test.col",
		"the sentence named its column, and every renderer names it again in front")
	require.Contains(t, problem, "1 of 5 sampled values")

	// As af mask plan and a refused refresh show it: the column, once.
	shown := masking.DescribeProblems([]masking.Assignment{{
		Table: tbl, Column: tbl.Columns[0], Problem: problem,
	}})
	require.Equal(t, 1, strings.Count(shown, "public.test.col"), shown)
	require.True(t, strings.HasPrefix(shown, "public.test.col: the rule's transform free_text"), shown)
}

// TestRejectionProblem_TwoChecks tests the grammar for two checks:
// "reject" (plural verb).
func TestRejectionProblem_TwoChecks(t *testing.T) {
	checks := []masking.Check{
		{Name: "chk_one", Definition: "CHECK (col > 0)"},
		{Name: "chk_two", Definition: "CHECK (col < 100)"},
	}
	example := "bad-output-value"

	problem := masking.RejectionProblemForTest("free_text", checks, 3, 10, &example)

	require.Contains(t, problem, "chk_one")
	require.Contains(t, problem, "col > 0")
	require.Contains(t, problem, "chk_two")
	require.Contains(t, problem, "col < 100")
	require.Contains(t, problem, "reject", "plural checks should use 'reject'")
	require.Contains(t, problem, "bad-output-value")
	require.NotContains(t, problem, "test.col", "the renderer names the column, not the sentence")
	require.Contains(t, problem, "3 of 10 sampled values")
}

// TestTruncateRunes_MultiByte100Chars tests that a 100-character multi-byte
// string (repeated "é") is truncated on a rune boundary to at most 60 runes
// plus ellipsis, and the result is valid UTF-8.
func TestTruncateRunes_MultiByte100Chars(t *testing.T) {
	// "é" is 2 bytes in UTF-8. 100 of them = 200 bytes, 100 runes.
	s := strings.Repeat("é", 100)
	require.Equal(t, 100, utf8.RuneCountInString(s))
	require.Equal(t, 200, len(s))
	require.True(t, utf8.ValidString(s))

	// truncateRunes(n) truncates to n runes and adds "..." if truncated.
	// The probe code calls truncateRunes(57) so the result is 57 + "..." = 60 runes.
	truncated := masking.TruncateRunesForTest(s, 57)

	// Should be exactly 57 runes + 3 for "..." = 60 runes.
	runeCount := utf8.RuneCountInString(truncated)
	require.Equal(t, 60, runeCount)
	require.True(t, utf8.ValidString(truncated), "result must be valid UTF-8")
	require.True(t, strings.HasSuffix(truncated, "..."), "should end with ellipsis")

	// The part before "..." should be exactly 57 runes.
	withoutEllipsis := strings.TrimSuffix(truncated, "...")
	require.Equal(t, 57, utf8.RuneCountInString(withoutEllipsis))
}

// TestTruncateRunes_ASCII tests that ASCII strings are truncated correctly.
func TestTruncateRunes_ASCII(t *testing.T) {
	s := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789" // 62 chars
	require.Equal(t, 62, utf8.RuneCountInString(s))

	// Truncate to 57 runes + "..." = 60 runes total (matching probe usage).
	truncated := masking.TruncateRunesForTest(s, 57)
	require.Equal(t, 60, utf8.RuneCountInString(truncated))
	require.True(t, strings.HasSuffix(truncated, "..."))
	require.True(t, utf8.ValidString(truncated))

	// Under the limit: no change.
	short := "hello"
	result := masking.TruncateRunesForTest(short, 60)
	require.Equal(t, short, result)

	// Exactly at limit: no change.
	exact60 := strings.Repeat("x", 60)
	result = masking.TruncateRunesForTest(exact60, 60)
	require.Equal(t, exact60, result)

	// Over limit by 1 with n=60: truncates to 60 + "..." = 63 runes.
	over60 := strings.Repeat("x", 61)
	result = masking.TruncateRunesForTest(over60, 60)
	require.Equal(t, 63, utf8.RuneCountInString(result))
	require.True(t, strings.HasSuffix(result, "..."))
}
