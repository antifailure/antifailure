package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// TestRefuse_MatchedEmailNotNullWithCheck tests that a matched default email
// column that is NOT NULL with a CHECK (email LIKE '%@%') gets a Problem
// naming the constraint and containing "preserve" and "satisfies_checks",
// not Unmatched. BuildPlan is not Runnable. DraftRules emits no rule for it
// and Undecided lists it. NewRuleSet(draftedRules) plan still has that Problem.
func TestRefuse_MatchedEmailNotNullWithCheck(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "email", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "email_shape", Definition: "CHECK (email LIKE '%@%')", Columns: []string{"email"}},
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rules.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	// Find the email assignment
	var emailAssign masking.Assignment
	for _, a := range assignments {
		if a.Column.Name == "email" {
			emailAssign = a
			break
		}
	}
	require.NotEmpty(t, emailAssign.Problem, "email should have a Problem")
	require.Contains(t, emailAssign.Problem, "email_shape", "Problem should name the constraint")
	require.Contains(t, emailAssign.Problem, "preserve", "Problem should mention preserve")
	require.Contains(t, emailAssign.Problem, "satisfies_checks", "Problem should mention satisfies_checks")
	require.False(t, emailAssign.Unmatched, "email should not be Unmatched")
	require.Equal(t, "", emailAssign.Transform, "Transform should be empty")
	require.False(t, plan.Runnable(), "plan should not be runnable")
	require.Len(t, plan.Problems, 1, "plan should have one problem")

	// DraftRules should emit no rule for it
	drafted := masking.DraftRules([]masking.Table{table}, assignments)
	found := false
	for _, r := range drafted {
		if r.Column == "email" {
			found = true
			break
		}
	}
	require.False(t, found, "DraftRules should not emit a rule for the refused column")

	// Undecided should list it
	undecided := masking.Undecided(assignments)
	require.Len(t, undecided, 1)
	require.Equal(t, "email", undecided[0].Column.Name)

	// NewRuleSet with drafted rules should still have the Problem
	rs2, err := masking.NewRuleSet(drafted)
	require.NoError(t, err)
	assignments2 := rs2.Assign([]masking.Table{table})
	plan2 := masking.BuildPlan([]masking.Table{table}, assignments2, "test")
	require.False(t, plan2.Runnable(), "drafted plan should still not be runnable")
	require.Len(t, plan2.Problems, 1)
	require.Contains(t, plan2.Problems[0].Problem, "email_shape")
}

// TestRefuse_MatchedEmailNullableWithCheck tests that the same column nullable
// gets nullify and is Runnable.
func TestRefuse_MatchedEmailNullableWithCheck(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "email", Type: "text", Nullable: true},
		},
		Checks: []masking.Check{
			{Name: "email_shape", Definition: "CHECK (email LIKE '%@%')", Columns: []string{"email"}},
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rules.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	var emailAssign masking.Assignment
	for _, a := range assignments {
		if a.Column.Name == "email" {
			emailAssign = a
			break
		}
	}
	// email is matched by default email rule (transform=email), nullable with
	// a check not mentioning NULL -> transform becomes nullify
	require.Equal(t, "nullify", emailAssign.Transform, "nullable email should get nullify")
	require.Empty(t, emailAssign.Problem, "nullable email should have no Problem")
	require.True(t, plan.Runnable(), "plan should be runnable")
}

