package masking_test

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// reconcileHashTables is the shape that broke `af mask init`: a hashed key that
// a foreign key points at without ON UPDATE CASCADE. The default rules are fine
// with it, and a rule written for it as a user rule is refused by the plan.
func reconcileHashTables() []masking.Table {
	codes := masking.Table{
		Schema: "public", Name: "mcp_oauth_codes", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "hash", Type: "text", Unique: true},
		},
		ReferencedBy: []masking.Reference{{
			Constraint:    "mcp_oauth_tokens_code_hash_fkey",
			Child:         "public.mcp_oauth_tokens",
			ChildColumns:  []string{"code_hash"},
			ParentColumns: []string{"hash"},
			OnUpdate:      "a",
		}},
	}
	tokens := masking.Table{
		Schema: "public", Name: "mcp_oauth_tokens", PrimaryKey: []string{"id"},
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "code_hash", Type: "text", Nullable: true},
			{Name: "note", Type: "text", Nullable: true},
		},
	}
	return []masking.Table{codes, tokens}
}

func reconcileFind(t *testing.T, assignments []masking.Assignment, table, column string) masking.Assignment {
	t.Helper()
	for _, a := range assignments {
		if a.Table.String() == table && a.Column.Name == column {
			return a
		}
	}
	t.Fatalf("no assignment for %s.%s", table, column)
	return masking.Assignment{}
}

func reconcileFirstPass(t *testing.T, tables []masking.Table) []masking.Assignment {
	t.Helper()
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	return rs.Assign(tables)
}

// The referenced hash is text no rule names. The first pass used to copy it and
// say nothing, and now it refuses it by name, before anything is drafted.
func TestDraftRefusals_TheReferencedHashIsRefusedInTheFirstPass(t *testing.T) {
	hash := reconcileFind(t, reconcileFirstPass(t, reconcileHashTables()), "public.mcp_oauth_codes", "hash")
	require.Contains(t, hash.Problem, "mcp_oauth_tokens_code_hash_fkey")
}

// TestDraftRefusals_ReportsTheReferencedHashAndKeepsItsRule is the case that
// broke init: fine in the first pass, refused when the drafted rule is read
// back. The refusal is reported, and the rule stays in the draft. The first pass
// refuses this column itself now, so its answer is written by hand here.
func TestDraftRefusals_ReportsTheReferencedHashAndKeepsItsRule(t *testing.T) {
	tables := reconcileHashTables()
	first := reconcileFirstPass(t, tables)
	for i := range first {
		if first[i].Table.String() == "public.mcp_oauth_codes" && first[i].Column.Name == "hash" {
			first[i].Problem, first[i].Transform = "", "hash_hex"
		}
	}

	refused, err := masking.DraftRefusals(tables, first, nil, nil)
	require.NoError(t, err)
	require.Len(t, refused, 1)
	require.Equal(t, "public.mcp_oauth_codes", refused[0].Table.String())
	require.Equal(t, "hash", refused[0].Column.Name)
	require.NotEmpty(t, refused[0].Problem, "the plan refuses the drafted rule, and the Problem says why")
	require.Contains(t, refused[0].Problem, "mcp_oauth_tokens_code_hash_fkey")

	var drafted bool
	for _, r := range masking.DraftRules(tables, first) {
		if r.Table == "public.mcp_oauth_codes" && r.Column == "hash" {
			drafted = true
			require.Equal(t, "hash_hex", r.Transform, "the draft still writes hash_hex, so the plan keeps refusing it")
		}
	}
	require.True(t, drafted, "DraftRules must still write the rule for the hash")
}

// TestDraftRefusals_NothingRefusedReturnsEmptyAndLeavesFirstAlone checks the
// common case: no refusals, and the first pass is not touched at all.
func TestDraftRefusals_NothingRefusedReturnsEmptyAndLeavesFirstAlone(t *testing.T) {
	tables := reconcileHashTables()
	// Give the child table a user rule that the plan accepts, so no column
	// in the draft is refused.
	rs, err := masking.NewRuleSet([]masking.Rule{{
		Table: "public.mcp_oauth_codes", Column: "hash", Transform: masking.PreserveTransform,
		Why: "The hash is a key that carries no personal data.",
	}})
	require.NoError(t, err)
	first := rs.Assign(tables)
	before := reflect.ValueOf(first).Interface()
	snapshot := append([]masking.Assignment(nil), first...)

	refused, err := masking.DraftRefusals(tables, first, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, refused)
	require.Empty(t, refused)
	require.True(t, reflect.DeepEqual(snapshot, first), "first must not change")
	require.True(t, reflect.DeepEqual(before, first))
}

// TestDraftRefusals_ColumnAlreadyRefusedInFirstIsNotReturned checks that a
// column the built in rules already refused is listed by the first pass, not
// returned again.
func TestDraftRefusals_ColumnAlreadyRefusedInFirstIsNotReturned(t *testing.T) {
	tables := reconcileHashTables()
	first := reconcileFirstPass(t, tables)
	for i := range first {
		if first[i].Table.String() == "public.mcp_oauth_codes" && first[i].Column.Name == "hash" {
			first[i].Problem = "already refused by the built in rules"
		}
	}

	refused, err := masking.DraftRefusals(tables, first, nil, nil)
	require.NoError(t, err)
	for _, a := range refused {
		require.NotEqual(t, "hash", a.Column.Name, "a column already in first is not returned again")
	}
}

// TestDraftRefusals_UserCanStillResolveTheRefusal shows the way out: a preserve
// rule the person writes for the referenced hash makes the plan accept it, so
// it is not returned.
func TestDraftRefusals_UserCanStillResolveTheRefusal(t *testing.T) {
	tables := reconcileHashTables()
	rs, err := masking.NewRuleSet([]masking.Rule{{
		Table:     "public.mcp_oauth_codes",
		Column:    "hash",
		Transform: masking.PreserveTransform,
		Why:       "The hash is a key that carries no personal data, and its child rows are kept by their own rule.",
	}})
	require.NoError(t, err)

	assignments := rs.Assign(tables)
	hash := reconcileFind(t, assignments, "public.mcp_oauth_codes", "hash")
	require.Empty(t, hash.Problem, "a user preserve rule is accepted by the plan")
}

// TestDraftRefusals_NeverTurnsAColumnIntoPreserve keeps the old guarantee: the
// function only reports, so no column in first changes, and nothing it returns
// is preserve.
func TestDraftRefusals_NeverTurnsAColumnIntoPreserve(t *testing.T) {
	tables := reconcileHashTables()
	first := reconcileFirstPass(t, tables)
	snapshot := append([]masking.Assignment(nil), first...)

	refused, err := masking.DraftRefusals(tables, first, nil, nil)
	require.NoError(t, err)
	require.True(t, reflect.DeepEqual(snapshot, first))
	for _, a := range refused {
		require.NotEqual(t, masking.PreserveTransform, a.Transform)
	}
}
