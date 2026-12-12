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
// has no length limit, and it never runs the pattern rules one line at a time,
// because a rule can match across a newline: a key name on one line with its
// value on the next, or a whole PEM private key block.
//
// Blob works in three steps over the whole string:
//
//  1. The exact pass replaces every registered value, including one whose
//     bytes span a newline or sits past 1 MiB.
//  2. Each line longer than maxLineLength is replaced whole with a withheld
//     message. Pattern rules cannot be trusted across that window, so the line
//     is not scanned; it is withheld (fail closed).
//  3. The pattern rules run once over the joined text, in linear time, with no
//     length limit. The lines are joined back with newline characters, so a
//     trailing newline comes back exactly as it was.
func (r *Redactor) Blob(s string) string {
	// Exact values first, over the whole string with no length limit.
	if es := r.loadExact(); !es.filter.empty {
		for _, idx := range es.filter.matchSet(s) {
			s = strings.ReplaceAll(s, es.values[idx], Marker)
		}
	}

	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if len(line) <= maxLineLength {
			continue
		}
		// Fail closed: a line past the window cannot be checked by the
		// pattern rules, so it is withheld whole instead of scanned.
		lines[i] = fmt.Sprintf("[a line of %d bytes was withheld]", len(line))
	}
	return r.applyRules(strings.Join(lines, "\n"))
}
