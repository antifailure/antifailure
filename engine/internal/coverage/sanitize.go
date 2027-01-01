package coverage

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Sanitize makes a value that came from the repository or from a run safe to
// print on one line. Every control character becomes a space, which includes
// ESC, CR, LF, TAB and U+0085, and so does every bidirectional override and
// zero-width or direction mark that could reorder or hide the text around it.
// Runs of spaces collapse to one, and a value longer than sanitizeMaxRunes is
// cut with an ellipsis that counts toward the limit.
//
// Route patterns, file paths, notes and observed requests all pass through here
// before they reach a terminal, a Markdown comment or a YAML comment, so none of
// them can start a new line, a new block or a new workflow.
func Sanitize(s string) string {
	return capRunes(Flatten(s), sanitizeMaxRunes)
}

// plainName is a name that a reader takes for one without quotes around it.
var plainName = regexp.MustCompile(`^[\pL\pN_][\pL\pN_.$-]*$`)

// Names joins the names of tables. One that is not a plain word stands in quotes, so that a
// table called "a, b" never reads as two.
func Names(names []string) string {
	shown := make([]string, len(names))
	for i, name := range names {
		shown[i] = name
		if !plainName.MatchString(name) {
			shown[i] = strconv.Quote(name)
		}
	}
	return strings.Join(shown, ", ")
}

// SplitNames reads back what Names joined. A comma inside quotes is a part of a name.
func SplitNames(joined string) []string {
	var names []string
	for {
		name, rest := "", ""
		if quoted, err := strconv.QuotedPrefix(joined); err == nil && joined[0] == '"' &&
			(len(quoted) == len(joined) || strings.HasPrefix(joined[len(quoted):], ", ")) {
			name, _ = strconv.Unquote(quoted)
			rest = joined[len(quoted):]
		} else {
			name, _, _ = strings.Cut(joined, ", ")
			rest = joined[len(name):]
		}
		names = append(names, name)
		if rest == "" {
			return names
		}
		joined = strings.TrimPrefix(rest, ", ")
	}
}

// Flatten is Sanitize without the length cap. It is for text that is wrapped over
// several lines rather than cut, such as a note in a manifest comment.
func Flatten(s string) string {
	var b strings.Builder
	inRun := false
	for _, r := range s {
		if unicode.IsControl(r) || r == 0x2028 || r == 0x2029 || isBidiOrFormat(r) {
			r = ' '
		}
		if r == ' ' {
			if !inRun {
				b.WriteByte(' ')
				inRun = true
			}
			continue
		}
		inRun = false
		b.WriteRune(r)
	}
	return b.String()
}

// sanitizeMaxRunes is the longest value Sanitize returns, in runes.
const sanitizeMaxRunes = 300

// isBidiOrFormat reports the invisible characters that reorder or hide text:
// the bidirectional embeddings and overrides, the isolates, and the zero-width
// space and the direction marks.
func isBidiOrFormat(r rune) bool {
	switch {
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r >= 0x200B && r <= 0x200F:
		return true
	}
	return false
}
