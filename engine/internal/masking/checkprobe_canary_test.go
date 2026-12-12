package masking_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// TestProbingUsesAFreshRandomKey verifies that each RuleSet.Probing call
// generates a different random probe key, and neither equals the old fixed
// key fingerprint.
func TestProbingUsesAFreshRandomKey(t *testing.T) {
	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)

	// First Probing call
	rs1 := rules.Probing(nil)
	fp1 := masking.ProbeKeyFingerprint(rs1)
	require.NotEmpty(t, fp1, "first probe key fingerprint should not be empty")

	// Second Probing call from the same rule set
	rs2 := rules.Probing(nil)
	fp2 := masking.ProbeKeyFingerprint(rs2)
	require.NotEmpty(t, fp2, "second probe key fingerprint should not be empty")

	// They should be different
	require.NotEqual(t, fp1, fp2, "two Probing calls should have different probe keys")

	// Neither should equal the old fixed key fingerprint
	oldFixedKey, _ := masking.NewKeyFromBytes([]byte("antifailure-check-probe-key-000"))
	oldFP := oldFixedKey.Fingerprint()
	require.NotEqual(t, fp1, oldFP, "first probe key should not equal old fixed key")
	require.NotEqual(t, fp2, oldFP, "second probe key should not equal old fixed key")

	// With SetProbeKeyForTest, the fingerprint should equal that key's fingerprint
	testKey, _ := masking.NewKeyFromBytes([]byte("test-probe-key-1234567890123456"))
	restore := masking.SetProbeKeyForTest(testKey)
	defer restore()

	rs3 := rules.Probing(nil)
	fp3 := masking.ProbeKeyFingerprint(rs3)
	require.Equal(t, testKey.Fingerprint(), fp3, "probe key fingerprint should match test key when overridden")
}

// buildForbiddenSet computes the forbidden strings for a set of canary inputs:
// the canaries themselves plus every transform output (length >= 8) under
// the injected test key and under a production-style random key.
func buildForbiddenSet(t *testing.T, canaries []string) map[string]bool {
	forbidden := make(map[string]bool)

	// Add the canaries themselves
	for _, c := range canaries {
		forbidden[c] = true
	}

	// Get all registered transform names
	transformNames := masking.Names()

	// Test key for deterministic outputs
	testKey, _ := masking.NewKeyFromBytes([]byte("test-probe-key-1234567890123456"))
	testKeyFP := testKey.Fingerprint()

	// Also use a production-style random key (different each time)
	// We'll just use another fixed key for reproducibility in tests
	prodKey, _ := masking.NewKeyFromBytes([]byte("prod-probe-key-abcdefghijklmnop"))
	prodKeyFP := prodKey.Fingerprint()

	require.NotEqual(t, testKeyFP, prodKeyFP, "test and prod keys should differ")

	col := masking.Column{
		Schema: "public",
		Table:  "test",
		Name:   "col",
	}

	for _, transformName := range transformNames {
		// Skip nullify - it produces nil output
		if transformName == "nullify" {
			continue
		}

		tfn, ok := masking.Lookup(transformName)
		if !ok {
			continue
		}

		for _, canary := range canaries {
			in := canary

			// Test with test key
			out, err := tfn.Apply(testKey, col, &in)
			if err == nil && out != nil && len(*out) >= 8 {
				forbidden[*out] = true
			}

			// Test with production-style key
			out2, err := tfn.Apply(prodKey, col, &in)
			if err == nil && out2 != nil && len(*out2) >= 8 {
				forbidden[*out2] = true
			}
		}
	}

	return forbidden
}

// assertNoForbiddenInAssignment checks that no forbidden string appears in
// any of the assignment's string fields.
func assertNoForbiddenInAssignment(t *testing.T, a masking.Assignment, forbidden map[string]bool, context string) {
	checkField := func(fieldName, value string) {
		for f := range forbidden {
			if strings.Contains(value, f) {
				t.Errorf("%s: %s contains forbidden string %q in %s", context, fieldName, f, value)
			}
		}
	}

	checkField("Why", a.Why)
	checkField("Problem", a.Problem)
	checkField("ProbeFailure", a.ProbeFailure)
	checkField("Link", a.Link)
}

// assertNoForbiddenInProblems checks DescribeProblems output
func assertNoForbiddenInProblems(t *testing.T, problems []masking.Assignment, forbidden map[string]bool, context string) {
	desc := masking.DescribeProblems(problems)
	for f := range forbidden {
		if strings.Contains(desc, f) {
			t.Errorf("%s: DescribeProblems contains forbidden string %q", context, f)
		}
	}
}

// assertNoForbiddenInUndecided checks Undecided reasons
func assertNoForbiddenInUndecided(t *testing.T, undecided []masking.Assignment, forbidden map[string]bool, context string) {
	for _, u := range undecided {
		for f := range forbidden {
			if strings.Contains(u.Why, f) {
				t.Errorf("%s: Undecided Why contains forbidden string %q", context, f)
			}
			if strings.Contains(u.Problem, f) {
				t.Errorf("%s: Undecided Problem contains forbidden string %q", context, f)
			}
		}
	}
}

