package insights

import "strings"

// CheckUse records every fact the expression needs from one column.
// A use of the value itself requires the original column.
type CheckUse uint8

const (
	CheckValue CheckUse = 1 << iota
	CheckLength
	CheckEmpty
	CheckNull
)

// CatalogCheck reads Postgres's expression without evaluating it.
func CatalogCheck(table FailureTarget, expression string) map[string]CheckUse {
	return checkUses(table, tokens(expression), 0)
}

// A failed AND or OR still fails if every false term stays false.
// Do not apply that reasoning inside NOT or an arbitrary expression.
func checkUses(table FailureTarget, l tokenList, depth int) map[string]CheckUse {
	if len(l) == 0 || depth > 32 {
		return nil
	}
	// AND inside BETWEEN and CASE need not join independent predicates.
	if l.has("between") || l.has("case") {
		return originalInputs(table, l)
	}
	uses := map[string]CheckUse{}
	level, from := 0, 0
	outer := l.start("(")
	add := func(term tokenList) bool {
		needed := checkUses(table, term, depth+1)
		if needed == nil {
			return false
		}
		for name, need := range needed {
			uses[name] |= need
		}
		return true
	}
	for i := range l {
		switch {
		case l.at(i, "("):
			level++
		case l.at(i, ")"):
			level -= 1
		case level == 0 && (l.at(i, "and") || l.at(i, "or")):
			if !add(l[from:i]) {
				return nil
			}
			from = i + 1
		}
		if level < 0 {
			return nil
		}
		if level == 0 && i < len(l)-1 {
			outer = false
		}
	}
	if level != 0 {
		return nil
	}
	if outer {
		return checkUses(table, l[1:len(l)-1], depth+1)
	}
	if from != 0 {
		if !add(l[from:]) {
			return nil
		}
		return uses
	}
	if simple := simpleCheck(table, l); simple != nil {
		return simple
	}
	return originalInputs(table, l)
}

// Other row-local expressions require every input unchanged.
func originalInputs(table FailureTarget, l tokenList) map[string]CheckUse {
	uses := map[string]CheckUse{}
	for i := 0; i < len(l); {
		switch {
		case l[i].literal, l.isInteger(i):
			i++
		case l.at(i, ":", ":"):
			if i+2 >= len(l) || l[i+2].quoted {
				return nil
			}
			switch l[i+2].name {
			case "text", "smallint", "integer", "bigint", "numeric", "boolean":
				i += 3
			default:
				return nil
			}
		case l.at(i, "distinct", "from"):
			i += 2
		case !l[i].quoted && strings.Contains("()+-*/%=<>!~|&,.", l[i].name) && len(l[i].name) == 1:
			i++
		case l.identifier(i):
			if !l[i].quoted {
				switch l[i].name {
				case "and", "or", "not", "is", "in", "between", "like", "ilike", "null", "true", "false", "unknown", "distinct",
					"case", "when", "then", "else", "end":
					i++
					continue
				}
			}
			if l.at(i+1, "(") {
				if l[i].quoted {
					return nil
				}
				switch l[i].name {
				case "length", "char_length", "character_length", "octet_length", "abs", "lower", "upper", "trim", "btrim", "coalesce", "nullif", "greatest", "least", "round":
					i++
					continue
				}
				return nil
			}
			name, next := checkColumn(table, l[i:])
			if name == "" || l.at(i+next, "(") {
				return nil
			}
			uses[name] |= CheckValue
			i += next
		default:
			return nil
		}
	}
	return uses
}

func checkColumn(table FailureTarget, l tokenList) (string, int) {
	i := 0
	if l.at(1, ".") {
		if l.at(3, ".") {
			if !l.is(0, table.Schema) {
				return "", 0
			}
			i = 2
		}
		if !l.is(i, table.Table) {
			return "", 0
		}
		i += 2
	}
	if !l.identifier(i) || l.at(i+1, ".") {
		return "", 0
	}
	if !l[i].quoted {
		switch l[i].name {
		case "select", "exists", "with", "from", "table", "values", "current_date", "current_time", "current_timestamp",
			"current_user", "current_role", "current_schema", "session_user", "user", "localtime", "localtimestamp":
			return "", 0
		}
	}
	return l[i].name, i + 1
}

// Postgres can print a varchar input as (column)::text. Length and
// emptiness proofs also require a text column in the original catalog.
func checkTextColumn(table FailureTarget, l tokenList) (string, int) {
	start := 0
	if l.start("(") {
		start = 1
	}
	name, n := checkColumn(table, l[start:])
	if name == "" {
		return "", 0
	}
	n += start
	if start != 0 {
		if !l.at(n, ")") {
			return "", 0
		}
		n++
	}
	if l.at(n, ":", ":", "text") {
		n += 3
	}
	return name, n
}

func simpleCheck(table FailureTarget, l tokenList) map[string]CheckUse {
	if l.start("length", "(") || l.start("char_length", "(") || l.start("character_length", "(") {
		name, n := checkTextColumn(table, l[2:])
		tail := l[2+n:]
		// Escapes in JSON text can be shortened. Only an upper bound
		// violated by a shorter string proves the original also failed.
		if name == "" || !tail.start(")", "<") {
			return nil
		}
		bound := tail[2:]
		if bound.start("=") {
			bound = bound[1:]
		}
		if len(bound) == 1 && bound.isInteger(0) {
			return map[string]CheckUse{name: CheckLength}
		}
		if limit, n := checkColumn(table, bound); limit != "" && n == len(bound) && limit != name {
			return map[string]CheckUse{name: CheckLength, limit: CheckValue}
		}
		return nil
	}
	if name, n := checkColumn(table, l); name != "" {
		tail := l[n:]
		if len(tail) == 3 && tail.start("is", "not", "null") || len(tail) == 2 && tail.start("is", "null") {
			return map[string]CheckUse{name: CheckNull}
		}
	}
	name, n := checkTextColumn(table, l)
	if name == "" {
		return nil
	}
	tail := l[n:]
	// Postgres prints a type cast on the empty literal in the catalog.
	if tail.at(len(tail)-3, ":", ":", "text") {
		tail = tail[:len(tail)-3]
	}
	if len(tail) == 0 || !tail[len(tail)-1].empty {
		return nil
	}
	if len(tail) == 3 && (tail.start("<", ">") || tail.start("!", "=")) || len(tail) == 2 && tail.start("=") {
		return map[string]CheckUse{name: CheckEmpty}
	}
	return nil
}
