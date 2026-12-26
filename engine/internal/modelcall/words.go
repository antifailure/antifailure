package modelcall

import (
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// Words say which names and which short values of a request a project's code
// writes itself.
//
// A name leaves only when it is one of them as a whole, because a name can be data
// too: a map from mail addresses, a customer in a path. Its pieces prove nothing,
// since jane and doe can each stand in the code for two other reasons. Values have
// a list of their own, because code has identifiers such as mark and bill. Without
// a list nothing leaves.
type Words struct{ names, values map[string]bool }

// NewWords takes whole names and whole values.
func NewWords(names, values []string) Words {
	w := Words{map[string]bool{}, map[string]bool{}}
	for _, n := range names {
		w.names[Fold(n)] = true
	}
	for _, v := range values {
		w.values[v] = true
	}
	return w
}

var piece = regexp.MustCompile(`[A-Z]+(?:[a-z]+)?|[a-z]+|[0-9]+|[^A-Za-z0-9_$-]`)

// Fold writes a name in one form, so that userId, user_id and user-id are one name.
// HTTPServer is http_server.
func Fold(name string) string {
	var out []string
	for _, p := range piece.FindAllString(name, -1) {
		upper := 0
		for upper < len(p) && p[upper] >= 'A' && p[upper] <= 'Z' {
			upper++
		}
		if upper > 1 && upper < len(p) {
			out = append(out, strings.ToLower(p[:upper-1]))
			p = p[upper-1:]
		}
		out = append(out, strings.ToLower(p))
	}
	return strings.Join(out, "_")
}

var (
	nameLike  = regexp.MustCompile(`^[A-Za-z_$][\w$.-]{0,39}$`)
	valueLike = regexp.MustCompile(`^[A-Za-z_][\w.\[\]-]{0,39}$`)
	secretish = regexp.MustCompile(`(?i)secret|passw|token|credential|authorization|^key$|(?:api|access|private|routing|signing|encryption|service)[_-]?key`)
)

// shapes is the engine's one list of what a credential looks like.
var shapes = redact.New()

func hasSecretShape(s string) bool { return shapes.String(s) != s }

// name says that a name may leave as it is.
func (w Words) name(n string) bool {
	return nameLike.MatchString(n) && w.names[Fold(n)] && !hasSecretShape(n)
}

// plain are the fields whose value decides what an answer looks like, such as
// which operation is asked for. The list is short and fixed on purpose.
var plain = map[string]bool{
	"action": true, "method": true, "operation": true, "fields": true, "include": true,
	"expand": true, "format": true, "version": true, "object": true, "type": true,
}

// IsValue says that a text has the form of a value that may be on the list.
func IsValue(v string) bool { return valueLike.MatchString(v) }

// value says that a value may leave as it is: its field is one of plain, and the
// code writes this value, in these letters. A list with commas is several.
func (w Words) value(field, v string) bool {
	field, _, _ = strings.Cut(field, "[")
	if !plain[strings.ToLower(field)] || len(v) > 200 || hasSecretShape(v) {
		return false
	}
	for _, p := range strings.Split(v, ",") {
		if !IsValue(p) || !w.values[p] {
			return false
		}
	}
	return true
}