// assertNoForbiddenInDraftedRules checks DraftRules and RulesFile output
func assertNoForbiddenInDraftedRules(t *testing.T, tables []masking.Table, assignments []masking.Assignment, forbidden map[string]bool, context string) {
	drafted := masking.DraftRules(tables, assignments)
	for _, r := range drafted {
		for f := range forbidden {
			if strings.Contains(r.Why, f) {
				t.Errorf("%s: Drafted rule Why contains forbidden string %q", context, f)
			}
			if strings.Contains(r.Transform, f) {
				t.Errorf("%s: Drafted rule Transform contains forbidden string %q", context, f)
			}
		}
	}

	file := masking.RulesFile(drafted, "test", len(tables), len(assignments))
	for f := range forbidden {
		if strings.Contains(file, f) {
			t.Errorf("%s: RulesFile contains forbidden string %q", context, f)
		}
	}
}

// TestCanary_BuiltInRuleAllCandidatesFail tests a built-in rule where every
// candidate fails on real values (fake Evaluate returns Rejected counts).
func TestCanary_BuiltInRuleAllCandidatesFail(t *testing.T) {
	// Distinctive canary values
	canaries := []string{
		"CANARY-Alpha-93117@canary-example.test",
		"CANARY-Beta-48291@canary-example.test",
		"CANARY-Gamma-77302@canary-example.test",
	}

	forbidden := buildForbiddenSet(t, canaries)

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

	// Fake prober: Sample returns canaries, Evaluate always fails with counts
	fake := &fakeProber{
		sample: func() ([]*string, error) {
			var out []*string
			for _, c := range canaries {
				copy := c
				out = append(out, &copy)
			}
			return out, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// All values rejected
			return masking.CheckResult{OK: false, Rejected: len(values), Total: len(values)}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // body

	// Should have a Problem with counts, no real values leaked
	require.NotEmpty(t, a.Problem)
	// The counts come from the probe's sample, which the synthetic top up
	// makes larger than the three real canaries.
	requireFailCountsFromSample(t, a.Problem, 3)
	assertNoForbiddenInAssignment(t, a, forbidden, "BuiltInAllFail")

	// Also check DescribeProblems, Undecided, DraftedRules
	problems := masking.Problems(assignments)
	assertNoForbiddenInProblems(t, problems, forbidden, "BuiltInAllFail")
	undecided := masking.Undecided(assignments)
	assertNoForbiddenInUndecided(t, undecided, forbidden, "BuiltInAllFail")
	assertNoForbiddenInDraftedRules(t, []masking.Table{table}, assignments, forbidden, "BuiltInAllFail")
}

// TestCanary_UserRuleRejected tests a user rule that is rejected by the probe.
func TestCanary_UserRuleRejected(t *testing.T) {
	canaries := []string{
		"CANARY-Delta-11993@canary-example.test",
		"CANARY-Epsilon-55281@canary-example.test",
	}

	forbidden := buildForbiddenSet(t, canaries)

	table := masking.Table{
		Schema: "public", Name: "test", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "email", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "email_shape", Definition: "CHECK (email LIKE '%@%')", Columns: []string{"email"}, Expr: "email LIKE '%@%'"},
		},
	}

	fake := &fakeProber{
		sample: func() ([]*string, error) {
			var out []*string
			for _, c := range canaries {
				copy := c
				out = append(out, &copy)
			}
			return out, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// Fail with counts
			return masking.CheckResult{OK: false, Rejected: len(values), Total: len(values)}, nil
		},
		admissible: func(values []*string) ([]*string, error) {
			// Return some synthetic inputs that also fail
			synth := []*string{strPtr("synthetic@fail.test")}
			return synth, nil
		},
	}

	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "email", Transform: "hash_hex", Why: "user decided"},
	})
	require.NoError(t, err)
	rs := userRules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1] // email

	// User rule should be rejected with ProbeFailure containing counts
	require.Equal(t, "hash_hex", a.Transform)
	require.NotEmpty(t, a.ProbeFailure)
	require.Contains(t, a.ProbeFailure, "2 of 2 sampled values")
	require.Contains(t, a.ProbeFailure, "rejects")
	assertNoForbiddenInAssignment(t, a, forbidden, "UserRuleRejected")

	problems := masking.Problems(assignments)
	assertNoForbiddenInProblems(t, problems, forbidden, "UserRuleRejected")
	undecided := masking.Undecided(assignments)
	assertNoForbiddenInUndecided(t, undecided, forbidden, "UserRuleRejected")
	assertNoForbiddenInDraftedRules(t, []masking.Table{table}, assignments, forbidden, "UserRuleRejected")
}

