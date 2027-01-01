package masking_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// TestAssign_NeverTransformsAGeneratedColumnByDefault verifies that generated
// columns get no transform and are unclassified, and that an explicit user
// rule on a generated column is still refused.
func TestAssign_NeverTransformsAGeneratedColumnByDefault(t *testing.T) {
	tables := []masking.Table{
		{
			Schema: "public", Name: "t", PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "email", Type: "text", Generated: true},
				{Name: "full_name", Type: "text", Generated: true},
				{Name: "unmatched_gen", Type: "text", Generated: true},
			},
		},
	}

	// Default rules only.
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign(tables)

	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	// Generated columns matched by default rules (email, full_name) get
	// no transform and are unclassified.
	for _, name := range []string{"email", "full_name"} {
		a := byCol[name]
		require.Equal(t, "", a.Transform, "%s: generated column should have no transform", name)
		require.Equal(t, "", a.Problem, "%s: generated column should have no problem", name)
		require.True(t, a.Unmatched, "%s: generated column should be unmatched", name)
	}

	// Unmatched generated column also gets no transform and is unclassified.
	a := byCol["unmatched_gen"]
	require.Equal(t, "", a.Transform, "unmatched_gen: generated column should have no transform")
	require.Equal(t, "", a.Problem, "unmatched_gen: generated column should have no problem")
	require.True(t, a.Unmatched, "unmatched_gen: generated column should be unmatched")

	// All three should be in plan.Unclassified.
	plan := masking.BuildPlan(tables, assignments, "test")
	unclassifiedNames := map[string]bool{}
	for _, u := range plan.Unclassified {
		unclassifiedNames[u.Column.Name] = true
	}
	require.True(t, unclassifiedNames["email"], "email should be in Unclassified")
	require.True(t, unclassifiedNames["full_name"], "full_name should be in Unclassified")
	require.True(t, unclassifiedNames["unmatched_gen"], "unmatched_gen should be in Unclassified")

	// An explicit user rule on a generated column is STILL a Problem.
	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "t", Column: "email", Transform: "email"},
	})
	require.NoError(t, err)
	userAssignments := userRules.Assign(tables)
	userPlan := masking.BuildPlan(tables, userAssignments, "test")
	require.False(t, userPlan.Runnable(), "user rule on generated column should be refused")
	require.Len(t, userPlan.Problems, 1)
	require.Contains(t, userPlan.Problems[0].Problem, "computes this column",
		"problem should mention that the database computes this column")
}

