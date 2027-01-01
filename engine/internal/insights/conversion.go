package insights

import "strings"

func (l tokenList) identifier(i int) bool {
	if i < 0 || i >= len(l) || l[i].name == "" {
		return false
	}
	c := l[i].name[0]
	return l[i].quoted || c == '_' || c >= 'a' && c <= 'z' || c >= 128
}

// conversionSource accepts only expressions whose sole input is one column.
// Any unconsumed token makes the caller check the whole table.
func conversionSource(l tokenList, depth int) string {
	if depth > 32 || len(l) == 0 {
		return ""
	}
	for len(l) >= 4 {
		at := l.typeStart()
		if at < 3 || !l.at(at-2, ":", ":") {
			break
		}
		l = l[:at-2]
	}
	if len(l) == 1 && l.identifier(0) && !l.start("NULL") && !l.start("DEFAULT") {
		return l[0].name
	}
	if !l.at(len(l)-1, ")") {
		return ""
	}
	if l.start("(") {
		return conversionSource(l[1:len(l)-1], depth+1)
	}
	if !l.at(1, "(") {
		return ""
	}
	body := l[2 : len(l)-1]
	args := body.actions()
	switch {
	case l.start("trim"), l.start("btrim"):
		if len(args) != 1 {
			return ""
		}
	case l.start("nullif"):
		if len(args) != 2 || len(args[1]) != 1 || !args[1][0].empty {
			return ""
		}
	case l.start("replace"):
		if len(args) != 3 || len(args[1]) != 1 || !args[1][0].literal || len(args[2]) != 1 || !args[2][0].literal {
			return ""
		}
	case l.start("cast"):
		at := body.typeStart()
		if at < 2 || !body.at(at-1, "as") {
			return ""
		}
		return conversionSource(body[:at-1], depth+1)
	default:
		return ""
	}
	return conversionSource(args[0], depth+1)
}

func (l tokenList) isInteger(i int) bool {
	return i < len(l) && !l[i].quoted && l[i].name != "" && strings.Trim(l[i].name, "0123456789") == ""
}

// typeStart includes a schema and literal type modifiers such as numeric(8,2).
func (l tokenList) typeStart() int {
	i := len(l) - 1
	if l.at(i, ")") {
		switch {
		case i >= 5 && l.at(i-4, "(") && l.isInteger(i-3) && l.at(i-2, ",") && l.isInteger(i-1):
			i -= 5
		case i >= 3 && l.at(i-2, "(") && l.isInteger(i-1):
			i -= 3
		default:
			return -1
		}
	}
	if !l.identifier(i) {
		return -1
	}
	if l.at(i-1, ".") && l.identifier(i-2) {
		return i - 2
	}
	return i
}
