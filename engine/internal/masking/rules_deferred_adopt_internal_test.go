package masking

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A default child adopts the transform and Link of the column it references when
// that column is rewritten, with deferred keys on. text columns are used because
// the defaults keep an unmatched uuid that a key points at, so they would not
// decide a transform for it.

// The default child takes the parent's transform and Link with the option on, and
// the pair is cleared. With the option off it keeps its default and the refusal
// stays.
func TestDefaultChildAdoptsTheParentsTransformOnlyWithTheOption(t *testing.T) {
	tables := dpKeyTablesOf("text", "a", []string{"ref"}, []string{"parent_ref"})
	rules := []Rule{dpRule("parents", "ref", "hash_hex", "customer")}

	off := dpAssign(t, tables, rules, false)
	child := dpFind(t, off, "public.kids.parent_ref")
	require.Equal(t, shapeRemap, child.Transform, "option off: the child keeps its default")
	require.Equal(t, []string{"public.parents.ref"}, dpRefused(off), "option off: refused")

	on := dpAssign(t, tables, rules, true)
	child = dpFind(t, on, "public.kids.parent_ref")
	require.Equal(t, "hash_hex", child.Transform, "option on: the child adopts the parent's transform")
	require.Equal(t, "customer", child.Link, "option on: and the parent's Link")
	require.True(t, child.Rewrites())
	require.Empty(t, dpRefused(on), "option on: the pair is cleared")
}

// A user rule on the child is never changed, so the pair stays refused.
func TestUserRuleChildIsNotChanged(t *testing.T) {
	tables := dpKeyTablesOf("text", "a", []string{"ref"}, []string{"parent_ref"})
	rules := []Rule{
		dpRule("parents", "ref", "hash_hex", "customer"),
		dpRule("kids", "parent_ref", "nullify", "customer"),
	}
	on := dpAssign(t, tables, rules, true)
	child := dpFind(t, on, "public.kids.parent_ref")
	require.Equal(t, "nullify", child.Transform)
	require.Equal(t, "customer", child.Link)
	require.Equal(t, []string{"public.parents.ref"}, dpRefused(on))
}

// A kept parent and an incomplete catalog cannot prove the child safe.
// With no rule both sides use the same keyed replacement.
func TestPreservedOrUnrewrittenParentChangesNothing(t *testing.T) {
	tables := dpKeyTablesOf("text", "a", []string{"ref"}, []string{"parent_ref"})
	for name, rules := range map[string][]Rule{
		"preserved parent":    {dpRule("parents", "ref", "preserve", "")},
		"parent with no rule": {},
	} {
		on := dpAssign(t, tables, rules, true)
		child := dpFind(t, on, "public.kids.parent_ref")
		if len(rules) == 0 {
			require.Equal(t, shapeRemap, child.Transform, name)
			require.Equal(t, `shape/"public"."kids"."parent_ref"`, child.Link, name)
			require.True(t, child.Rewrites())
			require.Empty(t, dpRefused(on), name)
			continue
		}
		require.Equal(t, "nullify", child.Transform, name)
		require.Equal(t, "nullify", child.Link, name, "its own default link")
		require.Empty(t, dpRefused(on), name)
	}
}

// A child that another key references without cascade is not adopted: the
// transform change would have to be deferred for that key too.
func TestChildReferencedByAnotherKeyKeepsItsDefault(t *testing.T) {
	tables := dpKeyTablesOf("text", "a", []string{"ref"}, []string{"parent_ref"})
	kids := &tables[1]
	kids.ReferencedBy = []Reference{{Constraint: "grandkids_kid_fk", Child: "public.grandkids", ChildColumns: []string{"kid_ref"},
		Parent: "public.kids", ParentColumns: []string{"parent_ref"}, OnUpdate: "a", OnDelete: "a"}}
	grand := Table{Schema: "public", Name: "grandkids", Columns: []ColumnInfo{{Name: "kid_ref", Type: "text", SQLType: "text", Nullable: true}},
		References: []Reference{kids.ReferencedBy[0]}}
	tables = append(tables, grand)
	rules := []Rule{dpRule("parents", "ref", "hash_hex", "customer"), dpRule("grandkids", "kid_ref", "preserve", "")}
	on := dpAssign(t, tables, rules, true)
	child := dpFind(t, on, "public.kids.parent_ref")
	require.Equal(t, "string_remap", child.Transform, "the preserved grandchild has no sample proving shape is safe")
	require.Contains(t, child.Why, "referencing column")
	require.Contains(t, dpRefused(on), "public.parents.ref")
}

// The draft writes no rule for a default child of a column it rewrites, so that the
// planner can give it the parent's transform. The parent's own rule is still there.
func TestDraftLeavesADefaultChildOfARewrittenParentToThePlanner(t *testing.T) {
	tables := dpKeyTablesOf("text", "a", []string{"ref"}, []string{"parent_ref"})
	// NOT NULL, so the default for the parent is a rewrite and not a refusal.
	tables[0].Columns[0].Nullable = false
	rs, err := NewRuleSet(nil)
	require.NoError(t, err)
	// The way af mask init reads it, with the keys planned.
	first := rs.WithDeferredKeys().Assign(tables)
	rules := DraftRules(tables, first)
	var names []string
	for _, r := range rules {
		names = append(names, r.Table+"."+r.Column)
	}
	require.Contains(t, names, "public.parents.ref", "the parent keeps its drafted rule")
	require.NotContains(t, names, "public.kids.parent_ref", "the child is left to the planner")
}
