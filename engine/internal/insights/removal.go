package insights

import (
	"regexp"
	"strings"
	"unicode"
)

type removal struct{ schema, table string }

const removalName = `("(?:[^"]|"")+"|[A-Za-z_\x80-\x{10ffff}][A-Za-z0-9_$\x80-\x{10ffff}]*)`

var removalLine = regexp.MustCompile(`^-- antifailure: removes records from (?:` + removalName + `\.)?` + removalName + ` because .+$`)

// The catalog quotes both identifiers. Never flatten a name into a different one.
func (t *recordTable) removalFix(started bool) (string, string) {
	line := "-- antifailure: removes records from " + t.label + " because <reason>"
	name, ok := parseRemoval(line)
	if !ok || name != (removal{t.schema, t.name}) || strings.IndexFunc(line, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return "For an intended removal, see https://antifailure.dev/docs/concepts/insights#records-before-and-after-the-migration", ""
	}
	fix := "If this is intended, add this line to the migration"
	if started {
		fix += " (in a code file, behind its comment sign)"
	}
	return fix + ".", line
}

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
