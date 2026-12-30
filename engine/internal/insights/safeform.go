package insights

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// What kind of statement took a lock, and the way to write it that lets everybody go on
// working.

// form is one kind of change to a table.
type form string

const (
	formIndex    form = "index"
	formReindex  form = "reindex"
	formForeign  form = "foreign"
	formCheck    form = "check"
	formNotNull  form = "notnull"
	formUnique   form = "unique"
	formType     form = "type"
	formDefault  form = "default"
	formRewrite  form = "rewrite"
	formRefresh  form = "refresh"
	formRows     form = "rows"
	formQuick    form = "quick"
	formUnknown  form = "unknown"
	formHarmless form = ""
)

// madeFresh are the defaults that differ from row to row, so Postgres writes every row.
var madeFresh = []string{"gen_random_uuid", "uuid_generate_v4", "uuid_generate_v1", "uuidv4", "uuidv7",
	"random", "clock_timestamp", "timeofday", "nextval", "gen_random_bytes"}

// name reads a table name at i, without its schema, and what comes after it.
func (l tokenList) name(i int) (string, int) {
	for l.at(i, "IF") || l.at(i, "NOT") || l.at(i, "EXISTS") || l.at(i, "ONLY") || l.at(i, "CONCURRENTLY") {
		i++
	}
	inside := l.at(i-1, "ONLY", "(")
	if inside {
		i++
	}
	for l.at(i+1, ".") {
		i += 2
	}
	if i < 0 || i >= len(l) {
		return "", i
	}
	if l.at(i, "U", "&") {
		return "", i + 3 // it can spell any name
	}
	if inside {
		return l[i].name, i + 2
	}
	return l[i].name, i + 1
}

// shapes are how the statements begin, and the word before the name of the table.
var shapes = []struct {
	begins string
	form   form
	before string
}{
	{"CREATE INDEX", formIndex, "ON"}, {"CREATE UNIQUE INDEX", formIndex, "ON"},
	{"REINDEX", formReindex, "TABLE"}, {"DROP INDEX", formQuick, ""},
	{"REFRESH MATERIALIZED VIEW", formRefresh, "VIEW"}, {"CLUSTER", formRewrite, ""}, {"VACUUM", formRewrite, ""},
	{"UPDATE", formRows, "UPDATE"}, {"DELETE FROM", formRows, "FROM"}, {"MERGE INTO", formRows, "INTO"},
	{"DROP TABLE", formQuick, "TABLE"}, {"LOCK TABLE", formQuick, "TABLE"}, {"LOCK", formQuick, "LOCK"},
	{"TRUNCATE TABLE", formQuick, "TABLE"}, {"TRUNCATE", formQuick, "TRUNCATE"},
	{"CREATE TRIGGER", formQuick, "ON"}, {"CREATE CONSTRAINT TRIGGER", formQuick, "ON"}, {"CREATE OR REPLACE TRIGGER", formQuick, "ON"},
	{"DO", formUnknown, ""}, {"SELECT", formUnknown, ""}, {"CALL", formUnknown, ""},
	{"ALTER TABLE", formQuick, "TABLE"},
}

// read says what a statement does and to which table. The table is empty when the
// statement does not name it.
func (l tokenList) read() (form, string) {
	if l.start("WITH") {
		// The change stands behind the queries that it uses.
		for i := range l {
			// ON CONFLICT DO UPDATE and FOR UPDATE change no more than the statement around them.
			if l.at(i, "UPDATE") && !l.at(i-1, "DO") && !l.at(i-1, "FOR") && !l.at(i-1, "KEY") && !l.at(i-1, "ON") || l.at(i, "DELETE", "FROM") {
				l = l[i:]
				break
			}
		}
	}
	for _, s := range shapes {
		if !l.start(strings.Fields(s.begins)...) {
			continue
		}
		table, next := "", 0
		if i := l.find(s.before); s.before != "" && i > 0 {
			table, next = l.name(i)
		}
		switch {
		case s.begins == "ALTER TABLE":
			f := formHarmless
			for _, a := range l[min(next, len(l)):].actions() {
				// The one that costs the most speaks for the statement.
				if one := a.action(); f == formHarmless || f == formQuick && one != formHarmless {
					f = one
				}
			}
			return f, table
		case s.begins != "DO" && l[:min(9, len(l))].has("CONCURRENTLY"), s.begins == "VACUUM" && !l.has("FULL"):
			return formHarmless, ""
		}
		return s.form, table
	}
	return formHarmless, ""
}

// actions cuts the part after ALTER TABLE at the commas between its actions.
func (l tokenList) actions() (out []tokenList) {
	depth, from := 0, 0
	for i := range l {
		switch {
		case l.at(i, "("):
			depth++
		case l.at(i, ")"):
			depth--
		case l.at(i, ",") && depth == 0:
			out, from = append(out, l[from:i]), i+1
		}
	}
	return append(out, l[from:])
}