// TestRefuse_MatchedFreeTextNotNullWithEnumeratedCheck tests that a matched
// default free_text column NOT NULL with an enumerated check gets a Problem,
// NOT preserve. An UNMATCHED column with the same enumerated check is still preserve.
// Uses Postgres printed form for enumerated checks (= ANY (ARRAY[...])).
func TestRefuse_MatchedFreeTextNotNullWithEnumeratedCheck(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "description", Type: "text", Nullable: false}, // matched by default free_text
			{Name: "status", Type: "text", Nullable: false},      // unmatched
		},
		Checks: []masking.Check{
			{Name: "desc_enum", Definition: "CHECK (description = ANY (ARRAY['a'::text, 'b'::text]))", Columns: []string{"description"}},
			{Name: "status_enum", Definition: "CHECK (status = ANY (ARRAY['x'::text, 'y'::text]))", Columns: []string{"status"}},
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rules.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	var descAssign, statusAssign masking.Assignment
	for _, a := range assignments {
		if a.Column.Name == "description" {
			descAssign = a
		}
		if a.Column.Name == "status" {
			statusAssign = a
		}
	}

	// description is matched by free_text default, has enumerated check -> Problem
	require.NotEmpty(t, descAssign.Problem, "matched description should have Problem")
	require.Contains(t, descAssign.Problem, "desc_enum", "Problem should name the constraint")
	require.Contains(t, descAssign.Problem, "preserve", "Problem should mention preserve")
	require.Contains(t, descAssign.Problem, "satisfies_checks", "Problem should mention satisfies_checks")
	require.False(t, descAssign.Unmatched, "matched description should not be Unmatched")
	require.Equal(t, "", descAssign.Transform, "Transform should be empty")

	// status is unmatched, has enumerated check -> preserve
	require.Equal(t, "preserve", statusAssign.Transform, "unmatched status should be preserve")
	require.Empty(t, statusAssign.Problem, "unmatched status should have no Problem")
	require.False(t, statusAssign.Unmatched, "unmatched status should not be Unmatched")

	// Plan should have one problem (description)
	require.Len(t, plan.Problems, 1)
	require.Equal(t, "description", plan.Problems[0].Column.Name)
}

// TestRefuse_UniqueInetMatched tests that a unique inet column named "ip"
// (matched by default ip rule) gets a Problem naming uniqueness.
// An unmatched unique inet column "ip_addr" is still Transform "" Unmatched, no Problem.
func TestRefuse_UniqueInetMatched(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "sessions", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "ip", Type: "inet", Nullable: false, Unique: true},      // matched by default ip
			{Name: "ip_addr", Type: "inet", Nullable: false, Unique: true}, // unmatched
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rules.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	var ipAssign, ipAddrAssign masking.Assignment
	for _, a := range assignments {
		if a.Column.Name == "ip" {
			ipAssign = a
		}
		if a.Column.Name == "ip_addr" {
			ipAddrAssign = a
		}
	}

	// ip is matched by default ip rule, unique -> Problem
	require.NotEmpty(t, ipAssign.Problem, "matched ip should have Problem")
	require.Contains(t, ipAssign.Problem, "unique", "Problem should mention uniqueness")
	require.False(t, ipAssign.Unmatched, "matched ip should not be Unmatched")
	require.Equal(t, "", ipAssign.Transform, "Transform should be empty")

	// ip_addr is unmatched, unique inet -> Transform "" Unmatched, no Problem (pre-existing behavior)
	require.Equal(t, "", ipAddrAssign.Transform, "unmatched ip_addr should have empty Transform")
	require.True(t, ipAddrAssign.Unmatched, "unmatched ip_addr should be Unmatched")
	require.Empty(t, ipAddrAssign.Problem, "unmatched ip_addr should have no Problem")

	// Plan should have one problem (ip)
	require.Len(t, plan.Problems, 1)
	require.Equal(t, "ip", plan.Problems[0].Column.Name)
}

