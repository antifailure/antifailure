package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestCheck_EnumeratesRecognisesAFixedList(t *testing.T) {
	tests := []struct {
		name       string
		check      masking.Check
		column     string
		wantEnum   bool
		wantCovers bool
	}{
		{
			name: "simple ANY ARRAY",
			check: masking.Check{
				Name:       "status_check",
				Definition: "CHECK ((status = ANY (ARRAY['a'::text, 'b'::text])))",
				Columns:    []string{"status"},
			},
			column:     "status",
			wantEnum:   true,
			wantCovers: true,
		},
		{
			name: "Postgres printed form with casts",
			check: masking.Check{
				Name:       "status_check",
				Definition: "CHECK (((status)::text = ANY ((ARRAY['a'::character varying, 'b'::character varying])::text[])))",
				Columns:    []string{"status"},
			},
			column:     "status",
			wantEnum:   true,
			wantCovers: true,
		},
		{
			name: "IN list",
			check: masking.Check{
				Name:       "kind_check",
				Definition: "CHECK ((kind IN ('x','y')))",
				Columns:    []string{"kind"},
			},
			column:     "kind",
			wantEnum:   false, // Postgres prints IN lists as = ANY (ARRAY[...]), so a literal IN is not the printed form
			wantCovers: true,
		},
		{
			name: "length check is not enumerated",
			check: masking.Check{
				Name:       "bio_length",
				Definition: "CHECK ((length(bio) > 0))",
				Columns:    []string{"bio"},
			},
			column:     "bio",
			wantEnum:   false,
			wantCovers: true,
		},
		{
			name: "two column check is not enumerated for either",
			check: masking.Check{
				Name:       "pair_check",
				Definition: "CHECK (note IS NULL OR status <> 'void')",
				Columns:    []string{"note", "status"},
			},
			column:     "note",
			wantEnum:   false,
			wantCovers: true,
		},
		{
			name: "enumerated check on wrong column",
			check: masking.Check{
				Name:       "status_check",
				Definition: "CHECK ((status = ANY (ARRAY['a'::text, 'b'::text])))",
				Columns:    []string{"status"},
			},
			column:     "other",
			wantEnum:   false,
			wantCovers: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotEnum := tc.check.Enumerates(tc.column)
			require.Equal(t, tc.wantEnum, gotEnum, "Enumerates(%q)", tc.column)
			gotCovers := tc.check.Covers(tc.column)
			require.Equal(t, tc.wantCovers, gotCovers, "Covers(%q)", tc.column)
		})
	}
}

func TestPlan_RefusesATransformThatCanViolateACheck(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "bio", Type: "text", Nullable: true},
			{Name: "nick", Type: "text", Nullable: true},
			{Name: "status", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "bio_length", Definition: "CHECK ((length(bio) > 0))", Columns: []string{"bio"}},
			{Name: "nick_not_null", Definition: "CHECK ((nick IS NOT NULL))", Columns: []string{"nick"}},
			{Name: "status_enum", Definition: "CHECK ((status = ANY (ARRAY['open'::text, 'paid'::text])))", Columns: []string{"status"}},
		},
	}

	// nick is an unmatched column with a CHECK constraint and no prober,
	// so it gets a Problem in all subtests where no rule targets it.
	nickProblem := "public.users.nick has the CHECK constraint nick_not_null, CHECK ((nick IS NOT NULL)). Nothing recognised this column and the check could not be tested against the database because planning had no database connection. Write a rule with a transform that fits and satisfies_checks: true, or write preserve once you have decided its values are not personal data."

	t.Run("free_text on column with length check is refused", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "bio", Transform: "free_text", Why: "test"},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		require.False(t, plan.Runnable())
		require.Len(t, plan.Problems, 2, "bio (user rule) and nick (unmatched with check) both have Problems")
		// Find bio problem
		foundBio := false
		for _, p := range plan.Problems {
			if p.Column.Name == "bio" {
				require.Contains(t, p.Problem, "bio_length")
				require.Contains(t, p.Problem, "length(bio) > 0")
				foundBio = true
			}
		}
		require.True(t, foundBio, "bio problem not found")
		// Find nick problem
		foundNick := false
		for _, p := range plan.Problems {
			if p.Column.Name == "nick" {
				require.Equal(t, nickProblem, p.Problem)
				foundNick = true
			}
		}
		require.True(t, foundNick, "nick problem not found")
	})

	t.Run("free_text with satisfies_checks is allowed", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "bio", Transform: "free_text", Why: "test", SatisfiesChecks: true},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		// nick still has a Problem (unmatched with check, no prober)
		require.False(t, plan.Runnable(), "plan not runnable due to nick: %s", masking.DescribeProblems(plan.Problems))
		require.Len(t, plan.Problems, 1)
		require.Equal(t, "nick", plan.Problems[0].Column.Name)
		require.Equal(t, nickProblem, plan.Problems[0].Problem)
	})

	t.Run("preserve is always allowed", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "bio", Transform: "preserve", Why: "test"},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		require.False(t, plan.Runnable(), "plan not runnable due to nick: %s", masking.DescribeProblems(plan.Problems))
		require.Len(t, plan.Problems, 1)
		require.Equal(t, "nick", plan.Problems[0].Column.Name)
		require.Equal(t, nickProblem, plan.Problems[0].Problem)
	})

	t.Run("nullify on nullable column with length check is allowed", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "bio", Transform: "nullify", Why: "test"},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		require.False(t, plan.Runnable(), "plan not runnable due to nick: %s", masking.DescribeProblems(plan.Problems))
		require.Len(t, plan.Problems, 1)
		require.Equal(t, "nick", plan.Problems[0].Column.Name)
		require.Equal(t, nickProblem, plan.Problems[0].Problem)
	})

	t.Run("nullify with IS NOT NULL check is refused", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "nick", Transform: "nullify", Why: "test"},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		require.False(t, plan.Runnable())
		// nick has a Problem from the user rule (nullify violates IS NOT NULL)
		// No Problem from adaptToChecks because nick is matched by the user rule
		require.Len(t, plan.Problems, 1)
		require.Contains(t, plan.Problems[0].Problem, "nick_not_null")
		require.Contains(t, plan.Problems[0].Problem, "IS NOT NULL")
	})
}

