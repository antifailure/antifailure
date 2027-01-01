package redact

import (
	"fmt"
	"strings"
)

// Blob returns s with every registered secret and every matching pattern rule
// replaced by the marker, for text of any size.
//
// String truncates its input at maxLineLength before matching, so a secret
// that straddles that offset or sits beyond it survives in the output. Blob
// has no length limit. It also has to cope with rules whose match crosses a
// newline: a key name on one line with its value on the next, or a whole PEM
// private key block. Blob works in five steps:
//
//  1. The exact pass replaces every registered value over the whole text,
//     including one whose bytes span a newline or sits past 1 MiB.
//  2. Each line longer than maxLineLength is replaced whole with a withheld
//     message. Pattern rules cannot be trusted across that window, so the line
//     is not scanned; it is withheld (fail closed).
//  3. The PEM private key block rule runs over the whole text first. Its body
//     spans lines, and the per-line pass would replace the BEGIN line and break
//     the match for the rest of the block.
//  4. The pattern rules run on each line on its own, as String runs them on a
//     line. Each line is matched alone, so a value cannot be taken from the
//     line after it here.
//  5. The pattern rules run once more over the joined text, which finds the
//     matches that span lines, such as a key on one line and its value on the
//     next. Steps 4 and 5 are both needed: neither replaces the other.
//
// The lines are joined back with newline characters, so a trailing newline
// comes back exactly as it was.
func (r *Redactor) Blob(s string) string {
	// 1. Exact values over the whole string with no length limit.
	if es := r.loadExact(); !es.filter.empty {
		for _, idx := range es.filter.matchSet(s) {
			s = strings.ReplaceAll(s, es.values[idx], Marker)
		}
	}

	// 2. Withhold every line past the window. Fail closed: a line this long
	// cannot be checked by the pattern rules, so it is not scanned.
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if len(line) <= maxLineLength {
			continue
		}
		lines[i] = fmt.Sprintf("[a line of %d bytes was withheld]", len(line))
	}
	s = strings.Join(lines, "\n")

	// 3. The PEM block rule over the whole text, before any per-line pass.
	s = r.applyPEMBlocks(s)

	// 4. The pattern rules on each line on its own.
	lines = strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = r.applyRules(line)
	}

	// 5. The pattern rules over the joined text, for matches across lines.
	return r.applyRules(strings.Join(lines, "\n"))
}

// applyPEMBlocks runs only the rule named pem-block, over the whole of s. It
// is the one rule that must see the text with its newlines. A rule set without
// that rule is returned unchanged.
func (r *Redactor) applyPEMBlocks(s string) string {
	for _, rule := range r.rules {
		if rule.Name != "pem-block" {
			continue
		}
		lower := strings.ToLower(s)
		for _, lit := range rule.Require {
			if strings.Contains(lower, lit) {
				return applyRule(rule, s, nil)
			}
		}
		return s
	}
	return s
}