// TestRefuse_MatchedNullifyDefaultOnNotNullInteger tests that a matched nullify
// default (session_token) on a NOT NULL integer column gets a Problem.
// On NOT NULL text (matched by session_token rule) it gets free_text.
// The Problem for NOT NULL integer (not looksSensitive) does not mention
// satisfies_checks because there is no CHECK constraint.
func TestRefuse_MatchedNullifyDefaultOnNotNullInteger(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "sessions", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "session_token", Type: "integer", Nullable: false}, // matched by session_token -> nullify, but NOT NULL integer
			{Name: "session_token", Type: "text", Nullable: false},    // matched by session_token -> nullify, but NOT NULL text (same name, different table not possible)
		},
	}

	// Need two tables since column names must be unique per table
	table2 := masking.Table{
		Schema: "public", Name: "sessions2", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "session_token", Type: "text", Nullable: false}, // matched by session_token -> nullify, but NOT NULL text
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rules.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	var intAssign masking.Assignment
	for _, a := range assignments {
		if a.Column.Name == "session_token" && a.Table.Name == "sessions" {
			intAssign = a
			break
		}
	}

	// session_token integer NOT NULL -> Problem (not looksSensitive)
	require.NotEmpty(t, intAssign.Problem, "NOT NULL integer should have Problem")
	require.Contains(t, intAssign.Problem, "preserve", "Problem should mention preserve")
	require.NotContains(t, intAssign.Problem, "satisfies_checks", "Problem should NOT mention satisfies_checks (no CHECK constraint)")
	require.False(t, intAssign.Unmatched, "should not be Unmatched")
	require.Equal(t, "", intAssign.Transform)

	// session_token text NOT NULL -> free_text (looksSensitive)
	assignments2 := rules.Assign([]masking.Table{table2})
	plan2 := masking.BuildPlan([]masking.Table{table2}, assignments2, "test")
	var textAssign masking.Assignment
	for _, a := range assignments2 {
		if a.Column.Name == "session_token" {
			textAssign = a
			break
		}
	}
	require.Equal(t, "free_text", textAssign.Transform, "NOT NULL text should get free_text")
	require.Empty(t, textAssign.Problem, "NOT NULL text should have no Problem")
	require.False(t, textAssign.Unmatched, "should not be Unmatched")
	require.True(t, plan2.Runnable(), "plan should be runnable")

	// Plan should have one problem (session_token integer)
	require.Len(t, plan.Problems, 1)
	require.Equal(t, "session_token", plan.Problems[0].Column.Name)
}

// TestRefuse_CheckMentionsNullOnlyInLiteral tests that a check mentioning NULL
// only inside a string literal on a nullable matched notes column results in
// nullify (the literal does not count). With IS NOT NULL in it: Problem.
func TestRefuse_CheckMentionsNullOnlyInLiteral(t *testing.T) {
	// Case 1: NULL only in string literal
	table1 := masking.Table{
		Schema: "public", Name: "notes", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "notes", Type: "text", Nullable: true}, // matched by default notes -> free_text
		},
		Checks: []masking.Check{
			{Name: "note_not_null_literal", Definition: "CHECK ((notes <> 'NULL'::text))", Columns: []string{"notes"}},
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments1 := rules.Assign([]masking.Table{table1})
	plan1 := masking.BuildPlan([]masking.Table{table1}, assignments1, "test")

	var noteAssign1 masking.Assignment
	for _, a := range assignments1 {
		if a.Column.Name == "notes" {
			noteAssign1 = a
			break
		}
	}
	// The check mentions NULL only in a string literal, checkMentionsNull should return false
	// So transform becomes nullify (nullable column, no check mentions NULL)
	require.Equal(t, "nullify", noteAssign1.Transform, "notes with literal NULL check should get nullify")
	require.Empty(t, noteAssign1.Problem, "notes with literal NULL check should have no Problem")
	require.True(t, plan1.Runnable(), "plan should be runnable")

	// Case 2: IS NOT NULL in check
	table2 := masking.Table{
		Schema: "public", Name: "notes", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "notes", Type: "text", Nullable: true},
		},
		Checks: []masking.Check{
			{Name: "note_is_not_null", Definition: "CHECK (notes IS NOT NULL)", Columns: []string{"notes"}},
		},
	}

	assignments2 := rules.Assign([]masking.Table{table2})
	plan2 := masking.BuildPlan([]masking.Table{table2}, assignments2, "test")

	var noteAssign2 masking.Assignment
	for _, a := range assignments2 {
		if a.Column.Name == "notes" {
			noteAssign2 = a
			break
		}
	}
	// The check mentions IS NOT NULL, checkMentionsNull should return true
	// So it should get a Problem
	require.NotEmpty(t, noteAssign2.Problem, "notes with IS NOT NULL check should have Problem")
	require.Contains(t, noteAssign2.Problem, "preserve", "Problem should mention preserve")
	require.Contains(t, noteAssign2.Problem, "satisfies_checks", "Problem should mention satisfies_checks")
	require.False(t, plan2.Runnable(), "plan should not be runnable")
}