// TestCanary_UserRuleCannotDecide tests a user rule where the probe cannot
// decide (Evaluate error). The plan should never include arbitrary error text.
func TestCanary_UserRuleCannotDecide(t *testing.T) {
	canaries := []string{
		"CANARY-Zeta-33441@canary-example.test",
	}

	forbidden := buildForbiddenSet(t, canaries)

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

	// Fake prober with an error that contains a canary - the plan should
	// NOT surface this error text directly
	fake := &fakeProber{
		sample: func() ([]*string, error) {
			var out []*string
			for _, c := range canaries {
				copy := c
				out = append(out, &copy)
			}
			return out, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// Error text contains a canary - this should NOT appear in output
			return masking.CheckResult{}, fmt.Errorf("query failed on %s", canaries[0])
		},
	}

	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
	})
	require.NoError(t, err)
	rs := userRules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1]

	// Should have a Problem but it should NOT contain the canary from the error
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "the test query failed") // fixed phrase
	require.NotContains(t, a.Problem, canaries[0])          // canary not leaked
	assertNoForbiddenInAssignment(t, a, forbidden, "UserRuleCannotDecide")

	// Also test with UnprovableError - this one SHOULD surface the reason
	fake2 := &fakeProber{
		sample: func() ([]*string, error) {
			var out []*string
			for _, c := range canaries {
				copy := c
				out = append(out, &copy)
			}
			return out, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{}, &masking.UnprovableError{Reason: "calls now()"}
		},
	}

	userRules2, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "free_text", Why: "user decided"},
	})
	require.NoError(t, err)
	rs2 := userRules2.Probing(fake2)

	assignments2 := rs2.Assign([]masking.Table{table})
	a2 := assignments2[1]

	require.NotEmpty(t, a2.Problem)
	require.Contains(t, a2.Problem, "calls now()") // UnprovableError reason is surfaced
	require.NotContains(t, a2.Problem, canaries[0])
	assertNoForbiddenInAssignment(t, a2, forbidden, "UserRuleCannotDecideUnprovable")
}

// TestCanary_MultiColumnCheck tests a multi-column check with canary values.
func TestCanary_MultiColumnCheck(t *testing.T) {
	canaries := []string{
		"CANARY-Eta-99881@canary-example.test",
		"CANARY-Theta-44772@canary-example.test",
	}

	forbidden := buildForbiddenSet(t, canaries)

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
		sample: func() ([]*string, error) {
			var out []*string
			for _, c := range canaries {
				copy := c
				out = append(out, &copy)
			}
			return out, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: false, Rejected: len(values), Total: len(values)}, nil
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
	require.NotEmpty(t, a.Problem)
	requireFailCountsFromSample(t, a.Problem, 2) // counts
	assertNoForbiddenInAssignment(t, a, forbidden, "MultiColumnCheck")
}

// TestCanary_SampleReturnsCanariesApplyFails tests the date_shift case
// where Sample returns canaries but Apply fails (e.g., date_shift on text).
func TestCanary_SampleReturnsCanariesApplyFails(t *testing.T) {
	canaries := []string{
		"CANARY-Iota-12345@canary-example.test",
		"CANARY-Kappa-67890@canary-example.test",
	}

	forbidden := buildForbiddenSet(t, canaries)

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
			var out []*string
			for _, c := range canaries {
				copy := c
				out = append(out, &copy)
			}
			return out, nil
		},
		// date_shift on text fails in Apply
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			return masking.CheckResult{OK: true}, nil
		},
	}

	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "test", Column: "body", Transform: "date_shift", Why: "user decided"},
	})
	require.NoError(t, err)
	rs := userRules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1]

	// date_shift Apply should fail, producing an undecided Problem
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "transform could not run")
	assertNoForbiddenInAssignment(t, a, forbidden, "SampleCanariesApplyFails")
}

// TestCanary_EmptyTableSyntheticRoute tests the empty table case where
// the synthetic inputs are the primary inputs and a failing example
// from synthetic may be shown.
func TestCanary_EmptyTableSyntheticRoute(t *testing.T) {
	canaries := []string{
		"CANARY-Lambda-11111@canary-example.test",
	}

	forbidden := buildForbiddenSet(t, canaries)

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

	// Empty table: Sample returns empty, Admissible returns synthetic that fail
	fake := &fakeProber{
		sample: func() ([]*string, error) {
			return []*string{}, nil // Empty table
		},
		admissible: func(values []*string) ([]*string, error) {
			// Return synthetic inputs that will fail the check (too short)
			s1 := "short"
			s2 := "also"
			return []*string{&s1, &s2}, nil
		},
		decide: func(values []*string, wantExample bool) (masking.CheckResult, error) {
			// All synthetic inputs fail
			return masking.CheckResult{OK: false, Rejected: len(values), Total: len(values), Failing: strPtr("short")}, nil
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(fake)

	assignments := rs.Assign([]masking.Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1]

	// Should have a Problem with counts from synthetic run
	// Since the table is empty, the synthetic run IS the primary run
	// and its failing example may be shown (it's from synthetic input)
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "2 of 2 sampled values")
	// The example "short" is from synthetic input, so it's allowed
	// but it should NOT be any of the canary outputs
	assertNoForbiddenInAssignment(t, a, forbidden, "EmptyTableSyntheticRoute")
}
