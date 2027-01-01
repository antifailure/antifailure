package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestAssign_AnUnmatchedNullableColumnUnderAnEnumeratedCheckIsKept(t *testing.T) {
	// 1. Table WITHOUT the check: category gets a keyed replacement + Unmatched true
	tableWithoutCheck := masking.Table{
		Schema: "public", Name: "items", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "category", Type: "text", Nullable: true},
			{Name: "tier", Type: "text", Nullable: true, Unique: true},
			{Name: "email", Type: "text", Nullable: true},
		},
		Checks: []masking.Check{},
	}

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)

	assignments := rules.Probing(variedSample()).Assign([]masking.Table{tableWithoutCheck})
	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	t.Run("category without check is masked and unmatched", func(t *testing.T) {
		a := byCol["category"]
		require.Equal(t, "string_remap:shape", a.Transform)
		require.True(t, a.Unmatched)
		require.Empty(t, a.Problem)
	})

	t.Run("tier without check (unique) -> string_remap Unmatched", func(t *testing.T) {
		// hash_hex keeps the length, and two short values collided in it.
		a := byCol["tier"]
		require.Equal(t, "string_remap:shape", a.Transform)
		require.True(t, a.Unmatched)
		require.Empty(t, a.Problem)
	})

	t.Run("email without check -> email FromDefault", func(t *testing.T) {
		a := byCol["email"]
		require.Equal(t, "email", a.Transform)
		require.True(t, a.FromDefault)
		require.False(t, a.Unmatched)
		require.Empty(t, a.Problem)
	})

	// 2. Table WITH the enumerated checks
	tableWithChecks := masking.Table{
		Schema: "public", Name: "items", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "category", Type: "text", Nullable: true},
			{Name: "tier", Type: "text", Nullable: true, Unique: true},
			{Name: "email", Type: "text", Nullable: true},
		},
		Checks: []masking.Check{
			{
				Name:       "category_enum",
				Definition: "CHECK ((category = ANY (ARRAY['a'::text, 'b'::text])))",
				Columns:    []string{"category"},
			},
			{
				Name:       "tier_enum",
				Definition: "CHECK ((tier = ANY (ARRAY['a'::text, 'b'::text])))",
				Columns:    []string{"tier"},
			},
			{
				Name:       "email_enum",
				Definition: "CHECK ((email = ANY (ARRAY['a'::text, 'b'::text])))",
				Columns:    []string{"email"},
			},
		},
	}

	assignments = rules.Assign([]masking.Table{tableWithChecks})
	byCol = map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Column.Name] = a
	}

	t.Run("category with enumerated check -> preserve", func(t *testing.T) {
		a := byCol["category"]
		require.Equal(t, "preserve", a.Transform)
		require.False(t, a.Unmatched)
		require.Empty(t, a.Problem)
		require.Contains(t, a.Why, "category_enum")
		require.Contains(t, a.Why, "category")
	})

	t.Run("tier with enumerated check (unique) -> preserve", func(t *testing.T) {
		a := byCol["tier"]
		require.Equal(t, "preserve", a.Transform)
		require.False(t, a.Unmatched)
		require.Empty(t, a.Problem)
		require.Contains(t, a.Why, "tier_enum")
		require.Contains(t, a.Why, "tier")
	})

	t.Run("email with enumerated check (matched by default rule) -> nullify", func(t *testing.T) {
		a := byCol["email"]
		// The email column is matched by the built-in email rule, so fromBuiltin is true.
		// The enumerated check does not mention NULL, and the column is nullable.
		// Per adaptToChecks, a matched column with an enumerated check must NOT be turned into preserve.
		// Instead, since it's nullable and the check doesn't mention NULL, it becomes nullify.
		require.Equal(t, "nullify", a.Transform)
		require.False(t, a.Unmatched)
		require.Empty(t, a.Problem)
	})
}
