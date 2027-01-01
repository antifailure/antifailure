package insights

import (
	"regexp"
	"slices"
	"strings"
)

// newTables are the tables that a file creates itself, by file and by name as it is written.
// Nobody uses such a table while the file runs, so a lock on it makes nobody wait.
//
// It is an exception for the certain case only, a plain file. In any doubt the table counts as
// one in use, because a warning too many costs a reader one look, and a missing one an outage.
type newTables map[[3]string]newTable

type newTable struct {
	// at is the statement that creates it.
	at int
	// linked says that a foreign key goes from it or to it, and filled that it may have rows.
	linked, filled bool
}

func findNew(stmts []Statement, schema Schema) newTables {
	out := newTables{}
	odd, seen, twice := map[string]bool{}, map[string]bool{}, map[string]bool{}
	linked, filled := map[[2]string]bool{}, map[[2]string]bool{}
	fills, touched := map[string]bool{}, map[string][][2]string{}
	moved := false
	for i, st := range stmts {
		l := tokens(masked(st.SQL))
		last := i+1 == len(stmts) || stmts[i+1].Migration != st.Migration
		// Which table a name stands for depends on the search_path, for the files after it too.
		moved = moved || strings.Contains(strings.ToLower(st.SQL), "search_path")
		if ends := last && l.start("COMMIT"); moved || !ends && !l.plain() {
			odd[st.Migration] = true
		}
		fills[st.Migration] = fills[st.Migration] || l.changesRows()
		touched[st.Migration] = append(touched[st.Migration], l.touches()...)
		for _, t := range l {
			linked[[2]string{st.Migration, t.name}] = l.has("REFERENCES") || linked[[2]string{st.Migration, t.name}]
			filled[[2]string{st.Migration, t.name}] = l.changesRows() || filled[[2]string{st.Migration, t.name}]
		}
		switch schemaName, name := l.written(2); {
		case l.start("CREATE", "TABLE") && !l.at(2, "IF"):
			_, next := l.name(2)
			_, there := schema.Rows[name]
			if rest := l.from(next).outer(); there || seen[name] || name == "" || rest.has("AS") || rest.has("PARTITION", "OF") {
				twice[name] = true // a copy has rows, and a partition belongs to another table
			}
			seen[name] = true
			out[[3]string{st.Migration, schemaName, name}] = newTable{at: st.Index}
		case l.start("CREATE") && l[:min(5, len(l))].has("TABLE"):
			_, name := l.written(l.find("TABLE"))
			twice[name] = true
		case l.start("DROP", "TABLE"):
			for _, table := range l.targets(2) {
				twice[table] = true
			}
		}
	}
	// The lock on a table in use stays until the file is done. When rows are changed as well, every
	// statement in it makes people wait longer, also one about a new table.
	for file, tables := range touched {
		odd[file] = odd[file] || fills[file] && slices.ContainsFunc(tables, func(t [2]string) bool {
			_, ok := out[[3]string{file, t[0], t[1]}]
			return !ok || twice[t[1]]
		})
	}
	for id, table := range out {
		file, name := id[0], id[2]
		if odd[file] || twice[name] {
			delete(out, id)
			continue
		}
		table.linked, table.filled = linked[[2]string{file, name}], filled[[2]string{file, name}]
		out[id] = table
	}
	return out
}

// plain reports whether a statement leaves no doubt about which table a name stands for, and
// about who can see a new one. A function, a trigger or a DO block can do anything, and after a
// COMMIT the table is in use. Only as the last statement of the file does a COMMIT change nothing.
func (l tokenList) plain() bool {
	for _, words := range [][]string{{"ATTACH"}, {"INHERIT"}, {"INHERITS"}, {"SET", "SCHEMA"}, {"RENAME", "TO"}, {"OWNED", "BY"}, {"EXECUTE"}, {"TRIGGER"}} {
		if l.has(words...) {
			return false
		}
	}
	for _, words := range [][]string{
		{"CREATE", "TABLE"}, {"CREATE", "TEMP"}, {"CREATE", "TEMPORARY"}, {"CREATE", "UNLOGGED"}, {"CREATE", "INDEX"}, {"CREATE", "UNIQUE"},
		{"CREATE", "TYPE"}, {"CREATE", "DOMAIN"}, {"CREATE", "SEQUENCE"}, {"CREATE", "SCHEMA"}, {"CREATE", "EXTENSION"}, {"CREATE", "POLICY"}, {"CREATE", "VIEW"},
		{"CREATE", "ROLE"}, {"ALTER", "TABLE"}, {"ALTER", "TYPE"}, {"ALTER", "SEQUENCE"}, {"ALTER", "POLICY"}, {"ALTER", "ROLE"}, {"DROP"},
		{"INSERT"}, {"UPDATE"}, {"DELETE"}, {"WITH"}, {"COPY"}, {"MERGE"}, {"COMMENT"}, {"GRANT"}, {"REVOKE"}, {"ANALYZE"}, {"BEGIN"}, {"START"},
		{"SELECT", "setval", "("}, {"SELECT", "pg_catalog", ".", "setval", "("},
	} {
		if l.start(words...) {
			return true
		}
	}
	return l.start("SET") && !l.has("ROLE") && !l.has("AUTHORIZATION")
}

