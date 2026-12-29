package masking

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// dpKeyTables is a parent and a child joined by kids_parent_fk, on the given
// columns, with one update action. Every column is nullable, so nullify is a rule
// as well as uuid_remap.
func dpKeyTables(onUpdate string, parentCols, childCols []string) []Table {
	return dpKeyTablesOf("uuid", onUpdate, parentCols, childCols)
}

// dpKeyTablesOf is dpKeyTables with the key's column type given. A uuid a key points
// at is a surrogate and the defaults keep it unchanged, so a test of a default
// child's decision uses text, which the defaults rewrite.
func dpKeyTablesOf(colType, onUpdate string, parentCols, childCols []string) []Table {
	var pc, cc []ColumnInfo
	for _, c := range parentCols {
		pc = append(pc, ColumnInfo{Name: c, Type: colType, SQLType: colType, Nullable: true})
	}
	cc = append(cc, ColumnInfo{Name: "id", Type: "integer", SQLType: "integer"})
	for _, c := range childCols {
		cc = append(cc, ColumnInfo{Name: c, Type: colType, SQLType: colType, Nullable: true})
	}
	ref := Reference{Constraint: "kids_parent_fk", Child: "public.kids", ChildColumns: childCols,
		Parent: "public.parents", ParentColumns: parentCols, OnUpdate: onUpdate, OnDelete: "a"}
	return []Table{
		{Schema: "public", Name: "parents", Columns: pc, ReferencedBy: []Reference{ref}},
		{Schema: "public", Name: "kids", Columns: cc, References: []Reference{ref}},
	}
}

func dpRule(table, column, transform, link string) Rule {
	return Rule{Table: table, Column: column, Transform: transform, Link: link, Why: "decided in a planner test"}
}

// dpAssign decides every column with the rules, with deferred keys on or off.
func dpAssign(t *testing.T, tables []Table, rules []Rule, deferred bool) []Assignment {
	t.Helper()
	rs, err := NewRuleSet(rules)
	require.NoError(t, err)
	if deferred {
		rs = rs.WithDeferredKeys()
	}
	return rs.Probing(shapeTestProbe{}).Assign(tables)
}

// dpRefused names the columns refused for their referencing keys, sorted.
func dpRefused(as []Assignment) []string {
	var out []string
	for _, a := range as {
		if strings.Contains(a.Problem, "without ON UPDATE CASCADE") {
			out = append(out, a.Table.String()+"."+a.Column.Name)
		}
	}
	sort.Strings(out)
	return out
}

// dpFind returns the assignment of one column.
func dpFind(t *testing.T, as []Assignment, qualified string) Assignment {
	t.Helper()
	for _, a := range as {
		if a.Table.String()+"."+a.Column.Name == qualified {
			return a
		}
	}
	require.Failf(t, "no assignment", "%s", qualified)
	return Assignment{}
}

// pairRules rewrites the parent and the child with the same transform and link.
var pairRules = []Rule{
	dpRule("parents", "ref", "uuid_remap", "customer"),
	dpRule("kids", "parent_ref", "uuid_remap", "customer"),
}

