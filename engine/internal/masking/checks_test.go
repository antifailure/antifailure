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
			wantEnum:   true,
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

	t.Run("free_text on column with length check is refused", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "bio", Transform: "free_text", Why: "test"},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		require.False(t, plan.Runnable())
		require.Len(t, plan.Problems, 1)
		require.Contains(t, plan.Problems[0].Problem, "bio_length")
		require.Contains(t, plan.Problems[0].Problem, "length(bio) > 0")
	})

	t.Run("free_text with satisfies_checks is allowed", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "bio", Transform: "free_text", Why: "test", SatisfiesChecks: true},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	})

	t.Run("preserve is always allowed", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "bio", Transform: "preserve", Why: "test"},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	})

	t.Run("nullify on nullable column with length check is allowed", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "bio", Transform: "nullify", Why: "test"},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	})

	t.Run("nullify with IS NOT NULL check is refused", func(t *testing.T) {
		rules, err := masking.NewRuleSet([]masking.Rule{
			{Table: "users", Column: "nick", Transform: "nullify", Why: "test"},
		})
		require.NoError(t, err)
		plan := masking.BuildPlan([]masking.Table{table}, rules.Assign([]masking.Table{table}), "test")
		require.False(t, plan.Runnable())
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
			{Name: "status_enum", Definition: "CHECK (status IN ('open','paid','void'))", Columns: []string{"status"}},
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

	t.Run("email NOT NULL with non-enumerated check -> unmatched", func(t *testing.T) {
		a := byCol["email"]
		require.Equal(t, "", a.Transform)
		require.True(t, a.Unmatched)
		require.Contains(t, a.Why, "email_shape")
		require.Contains(t, a.Why, "copied unchanged")
	})

	t.Run("notes nullable with non-enumerated check not mentioning NULL -> nullify", func(t *testing.T) {
		a := byCol["notes"]
		require.Equal(t, "nullify", a.Transform)
		require.False(t, a.Unmatched)
	})

	t.Run("status NOT NULL with enumerated check -> preserve", func(t *testing.T) {
		a := byCol["status"]
		require.Equal(t, "preserve", a.Transform)
		require.False(t, a.Unmatched)
		require.Contains(t, a.Why, "category")
		require.Contains(t, a.Why, "status_enum")
	})

	t.Run("kind NOT NULL with enumerated check -> preserve", func(t *testing.T) {
		// The column is unmatched and NOT NULL, and the enumerated check makes it preserve.
		a := byCol["kind"]
		require.Equal(t, "preserve", a.Transform)
		require.False(t, a.Unmatched)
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
				{Name: "status_enum", Definition: "CHECK (status IN ('open','paid','void'))", Columns: []string{"status"}},
				{Name: "kind_enum", Definition: "CHECK (kind = ANY (ARRAY['a'::text, 'b'::text]))", Columns: []string{"kind"}},
			},
		},
	}

	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := defaults.Assign(tables)
	rules := masking.DraftRules(tables, assignments)

	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.Assign(tables), "test")
	require.Empty(t, plan.Problems, "drafted rules must not produce problems: %v", masking.DescribeProblems(plan.Problems))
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

	t.Run("email non-enumerated NOT NULL -> preserve with constraint name", func(t *testing.T) {
		r := byCol["public.users.email"]
		require.Equal(t, "preserve", r.Transform)
		require.Contains(t, r.Why, "email_shape")
		require.Contains(t, r.Why, "copied unchanged")
	})

	t.Run("kind enumerated with default free_text -> preserve", func(t *testing.T) {
		r := byCol["public.users.kind"]
		require.Equal(t, "preserve", r.Transform)
		require.Contains(t, r.Why, "category")
		require.Contains(t, r.Why, "kind_enum")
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

	// Table WITH the enumerated check: the check should override to preserve.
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
	require.Equal(t, "preserve", a.Transform)
	require.False(t, a.Unmatched)
	require.True(t, a.FromDefault)
	require.Contains(t, a.Why, "category")
	require.Contains(t, a.Why, "description_enum")

	// BuildPlan on the checked table must be runnable.
	plan := masking.BuildPlan([]masking.Table{tableWithCheck}, assignments, "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
}
