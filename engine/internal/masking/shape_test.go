package masking_test

import (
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

	// phone, name, handle, address are text unique -> hash_hex (default rules
	// match phone and name, handle and address are unmatched)
	require.Equal(t, "hash_hex", byCol["phone"].Transform)
	require.Equal(t, "", byCol["phone"].Problem)
	require.Equal(t, "hash_hex", byCol["name"].Transform)
	require.Equal(t, "", byCol["name"].Problem)
	require.Equal(t, "hash_hex", byCol["handle"].Transform)
	require.Equal(t, "", byCol["handle"].Problem)
	require.Equal(t, "hash_hex", byCol["address"].Transform)
	require.Equal(t, "", byCol["address"].Problem)

	// ip is inet unique -> no built-in transform preserves uniqueness for inet,
	// so it becomes unmatched with no transform.
	require.Equal(t, "", byCol["ip"].Transform)
	require.Equal(t, "", byCol["ip"].Problem)
	require.True(t, byCol["ip"].Unmatched)

	plan := masking.BuildPlan(tables, assignments, "test")
	require.True(t, plan.Runnable(), "default rules on unique columns should be runnable: %v", masking.DescribeProblems(plan.Problems))

	// A USER rule for phone (which is unique) that doesn't preserve uniqueness
	// is still a Problem.
	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "t", Column: "phone", Transform: "phone"},
	})
	require.NoError(t, err)
	userAssignments := userRules.Assign(tables)
	userPlan := masking.BuildPlan(tables, userAssignments, "test")
	require.False(t, userPlan.Runnable(), "user rule 'phone' on unique column should be refused")
	require.Len(t, userPlan.Problems, 1)
	require.Contains(t, userPlan.Problems[0].Problem, "uniqueness",
		"problem should mention uniqueness")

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
	assignments := rs.Assign(tables)

	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	// session_token has its own default rule, nullify, and the column cannot
	// hold null, so generated text is written instead.
	require.Equal(t, "free_text", byCol["session_token"].Transform)
	require.Equal(t, "", byCol["session_token"].Problem)

	// An unmatched NOT NULL column is deliberately copied unchanged and listed.
	require.Equal(t, "", byCol["unmatched_notnull"].Transform)
	require.True(t, byCol["unmatched_notnull"].Unmatched)
	require.Equal(t, "", byCol["unmatched_notnull"].Problem)

	// unmatched_nullable is nullable and unmatched -> nullify
	require.Equal(t, "nullify", byCol["unmatched_nullable"].Transform)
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
				{Name: "status_enum", Definition: "CHECK (status IN ('open','paid','void'))", Columns: []string{"status"}},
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
	require.True(t, plan.Runnable(), "default rules must leave a runnable plan: %v", masking.DescribeProblems(plan.Problems))

	// Second pass: draft rules, then re-plan
	rules := masking.DraftRules(tables, assignments)
	rs2, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	assignments2 := rs2.Assign(tables)
	plan2 := masking.BuildPlan(tables, assignments2, "test")
	require.True(t, plan2.Runnable(), "drafted rules must leave a runnable plan: %v", masking.DescribeProblems(plan2.Problems))
	require.Empty(t, plan2.Unclassified, "drafted rules must leave zero unclassified columns, got: %v", plan2.Unclassified)
}
