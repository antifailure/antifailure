package credentials

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/livekey"
)

// marker is what somebody writes beside a key that was made up for a test. It
// is plain text, so it works in any comment, in a JSON field and in the lines
// before a PEM block, and it covers one key rather than one line or one file.
const marker = "antifailure: test key"

// around is how much text on each side of a match the detector is given when
// one match is asked about alone. The detector looks 4096 bytes either way for
// the marker that says whose a private key is.
const around = 4096 + 512

// accountKey is the field of an Azure storage key. The detector excuses the
// emulator's published key when the emulator is named within 4096 bytes. That is
// right for one request, and in a file it excuses the real account on the next
// line. So this field is asked about in every file that has it, with nothing
// around it to excuse it.
const accountKey = "Account" + "Key="

// found is one key and where it starts.
type found struct {
	at       int
	key      report.PolicyKey
	provider string
}

// findKeys returns every key in a file, with its line, and whether it got to
// the end before the run was cancelled.
//
// The detector answers "is there one", once for each kind, which is all a
// request needs. A file needs every one of them, or a marked test key at the
// top would hide a real key of the same kind below it. So a file with a match
// has each place the prefix occurs asked about alone.
func findKeys(ctx context.Context, text, path string) ([]hit, bool) {
	kinds := livekey.Scan(text, path)
	prefixes := map[string]bool{}
	for _, kind := range kinds {
		prefixes[kind.Prefix] = true
	}
	if strings.Contains(text, accountKey) {
		prefixes[accountKey] = true
	}
	if len(prefixes) == 0 {
		return nil, true
	}

	config := firebaseFile{text: text}
	var keys []found
	for prefix := range prefixes {
		for from := 0; ; {
			i := strings.Index(text[from:], prefix)
			if i < 0 {
				break
			}
			if ctx.Err() != nil {
				return locate(text, path, keys), false
			}
			at := from + i
			from = at + len(prefix)
			// Judged first because it is the cheap half: a file of uppercase
			// checksums holds the two letters of a Twilio id thousands of times.
			key, isKey := judge(text, at, prefix, &config)
			if !isKey {
				continue
			}
			if f, ok := detectAt(text, at, prefix); ok {
				keys = append(keys, found{at: at, key: inTest(key, f, path), provider: f.Provider})
			}
		}
	}

	// A key that was base64 encoded has no prefix to find in the text, so each
	// run of base64 long enough to hold one is asked about.
	if len(kinds) > 0 {
		for from := 0; from < len(text); {
			if ctx.Err() != nil {
				return locate(text, path, keys), false
			}
			run := base64Run.FindStringIndex(text[from:])
			if run == nil {
				break
			}
			at, end := from+run[0], from+run[1]
			from = end
			for _, f := range livekey.Scan(text[at:end], path) {
				if !strings.Contains(text[at:end], f.Prefix) {
					keys = append(keys, found{at: at, key: inTest(KeyInRepository, f, path), provider: f.Provider})
				}
			}
		}
	}
	return locate(text, path, keys), true
}

// base64Run is a value that could hold an encoded private key. The shortest one
// the detector accepts is over 100 characters encoded.
var base64Run = regexp.MustCompile(`[A-Za-z0-9+/]{100,}={0,2}`)

// locate gives each key its line and applies the markers. It walks the text
// once, however many keys there are.
func locate(text, path string, keys []found) []hit {
	sort.Slice(keys, func(i, j int) bool { return keys[i].at < keys[j].at })
	hits := make([]hit, len(keys))
	line, from := 1, 0
	for i, k := range keys {
		line += strings.Count(text[from:k.at], "\n")
		from = k.at
		hits[i] = hit{key: k.key, path: path, provider: k.provider, line: line, at: k.at}
	}
	if len(keys) == 0 {
		return hits
	}
	line, from = 1, 0
	for {
		i := strings.Index(text[from:], marker)
		if i < 0 {
			return hits
		}
		line += strings.Count(text[from:from+i], "\n")
		at := from + i
		from = at + len(marker)
		if n := covered(keys, hits, at, line); n >= 0 {
			hits[n].excused = true
		}
	}
}

// covered is the one key a marker excuses: the nearest before it on its own
// line, or else the next one after it on that line, or else the first on the
// next line. A key another marker has excused is not counted twice. Every other
// key stays reported, however close it is.
func covered(keys []found, hits []hit, at, line int) int {
	next := sort.Search(len(keys), func(i int) bool { return keys[i].at > at })
	below := sort.Search(len(hits), func(i int) bool { return hits[i].line > line })
	free := func(i, onLine int) bool {
		return i >= 0 && i < len(hits) && hits[i].line == onLine && !hits[i].excused
	}
	switch {
	case free(next-1, line):
		return next - 1
	case free(next, line):
		return next
	case free(below, line+1):
		return below
	}
	return -1
}

// detectAt asks the detector about the prefix at one place. The same prefix
// anywhere else nearby is blanked out, so the answer is about this one.
func detectAt(text string, at int, prefix string) (livekey.Finding, bool) {
	// Only a private key is told apart by what is around it: whose it is.
	lo, hi := at, min(len(text), at+len(prefix)+longestBody)
	if strings.HasPrefix(prefix, "-----BEGIN") {
		lo, hi = max(0, at-around), min(len(text), at+len(prefix)+around)
	}
	if prefix == accountKey {
		hi = at + len(prefix) + len(azureValue(text[at+len(prefix):hi]))
	}
	blank := strings.Repeat(" ", len(prefix))
	window := strings.ReplaceAll(text[lo:at], prefix, blank) + prefix +
		strings.ReplaceAll(text[at+len(prefix):hi], prefix, blank)
	for _, f := range livekey.Scan(window, "") {
		if f.Prefix == prefix {
			return f, true
		}
	}
	return livekey.Finding{}, false
}

