package insights

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
)

// AddedKey lists the columns of a constraint. References alternate child and
// parent. An empty parent column means the corresponding primary key column.
type AddedKey struct {
	Columns   []FailureTarget
	NewColumn bool
	Where     string
	Check     map[string]CheckUse
}

type keyKind int

const (
	uniqueAction keyKind = iota
	foreignAction
	checkAction
)

type keyAction struct {
	name string
	kind keyKind
	AddedKey
}

// FailureKey reads the definition that rolled back. Without a position,
// only one explicitly named definition among pending migrations counts.
func (s MigrationSet) FailureKey(where, name, table string, foreign bool, applied map[string]bool) AddedKey {
	kind := uniqueAction
	if foreign {
		kind = foreignAction
	}
	return s.failureDefinition(where, name, table, kind, applied)
}

// FailureCheck locates a CHECK under the same rules as a key.
func (s MigrationSet) FailureCheck(where, name, table string, applied map[string]bool) AddedKey {
	return s.failureDefinition(where, name, table, checkAction, applied)
}

func (s MigrationSet) failureDefinition(where, name, table string, kind keyKind, applied map[string]bool) AddedKey {
	if name == "" {
		return AddedKey{}
	}
	s.Migrations = s.whole(applied)
	var candidates []keyAction
	located := strings.Contains(where, ":") || strings.Contains(where, " statement ")
	look := func(st Statement, place string) {
		for _, key := range addedKeys(tokens(st.SQL)) {
			if key.kind == kind && (located || key.name == name) {
				key.Where = place
				candidates = append(candidates, key)
			}
		}
	}
	if located {
		for _, st := range s.failureStatements(where) {
			look(st, where)
		}
	} else {
		if applied == nil {
			return AddedKey{}
		}
		for _, m := range s.Pending(applied) {
			for _, st := range m.Statements() {
				look(st, fmt.Sprintf("%s statement %d", m.Path, st.Index))
			}
		}
	}
	var hit *keyAction
	for i, k := range candidates {
		if k.name != name && (k.name != "" || len(candidates) != 1) {
			continue
		}
		if hit != nil || len(k.Columns) == 0 || table != "" && k.Columns[0].Table != table {
			return AddedKey{}
		}
		hit = &candidates[i]
	}
	if hit == nil {
		return AddedKey{}
	}
	if !located && where != "" {
		file, _, _ := strings.Cut(hit.Where, " statement ")
		if where != file && where != path.Base(file) && !strings.HasSuffix(where, "/"+file) {
			return AddedKey{}
		}
	}
	return hit.AddedKey
}

// An unsupported action still counts when deciding whether a name is ambiguous.
func addedKeys(l tokenList) []keyAction {
	if l.start("create", "unique", "index") {
		i := 3
		if l.at(i, "concurrently") {
			i++
		}
		if l.at(i, "if", "not", "exists") {
			i += 3
		}
		if !l.identifier(i) || !l.at(i+1, "on") {
			return nil
		}
		k := keyAction{name: l[i].name}
		table, next := l.relation(i + 2)
		if l.at(next, "using", "btree") {
			next += 2
		}
		if cols, end := l.keyColumns(next, table); end == len(l) {
			k.Columns = cols
		}
		return []keyAction{k}
	}
	if !l.start("alter", "table") {
		return nil
	}
	table, next := l.relation(2)
	if table.Table == "" || next >= len(l) {
		return nil
	}
	var out []keyAction
	for _, a := range l[next:].actions() {
		if !a.start("add") {
			continue
		}
		k, ok := addKey(a[1:], table)
		if ok {
			out = append(out, k)
			continue
		}
		// A complex inline definition can still make an unnamed key ambiguous.
		if a.has("unique") || a.has("primary", "key") {
			out = append(out, keyAction{})
		}
		if a.has("references") {
			out = append(out, keyAction{kind: foreignAction})
		}
		if a.has("check") {
			out = append(out, keyAction{kind: checkAction})
		}
	}
	return out
}

func addKey(a tokenList, table FailureTarget) (keyAction, bool) {
	var k keyAction
	i := 0
	if a.start("column") {
		// A simple new column can only have a constant or NULL on old rows.
		if !a.identifier(1) || !a.identifier(2) {
			return k, false
		}
		table.Column = a[1].name
		k.NewColumn = true
		i = 3
		if a.at(i, "default") && i+1 < len(a) && (a[i+1].literal || a.isInteger(i+1) || a.at(i+1, "null")) {
			i += 2
		}
	}
	if a.at(i, "constraint") && a.identifier(i+1) {
		k.name = a[i+1].name
		i += 2
	}
	switch {
	case !k.NewColumn && a.at(i, "check", "("):
		k.kind = checkAction
		// Keep an unsupported CHECK in the ambiguity count.
		if a.at(len(a)-1, ")") {
			k.Check = checkUses(table, a[i+2:len(a)-1], 0)
			for _, name := range slices.Sorted(maps.Keys(k.Check)) {
				table.Column = name
				k.Columns = append(k.Columns, table)
			}
		}
		return k, true
	case a.at(i, "unique"):
		i++
	case !k.NewColumn && a.at(i, "primary", "key"):
		i += 2
	case !k.NewColumn && a.at(i, "foreign", "key"):
		i += 2
		k.kind = foreignAction
	case k.NewColumn && a.at(i, "references"):
		k.kind = foreignAction
	default:
		return k, false
	}
	cols := []FailureTarget{table}
	if !k.NewColumn {
		cols, i = a.keyColumns(i, table)
		if len(cols) == 0 {
			return k, true
		}
	}
	if k.kind != foreignAction {
		if i == len(a) {
			k.Columns = cols
		}
		return k, true
	}
	if !a.at(i, "references") {
		return k, true
	}
	parent, next := a.relation(i + 1)
	if parent.Table == "" {
		return k, true
	}
	var refs []FailureTarget
	if a.at(next, "(") {
		refs, next = a.keyColumns(next, parent)
		if len(refs) != len(cols) {
			return k, true
		}
	}
	if next != len(a) {
		return k, true
	}
	for j, c := range cols {
		if refs != nil {
			parent = refs[j]
		}
		k.Columns = append(k.Columns, c, parent)
	}
	return k, true
}

func (l tokenList) keyColumns(i int, t FailureTarget) ([]FailureTarget, int) {
	if !l.at(i, "(") {
		return nil, i
	}
	var out []FailureTarget
	for i++; l.identifier(i); i += 2 {
		t.Column = l[i].name
		out = append(out, t)
		if l.at(i+1, ")") {
			return out, i + 2
		}
		if !l.at(i+1, ",") {
			break
		}
	}
	return nil, i
}