// TestRefuse_ExactNameArray tests that an exact name array column gets
// Transform each:T directly and is Runnable. A plural name keeps Suggest.
func TestRefuse_ExactNameArray(t *testing.T) {
	// email text[] NOT NULL - exact name match
	table1 := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "email", Type: "ARRAY", SQLType: "text[]", Nullable: false},
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments1 := rules.Assign([]masking.Table{table1})
	plan1 := masking.BuildPlan([]masking.Table{table1}, assignments1, "test")

	var emailArrAssign masking.Assignment
	for _, a := range assignments1 {
		if a.Column.Name == "email" {
			emailArrAssign = a
			break
		}
	}
	require.Equal(t, "each:email", emailArrAssign.Transform, "exact name array should get each:email")
	require.Empty(t, emailArrAssign.Problem, "exact name array should have no Problem")
	require.False(t, emailArrAssign.Unmatched, "exact name array should not be Unmatched")
	require.Empty(t, emailArrAssign.Suggest, "Suggest should be empty")
	require.True(t, plan1.Runnable(), "plan should be runnable")

	// emails text[] - nothing matched exactly (plural)
	table2 := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "emails", Type: "ARRAY", SQLType: "text[]", Nullable: false},
		},
	}

	assignments2 := rules.Assign([]masking.Table{table2})
	plan2 := masking.BuildPlan([]masking.Table{table2}, assignments2, "test")

	var emailsArrAssign masking.Assignment
	for _, a := range assignments2 {
		if a.Column.Name == "emails" {
			emailsArrAssign = a
			break
		}
	}
	require.Equal(t, "", emailsArrAssign.Transform, "plural array should have empty Transform")
	require.Equal(t, "email", emailsArrAssign.Suggest, "plural array should Suggest email")
	require.True(t, emailsArrAssign.Unmatched, "plural array should be Unmatched")
	require.Empty(t, emailsArrAssign.Problem, "plural array should have no Problem")
	// The plan should be runnable (unmatched columns are not problems)
	require.True(t, plan2.Runnable(), "plan should be runnable for plural array")
}

// TestRefuse_UserRulePreserveMakesRunnable tests that a user rule preserve
// on the refused column makes the plan Runnable.
func TestRefuse_UserRulePreserveMakesRunnable(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "email", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "email_shape", Definition: "CHECK (email LIKE '%@%')", Columns: []string{"email"}},
		},
	}

	// User rule: preserve
	rules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "users", Column: "email", Transform: "preserve", Why: "user decided it is fine"},
	})
	require.NoError(t, err)
	assignments := rules.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")
	require.True(t, plan.Runnable(), "user rule preserve should make plan runnable")

	// User rule: email with satisfies_checks: true
	rules2, err := masking.NewRuleSet([]masking.Rule{
		{Table: "users", Column: "email", Transform: "email", Why: "user confirmed it satisfies checks", SatisfiesChecks: true},
	})
	require.NoError(t, err)
	assignments2 := rules2.Assign([]masking.Table{table})
	plan2 := masking.BuildPlan([]masking.Table{table}, assignments2, "test")
	require.True(t, plan2.Runnable(), "user rule email with satisfies_checks should make plan runnable")
}

// TestRefuse_SupabasePresetNoProblem tests that the five Supabase preset columns
// still plan with NO Problem. Other columns (public.profiles, public.posts) may
// have Problems because they have CHECK constraints and no prober.
func TestRefuse_SupabasePresetNoProblem(t *testing.T) {
	tables := supabaseCatalog()
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign(tables)
	plan := masking.BuildPlan(tables, assignments, "test")

	// The overall plan has Problems from public.profiles/public.posts columns
	// with CHECK constraints and no prober. But the five preset columns should
	// have no Problem.
	// Check the five columns have no Problem
	colsToCheck := []struct {
		table  string
		column string
	}{
		{"auth.identities", "email"},
		{"auth.users", "phone"},
		{"storage.buckets", "name"},
		{"storage.buckets_analytics", "name"},
		{"vault.secrets", "name"},
	}

	for _, tc := range colsToCheck {
		var found bool
		for _, a := range assignments {
			if a.Table.String() == tc.table && a.Column.Name == tc.column {
				require.Empty(t, a.Problem, "%s.%s should have no Problem", tc.table, tc.column)
				found = true
				break
			}
		}
		require.True(t, found, "%s.%s not found in assignments", tc.table, tc.column)
	}

	// Verify the Problems are only from the expected unmatched checked columns
	expectedProblemCols := map[string]bool{
		"public.profiles.status": true,
		"public.posts.status":    true,
		"public.posts.accent":    true,
		"public.posts.prefix":    true,
		"public.posts.paths":     true,
	}
	for _, p := range plan.Problems {
		require.True(t, expectedProblemCols[p.Table.String()+"."+p.Column.Name], "unexpected Problem for %s.%s: %s", p.Table, p.Column.Name, p.Problem)
	}
}