// The planner's answer for each shape of key, with the option off (the refusal it
// always had) and on (the refusal that is left once the executor can mask the key
// with its child). Each case is one thing the rule must get right or wrong.
func TestPlannerClearsOnlyTheKeysTheExecutorCanMaskTogether(t *testing.T) {
	stray := func() ([]Table, []Rule) {
		tables := dpKeyTables("a", []string{"ref"}, []string{"parent_ref"})
		others := Table{Schema: "public", Name: "others", Columns: []ColumnInfo{{Name: "ref", Type: "uuid", SQLType: "uuid", Nullable: true}},
			ReferencedBy: []Reference{{Constraint: "kids_other_fk", Child: "public.kids", ChildColumns: []string{"other_ref"},
				Parent: "public.others", ParentColumns: []string{"ref"}, OnUpdate: "a", OnDelete: "a"}}}
		kids := &tables[1]
		kids.Columns = append(kids.Columns, ColumnInfo{Name: "other_ref", Type: "uuid", SQLType: "uuid", Nullable: true})
		kids.References = append(kids.References, Reference{Constraint: "kids_other_fk", Child: "public.kids", ChildColumns: []string{"other_ref"},
			Parent: "public.others", ParentColumns: []string{"ref"}, OnUpdate: "a", OnDelete: "a"})
		rules := append(append([]Rule{}, pairRules...),
			dpRule("kids", "other_ref", "uuid_remap", "customer"),
			dpRule("others", "ref", "preserve", ""))
		return append(tables, others), rules
	}
	chain := func() ([]Table, []Rule) {
		tables := dpKeyTables("a", []string{"ref"}, []string{"parent_ref"})
		kids := &tables[1]
		kids.ReferencedBy = []Reference{{Constraint: "grandkids_kid_fk", Child: "public.grandkids", ChildColumns: []string{"kid_ref"},
			Parent: "public.kids", ParentColumns: []string{"parent_ref"}, OnUpdate: "a", OnDelete: "a"}}
		grand := Table{Schema: "public", Name: "grandkids", Columns: []ColumnInfo{{Name: "kid_ref", Type: "uuid", SQLType: "uuid", Nullable: true}},
			References: []Reference{kids.ReferencedBy[0]}}
		rules := append(append([]Rule{}, pairRules...), dpRule("grandkids", "kid_ref", "preserve", ""))
		return append(tables, grand), rules
	}
	composite := func() ([]Table, []Rule) {
		return dpKeyTables("a", []string{"ref", "code"}, []string{"parent_ref", "parent_code"}), []Rule{
			dpRule("parents", "ref", "uuid_remap", "customer"), dpRule("parents", "code", "uuid_remap", "customer"),
			dpRule("kids", "parent_ref", "uuid_remap", "customer"), dpRule("kids", "parent_code", "uuid_remap", "customer"),
		}
	}
	shaped := func(onUpdate string, childRule *Rule) func() ([]Table, []Rule) {
		return func() ([]Table, []Rule) {
			rules := append([]Rule{}, pairRules...)
			if childRule != nil {
				rules[1] = *childRule
			}
			return dpKeyTables(onUpdate, []string{"ref"}, []string{"parent_ref"}), rules
		}
	}
	childNullify := dpRule("kids", "parent_ref", "nullify", "customer")
	childOtherLink := dpRule("kids", "parent_ref", "uuid_remap", "elsewhere")
	cases := []struct {
		name                  string
		build                 func() ([]Table, []Rule)
		refusedOff, refusedOn []string
	}{
		{"an eligible pair is cleared", shaped("a", nil), []string{"public.parents.ref"}, nil},
		{"a composite key keeps its refusal", composite,
			[]string{"public.parents.code", "public.parents.ref"}, []string{"public.parents.code", "public.parents.ref"}},
		{"RESTRICT keeps its refusal", shaped("r", nil), []string{"public.parents.ref"}, []string{"public.parents.ref"}},
		{"SET NULL keeps its refusal", shaped("n", nil), []string{"public.parents.ref"}, []string{"public.parents.ref"}},
		{"a child with another transform keeps its refusal", shaped("a", &childNullify),
			[]string{"public.parents.ref"}, []string{"public.parents.ref"}},
		{"a child with another link keeps its refusal", shaped("a", &childOtherLink),
			[]string{"public.parents.ref"}, []string{"public.parents.ref"}},
		{"a child decided by default adopts the parent's transform", func() ([]Table, []Rule) {
			return dpKeyTablesOf("text", "a", []string{"ref"}, []string{"parent_ref"}),
				[]Rule{dpRule("parents", "ref", "hash_hex", "customer")}
		}, []string{"public.parents.ref"}, nil},
		{"a chain is refused, not grouped", chain,
			[]string{"public.kids.parent_ref", "public.parents.ref"}, []string{"public.kids.parent_ref", "public.parents.ref"}},
		{"a stray child key keeps the refusal of the table it sits on", stray,
			[]string{"public.parents.ref"}, []string{"public.parents.ref"}},
		{"ON UPDATE CASCADE needed no refusal at all", shaped("c", nil), nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tables, rules := c.build()
			require.Equal(t, c.refusedOff, dpRefused(dpAssign(t, tables, rules, false)), "option off")
			require.Equal(t, c.refusedOn, dpRefused(dpAssign(t, tables, rules, true)), "option on")
		})
	}
}

