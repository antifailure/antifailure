package insights

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

// FailureTarget names a column a failing statement reads, or a whole table
// when the columns cannot be narrowed down.
type FailureTarget struct {
	Schema, Table, Column string
}

// FailureTargets matches a container path against files the migration reader
// discovered. Never open a path from a log.
func (s MigrationSet) FailureTargets(where string) []FailureTarget {
	var targets []FailureTarget
	for _, st := range s.failureStatements(where) {
		names := statementTargets(tokens(st.SQL))
		if len(names) == 0 {
			return nil
		}
		targets = append(targets, names...)
	}
	return targets
}

// FailureCodeSource identifies a conversion of an original numbered code.
// A table-wide match cannot tell us which replacement produced the error.
func (s MigrationSet) FailureCodeSource(where string, applied map[string]bool) FailureTarget {
	// Drizzle's journal already rejects a missing entry. For directory
	// runners, put unreadable files back in order for this check alone.
	if len(s.unread) != 0 && s.Tool != ToolDrizzle {
		s.Migrations = slices.Concat(s.Migrations, s.unread)
		if s.Tool == ToolFlyway {
			sortByVersion(s.Migrations)
		} else {
			sortMigrations(s.Migrations)
		}
	}
	hits := s.failureStatements(where)
	if len(hits) != 1 {
		return FailureTarget{}
	}
	hit := hits[0]
	l := tokens(hit.SQL)
	targets := statementTargets(l)
	if len(targets) != 1 || targets[0].Column == "" || !l.keepsCodeShape(targets[0].Column) {
		return FailureTarget{}
	}
	// statementTargets consumes the whole UPDATE expression. WHERE, FROM
	// and joins all leave it without a column.
	for _, m := range s.Pending(applied) {
		if slices.Contains(s.unread, m) {
			return FailureTarget{}
		}
		for _, st := range Split(m.Path, m.SQL) {
			if st.Migration == hit.Migration && st.Index == hit.Index {
				return targets[0]
			}
			if !tokens(st.SQL).leavesCodesAlone(targets[0]) {
				return FailureTarget{}
			}
		}
	}
	return FailureTarget{}
}

// conversionSource also accepts casts to user types. Their input functions
// can interpret a prefix just as a replacement with a literal can.
func (l tokenList) keepsCodeShape(column string) bool {
	for i, t := range l {
		if t.unsafeForCode {
			return false
		}
		change := l.at(i-1, "TYPE") && (l.is(i-2, column) || l.at(i-2, "DATA"))
		if !change && !l.at(i-2, ":", ":") && !l.at(i-1, "AS") {
			continue
		}
		if l.at(i, "pg_catalog", ".") {
			i += 2
		}
		if i >= len(l) || l[i].quoted || l.at(i+1, ".") {
			return false
		}
		switch l[i].name {
		case "text", "int", "integer", "smallint", "bigint", "int2", "int4", "int8":
		default:
			return false
		}
	}
	return true
}

// Unknown statements can run arbitrary code, even a SELECT or a WITH.
func (l tokenList) leavesCodesAlone(source FailureTarget) bool {
	switch {
	case l.start("BEGIN"), l.start("COMMIT"), l.start("SET"), l.start("COMMENT", "ON"),
		l.start("CREATE", "INDEX"), l.start("CREATE", "UNIQUE", "INDEX"):
		return true
	case l.start("CREATE", "TABLE"):
		table, i := l.relation(2)
		return table.Table != "" && table.Table != source.Table && l.at(i, "(") && !l.has("AS")
	case l.start("ALTER", "TABLE"):
		table, i := l.relation(2)
		if table.Table == "" || i >= len(l) {
			return false
		}
		for _, a := range l[i:].actions() {
			column, next := a.name(2)
			if !a.start("ADD", "COLUMN") || column == "" || !a.identifier(next) ||
				table.Table == source.Table && column == source.Column || a.has("(") && a.typeStart() != next {
				return false
			}
		}
		return true
	}
	return false
}

func (s MigrationSet) failureStatements(where string) []Statement {
	file, number, byIndex := strings.Cut(where, " statement ")
	if !byIndex {
		file, number, _ = strings.Cut(where, ":")
	}
	var hit *Migration
	for i := range s.Migrations {
		m := &s.Migrations[i]
		if file == m.Path || strings.HasSuffix(file, "/"+m.Path) || file == path.Base(m.Path) {
			if hit != nil {
				return nil
			}
			hit = m
		}
	}
	if hit == nil {
		return nil
	}
	var lines []int
	from, line := 0, 1
	statements := scanStatements(hit.Path, strings.TrimRight(hit.SQL, " \t\n\r"), nil, func(end int) {
		line += strings.Count(hit.SQL[from:end], "\n")
		lines = append(lines, line)
		from = end
	})
	// psql reports the line where the statement ended.
	n, err := strconv.Atoi(number)
	if number != "" && (err != nil || n < 1) {
		return nil
	}
	var selected []Statement
	for i, st := range statements {
		if number != "" && (byIndex && st.Index != n || !byIndex && lines[i] != n) {
			continue
		}
		selected = append(selected, st)
	}
	return selected
}

func (l tokenList) relation(i int) (FailureTarget, int) {
	table, next := l.name(i)
	t := FailureTarget{Table: table}
	if next >= 3 && l.at(next-2, ".") {
		t.Schema = l[next-3].name
	}
	return t, next
}

func statementTargets(l tokenList) []FailureTarget {
	if l.start("DO") || l.start("CREATE", "FUNCTION") || l.start("CREATE", "OR", "REPLACE", "FUNCTION") {
		return nil
	}
	if l.start("UPDATE") {
		t, i := l.relation(1)
		if l.at(i, "SET") && l.at(i+2, "=") && l.identifier(i+1) {
			if source := conversionSource(l[i+3:], 0); source != "" {
				t.Column = source
				return []FailureTarget{t}
			}
		}
	}
	if l.start("ALTER", "TABLE") {
		table, next := l.relation(2)
		if table.Table == "" || next >= len(l) {
			return nil
		}
		var out []FailureTarget
		for _, a := range l[next:].actions() {
			if a.action() != formType {
				return []FailureTarget{table}
			}
			columns := a.changed(formType)
			if len(columns) != 1 {
				return []FailureTarget{table}
			}
			if i := a.find("USING"); i > 0 && conversionSource(a[i:], 0) != columns[0] {
				return []FailureTarget{table}
			}
			c := table
			c.Column = columns[0]
			out = append(out, c)
		}
		return out
	}
	// Expressions can draw values from a different table than the one written.
	var out []FailureTarget
	for i := range l {
		if !l.at(i, "UPDATE") && !l.at(i, "INTO") && !l.at(i, "FROM") && !l.at(i, "JOIN") && !l.at(i, "USING") {
			continue
		}
		t, next := l.relation(i + 1)
		if t.Table == "" || t.Table == "(" {
			return nil
		}
		out = append(out, t)
		if l.at(i, "FROM") {
			for {
				if l.at(next, "AS") {
					next++
				}
				if next < len(l) && !l.at(next, ",") && l.at(next+1, ",") {
					next++
				}
				if !l.at(next, ",") {
					break
				}
				t, next = l.relation(next + 1)
				if t.Table == "" {
					return nil
				}
				out = append(out, t)
			}
		}
	}
	return out
}
