package masking

import (
	"regexp"
	"strings"
)

// maxPatternCandidates bounds how many matches: candidates one column may
// offer. A regex, its case folded form and an equality are the most a single
// CHECK on one column reads as, and every candidate costs a probe.
const maxPatternCandidates = 3

// patternCandidates returns the matches: transform names a CHECK on column
// could be satisfied by, in order of appearance and without duplicates. A
// CHECK that is a regular expression on the column gives that expression; a
// CHECK that is one constant gives an anchored, quoted expression for it.
//
// Nothing here decides that a candidate is right. The caller tests every name
// against the real CHECK through evaluateTransform, so a guess the database
// rejects is never used. Anything this reads wrong therefore costs a probe,
// not a wrong mask, and the function fails closed: a CHECK it cannot tokenize
// or cannot read yields nothing.
func patternCandidates(checks []Check, column string) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range checks {
		if !c.Covers(column) {
			continue
		}
		toks, ok := tokenizeCheck(c.Definition)
		if !ok {
			continue
		}
		for _, re := range patternsIn(toks, column) {
			if seen[re] || !PatternSupported(re) {
				continue
			}
			seen[re] = true
			out = append(out, patternPrefix+re)
			if len(out) == maxPatternCandidates {
				return out
			}
		}
	}
	return out
}

// patternsIn finds every predicate in the token list that compares column with
// a string constant, and returns the regular expression each one implies.
func patternsIn(toks []checkToken, column string) []string {
	var out []string
	for i := range toks {
		if !isColumnRef(toks[i], column) || negatedBefore(toks, i) {
			continue
		}
		k := skipType(toks, i+1)
		if k >= len(toks) {
			continue
		}
		if re, ok := regexPredicate(toks, k); ok {
			out = append(out, re)
		} else if re, ok := constantPredicate(toks, k); ok {
			out = append(out, re)
		}
	}
	return out
}

// regexPredicate reads `~ 'pattern'` and `~* 'pattern'` at k. A `!~` is the
// negation and tokenizes as `!` then `~`, so a `!` here is not a match.
func regexPredicate(toks []checkToken, k int) (string, bool) {
	if !isPunct(toks[k], "~") {
		return "", false
	}
	j := k + 1
	if j < len(toks) && isPunct(toks[j], "*") {
		if s, ok := stringAt(toks, j+1); ok {
			return "(?i)" + s, true
		}
		return "", false
	}
	if s, ok := stringAt(toks, j); ok {
		return s, true
	}
	return "", false
}

// constantPredicate reads `= 'value'`, with an optional cast on the value, and
// returns an expression that matches exactly that value. `= ANY (...)` is not a
// single constant, so a string followed by ANY is refused.
func constantPredicate(toks []checkToken, k int) (string, bool) {
	if !isPunct(toks[k], "=") {
		return "", false
	}
	s, ok := stringAt(toks, k+1)
	if !ok {
		return "", false
	}
	after := skipType(toks, k+2)
	if after < len(toks) && isWord(toks[after], "ANY") {
		return "", false
	}
	return "^" + regexp.QuoteMeta(s) + "$", true
}

// negatedBefore reports whether the column sits under a NOT, as in
// `NOT (accent ~ '...')`. A negated pattern is the opposite of what it says,
// so it is not offered. The probe would reject it too; this only saves the
// probe.
func negatedBefore(toks []checkToken, i int) bool {
	j := i - 1
	for j >= 0 && isPunct(toks[j], "(") {
		j--
	}
	return j >= 0 && isWord(toks[j], "NOT")
}

// skipType returns the index just past an optional `::type` cast that starts
// at k, or k when there is no cast. A type may be several words, as in
// `character varying`, and may carry a length, as in `varchar(20)`. The words
// stop at the keywords that can follow a cast in a CHECK.
func skipType(toks []checkToken, k int) int {
	if k >= len(toks) || !isPunct(toks[k], "::") {
		return k
	}
	k++
	for k < len(toks) && toks[k].kind == tokenWord && !isTypeStop(toks[k].text) {
		k++
	}
	if k < len(toks) && isPunct(toks[k], "(") {
		k++
		for k < len(toks) && (toks[k].kind == tokenNumber || isPunct(toks[k], ",")) {
			k++
		}
		if k < len(toks) && isPunct(toks[k], ")") {
			k++
		}
	}
	return k
}

func isTypeStop(word string) bool {
	switch strings.ToUpper(word) {
	case "AND", "OR", "NOT", "ANY", "IS":
		return true
	}
	return false
}

// stringAt returns the value of a string literal at k.
func stringAt(toks []checkToken, k int) (string, bool) {
	if k < len(toks) && toks[k].kind == tokenString {
		return toks[k].value, true
	}
	return "", false
}

// isColumnRef reports whether a token names the column. Identifiers are case
// sensitive, as Postgres prints them: an unquoted name in lower case, a quoted
// one exactly as written.
func isColumnRef(tok checkToken, column string) bool {
	return (tok.kind == tokenWord || tok.kind == tokenQuotedIdent) && tok.text == column
}

func isPunct(tok checkToken, text string) bool {
	return tok.kind == tokenPunct && tok.text == text
}

func isWord(tok checkToken, text string) bool {
	return tok.kind == tokenWord && strings.EqualFold(tok.text, text)
}
