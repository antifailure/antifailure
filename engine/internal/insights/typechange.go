package insights

import (
	"slices"
	"strconv"
	"strings"
)

// typeCost is what a new type for a column costs.
type typeCost int

const (
	keepsRows typeCost = iota
	// keepsRowsInUTC is a change that depends on the time zone of the session.
	keepsRowsInUTC
	rewritesRows
	// worksOutRows is a USING that makes a new value, which rewrites whatever the types are.
	worksOutRows
)

type columnType struct {
	base  string
	args  []int
	array bool
}

// typeNames are the names that Postgres takes for the same type.
var typeNames = map[string]string{
	"character": "char", "bpchar": "char", "decimal": "numeric", "dec": "numeric",
	"int": "int4", "integer": "int4", "bigint": "int8", "smallint": "int2", "boolean": "bool",
	"real": "float4", "serial": "int4", "bigserial": "int8", "smallserial": "int2",
}

// readType reads a type, and returns the index after it.
func (l tokenList) readType() (columnType, int) {
	i := 0
	for l.at(i+1, ".") {
		i += 2
	}
	if i >= len(l) {
		return columnType{}, i
	}
	t := columnType{base: l[i].name}
	i++
	if name, ok := strings.CutPrefix(t.base, "_"); ok {
		t.base, t.array = name, true // the catalogue's name of an array
	}
	switch {
	case (t.base == "character" || t.base == "char") && l.at(i, "VARYING"):
		t.base = "varchar"
		i++
	case t.base == "bit" && l.at(i, "VARYING"):
		t.base = "varbit"
		i++
	case t.base == "double" && l.at(i, "PRECISION"):
		t.base = "float8"
		i++
	}
	if name, ok := typeNames[t.base]; ok {
		t.base = name
	}
	if l.at(i, "(") {
		for i++; i < len(l) && !l.at(i, ")"); i++ {
			if n, err := strconv.Atoi(l[i].name); err == nil {
				t.args = append(t.args, n)
			}
		}
		i++
	}
	switch {
	case l.at(i, "WITH", "TIME", "ZONE"):
		t.base += "tz"
		i += 3
	case l.at(i, "WITHOUT", "TIME", "ZONE"):
		i += 3
	}
	for l.at(i, "[") || l.at(i, "ARRAY") {
		for t.array = true; i < len(l) && !l.at(i, "]") && !l.at(i, "ARRAY"); i++ {
		}
		i++
	}
	if t.base == "numeric" && len(t.args) == 1 {
		t.args = append(t.args, 0)
	}
	return t, min(i, len(l))
}

// text puts a type back into words.
func (l tokenList) text() string {
	var b strings.Builder
	for i := range l {
		if i > 0 && !strings.Contains("()[],.", l[i].name) && !l.at(i-1, "(") && !l.at(i-1, ",") && !l.at(i-1, "[") && !l.at(i-1, ".") {
			b.WriteByte(' ')
		}
		b.WriteString(l[i].name)
	}
	return b.String()
}

// typeChange says which type a column gets, and what that costs. from is the type that it
// has, as the catalogue or a migration writes it, and empty when nobody knows.
//
// Postgres keeps the rows only where the old value is a value of the new type as it stands.
// Everything else writes them all again, int to bigint most of all. An unknown type counts
// as that. A false warning costs a reader ten seconds, and a missed rewrite an outage.
func (a alteration) typeChange(from string) (to string, cost typeCost) {
	target, end := a.rest.readType()
	name := a.rest[:end]
	to = name.text()
	if a.rest.at(1, ".") && !a.rest.at(0, "pg_catalog") {
		return to, rewritesRows // it is not the type that Postgres comes with
	}
	if i := a.rest.find("USING"); i > 0 && !a.rest.from(i).onlyConverts(a.column, name) {
		return to, worksOutRows
	}
	if from == "" {
		return to, rewritesRows
	}
	source, _ := tokens(from).readType()
	return to, source.becomes(target)
}

