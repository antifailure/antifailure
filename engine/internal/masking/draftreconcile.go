package masking

import "sort"

// DraftRefusals reads a drafted rules file back the way the plan will, and
// returns the columns the plan would refuse.
//
// DraftRules writes a rule for every column the built in rules decided, and
// `af mask plan` later reads that file as user rules. A user rule is refused
// where a built in rule would have been overridden, and some refusals depend
// on the rule itself: a hashed key that a foreign key points at is fine as a
// default and refused as a user rule, because the database would refuse the
// rewrite. The rule stays in the drafted file, so the plan keeps refusing it
// until the person decides, and this function tells init about it.
//
// first is the assignment set from the built in rules. The drafted file is
// read back the way the plan reads it: NewRuleSet(DraftRules(first)),
// configure to add the provider's facts, Probing(prober) when a prober is
// given, then Assign. Every column with no Problem in first but a Problem in
// that second pass is returned as the second pass assigned it, sorted by table
// then column, the same order Undecided uses. first is never changed.
func DraftRefusals(tables []Table, first []Assignment, configure func(*RuleSet) (*RuleSet, error), prober CheckProber) ([]Assignment, error) {
	second, err := assignDrafted(tables, first, configure, prober)
	if err != nil {
		return nil, err
	}
	fine := map[string]bool{}
	for _, a := range first {
		if a.Problem == "" {
			fine[assignmentKey(a)] = true
		}
	}
	refused := []Assignment{}
	for _, a := range second {
		if a.Problem != "" && fine[assignmentKey(a)] {
			refused = append(refused, a)
		}
	}
	sort.SliceStable(refused, func(i, j int) bool {
		if refused[i].Table.String() != refused[j].Table.String() {
			return refused[i].Table.String() < refused[j].Table.String()
		}
		return refused[i].Column.Name < refused[j].Column.Name
	})
	return refused, nil
}

// assignDrafted reads the drafted rules back as the plan will and returns what
// the plan would decide for every column.
func assignDrafted(tables []Table, first []Assignment, configure func(*RuleSet) (*RuleSet, error), prober CheckProber) ([]Assignment, error) {
	rs, err := NewRuleSet(DraftRules(tables, first))
	if err != nil {
		return nil, err
	}
	if configure != nil {
		if rs, err = configure(rs); err != nil {
			return nil, err
		}
	}
	// The plan that init previews is the one the golden refresh runs, so the
	// second pass plans deferred keys the same way (WithDeferredKeys).
	rs = rs.WithDeferredKeys()
	if prober != nil {
		rs = rs.Probing(prober)
	}
	return rs.Assign(tables), nil
}

// assignmentKey names a column the way a rules file does, schema.table.column,
// so the two passes can be matched column for column.
func assignmentKey(a Assignment) string {
	return a.Table.String() + "." + a.Column.Name
}
