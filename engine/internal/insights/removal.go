package insights

import (
	"regexp"
	"strings"
)

type removal struct{ schema, table string }

const removalName = `("(?:[^"]|"")+"|[A-Za-z_\x80-\x{10ffff}][A-Za-z0-9_$\x80-\x{10ffff}]*)`

var removalLine = regexp.MustCompile(`^-- antifailure: removes records from (?:` + removalName + `\.)?` + removalName + ` because .+$`)

func parseRemoval(line string) (removal, bool) {
	m := removalLine.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return removal{}, false
	}
	return removal{removalIdentifier(m[1]), removalIdentifier(m[2])}, true
}

// PostgreSQL folds only ASCII capitals in unquoted UTF-8 identifiers.
func removalIdentifier(s string) string {
	if strings.HasPrefix(s, `"`) {
		return unquote(s)
	}
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

func (r *Rehearsal) declaredRemovals() map[removal]bool {
	declared := map[removal]bool{}
	for _, s := range r.Statements {
		for _, n := range s.removals {
			declared[n] = true
		}
	}
	return declared
}
