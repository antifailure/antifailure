package masking

import "strings"

type vocabularySubject struct {
	private, person bool
	// known means that a name says so, here or behind the keys. An unknown
	// name also makes a table private, but only for its direct neighbours.
	known   bool
	checked bool
}

var businessNames = setOf(`account billing booking cart checkout delivery document event invoice
item order payment product project purchase refund session shipment subscription team ticket`)

var personalNames = setOf(`first_name last_name full_name given_name family_name surname`)

func (s *vocabularySubject) include(schema, table string) {
	if !knownName(table, personNames) || privateVocabularyName(table) ||
		schema != "public" && (!knownName(schema, personNames) || privateVocabularyName(schema)) {
		s.private = true
	}
	if privateVocabularyName(table) || privateVocabularyName(schema) {
		s.known = true
	}
	person, business := false, true
	words := nameWords(table)
	for _, word := range words {
		singular := singularize(word)
		if personNames[word] || personNames[singular] {
			if person {
				business = false
			}
			person = true
		} else if !businessNames[singular] {
			business = false
		}
	}
	s.person = s.person || person
	if person && len(words) > 1 && !business {
		s.private = true
	}
}

// Read each table before following keys so catalog order cannot matter.
func vocabularySubjects(tables []Table, overrides ...Rule) map[string]vocabularySubject {
	own := make(map[string]vocabularySubject, len(tables))
	for _, t := range tables {
		s := t.subject
		s.include(t.Schema, t.Name)
		for _, c := range t.Columns {
			// Failed beside a name is a judgement about that person.
			s.person = s.person || personalNames[builtinName(c.Name)]
			if privateVocabularyType(c) || privateVocabularyName(c.Name) && !maskedDetail(t, c, overrides) {
				s.private = true
				break
			}
		}
		own[t.String()] = s
	}
	// An event of a session of a patient is about the patient as well. The flag
	// is only ever set, so this ends for keys in a circle too.
	for changed := true; changed; {
		changed = false
		for _, t := range tables {
			s := own[t.String()]
			if s.known {
				continue
			}
			eachParent(t, own, func(ref Reference) {
				s.known = s.known || parentSubject(own, ref).known
			})
			if s.known {
				s.private, changed = true, true
				own[t.String()] = s
			}
		}
	}
	return own
}

// A masked address or password says who uses the account. It says
// nothing about an order. A private subject like patient still counts.
func maskedDetail(t Table, c ColumnInfo, overrides []Rule) bool {
	cc := canonical(t, c)
	if c.Generated || !plainText(t, c, cc) {
		return false
	}
	for _, r := range overrides {
		if _, ok := r.matches(t, cc); ok && r.Transform == PreserveTransform {
			return false
		}
	}
	name := builtinName(c.Name)
	for _, r := range DefaultRules() {
		if r.Transform == PreserveTransform || r.Type != "" && !strings.EqualFold(r.Type, cc.Type) {
			continue
		}
		if name == r.Column {
			return true
		}
		if suffix, glob := strings.CutPrefix(r.Column, "*"); glob {
			if prefix, ok := strings.CutSuffix(name, suffix); ok && knownColumnName(prefix) && !privateVocabularyName(prefix) {
				return true
			}
		}
	}
	// The default for private text also empties a shipping address.
	return snakeName(name) == "shipping_address"
}

func parentSubject(own map[string]vocabularySubject, ref Reference) vocabularySubject {
	parent, ok := own[ref.Parent]
	if !ok {
		schema, name, _ := strings.Cut(ref.Parent, ".")
		parent.include(schema, name)
	}
	return parent
}

func tableSubject(t Table, own map[string]vocabularySubject) vocabularySubject {
	if own == nil && t.subject.checked {
		return t.subject
	}
	if own == nil {
		own = vocabularySubjects([]Table{t})
	}
	s := own[t.String()]
	s.checked = true
	eachParent(t, own, func(ref Reference) {
		parent := parentSubject(own, ref)
		if parent.private {
			s.private = true
		}
		if parent.person && identifiesRow(t, ref.ChildColumns) {
			s.person = true
		}
	})
	return s
}

func eachParent(t Table, own map[string]vocabularySubject, visit func(Reference)) {
	declared := map[string]bool{}
	for _, ref := range t.References {
		visit(ref)
		for _, name := range ref.ChildColumns {
			declared[name] = true
		}
	}
	for _, ref := range t.partitionReferences {
		visit(ref)
	}
	for _, c := range t.Columns {
		if declared[c.Name] {
			continue
		}
		if c.ForeignKey != "" {
			for _, ref := range keysOf(Assignment{Column: c}) {
				visit(ref)
			}
			continue
		}
		// Use the name only for privacy. Never invent a join for the writer.
		name, ok := strings.CutSuffix(snakeName(c.Name), "_id")
		if !ok {
			continue
		}
		ref := Reference{Parent: t.Schema + "." + name, ChildColumns: []string{c.Name}}
		visit(ref)
		if _, ok := own[ref.Parent+"s"]; ok {
			ref.Parent += "s"
			visit(ref)
		}
	}
}

// Many orders can share a customer. A key that names the row is different.
func identifiesRow(t Table, columns []string) bool {
	for _, name := range columns {
		if t.ColumnNamed(name).Unique {
			return true
		}
	}
	for _, key := range t.PrimaryKey {
		if !hasColumn(columns, key) {
			return false
		}
	}
	return len(t.PrimaryKey) > 0
}
