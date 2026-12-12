// Package urlshape reduces the URLs and paths a browser run reports to the one
// shape a report may keep: the origin when the address was absolute, the path
// with every token-shaped segment replaced, and the query's parameter NAMES
// only. No value and no fragment survives.
//
// The runner reduces every address it records with the same rules, and it
// additionally removes the values its sign in holds, which only the runner can
// know. This package does the part that needs no secrets, and the engine applies
// it to every result it decodes from the runner, so an address reduced by an
// older runner, or by one that missed a value, still cannot leave the engine
// with a value in it. The two implementations are held to one table of input and
// output pairs in testdata/reduce.golden.json, which the runner's tests read too,
// so the two cannot drift apart.
package urlshape

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// TokenSegment is the path segment that stands in for a value. A reader that
// templates routes treats it as the value it replaced.
const TokenSegment = ":token"

// ReduceAll reduces each address in order, dropping any that reduces to nothing
// and any that repeats an earlier one. A nil input stays nil, so an absent
// observation stays absent, and a non-nil input stays non-nil.
func ReduceAll(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		reduced := Reduce(raw)
		if reduced == "" || seen[reduced] {
			continue
		}
		seen[reduced] = true
		out = append(out, reduced)
	}
	return out
}

// ScrubAll applies ScrubText to each string, in order. A nil input stays nil,
// so an absent list stays absent, and no string is dropped.
func ScrubAll(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = ScrubText(s)
	}
	return out
}

// Reduce returns the shape of a URL or path that a report may keep. Input that
// cannot be read as a URL reduces to the empty string, which records nothing.
func Reduce(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}

	origin := ""
	if u.Scheme != "" {
		if u.Host != "" {
			origin = u.Scheme + "://" + strings.ToLower(u.Host)
		} else {
			origin = u.Scheme + ":"
		}
	}

	escaped := u.EscapedPath()
	if escaped == "" {
		escaped = "/"
	}
	segments := strings.Split(escaped, "/")
	for i, segment := range segments {
		if looksMinted(segment) {
			segments[i] = TokenSegment
		}
	}
	path := strings.Join(segments, "/")

	var names []string
	seen := map[string]bool{}
	for _, part := range strings.Split(u.RawQuery, "&") {
		if part == "" {
			continue
		}
		rawName := part
		if i := strings.IndexByte(part, '='); i >= 0 {
			rawName = part[:i]
		}
		name, err := url.QueryUnescape(rawName)
		if err != nil {
			name = rawName
		}
		if name == "" {
			continue
		}
		rendered := TokenSegment
		if !looksMinted(name) {
			rendered = encodeComponent(name)
		}
		if seen[rendered] {
			continue
		}
		seen[rendered] = true
		names = append(names, rendered+"=")
	}
	query := ""
	if len(names) > 0 {
		query = "?" + strings.Join(names, "&")
	}
	return origin + path + query
}

// urlToken is a URL-looking token in free text: an absolute http or https
// address, or a path that starts with a slash. A token ends at a space, a quote
// or an angle bracket. It must match the pattern in runner/src/observe.ts
// scrubReported, which the scrub golden table holds the two to.
var urlToken = regexp.MustCompile(`https?://[^\s"'<>]+|/[^\s"'<>]*`)

// ScrubText reduces every URL-looking token inside free text with Reduce, and
// leaves the rest of the text as it is. It is what a report applies to the
// prose a runner wrote (a step, a detail, a reproduction line, a failed request)
// where an address can sit inside a sentence. It removes no secret: the engine
// has none, so the runner's scrub is the one that removes a value a sign in
// minted, and this one reduces what is left to the shape a report may keep.
func ScrubText(text string) string {
	return urlToken.ReplaceAllStringFunc(text, Reduce)
}

var (
	uuidShape   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	hexShape    = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	jwtShape    = regexp.MustCompile(`^[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}$`)
	digitsShape = regexp.MustCompile(`^[0-9]{6,}$`)
	letters     = regexp.MustCompile(`[A-Za-z]`)
	digits      = regexp.MustCompile(`[0-9]`)
)

// looksMinted is whether a segment or a parameter name has the shape of a value
// an application issues rather than a word it names things with. It must agree
// with looksMinted in runner/src/observe.ts, which the golden table checks.
func looksMinted(text string) bool {
	if uuidShape.MatchString(text) || hexShape.MatchString(text) ||
		jwtShape.MatchString(text) || digitsShape.MatchString(text) {
		return true
	}
	return utf8.RuneCountInString(text) >= 20 && letters.MatchString(text) && digits.MatchString(text)
}

// encodeComponent escapes a name the way encodeURIComponent does, so a name
// is rendered the same way by the runner and by the engine.
func encodeComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if isAlnum(c) || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

func isAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