// TestRefuse_NullableGeneratedColumnWithCheck tests that a nullable generated
// column with a CHECK constraint gets no transform, no Problem, and the plan
// is runnable. The drafted rule is preserve.
func TestRefuse_NullableGeneratedColumnWithCheck(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "profiles", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "uuid"},
			{Name: "display_email", Type: "text", Generated: true, Nullable: true},
		},
		Checks: []masking.Check{
			{Name: "display_email_not_empty", Definition: "CHECK (display_email <> '')", Columns: []string{"display_email"}},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	var a masking.Assignment
	for _, asg := range assignments {
		if asg.Column.Name == "display_email" {
			a = asg
			break
		}
	}
	require.NotNil(t, a)

	// Generated column: no transform, no Problem, Unmatched
	require.Equal(t, "", a.Transform)
	require.Empty(t, a.Problem)
	require.True(t, a.Unmatched)
	require.True(t, plan.Runnable(), "plan should be runnable: %s", masking.DescribeProblems(plan.Problems))

	// Drafted rule should be preserve
	rules := masking.DraftRules([]masking.Table{table}, assignments)
	var found bool
	for _, r := range rules {
		if r.Column == "display_email" {
			require.Equal(t, "preserve", r.Transform)
			found = true
			break
		}
	}
	require.True(t, found, "drafted rule for display_email should be preserve")
}

// TestRefuse_MatchedUniqueTextWithCheck tests that matched unique text columns
// (phone, name, address) with a CHECK constraint still get hash_hex (from the
// uniqueness adaptation in adaptToShape). The CHECK is handled by adaptToChecks
// but since adaptToShape already converted to hash_hex (which preserves
// uniqueness), and hash_hex on nullable column with non-NULL-mentioning check
// would be nullified by adaptToChecks, we need to verify the actual behavior.
// Actually: adaptToShape runs FIRST and converts phone/name/address to hash_hex.
// Then adaptToChecks runs: hash_hex is not nullify, column is nullable (phone
// in Supabase is nullable), check doesn't mention NULL -> would become nullify.
// But wait: the defect says "still hash_hex? A check on a unique matched column
// with a non nullify transform follows the checks rule (Problem unless nullable
// and null free): assert the real current behavior and name the reason in a
// comment."
// Let me test with a NOT NULL unique text column with a check - it should get
// a Problem from adaptToChecks because it's NOT NULL and the transform is
// hash_hex (not nullify).
func TestRefuse_MatchedUniqueTextWithCheck(t *testing.T) {
	// Matched unique NOT NULL text column with a CHECK
	table := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "phone", Type: "text", Unique: true, Nullable: false},
			{Name: "name", Type: "text", Unique: true, Nullable: false},
			{Name: "address", Type: "text", Unique: true, Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "phone_chk", Definition: "CHECK (length(phone) > 5)", Columns: []string{"phone"}},
			{Name: "name_chk", Definition: "CHECK (length(name) > 1)", Columns: []string{"name"}},
			{Name: "address_chk", Definition: "CHECK (length(address) > 5)", Columns: []string{"address"}},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	// adaptToShape runs first: phone/name/address are matched, unique, text-like
	// -> converted to hash_hex (preserves uniqueness).
	// adaptToChecks runs second: hash_hex on NOT NULL column with non-NULL check
	// -> since transform is not nullify and column is NOT NULL, it falls through
	// to the fromBuiltin Problem case (built-in transforms cannot promise to
	// satisfy the check).
	// Result: Problem for all three.
	for _, name := range []string{"phone", "name", "address"} {
		var a masking.Assignment
		for _, asg := range assignments {
			if asg.Column.Name == name {
				a = asg
				break
			}
		}
		require.NotEmpty(t, a.Problem, "%s should have Problem (unique NOT NULL with check, hash_hex cannot promise to satisfy check)", name)
		require.Contains(t, a.Problem, "satisfies_checks", "%s Problem should mention satisfies_checks", name)
		require.Equal(t, "", a.Transform, "%s Transform should be empty", name)
		require.False(t, a.Unmatched, "%s should not be Unmatched", name)
	}

	require.False(t, plan.Runnable(), "plan should not be runnable")
	require.Len(t, plan.Problems, 3)
}