// action reads one action of an ALTER TABLE.
func (l tokenList) action() form {
	a := l.alteration()
	switch {
	case l.start("VALIDATE"), l.start("ATTACH"), len(l) == 0:
		return formHarmless
	case a.kind == alterNotNull:
		return formNotNull
	case a.kind == alterType:
		return formType
	case l.start("SET", "LOGGED"), l.start("SET", "UNLOGGED"), l.start("SET", "TABLESPACE"), l.start("SET", "ACCESS", "METHOD"):
		return formRewrite
	case !l.start("ADD"):
		return formQuick
	case l.start("ADD", "CONSTRAINT"), l.start("ADD", "FOREIGN"), l.start("ADD", "CHECK"), l.start("ADD", "UNIQUE"), l.start("ADD", "PRIMARY"):
		switch {
		case l.has("NOT", "VALID"), l.has("USING", "INDEX"):
			return formQuick
		case l.has("FOREIGN", "KEY"):
			return formForeign
		case l.has("CHECK"):
			return formCheck
		case l.has("UNIQUE"), l.has("PRIMARY", "KEY"):
			return formUnique
		}
		return formQuick
	case l.has("STORED"), l.has("SERIAL"), l.has("BIGSERIAL"), l.has("AS", "IDENTITY"):
		return formDefault
	case l.has("DEFAULT") && slices.ContainsFunc(madeFresh, func(f string) bool { return l.has(f) }):
		return formDefault
	}
	return formQuick
}

// takes is what other work on the table has to wait with while the statement has it. A
// statement that does not say its table can be about any.
func takes(l tokenList, table string) Stops {
	f, target := l.read()
	if target != table && (l.start("ALTER", "TABLE") || l.start("CREATE", "TABLE")) {
		// A foreign key also takes the table it points to, which can still be read.
		for i := range l {
			if parent, _ := l.name(i + 1); l.at(i, "REFERENCES") && parent == table {
				return StopsWrites
			}
		}
	}
	switch {
	case f == formHarmless, target != "" && target != table:
		return ""
	case f == formUnknown:
		if !slices.ContainsFunc(l, func(t token) bool { return t.name == table }) || !l.has("ALTER") && !l.has("CREATE") && !l.has("LOCK") {
			return ""
		}
		return StopsAll
	case f == formIndex, f == formForeign:
		return StopsWrites
	case f == formRows:
		return StopsRows
	}
	return StopsAll
}

// changesRows reports whether a text that is running changes rows of this table.
func changesRows(sql, table string) bool {
	for _, st := range Split("", sql) {
		l := tokens(st.SQL)
		switch f, target := l.read(); {
		case f == formRows && target == table:
			return true
		case l.start("DO") && slices.ContainsFunc(l, func(t token) bool { return t.name == table }) &&
			(l.has("UPDATE") || l.has("DELETE")):
			return true
		}
	}
	return false
}

// slow reports whether a statement is of a kind that takes longer the more rows there are.
func slow(l tokenList) bool {
	f, _ := l.read()
	return f != formQuick && f != formUnknown && f != formHarmless
}

// safeForms is the way to write each kind that lets the others go on. from is the first
// version of Postgres that has it, and whole that it does not work on a table with
// partitions, where parts is said instead. A kind that is not here has no form that is
// always right.
var safeForms = map[form]struct {
	from  int
	whole bool
	parts string
	say   string
}{
	formIndex: {0, true, "Create it with ON ONLY for this table, build the index of each partition with CREATE INDEX CONCURRENTLY, and ATTACH them.",
		"Use CREATE INDEX CONCURRENTLY, outside a transaction. People can go on working while it runs. If it fails, drop the invalid index that it leaves, and try again."},
	formReindex: {12, false, "", "Use REINDEX with CONCURRENTLY, outside a transaction. People can go on working while it runs. If it fails, drop the index that ends in _ccnew, and try again."},
	formForeign: {0, true, "", "Add the constraint with NOT VALID, and run VALIDATE CONSTRAINT in a later migration. That one reads all rows while people go on working."},
	formCheck:   {0, false, "", "Add the constraint with NOT VALID, and run VALIDATE CONSTRAINT in a later migration. That one reads all rows while people go on working."},
	formNotNull: {12, false, "", "First add CHECK (%s IS NOT NULL) NOT VALID, and run VALIDATE CONSTRAINT in a later migration. From Postgres 12 on, SET NOT NULL then does not read the rows again. Drop the CHECK afterwards."},
	formUnique: {0, true, "", "Build it first with CREATE UNIQUE INDEX CONCURRENTLY, outside a transaction, and then add the constraint with USING INDEX. Give both the same name. " +
		"If the build fails, drop the invalid index, and try again."},
	formType:    {0, false, "", "Add a new column with the new type, let the app write both, fill the old rows in small steps, switch over, and then drop the old column."},
	formDefault: {0, false, "", "Add the column without a default, set the default in a second statement, and fill the old rows in small steps."},
	formRefresh: {0, false, "", "Give the view a unique index and use REFRESH MATERIALIZED VIEW CONCURRENTLY. People can read it while it runs."},
	formRows:    {0, false, "", "Change the rows in small steps, each in a transaction of its own."},
}