// changesRows reports whether a statement can take long because of the rows it writes.
func (l tokenList) changesRows() bool {
	return slices.ContainsFunc([]string{"INSERT", "UPDATE", "DELETE", "MERGE", "COPY"}, func(w string) bool {
		return l.start(w) || l.start("WITH") && l.has(w)
	}) || l.start("CREATE") && l[:min(5, len(l))].has("TABLE") && l.outer().has("AS")
}

// touches are the tables, with their schema, that a statement locks or points a foreign key to.
func (l tokenList) touches() (out [][2]string) {
	add := func(i int) {
		schema, name := l.written(i)
		out = append(out, [2]string{schema, name})
	}
	switch {
	case l.start("ALTER", "TABLE"):
		add(2)
	case l.start("CREATE", "INDEX"), l.start("CREATE", "UNIQUE"), l.start("CREATE", "POLICY"), l.start("ALTER", "POLICY"):
		add(l.find("ON"))
	case l.start("DROP"):
		out = append(out, [2]string{}) // whatever it drops was there before, or the file is an odd one
	}
	for i := range l {
		if l.at(i, "REFERENCES") || l.at(i-1, "PARTITION", "OF") {
			add(i + 1)
		}
	}
	return out
}

// written is the name at i, and the schema in front of it when there is one.
func (l tokenList) written(i int) (schema, name string) {
	name, next := l.name(i)
	if l.at(next-1, ")") {
		next--
	}
	if l.at(next-2, ".") && next > 2 {
		schema = l[next-3].name
	}
	return schema, name
}

// spares reports whether a statement only does things to a new table that lock and read no other
// one. Everything that is not on this short list is judged like a change of a table in use.
func (n newTables) spares(st Statement, l tokenList) bool {
	i := 2
	index := l.start("CREATE", "INDEX") || l.start("CREATE", "UNIQUE", "INDEX")
	if index {
		i = l.find("ON")
	} else if !l.start("ALTER", "TABLE") {
		return false
	}
	schema, name := l.written(i)
	table, ok := n[[3]string{st.Migration, schema, name}]
	if !ok || st.Index < table.at {
		return false
	}
	_, actions := l.altered()
	for _, a := range actions {
		switch a.kind {
		case alterNotNull, alterPrimary, alterUnique, alterCheck:
		case alterAddColumn:
			refused := table.filled && a.refusedWithRows()
			ok = ok && !refused && !a.rest.has("REFERENCES")
		case alterType:
			ok = ok && !table.linked // the foreign key is made again, and that locks the other table
		default:
			ok = ok && (a.rest.start("SET", "DEFAULT") || a.rest.start("DROP", "DEFAULT"))
		}
	}
	return ok && (index || len(actions) > 0)
}

// holds reports whether the lock of a statement stays on new tables for the rest of the file, so
// that a change of rows after it makes nobody wait. A foreign key can lock the other table too.
func (n newTables) holds(st Statement) bool {
	l := tokens(masked(st.SQL))
	_, name := l.written(2)
	if on := l.find("ON"); l.start("CREATE") {
		_, name = l.written(on)
	}
	for id, table := range n {
		if id[0] == st.Migration && id[2] == name && table.linked {
			return false
		}
	}
	return n.spares(st, l)
}

var (
	utcSet    = regexp.MustCompile(`(?i)^\s*SET\s+(?:TIME\s+ZONE|TIMEZONE\s*(?:=|TO))\s*'?UTC'?\s*$`)
	zoneOfRow = regexp.MustCompile(`(?i)\b(?:WITH|WITHOUT|AT)\s+TIME\s+ZONE\b`)
	zoneNamed = regexp.MustCompile(`(?i)timezone|\btime\s+zone\b`)
)

// inUTC reports whether the session is in UTC for certain after a statement: the file said so in
// plain words, and has not mentioned the time zone since. before is the answer for the one before it.
func inUTC(before bool, st Statement) bool {
	l := tokens(masked(st.SQL))
	switch {
	case utcSet.MatchString(st.SQL):
		return true
	case zoneNamed.MatchString(zoneOfRow.ReplaceAllString(st.SQL, "")),
		l.start("RESET"), l.start("DISCARD"), l.start("ROLLBACK"), l.start("ABORT"):
		return false
	}
	return before
}
