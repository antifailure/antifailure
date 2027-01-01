package insights

import (
	"path"
	"regexp"
	"strings"
)

// Rails, Django, Knex and Alembic write the SQL themselves, and the change stands in the
// project as a call. A line is only named when that one call has the kind of change, the
// table and every column of the statement in it, and no other call does.

// calls are the words for each kind of change.
// A reference makes an index too.
var calls = map[form]*regexp.Regexp{
	formIndex:   regexp.MustCompile(`(?i:add_?index|create_?index|add_?reference|belongs_?to|\bt\.references\b|(?:add|alter)_?field)|\.index\(|\bt\.index\b`),
	formForeign: regexp.MustCompile(`(?i)foreign_?key|\.foreign\(`),
	formCheck:   regexp.MustCompile(`(?i)check_?constraint|add_?constraint|\.checks?\(`),
	formNotNull: regexp.MustCompile(`(?i)change_?column|alter_?column|alter_?field|drop_?nullable|\.alter\(`),
	formUnique:  regexp.MustCompile(`(?i)unique|primary_?key`),
	formType:    regexp.MustCompile(`(?i)change_?column\b|alter_?column|alter_?field|\.alter\(|\bt\.change\b`),
	formDefault: regexp.MustCompile(`(?i)add_?column|add_?field|\.(?:uuid|specificType|timestamp)\(`),
	formRows:    regexp.MustCompile(`(?i)update_all|\.update\(`),
	formQuick:   regexp.MustCompile(`(?i)(?:add|remove|drop|rename)_?(?:column|field)|\.(?:string|text|integer|boolean|timestamp|jsonb?)\(`),
}

var (
	// undo is where the part begins that takes a migration back. No statement comes from there.
	undo = regexp.MustCompile(`^\s*(?:def (?:self\.)?down\b|def downgrade\b|(?:module\.)?exports\.down\b|export (?:async )?(?:function|const) down\b|(?:async )?down\s*[(:=])`)
	// around is a block that names the table for the calls in it.
	around  = regexp.MustCompile(`(?i)(?:alter|change)_?table|\.table\(|model_name`)
	comment = regexp.MustCompile(`^\s*(?:#|//|\*)`)
)

// findCall looks for the call that made the statement.
func findCall(from []*source, sql, table string) (string, int) {
	l := tokens(sql)
	f, _ := l.read()
	kind, need := calls[f], l.changed(f)
	if kind == nil || len(need) == 0 {
		return "", 0
	}
	var hit *source
	line := 0
	for _, s := range from {
		if !s.migration || path.Ext(s.path) == ".sql" {
			continue
		}
		block := ""
		for n, text := range s.lines {
			if undo.MatchString(text) {
				break
			}
			if around.MatchString(text) {
				block = text
			}
			if comment.MatchString(text) || !kind.MatchString(text) {
				continue
			}
			call := s.call(n)
			if f == formIndex && l.has("UNIQUE") != strings.Contains(call, "unique") ||
				!namesTable(call, table) && !namesTable(strings.ToLower(block), table) || !hasAll(call, need) {
				continue
			}
			switch {
			case hit != nil && hit != s:
				return "", 0
			case hit == s:
				line = 0 // The file is sure and the line is not.
			default:
				hit, line = s, n+1
			}
		}
	}
	if hit == nil {
		return "", 0
	}
	return hit.path, line
}

// call is the text of the call that begins on a line, up to where its brackets close.
func (s *source) call(n int) string {
	depth, end := 0, n
	for ; end < len(s.lines) && end < n+20; end++ {
		text := s.lines[end]
		depth += strings.Count(text, "(") - strings.Count(text, ")")
		if depth <= 0 && !strings.HasSuffix(strings.TrimSpace(text), ",") {
			end++
			break
		}
	}
	return strings.ToLower(strings.Join(s.lines[n:end], "\n"))
}

// changed are the names that the call must have: the columns, and for a CHECK its own name.
func (l tokenList) changed(f form) (out []string) {
	group := func(i int) {
		for ; i < len(l) && !l.at(i, ")"); i++ {
			if (l.at(i, "(") || l.at(i, ",")) && i+1 < len(l) {
				out = append(out, l[i+1].name)
			}
		}
	}
	switch f {
	case formIndex:
		if on := l.find("ON"); on > 0 {
			_, i := l.name(on)
			for i < len(l) && !l.at(i, "(") {
				i++
			}
			group(i)
		}
	case formForeign, formUnique:
		for i := range l {
			if (l.at(i, "KEY") || l.at(i, "UNIQUE")) && l.at(i+1, "(") {
				group(i + 1)
				break
			}
		}
	case formCheck:
		if i := l.find("CONSTRAINT"); i > 0 && i < len(l) {
			out = append(out, l[i].name)
		}
	case formRows:
		if i := l.find("SET"); i > 0 && i < len(l) {
			out = append(out, l[i].name)
		}
	default:
		for _, a := range l.actions() {
			for i := range a {
				if a.at(i, "ALTER") || a.at(i, "ADD") || a.at(i, "DROP") || a.at(i, "RENAME") {
					if a.at(i+1, "TABLE") {
						continue
					}
					if a.at(i+1, "COLUMN") {
						i++
					}
					if name, _ := a.name(i + 1); name != "" {
						out = append(out, name)
					}
					break
				}
			}
		}
	}
	return out
}

// hasAll reports whether every name is in the call. A reference has no _id in some tools.
func hasAll(call string, names []string) bool {
	for _, name := range names {
		name = strings.ToLower(name)
		if name == "" || !hasWord(call, name) && !hasWord(call, strings.TrimSuffix(name, "_id")) {
			return false
		}
	}
	return true
}

// namesTable also knows the model of a Django table, which is app_model there.
func namesTable(text, table string) bool {
	table = strings.ToLower(table)
	if hasWord(text, table) {
		return true
	}
	_, model, found := strings.Cut(table, "_")
	return found && strings.Contains(text, "model_name") && hasWord(text, model)
}

func hasWord(text, word string) bool {
	for from := 0; word != ""; {
		i := strings.Index(text[from:], word)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(word)
		if (i == 0 || !isIdentByte(text[i-1])) && (end == len(text) || !isIdentByte(text[end])) {
			return true
		}
		from = end
	}
	return false
}
