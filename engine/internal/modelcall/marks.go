package modelcall

import (
	"fmt"
	"net"
	"regexp"
	"strings"
)

// Marks are the values that were left out of one request, in the order in which
// they were met. They are the application's own and go back to it and to nobody
// else. The form of a mark is the one the runner's guard uses.
type Marks struct {
	at     map[string]int
	values []held
	// xml is the type of an answer in XML, where the request was one that is
	// answered so, and otherwise empty.
	xml string
}

type held struct {
	text string
	// kind is '"' for a text, '0' for a number and 'b' for true or false.
	kind   byte
	secret bool
}

func markText(n int) string { return fmt.Sprintf("[hidden-%d]", n+1) }

// mark is the mark for a value. The same value gets the same one, so that an id
// that is repeated can be seen to be repeated.
func (m *Marks) mark(text string, kind byte, field string) string {
	// JSON holds no other text, so nothing else could come back.
	text = strings.ToValidUTF8(text, "\ufffd")
	key := string(kind) + text
	n, seen := m.at[key]
	if !seen {
		n = len(m.values)
		if m.at == nil {
			m.at = map[string]int{}
		}
		m.at[key] = n
		m.values = append(m.values, held{text: text, kind: kind})
	}
	// By its name or by its shape, and wherever in the request it stood.
	if secretish.MatchString(field) || hasSecretShape(text) {
		m.values[n].secret = true
	}
	return markText(n)
}

// describe is one line for each mark, saying what kind of value stands there.
func (m *Marks) describe() string {
	var b strings.Builder
	for i, v := range m.values {
		fmt.Fprintf(&b, "%s %s\n", markText(i), looks(v))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

var (
	mailLike   = regexp.MustCompile(`^[^@\s<>]+@[^@\s<>]+\.[^@\s<>]+$`)
	webLike    = regexp.MustCompile(`(?i)^https?://`)
	dateLike   = regexp.MustCompile(`^\d{4}-\d\d-\d\d`)
	numberLike = regexp.MustCompile(`^-?\d+(?:\.\d+)?$`)
	spaceIn    = regexp.MustCompile(`\s`)
	digitIn    = regexp.MustCompile(`\d`)
	hostLike   = regexp.MustCompile(`^[a-z0-9-]+(?:\.[a-z0-9-]+)+$`)
)

// looks names the kind of a value, from a fixed set of words.
func looks(v held) string {
	switch {
	case v.kind == 'b':
		return "true or false"
	case v.kind == '0' || numberLike.MatchString(v.text):
		return "number"
	case mailLike.MatchString(v.text):
		return "text, a mail address"
	case webLike.MatchString(v.text):
		return "text, a web address"
	case dateLike.MatchString(v.text):
		return "text, a date"
	case spaceIn.MatchString(v.text):
		if len(v.text) < 60 {
			return "text, a few words"
		}
		return "text, a sentence or more"
	case net.ParseIP(v.text) != nil, digitIn.MatchString(v.text):
		return "text, an identifier"
	case hostLike.MatchString(v.text):
		return "text, a host name"
	}
	return "text, one word"
}