// TestAssign_DefaultsKeepAUniqueColumnUnique verifies that unique columns
// get hash_hex (or email/username which preserve uniqueness) and that
// an explicit user rule on a unique column that doesn't preserve uniqueness
// is refused.
//
// For matched built-in rules on unique text-like columns where the transform
// doesn't preserve uniqueness (phone, name, address), the column gets hash_hex.
// For matched built-in rules on unique non-text columns (ip on inet), the column
// gets a Problem because no built-in transform preserves uniqueness for inet.
// Unmatched unique text columns get hash_hex (fromBuiltin=false path).
// Unmatched unique inet columns are copied unchanged with no Problem.
func TestAssign_DefaultsKeepAUniqueColumnUnique(t *testing.T) {
	tables := []masking.Table{
		{
			Schema: "public", Name: "t", PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "phone", Type: "text", Unique: true},
				{Name: "name", Type: "text", Unique: true},
				{Name: "handle", Type: "text", Unique: true, Nullable: true},
				{Name: "address", Type: "text", Unique: true},
				{Name: "ip", Type: "inet", Unique: true},
				{Name: "ip_addr", Type: "inet", Unique: true},
			},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Probing(variedSample()).Assign(tables)

	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	// phone is matched by default "phone" rule, unique text.
	// phone transform doesn't preserve uniqueness -> hash_hex (text-like, looksSensitive)
	require.Equal(t, "hash_hex", byCol["phone"].Transform)
	require.Empty(t, byCol["phone"].Problem)
	require.Contains(t, byCol["phone"].Why, "unique")
	require.False(t, byCol["phone"].Unmatched)

	// name is matched by default "name" rule, unique text.
	// name transform doesn't preserve uniqueness -> hash_hex
	require.Equal(t, "hash_hex", byCol["name"].Transform)
	require.Empty(t, byCol["name"].Problem)
	require.Contains(t, byCol["name"].Why, "unique")
	require.False(t, byCol["name"].Unmatched)

	// handle is unmatched (no default rule for "handle"), nullable text unique.
	// Unmatched text a unique index covers -> string_remap, one to one at any length.
	require.Equal(t, "string_remap:shape", byCol["handle"].Transform)
	require.Empty(t, byCol["handle"].Problem)

	// address is matched by default "address" rule, unique text.
	// address transform doesn't preserve uniqueness -> hash_hex
	require.Equal(t, "hash_hex", byCol["address"].Transform)
	require.Empty(t, byCol["address"].Problem)
	require.Contains(t, byCol["address"].Why, "unique")
	require.False(t, byCol["address"].Unmatched)

	// ip is inet unique, matched by default ip rule -> Problem (no built-in
	// transform preserves uniqueness for inet)
	require.Equal(t, "", byCol["ip"].Transform)
	require.NotEmpty(t, byCol["ip"].Problem)
	require.Contains(t, byCol["ip"].Problem, "unique")
	require.Contains(t, byCol["ip"].Problem, "preserve")
	require.NotContains(t, byCol["ip"].Problem, "satisfies_checks", "uniqueness Problem should not mention satisfies_checks")
	require.False(t, byCol["ip"].Unmatched)

	// ip_addr is unmatched unique inet -> an address with enough choice that no
	// two collide. It used to be copied.
	require.Contains(t, byCol["ip_addr"].Transform, "2001:db8")
	require.Empty(t, byCol["ip_addr"].Problem)
	require.True(t, byCol["ip_addr"].Unmatched)

	plan := masking.BuildPlan(tables, assignments, "test")
	// Plan has Problem only for ip (matched rule on unique inet column)
	require.False(t, plan.Runnable(), "matched rule on unique inet column should be refused: %v", masking.DescribeProblems(plan.Problems))
	require.Len(t, plan.Problems, 1)
	problemCols := map[string]bool{}
	for _, p := range plan.Problems {
		problemCols[p.Column.Name] = true
	}
	require.True(t, problemCols["ip"])

	// A USER rule for phone (which is unique) that doesn't preserve uniqueness
	// is still a Problem (in addition to any default rule Problems).
	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "t", Column: "phone", Transform: "phone"},
	})
	require.NoError(t, err)
	userAssignments := userRules.Assign(tables)
	userPlan := masking.BuildPlan(tables, userAssignments, "test")
	require.False(t, userPlan.Runnable(), "user rule 'phone' on unique column should be refused")
	// Should have Problems for phone (user rule) and ip (default rule)
	require.Len(t, userPlan.Problems, 2)
	userRuleProblemFound := false
	for _, p := range userPlan.Problems {
		if p.Column.Name == "phone" && strings.Contains(p.Problem, "uniqueness") {
			userRuleProblemFound = true
		}
	}
	require.True(t, userRuleProblemFound, "user rule Problem for phone should mention uniqueness")

	// A unique column with email transform (which preserves uniqueness) is fine.
	emailRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "t", Column: "email_unique", Transform: "email"},
	})
	require.NoError(t, err)
	emailTables := []masking.Table{
		{
			Schema: "public", Name: "t", PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "email_unique", Type: "text", Unique: true},
			},
		},
	}
	emailAssignments := emailRules.Assign(emailTables)
	emailPlan := masking.BuildPlan(emailTables, emailAssignments, "test")
	require.True(t, emailPlan.Runnable(), "email transform on unique column should be runnable: %v", masking.DescribeProblems(emailPlan.Problems))
	require.Equal(t, "email", emailAssignments[1].Transform)
}