// onlyConverts reports whether a USING says no more than the new type says already: the
// column itself, or the column cast to that type.
func (l tokenList) onlyConverts(column string, to tokenList) bool {
	for l.at(1, ".") {
		l = l[2:] // the schema or the table in front of it
	}
	for len(l) > 2 && l.start("(") && l.at(len(l)-1, ")") {
		l = l[1 : len(l)-1]
	}
	if len(l) == 0 || l[0].name != column && !l.start("CAST", "(") {
		return false
	}
	switch {
	case len(l) == 1:
		return true
	case l.at(1, ":", ":"):
		return l[3:].text() == to.text()
	case l.start("CAST", "("):
		return len(l) > 5 && l[2].name == column && l.at(3, "AS") && l[4:len(l)-1].text() == to.text()
	}
	return false
}

// newOrder reports whether the values are sorted in another way from then on, so that every index
// on the column has to be built again. collation is the one that the column has.
func (a alteration) newOrder(from, collation string) bool {
	source, _ := tokens(from).readType()
	target, _ := a.rest.readType()
	if source.base != target.base && target.base != "text" && target.base != "varchar" {
		return true
	}
	given := ""
	if i := a.rest.find("COLLATE"); i > 0 {
		for a.rest.at(i+1, ".") {
			i += 2
		}
		if i < len(a.rest) && (a.rest[i].name != "default") {
			given = a.rest[i].name
		}
	}
	return given != collation
}

// becomes is short on purpose. It holds what was measured to keep the rows, and everything else,
// int to bigint most of all, counts as writing them again.
func (t columnType) becomes(to columnType) typeCost {
	fits := func(yes bool) typeCost {
		if yes {
			return keepsRows
		}
		return rewritesRows
	}
	// 6 is all the digits of a second that Postgres keeps.
	noDigitsLost := len(to.args) == 0 || to.args[0] >= 6
	text := func(t columnType) bool { return t.base == "varchar" || t.base == "text" }
	switch {
	case t.array || to.array:
		return rewritesRows
	case text(t) && text(to):
		return fits(len(to.args) == 0 || t.base == "varchar" && len(t.args) == 1 && to.args[0] >= t.args[0])
	case text(t) && to.base == "citext":
		return keepsRows
	case t.base == "numeric" && to.base == "numeric":
		return fits(len(to.args) == 0 || len(t.args) == 2 && len(to.args) == 2 && to.args[0] >= t.args[0] && to.args[1] == t.args[1])
	case t.base == to.base && slices.Contains([]string{"timestamp", "timestamptz", "time", "timetz"}, t.base):
		return fits(noDigitsLost || len(t.args) == 1 && to.args[0] >= t.args[0])
	case (t.base == "timestamp" && to.base == "timestamptz" || t.base == "timestamptz" && to.base == "timestamp") && noDigitsLost:
		return keepsRowsInUTC
	}
	return rewritesRows
}

// unsure are the columns, as "table.column", whose type an earlier statement of the same run may
// have changed. "table." is all of them, and "" is every column of the database.
type unsure map[string]bool

func (u unsure) has(table, column string) bool { return u[""] || u[table+"."] || u[table+"."+column] }

func (u unsure) after(st Statement) {
	l := tokens(masked(st.SQL))
	low := strings.ToLower(st.SQL)
	table, actions := l.altered()
	switch {
	case l.has("RENAME", "TO"), l.has("SET", "SCHEMA"), l.start("CALL"), l.start("EXECUTE"):
		u[""] = true
	case l.start("DO"), l.start("SELECT"):
		if strings.Contains(low, "alter") || strings.Contains(low, "execute") {
			u[""] = true
		}
		if l.start("DO") && strings.Contains(low, "index") {
			u[""] = true // it can build one on any column
		}
	case l.start("CREATE", "TABLE"):
		name, _ := l.name(2)
		u[name+"."] = true
	case l.start("DROP", "TABLE"):
		for _, name := range l.targets(2) {
			u[name+"."] = true
		}
	}
	for _, a := range actions {
		switch a.kind {
		case alterRenameColumn:
			u[table+"."] = true
		case alterType, alterAddColumn, alterDropColumn:
			u[table+"."+a.column] = true
		}
	}
}
