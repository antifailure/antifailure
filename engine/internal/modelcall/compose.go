package modelcall

import (
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// cleaned is what stands where the code reviewer took a value out.
var cleaned = regexp.MustCompile(`\[hidden-\d+\]`)

// byName are the redactor's rules that go by the name of a field. In code a name
// like that often has code after it, token = readToken(), so whoever knows what the
// text is has to judge those.
var byName = map[string]bool{"api-key-header": true, "libpq-password": true, "secret-assignment": true}

// ByName says that a rule of the redactor goes by the name of a field.
func ByName(rule string) bool { return byName[rule] }

// Compose makes a prompt of a fixed instruction of ours and of a text.
//
// The text has been cleaned by whoever knows what it is. This is the guard behind
// that: a value the run knows to be secret, and anything with the shape of a key,
// does not leave even when nobody cleaned it.
func Compose(instruction, text string, known *redact.Redactor) Safe {
	if known == nil {
		known = shapes
	}
	safe := Safe{instruction: instruction}
	safe.text = known.Mark(text, func(rule, whole string, from, to int) string {
		if ByName(rule) || strings.Trim(cleaned.ReplaceAllString(whole[from:to], ""), " \t") == "" {
			return whole[from:to]
		}
		safe.caught = true
		return "[hidden]"
	})
	return safe
}

// Caught says that whoever cleaned the text left something in it, which the guard then
// hid without knowing what stood beside it.
func (s Safe) Caught() bool { return s.caught }
