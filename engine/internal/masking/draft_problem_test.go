package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestDraftRules_WritesNoRuleForAnAssignmentWithAProblem(t *testing.T) {
	tables := []masking.Table{
		{Schema: "public", Name: "users", Columns: []masking.ColumnInfo{
			{Name: "email", Type: "text", Unique: true},
			{Name: "full_name", Type: "text", Nullable: true},
		}},
	}
	assignments := []masking.Assignment{
		{
			Table: tables[0],
			Column: masking.ColumnInfo{
				Name: "email", Type: "text", Unique: true,
			},
			Transform:   "free_text",
			Problem:     "refused for a test",
			FromDefault: true,
			Matched:     true,
		},
		{
			Table: tables[0],
			Column: masking.ColumnInfo{
				Name: "full_name", Type: "text", Nullable: true,
			},
			Transform:   "email",
			FromDefault: true,
		},
	}
	rules := masking.DraftRules(tables, assignments)
	require.Len(t, rules, 1, "only the healthy column gets a rule")
	require.Equal(t, "public.users", rules[0].Table)
	require.Equal(t, "full_name", rules[0].Column)
	require.Equal(t, "email", rules[0].Transform)
}

func TestUndecided_ListsOnlyProblemsThatAreNotGenerated(t *testing.T) {
	tables := []masking.Table{
		{Schema: "public", Name: "users", Columns: []masking.ColumnInfo{
			{Name: "email", Type: "text", Unique: true},
			{Name: "computed_email", Type: "text", Generated: true},
			{Name: "full_name", Type: "text", Nullable: true},
		}},
		{Schema: "public", Name: "orders", Columns: []masking.ColumnInfo{
			{Name: "customer_email", Type: "text", Nullable: true},
		}},
	}
	assignments := []masking.Assignment{
		{
			Table: tables[0],
			Column: masking.ColumnInfo{
				Name: "email", Type: "text", Unique: true,
			},
			Problem: "refused for a test",
		},
		{
			Table: tables[0],
			Column: masking.ColumnInfo{
				Name: "computed_email", Type: "text", Generated: true,
			},
			Problem: "refused for a test",
		},
		{
			Table: tables[1],
			Column: masking.ColumnInfo{
				Name: "customer_email", Type: "text", Nullable: true,
			},
			Problem: "refused for a test",
		},
		{
			Table: tables[0],
			Column: masking.ColumnInfo{
				Name: "full_name", Type: "text", Nullable: true,
			},
			Transform: "free_text",
		},
	}
	undecided := masking.Undecided(assignments)
	require.Len(t, undecided, 2, "only non-generated problem columns are listed")
	// Sorted by table then column
	require.Equal(t, "public.orders", undecided[0].Table.String())
	require.Equal(t, "customer_email", undecided[0].Column.Name)
	require.Equal(t, "public.users", undecided[1].Table.String())
	require.Equal(t, "email", undecided[1].Column.Name)
}
