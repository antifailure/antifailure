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
// has no length limit. It runs the exact pass over the whole string first, so
// a registered value is replaced wherever it appears, including across
// newlines and past 1 MiB. It then splits the string into lines. A line of at
// most maxLineLength bytes goes through String, which runs the pattern rules.
// A longer line is not passed to String: pattern rules cannot be trusted
// across the 1 MiB window, so the whole line is replaced with a fixed
// withheld message instead of being scanned. The lines are joined back with
// newline characters, and a trailing newline comes back exactly as it was.
func (r *Redactor) Blob(s string) string {
	// Exact values first, over the whole string with no length limit. A
	// registered secret is replaced wherever it appears, including one that
	// straddles the 1 MiB offset or sits beyond it, and including one whose
	// bytes span a newline.
	if es := r.loadExact(); !es.filter.empty {
		for _, idx := range es.filter.matchSet(s) {
			s = strings.ReplaceAll(s, es.values[idx], Marker)
		}
	}

	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if len(line) <= maxLineLength {
			lines[i] = r.String(line)
			continue
		}
		// Fail closed: a line past the window cannot be checked by the
		// pattern rules, so it is withheld whole instead of scanned.
		lines[i] = fmt.Sprintf("[a line of %d bytes was withheld]", len(line))
	}
	return strings.Join(lines, "\n")
}