// azureValue is the value of a field in one of the Azure shapes, which use more
// of the keyboard than the other keys do.
func azureValue(rest string) string {
	return leading(rest, func(c byte) bool { return isKeyByte(c) || strings.IndexByte("+/.~", c) >= 0 })
}

// emulatorKey is the storage key Microsoft publishes for its emulator. It is
// the same for everybody, and its exact value is the only thing that excuses a
// storage key. Kept in two halves for the
// scanners that do not know it.
const emulatorKey = "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6" +
	"IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw"

// inTest moves a private key nobody can name, in a test file, to its own key.
// A Google service account key says whose it is, so it stays where it was.
func inTest(key report.PolicyKey, f livekey.Finding, path string) report.PolicyKey {
	if f.Provider == "Private key" && change.SurfaceOf(path, nil) == change.SurfaceTest {
		return KeyTestPrivateKey
	}
	return key
}

// judge decides what the text after a prefix is: a secret, a public
// identifier, or not a key.
//
// There is one rule for every excuse here. It needs proof about this key
// itself: its own characters, or its own field in a file whose structure was
// read to the end. What the text around a key looks like is never enough, and
// where the structure is unclear the key is reported. A made up key that looks
// issued is reported too, and the marker is the way to say so.
func judge(text string, at int, prefix string, config *firebaseFile) (report.PolicyKey, bool) {
	// Bounded, because one line can be megabytes of letters and digits, and a
	// prefix can occur in it thousands of times. No rule needs more than this.
	rest := text[at+len(prefix):]
	rest = rest[:min(len(rest), longestBody)]
	if strings.HasPrefix(prefix, "-----BEGIN") {
		return KeyInRepository, true
	}
	var body string
	switch {
	case prefix == "AKIA" || prefix == "AC":
		body = leading(rest, isLetterOrDigit)
	case strings.HasSuffix(prefix, "=") || prefix == "ya29.":
		body = azureValue(rest)
	default:
		body = leading(rest, isKeyByte)
	}
	// The detector asks for at least this much of every shape. Asking here too
	// keeps a file that mentions a prefix a million times from being read that
	// often.
	if len(body) < longRun || isPlaceholder(body) {
		return "", false
	}
	switch prefix {
	case "AKIA":
		// Letters and digits only, and often no digit at all, so the rule about
		// names does not apply to it.
		return KeyInRepository, true
	case "AC":
		return KeyPublic, !isChecksum(text, at, body)
	}
	if isName(body) || (prefix == accountKey && body == emulatorKey) {
		return "", false
	}
	if prefix == "pk_live_" || (prefix == "AIza" && config.isPublic(at, prefix+body)) {
		return KeyPublic, true
	}
	return KeyInRepository, true
}

// isChecksum reports whether the two letters of a Twilio account id are part of
// an uppercase checksum. Twilio writes the 32 characters after them in
// lowercase, so 32 with no lowercase letter are not an id, as long as the whole
// value is hexadecimal and at least as long as the shortest checksum with room
// for them.
func isChecksum(text string, at int, body string) bool {
	if strings.ContainsAny(body[:min(len(body), 32)], "abcdefghijklmnopqrstuvwxyz") {
		return false
	}
	start := at
	for start > max(0, at-longestBody) && isHex(text[start-1]) {
		start--
	}
	return at-start+len("AC")+len(leading(body, isHex)) >= 40
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// placeholderWords are what documentation writes into a key. AWS puts EXAMPLE
// at the end of every key it publishes.
var placeholderWords = []string{"example", "redacted", "placeholder", "changeme"}

// longestBody is how much of what follows a prefix is judged.
const longestBody = 256

// longRun is the length of run a key always has and a word never does.
const longRun = 16

// isPlaceholder reports whether a body was typed to stand for a key: a few
// characters repeated, or one of the words above with nothing beside it that is
// long enough to be the key itself.
func isPlaceholder(body string) bool {
	if isRepeated(strings.ToLower(body)) {
		return true
	}
	named := false
	for _, part := range parts(body) {
		rest := strings.ToLower(part)
		for _, w := range placeholderWords {
			rest = strings.ReplaceAll(rest, w, "")
		}
		if len(rest) >= longRun && !isRepeated(rest) {
			return false
		}
		named = named || len(rest) < len(part)
	}
	return named
}

// isRepeated reports whether a run is one to three characters over and over.
func isRepeated(run string) bool {
	different := map[rune]bool{}
	for _, r := range run {
		if r < 128 && isLetterOrDigit(byte(r)) {
			different[r] = true
		}
	}
	return len(different) <= 3
}

// parts splits a body at everything that is not a letter or a digit.
func parts(body string) []string {
	return strings.FieldsFunc(body, func(r rune) bool { return r >= 128 || !isLetterOrDigit(byte(r)) })
}

// nameWord is one word of an identifier: get, devDependencies, utf8, MAX.
var nameWord = regexp.MustCompile(`^(?:(?:[A-Z]?[a-z]+)+|[A-Z]+)[0-9]{0,4}$`)

// isName reports whether a body is words joined by separators, the way the
// functions of the Node addon interface and npm's own variables are named. A random
// key has digits in the middle of its runs, and has long runs.
func isName(body string) bool {
	words := parts(body)
	if len(words) < 2 {
		return false
	}
	for _, w := range words {
		if len(w) >= longRun || !nameWord.MatchString(w) {
			return false
		}
	}
	return true
}

func leading(s string, ok func(byte) bool) string {
	for i := 0; i < len(s); i++ {
		if !ok(s[i]) {
			return s[:i]
		}
	}
	return s
}

func isLetterOrDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isKeyByte(c byte) bool { return isLetterOrDigit(c) || c == '_' || c == '-' }