// cure is the way to write a statement of this kind, or nothing when none is right. A version of 0 is one that nobody knows.
func (f form) cure(l tokenList, major int, partitioned bool) string {
	safe := safeForms[f]
	switch {
	case major > 0 && major < safe.from, f == formDefault && !l.has("DEFAULT"), f == formUnique && l.has("PRIMARY", "KEY"):
		return ""
	case partitioned && safe.whole:
		return safe.parts
	case f == formNotNull:
		column := ""
		for i := range l {
			if i == 0 || !l.at(i, "SET", "NOT", "NULL") {
				continue
			}
			if column != "" {
				return "" // one CHECK is not enough for two columns
			}
			if column = l[i-1].name; l[i-1].quoted {
				column = `"` + column + `"`
			}
		}
		return fmt.Sprintf(safe.say, column)
	}
	return safe.say
}

// safeForm is what to do about one wait, or nothing when nothing is right here. own is how
// long the statement itself took. The way to write it only helps when that was long.
func safeForm(l tokenList, major int, partitioned bool, w Wait, own float64) string {
	first := ""
	switch {
	case w.QueuedMS*2 > w.MS:
		first = "Put SET lock_timeout = '2s' in front of it and let the deploy try again, so that it gives up its place instead of making everybody wait behind it."
	case w.Kept:
		first = "Put this statement in a migration of its own, so that its lock ends before the slow part begins."
	}
	if first != "" && own < LongWait {
		return first
	}
	f, _ := l.read()
	return strings.TrimSpace(first + " " + f.cure(l, major, partitioned))
}

// aboutWaiting are the rules of the linter that a measured wait answers. The others say
// that data goes or that the app breaks, which is another matter.
var aboutWaiting = map[Rule]bool{
	RuleIndexNotConcurrent: true, RuleReindexNotConcurrent: true, RuleDropIndexNotConcurrent: true,
	RuleForeignKeyNotValid: true, RuleCheckNotValid: true, RuleUniqueConstraint: true, RuleSetNotNull: true,
	RuleAlterColumnType: true, RuleNoLockTimeout: true, RuleTableRewrite: true,
}

// Speaks reports whether the wait says all that the finding of the linter says: it is
// about the same statement, and somebody measured it.
func (w Wait) Speaks(l LintFinding) bool {
	return aboutWaiting[l.Rule] && !l.others && (w.Fix != "" || l.Fix == "") && w.Migration == l.Migration && sameSQL(w.raw, l.Statement)
}

// LintLeft is what the linter found and no wait says.
func (r Rehearsal) LintLeft() []LintFinding {
	return slices.DeleteFunc(slices.Clone(r.Lint), func(l LintFinding) bool {
		return slices.ContainsFunc(r.Waits, func(w Wait) bool { return w.Matters() && w.Speaks(l) })
	})
}

var plainNumber = regexp.MustCompile(`(^|[^$\w])[0-9]+(?:\.[0-9]+)?\b`)

// shownLimit is how much of a statement is repeated.
const shownLimit = 200

// shown is a statement as it may be repeated: without comments and without any value.
func shown(sql string) string {
	all := Split("", sql)
	if len(all) == 0 {
		return ""
	}
	s := all[0].SQL
	var b strings.Builder
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == '"':
			end := scanQuoted(s, i, c)
			b.WriteString(s[i:end])
			i = end
		case c == '\'':
			if isEscapeString(s, i) {
				i = scanEscaped(s, i)
			} else {
				i = scanQuoted(s, i, c)
			}
			b.WriteString("'...'")
		case c == '$' && (i == 0 || !isIdentByte(s[i-1])):
			tag, end := dollarTag(s, i)
			if end == i {
				b.WriteByte(c)
				i++
				continue
			}
			b.WriteString("'...'")
			if j := strings.Index(s[end:], tag); j >= 0 {
				i = end + j + len(tag)
			} else {
				i = len(s)
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if f, _ := tokens(s).read(); f == formHarmless || f == formRows || f == formUnknown {
		// A number in a query can be somebody's. In the others it is a size or a limit.
		out = plainNumber.ReplaceAllString(out, "${1}?")
	}
	if r := []rune(out); len(r) > shownLimit {
		out = string(r[:shownLimit]) + "..."
	}
	return redact.Log(out)
}