// The default decision for a child takes the parent's link when both get the same
// transform, so the two map one value to one value and the key can be masked
// together. The case that is refused stays refused (asserted above); this one shows
// the link change itself.
func TestDefaultChildTakesTheParentsLinkWhenTheTransformMatches(t *testing.T) {
	for _, tc := range []struct{ child, transform string }{
		{"parent_ref", shapeRemap},
		{"parent_notes", "nullify"},
	} {
		tables := dpKeyTablesOf("text", "a", []string{"ref"}, []string{tc.child})
		rules := []Rule{dpRule("parents", "ref", tc.transform, "customer")}
		as := dpAssign(t, tables, rules, false)
		child := dpFind(t, as, "public.kids."+tc.child)
		require.True(t, child.FromDefault || child.Unmatched, "the child is a default decision")
		require.Equal(t, tc.transform, child.Transform)
		require.Equal(t, "customer", child.Link, "the child takes the parent's link")
		require.Equal(t, []string{"public.parents.ref"}, dpRefused(as), "option off: still refused")

		on := dpAssign(t, tables, rules, true)
		require.Empty(t, dpRefused(on), "option on: the pair is cleared")
		cleared := dpFind(t, on, "public.parents.ref")
		require.Equal(t, tc.transform, cleared.Transform, "the transform is kept")
		require.Equal(t, "customer", cleared.Link, "the link is kept")
		require.Empty(t, cleared.Problem)
	}
}

// A child whose default transform differs keeps its own link.
func TestDefaultChildKeepsItsLinkWhenTheTransformDiffers(t *testing.T) {
	tables := dpKeyTablesOf("text", "a", []string{"ref"}, []string{"parent_ref"})
	as := dpAssign(t, tables, []Rule{dpRule("parents", "ref", "hash_hex", "customer")}, false)
	child := dpFind(t, as, "public.kids.parent_ref")
	require.Equal(t, shapeRemap, child.Transform)
	require.Equal(t, `shape/"public"."kids"."parent_ref"`, child.Link, "no link is copied across a different transform")
}

// Clearing a refusal changes nothing else about the column: the transform, the link,
// and the rest of the assignment are the ones the rules gave.
func TestClearedRefusalKeepsTheAssignmentAsWritten(t *testing.T) {
	tables := dpKeyTables("a", []string{"ref"}, []string{"parent_ref"})
	on := dpAssign(t, tables, pairRules, true)
	parent := dpFind(t, on, "public.parents.ref")
	require.Empty(t, parent.Problem)
	require.Equal(t, "uuid_remap", parent.Transform)
	require.Equal(t, "customer", parent.Link)
	require.True(t, parent.Rewrites())
	child := dpFind(t, on, "public.kids.parent_ref")
	require.Equal(t, "uuid_remap", child.Transform)
	require.Equal(t, "customer", child.Link)
}

// The refusal text is kept for every case that stays refused: the planner does not
// reword the message, and it still names the constraint.
func TestRefusedReferenceTextIsUnchanged(t *testing.T) {
	tables := dpKeyTables("r", []string{"ref"}, []string{"parent_ref"})
	as := dpAssign(t, tables, pairRules, true)
	parent := dpFind(t, as, "public.parents.ref")
	require.Contains(t, parent.Problem, "parents.ref is rewritten by uuid_remap")
	require.Contains(t, parent.Problem, "kids_parent_fk on public.kids (parent_ref)")
}
