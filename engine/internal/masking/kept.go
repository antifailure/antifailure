package masking

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

// AppliedRules records which columns shared a mapping without publishing link names.
func AppliedRules(assignments []Assignment) map[string]verify.AppliedRule {
	out := make(map[string]verify.AppliedRule, len(assignments))
	groups := map[string]int{"": 0}
	name := func(s string) string {
		if strings.HasPrefix(s, patternPrefix) {
			return "matches"
		}
		return s
	}
	for _, a := range assignments {
		if _, ok := groups[a.Link]; !ok {
			groups[a.Link] = len(groups)
		}
		out[a.Table.Qualified()+"."+quoteIdent(a.Column.Name)] = verify.AppliedRule{
			Transform: name(a.Transform), Group: groups[a.Link], Cascade: name(a.cascaded),
		}
	}
	return out
}

// RecordedColumns is for diagnostics only. Never run a saved decision on new data.
func RecordedColumns(tables []Table, applied map[string]verify.AppliedRule) []Assignment {
	var out []Assignment
	for _, t := range tables {
		for _, c := range t.Columns {
			r, ok := applied[t.Qualified()+"."+quoteIdent(c.Name)]
			a := Assignment{Table: t, Column: c, Transform: r.Transform, cascaded: r.Cascade}
			if !ok {
				a.Problem = "No recorded masking decision."
			}
			if r.Group > 0 {
				a.Link = strconv.Itoa(r.Group)
			}
			out = append(out, a)
		}
	}
	return out
}

// Masked is what a scan of the finished copy has to be told: which text the plan
// leaves as it is. schema is the name the copy is read under when that is not the
// table's own.
func (p Plan) Masked(schema string) *verify.Masked {
	out := &verify.Masked{Kept: map[string]verify.Original{}}
	for _, a := range append(p.Reviewed(), p.CopiedUnchanged()...) {
		if !a.holdsOriginalText() {
			continue
		}
		in := schema
		if in == "" {
			in = a.Table.Schema
		}
		out.Kept[in+"."+a.Table.Name+"."+a.Column.Name] = verify.Original{Decided: a.exact, Keep: fmt.Sprintf(
			"- {%s, transform: %s, why: \"holds nothing about our customers\"}", a.ruleHead(), PreserveTransform)}
	}
	return out
}

// count says how many of the tables have this name, in any schema.
func count(tables []Table, name string) int {
	n := 0
	for _, t := range tables {
		if t.Name == name {
			n++
		}
	}
	return n
}

// holdsOriginalText reports a kept column with text of its own. A computed column
// follows the columns it is computed from, a reference holds what the key it points at
// holds, an enum or a CHECK with a list of values is a list in the schema, and a platform's table has no rows of
// production in it.
func (a Assignment) holdsOriginalText() bool {
	if a.Column.Generated || a.Column.Enum || a.Why == platformTableWhy ||
		!slices.Contains([]string{"text", "bytea"}, verify.KindOf(canonical(a.Table, a.Column).Type)) ||
		slices.ContainsFunc(a.Table.Checks, func(c Check) bool { return c.Enumerates(a.Column.Name) }) {
		return false
	}
	return a.exact || !slices.ContainsFunc(a.Table.References, func(r Reference) bool {
		return !r.NotValid && len(r.ChildColumns) == 1 && r.ChildColumns[0] == a.Column.Name
	})
}