// TestAssign_DefaultNullifyOnANotNullColumn verifies that a NOT NULL
// text column gets free_text instead of nullify, while a nullable one
// stays nullify.
func TestAssign_DefaultNullifyOnANotNullColumn(t *testing.T) {
	tables := []masking.Table{
		{
			Schema: "public", Name: "t", PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "session_token", Type: "text"},                      // NOT NULL, default nullify
				{Name: "unmatched_notnull", Type: "text"},                  // NOT NULL, unmatched
				{Name: "unmatched_nullable", Type: "text", Nullable: true}, // nullable, unmatched
			},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Probing(variedSample()).Assign(tables)

	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	// session_token has its own default rule, nullify, and the column cannot
	// hold null, so generated text is written instead.
	require.Equal(t, "free_text", byCol["session_token"].Transform)
	require.Equal(t, "", byCol["session_token"].Problem)

	// An unmatched NOT NULL column is replaced, and still listed as a question.
	require.Equal(t, "string_remap:shape", byCol["unmatched_notnull"].Transform)
	require.True(t, byCol["unmatched_notnull"].Unmatched)
	require.Equal(t, "", byCol["unmatched_notnull"].Problem)

	// Nullable text uses the same mapping.
	require.Equal(t, "string_remap:shape", byCol["unmatched_nullable"].Transform)
	require.Equal(t, "", byCol["unmatched_nullable"].Problem)

	plan := masking.BuildPlan(tables, assignments, "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))
}

// TestAssign_DefaultsOnJSONColumnsWriteJSON verifies that JSON columns
// get empty_json regardless of nullability.
func TestAssign_DefaultsOnJSONColumnsWriteJSON(t *testing.T) {
	tables := []masking.Table{
		{
			Schema: "public", Name: "t", PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "description", Type: "jsonb"},           // NOT NULL (default)
				{Name: "notes", Type: "jsonb", Nullable: true}, // nullable
				{Name: "data", Type: "json", Nullable: true},   // json type
			},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign(tables)

	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	// All JSON columns should get empty_json
	require.Equal(t, "empty_json", byCol["description"].Transform)
	require.Equal(t, "", byCol["description"].Problem)
	require.Equal(t, "empty_json", byCol["notes"].Transform)
	require.Equal(t, "", byCol["notes"].Problem)
	require.Equal(t, "empty_json", byCol["data"].Transform)
	require.Equal(t, "", byCol["data"].Problem)

	plan := masking.BuildPlan(tables, assignments, "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))
}

// TestDraftRules_GeneratedColumnsGetPreserve verifies that a generated
// column gets a preserve rule in the draft, and the draft then plans
// with zero Problems and zero Unclassified.
func TestDraftRules_GeneratedColumnsGetPreserve(t *testing.T) {
	tables := []masking.Table{
		{
			Schema: "public", Name: "t", PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "email", Type: "text", Generated: true},
				{Name: "full_name", Type: "text", Generated: true},
			},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign(tables)
	rules := masking.DraftRules(tables, assignments)

	// Find the generated column rules.
	byCol := map[string]masking.Rule{}
	for _, r := range rules {
		byCol[r.Table+"."+r.Column] = r
	}

	emailRule := byCol["public.t.email"]
	require.Equal(t, "preserve", emailRule.Transform)
	require.Contains(t, emailRule.Why, "computes")

	fullNameRule := byCol["public.t.full_name"]
	require.Equal(t, "preserve", fullNameRule.Transform)
	require.Contains(t, fullNameRule.Why, "computes")

	// The drafted rules should plan with zero Problems and zero Unclassified.
	rs2, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs2.Assign(tables), "test")
	require.True(t, plan.Runnable(), "drafted plan should be runnable: %v", masking.DescribeProblems(plan.Problems))
	require.Empty(t, plan.Unclassified, "drafted plan should have zero unclassified columns")
}

// TestBuiltInRulesAlwaysLeaveARunnablePlan is a mini property test over a
// hand-built table set mixing every shape.
//
// The property: every built in rule on every column shape either plans
// Runnable, or every Problem is on the column under test, names the way out
// (contains the word preserve), and the drafted file contains no rule for
// that column and Undecided lists it.
func TestBuiltInRulesAlwaysLeaveARunnablePlan(t *testing.T) {
	tables := []masking.Table{
		{
			Schema: "public", Name: "mixed", PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				// Generated columns
				{Name: "computed_email", Type: "text", Generated: true},
				{Name: "computed_name", Type: "text", Generated: true},
				// Unique columns
				{Name: "phone", Type: "text", Unique: true},
				{Name: "username", Type: "text", Unique: true},
				{Name: "handle", Type: "text", Unique: true, Nullable: true},
				{Name: "address", Type: "text", Unique: true},
				{Name: "ip_addr", Type: "inet", Unique: true},
				{Name: "user_uuid", Type: "uuid", Unique: true},
				// NOT NULL columns
				{Name: "session_token", Type: "text"}, // matched by *_token -> hash_hex
				{Name: "api_key", Type: "text"},       // matched by api_key -> hash_hex
				{Name: "unmatched_notnull", Type: "text"},
				{Name: "unmatched_nullable", Type: "text", Nullable: true},
				// JSON columns
				{Name: "description", Type: "jsonb"},
				{Name: "notes", Type: "jsonb", Nullable: true},
				{Name: "metadata", Type: "json", Nullable: true},
				// Check constrained (from Task A) - enumerated
				{Name: "status", Type: "text", Nullable: false},
				// Check constrained - non-enumerated NOT NULL
				{Name: "email_shape", Type: "text", Nullable: false},
				// Check constrained - non-enumerated nullable
				{Name: "bio", Type: "text", Nullable: true},
				// Enumerated check (domain-like)
				{Name: "kind", Type: "text", Nullable: false},
				// inet unique (already covered)
				// uuid
				{Name: "correlation_id", Type: "uuid"},
				// Array typed
				{Name: "tags", Type: "ARRAY", Nullable: true},
				// citext (unrecognised type)
				{Name: "nickname", Type: "citext"},
			},
			Checks: []masking.Check{
				{Name: "status_enum", Definition: "CHECK (status = ANY (ARRAY['open'::text, 'paid'::text, 'void'::text]))", Columns: []string{"status"}},
				{Name: "email_shape_chk", Definition: "CHECK (email_shape LIKE '%@%')", Columns: []string{"email_shape"}},
				{Name: "bio_length", Definition: "CHECK (length(bio) > 10)", Columns: []string{"bio"}},
				{Name: "kind_enum", Definition: "CHECK (kind = ANY (ARRAY['a'::text, 'b'::text]))", Columns: []string{"kind"}},
			},
		},
	}

	// First pass: default rules only
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign(tables)
	plan := masking.BuildPlan(tables, assignments, "test")

	// Check the property for each column that has a Problem
	for _, prob := range plan.Problems {
		// Problem must be on the column under test
		require.Equal(t, "email_shape", prob.Column.Name, "Problem column mismatch")
		// Problem must name the way out (contain "preserve")
		require.Contains(t, prob.Problem, "preserve", "Problem for %s.%s must mention preserve: %s", prob.Table, prob.Column.Name, prob.Problem)
		// Problem must mention satisfies_checks for CHECK constraints or for uniqueness
		require.True(t,
			strings.Contains(prob.Problem, "satisfies_checks") || strings.Contains(prob.Problem, "unique"),
			"Problem for %s.%s must mention satisfies_checks or unique: %s", prob.Table, prob.Column.Name, prob.Problem)
	}

	// Matched columns that should have Problems:
	// - phone: matched by "phone" -> phone, unique text, phone doesn't preserve uniqueness -> hash_hex (OK)
	// - username: matched by "username" -> username, unique text, username preserves uniqueness -> OK
	// - address: matched by "address" -> address, unique text, address doesn't preserve uniqueness -> hash_hex (OK)
	// - session_token: matched by "*_token" -> hash_hex, NOT NULL text, hash_hex preserves uniqueness -> OK
	// - api_key: matched by "api_key" -> hash_hex, NOT NULL text, hash_hex preserves uniqueness -> OK
	// - description: matched by "description" -> free_text, jsonb -> empty_json -> OK
	// - notes: matched by "notes" -> free_text, jsonb nullable -> empty_json -> OK
	// - ip_addr: unmatched unique inet -> copied unchanged, no Problem
	//
	// Unmatched columns that should NOT have Problems:
	// - handle: unmatched, nullable text unique -> hash_hex (fromBuiltin=false) -> OK
	// - user_uuid: unmatched, uuid unique -> Unmatched, no Problem
	// - status: unmatched, enumerated check -> preserve, no Problem
	// - kind: unmatched, enumerated check -> preserve, no Problem
	// - bio: unmatched, nullable with check -> nullify, no Problem
	//
	// Unmatched columns that SHOULD have Problems (no prober available):
	// - email_shape: unmatched, NOT NULL with non-enumerating check -> Problem
	//
	// Expected Problems: email_shape only
	expectedProblemCols := map[string]bool{"email_shape": true}
	require.Len(t, plan.Problems, len(expectedProblemCols))
	for _, prob := range plan.Problems {
		require.True(t, expectedProblemCols[prob.Column.Name], "unexpected Problem for %s: %s", prob.Column.Name, prob.Problem)
	}

	// Second pass: draft rules, then re-plan
	rules := masking.DraftRules(tables, assignments)
	rs2, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	assignments2 := rs2.Assign(tables)
	plan2 := masking.BuildPlan(tables, assignments2, "test")

	// Drafted plan should have the same Problems (email_shape)
	require.Len(t, plan2.Problems, len(expectedProblemCols))
	for _, prob := range plan2.Problems {
		require.True(t, expectedProblemCols[prob.Column.Name])
	}

	// Verify Undecided lists the refused columns (email_shape)
	undecided := masking.Undecided(assignments)
	require.Len(t, undecided, len(expectedProblemCols))
	for _, u := range undecided {
		require.True(t, expectedProblemCols[u.Column.Name])
	}

	// Verify no rule is drafted for the refused columns (email_shape)
	for _, r := range rules {
		require.False(t, expectedProblemCols[r.Column], "drafted file must not contain rule for refused column %s", r.Column)
	}
}