func TestAssign_DefaultsStayClearOfChecks(t *testing.T) {
	table := masking.Table{
		Schema: "public", Name: "users", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "email", Type: "text", Nullable: false},
			{Name: "notes", Type: "text", Nullable: true},
			{Name: "status", Type: "text", Nullable: false},
			{Name: "kind", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "email_shape", Definition: "CHECK (email LIKE '%@%')", Columns: []string{"email"}},
			{Name: "notes_check", Definition: "CHECK (length(notes) > 10)", Columns: []string{"notes"}},
			{Name: "status_enum", Definition: "CHECK ((status = ANY (ARRAY['open'::text, 'paid'::text, 'void'::text])))", Columns: []string{"status"}},
			{Name: "kind_enum", Definition: "CHECK (kind = ANY (ARRAY['a'::text, 'b'::text]))", Columns: []string{"kind"}},
		},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rules.Assign([]masking.Table{table})
	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	t.Run("email NOT NULL with non-enumerated check (matched) -> Problem", func(t *testing.T) {
		a := byCol["email"]
		require.Equal(t, "", a.Transform)
		require.False(t, a.Unmatched)
		require.NotEmpty(t, a.Problem)
		require.Contains(t, a.Problem, "email_shape")
		require.Contains(t, a.Problem, "preserve")
		require.Contains(t, a.Problem, "satisfies_checks")
	})

	t.Run("notes nullable with non-enumerated check not mentioning NULL -> nullify", func(t *testing.T) {
		a := byCol["notes"]
		require.Equal(t, "nullify", a.Transform)
		require.False(t, a.Unmatched)
		require.Empty(t, a.Problem)
	})

	t.Run("status NOT NULL with enumerated check (unmatched) -> preserve", func(t *testing.T) {
		a := byCol["status"]
		require.Equal(t, "preserve", a.Transform)
		require.False(t, a.Unmatched)
		require.Empty(t, a.Problem)
		require.Contains(t, a.Why, "category")
		require.Contains(t, a.Why, "status_enum")
	})

	t.Run("kind NOT NULL with enumerated check (unmatched) -> preserve", func(t *testing.T) {
		// The column is unmatched and NOT NULL, and the enumerated check makes it preserve.
		a := byCol["kind"]
		require.Equal(t, "preserve", a.Transform)
		require.False(t, a.Unmatched)
		require.Empty(t, a.Problem)
		require.Contains(t, a.Why, "category")
		require.Contains(t, a.Why, "kind_enum")
	})
}

