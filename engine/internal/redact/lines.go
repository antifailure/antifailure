package redact

import (
	"regexp"
	"strings"
	"unicode"
)

// KeyMarker stands where a private key, or a line of one, was.
const KeyMarker = "[redacted private key]"

var (
	keyBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	keyEnd   = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	// keyBlock is a key with everything between its markers. One that was cut off
	// before its end is matched to the end of the text.
	keyBlock = regexp.MustCompile(`(?s)` + keyBegin.String() + `.*?(?:` + keyEnd.String() + `|\z)`)
	// keyBody is a full line of a key's body, after whatever a logger puts in
	// front of it. Encoders break a body at 64 or 76 characters.
	keyBody = regexp.MustCompile(`(?:^|\s)([A-Za-z0-9+/]{60,80}={0,2})$`)
	allHex  = regexp.MustCompile(`^[0-9a-fA-F]+$`)

	terminalCode = regexp.MustCompile(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[ -/]+[0-~]`)
)

// PrivateKeys replaces every private key in s with KeyMarker, a cut off one too.
func PrivateKeys(s string) string { return keyBlock.ReplaceAllString(s, KeyMarker) }

// Plain takes out colour codes and every character that a terminal would act on
// or that cannot be seen. It has to come before redaction: a secret with a
// colour code inside it matches nothing, and is whole again without the code.
func Plain(line string) string {
	line = terminalCode.ReplaceAllString(line, "")
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, line)
}

// Lines cleans one log that arrives line by line. What cleans it sees one line at
// a time and a private key is many, so this remembers that it is inside one.
//
// It is for one reader of one log and is not safe for concurrent use.
type Lines struct {
	clean func(string) string
	inKey bool
}

// NewLines starts at the beginning of a log. clean hides the secrets in one line.
func NewLines(clean func(string) string) *Lines { return &Lines{clean: clean} }

// Next returns the line as it may be kept. lastWasKey says that the log began in
// the middle of a key that ends here, so the line before this one, which looked
// like any other, was its last.
//
// The caller cuts a long line after this, never before: half a secret matches
// nothing.
func (l *Lines) Next(line string) (text string, lastWasKey bool) {
	line = Plain(line)
	kept := ""
	for {
		end := keyEnd.FindStringIndex(line)
		begin := keyBegin.FindStringIndex(line)
		if end == nil && l.inKey {
			return kept + KeyMarker, false
		}
		if end == nil || (!l.inKey && begin != nil && begin[0] < end[0]) {
			break
		}
		// Everything up to this end belongs to a key that began on an earlier
		// line, or before the log did.
		lastWasKey = lastWasKey || !l.inKey
		l.inKey, kept, line = false, KeyMarker, line[end[1]:]
	}
	// A key that begins here and does not end here goes on in the next line.
	l.inKey = lastIndex(keyBegin, line) > lastIndex(keyEnd, line)
	if kept == "" && !l.inKey {
		if m := keyBody.FindStringSubmatch(line); m != nil && !allHex.MatchString(m[1]) {
			return KeyMarker, false
		}
	}
	return kept + l.clean(PrivateKeys(line)), lastWasKey
}

func lastIndex(re *regexp.Regexp, s string) int {
	all := re.FindAllStringIndex(s, -1)
	if len(all) == 0 {
		return -1
	}
	return all[len(all)-1][0]
}