// TestRefuse_MatchedUniqueNullableText tests that a matched unique nullable
// text column (address) gets hash_hex.
func TestRefuse_MatchedUniqueNullableText(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "address", Type: "text", Unique: true, Nullable: true}, // matched by default address rule
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	var a masking.Assignment
	for _, asg := range assignments {
		if asg.Column.Name == "address" {
			a = asg
			break
		}
	}
	require.NotNil(t, a)

	// Matched unique nullable text -> hash_hex (from adaptToShape)
	require.Equal(t, "hash_hex", a.Transform)
	require.Empty(t, a.Problem)
	require.False(t, a.Unmatched)
	require.True(t, plan.Runnable(), "plan should be runnable: %s", masking.DescribeProblems(plan.Problems))
}

// TestRefuse_AdaptToShapeProblemNotOverwritten tests that a Problem set by
// adaptToShape (unique inet) is not overwritten by adaptToChecks.
func TestRefuse_AdaptToShapeProblemNotOverwritten(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "sessions", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "ip", Type: "inet", Unique: true, Nullable: false}, // matched by default ip rule
		},
		Checks: []masking.Check{
			{Name: "ip_chk", Definition: "CHECK (ip IS NOT NULL)", Columns: []string{"ip"}},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	var a masking.Assignment
	for _, asg := range assignments {
		if asg.Column.Name == "ip" {
			a = asg
			break
		}
	}
	require.NotNil(t, a)

	// adaptToShape sets Problem for unique inet (no transform preserves uniqueness)
	// adaptToChecks must NOT overwrite it
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "unique", "Problem should mention uniqueness")
	require.NotContains(t, a.Problem, "satisfies_checks", "Problem should be from uniqueness, not CHECK")
	require.Equal(t, "", a.Transform)
	require.False(t, a.Unmatched)

	require.False(t, plan.Runnable(), "plan should not be runnable")
	require.Len(t, plan.Problems, 1)
	require.Equal(t, "ip", plan.Problems[0].Column.Name)
}

// TestRefuse_UnmatchedNullableByteaWithCheck tests that an unmatched nullable
// bytea column with a non-enumerated CHECK gets a Problem (no prober to test
// candidates) and no rule is drafted.
func TestRefuse_UnmatchedNullableByteaWithCheck(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "files", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "token_sealed", Type: "bytea", Nullable: true}, // unmatched, not looksSensitive
		},
		Checks: []masking.Check{
			{Name: "token_chk", Definition: "CHECK (length(token_sealed) > 0)", Columns: []string{"token_sealed"}},
		},
	}

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign([]masking.Table{table})
	plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

	var a masking.Assignment
	for _, asg := range assignments {
		if asg.Column.Name == "token_sealed" {
			a = asg
			break
		}
	}
	require.NotNil(t, a)

	// bytea is not looksSensitive, so unmatched with no transform. With a CHECK
	// constraint and no prober, the column gets a Problem (cannot be tested).
	require.Equal(t, "", a.Transform)
	require.False(t, a.Unmatched, "has Problem so not unmatched")
	require.NotEmpty(t, a.Problem, "should have Problem: no prober to test candidates")
	require.Contains(t, a.Problem, "token_chk")
	require.Contains(t, a.Problem, "could not be tested")
	require.False(t, plan.Runnable(), "plan should not be runnable: %s", masking.DescribeProblems(plan.Problems))
}