func TestDraftRules_KeepCheckedColumnsAndTheDraftPlansClean(t *testing.T) {
	tables := []masking.Table{
		{
			Schema: "public", Name: "users", PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "integer"},
				{Name: "email", Type: "text", Nullable: false},
				{Name: "notes", Type: "text", Nullable: true},
				{Name: "status", Type: "text", Nullable: false},
				{Name: "kind", Type: "text", Nullable: false},
				{Name: "plain_notes", Type: "text", Nullable: true},
			},
			Checks: []masking.Check{
				{Name: "email_shape", Definition: "CHECK (email LIKE '%@%')", Columns: []string{"email"}},
				{Name: "notes_check", Definition: "CHECK (length(notes) > 10)", Columns: []string{"notes"}},
				{Name: "status_enum", Definition: "CHECK ((status = ANY (ARRAY['open'::text, 'paid'::text, 'void'::text])))", Columns: []string{"status"}},
				{Name: "kind_enum", Definition: "CHECK (kind = ANY (ARRAY['a'::text, 'b'::text]))", Columns: []string{"kind"}},
			},
		},
	}

	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := defaults.Assign(tables)
	rules := masking.DraftRules(tables, assignments)

	// email is matched by default email rule with a non-enumerated check -> Problem
	// DraftRules emits no rule for it, Undecided lists it
	undecided := masking.Undecided(assignments)
	require.Len(t, undecided, 1)
	require.Equal(t, "email", undecided[0].Column.Name)

	// Check that no rule is drafted for email
	found := false
	for _, r := range rules {
		if r.Column == "email" {
			found = true
			break
		}
	}
	require.False(t, found, "DraftRules should not emit a rule for matched email with check")

	// Re-plan with drafted rules - email will still have Problem
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.Assign(tables), "test")
	require.Len(t, plan.Problems, 1)
	require.Equal(t, "email", plan.Problems[0].Column.Name)

	// Other columns should be fine
	require.Empty(t, plan.Unclassified, "drafted rules must not leave unclassified columns")

	byCol := map[string]masking.Rule{}
	for _, r := range rules {
		byCol[r.Table+"."+r.Column] = r
	}

	t.Run("status enumerated -> preserve with category reason", func(t *testing.T) {
		r := byCol["public.users.status"]
		require.Equal(t, "preserve", r.Transform)
		require.Contains(t, r.Why, "category")
	})

	t.Run("notes nullable with check -> nullify", func(t *testing.T) {
		r := byCol["public.users.notes"]
		require.Equal(t, "nullify", r.Transform)
	})

	t.Run("kind enumerated (unmatched) -> preserve", func(t *testing.T) {
		r := byCol["public.users.kind"]
		require.Equal(t, "preserve", r.Transform)
		require.Contains(t, r.Why, "category")
		require.Contains(t, r.Why, "kind_enum")
	})

	t.Run("plain_notes unmatched nullable -> nullify", func(t *testing.T) {
		r := byCol["public.users.plain_notes"]
		require.Equal(t, "nullify", r.Transform)
	})
}

func TestAssign_ADefaultRuleOnAnEnumeratedColumnIsPreserved(t *testing.T) {
	// Table without the check: the default free_text rule matches "description".
	tableWithoutCheck := masking.Table{
		Schema: "public", Name: "items", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "description", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rules.Assign([]masking.Table{tableWithoutCheck})
	require.Len(t, assignments, 2)
	a := assignments[1] // description is the second column
	require.Equal(t, "free_text", a.Transform, "without the check the default free_text rule matches")
	require.True(t, a.FromDefault)

	// Table WITH the enumerated check: the matched default rule now gets a Problem
	// instead of preserve, because a matched column must not be auto-preserved.
	tableWithCheck := masking.Table{
		Schema: "public", Name: "items", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "description", Type: "text", Nullable: false},
		},
		Checks: []masking.Check{
			{Name: "description_enum", Definition: "CHECK (description = ANY (ARRAY['a'::text, 'b'::text]))", Columns: []string{"description"}},
		},
	}

	assignments = rules.Assign([]masking.Table{tableWithCheck})
	require.Len(t, assignments, 2)
	a = assignments[1]
	require.Equal(t, "", a.Transform)
	require.False(t, a.Unmatched)
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "description_enum")
	require.Contains(t, a.Problem, "preserve")
	require.Contains(t, a.Problem, "satisfies_checks")
	require.True(t, a.FromDefault)

	// BuildPlan on the checked table must NOT be runnable (has Problem).
	plan := masking.BuildPlan([]masking.Table{tableWithCheck}, assignments, "test")
	require.False(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Len(t, plan.Problems, 1)
	require.Equal(t, "description", plan.Problems[0].Column.Name)

	// With a user rule preserve, it becomes runnable.
	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "items", Column: "description", Transform: "preserve", Why: "user decided"},
	})
	require.NoError(t, err)
	userAssignments := userRules.Assign([]masking.Table{tableWithCheck})
	userPlan := masking.BuildPlan([]masking.Table{tableWithCheck}, userAssignments, "test")
	require.True(t, userPlan.Runnable(), "user rule preserve should make plan runnable: %v", masking.DescribeProblems(userPlan.Problems))
}
