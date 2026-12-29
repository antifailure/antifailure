package masking

import "strings"

type vocabularySubject struct {
	private, person, payment bool
	// known means that a name says so, here or behind the keys. An unknown
	// name also makes a table private, but only for its direct neighbours.
	known   bool
	checked bool
}

func (s *vocabularySubject) include(schema, table string) {
	if !knownName(table, personNames) || privateVocabularyName(table) ||
		schema != "public" && (!knownName(schema, personNames) || privateVocabularyName(schema)) {
		s.private = true
	}
	if privateVocabularyName(table) || privateVocabularyName(schema) {
		s.known = true
	}
	for _, word := range nameWords(table) {
		singular := singularize(word)
		s.payment = s.payment || singular == "payment"
		s.person = s.person || personNames[word] || personNames[singular]
	}
}

// Read each table before following keys so catalog order cannot matter.
func vocabularySubjects(tables []Table) map[string]vocabularySubject {
	own := make(map[string]vocabularySubject, len(tables))
	for _, t := range tables {
		s := t.subject
		s.include(t.Schema, t.Name)
		for _, c := range t.Columns {
			if privateVocabularyName(c.Name) {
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
			eachParent(t, func(ref Reference) {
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
	eachParent(t, func(ref Reference) {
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

func eachParent(t Table, visit func(Reference)) {
	for _, ref := range t.References {
		visit(ref)
	}
	for _, ref := range t.partitionReferences {
		visit(ref)
	}
	if len(t.References) > 0 {
		return
	}
	for _, c := range t.Columns {
		if c.ForeignKey == "" {
			continue
		}
		for _, ref := range keysOf(Assignment{Table: t, Column: c}) {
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
