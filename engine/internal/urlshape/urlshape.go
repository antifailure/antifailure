// Package urlshape reduces the URLs and paths a browser run reports to the one
// shape a report may keep: the path with every token-shaped segment replaced,
// and the query's parameter NAMES only. No scheme, host, port, value or fragment
// survives, because the host of an address can itself be sensitive.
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

// secretMark is the marker a path segment or a parameter name is replaced with
// when it holds the secret. The runner's SECRET_MARK has the same value, and the
// two must stay identical.
const secretMark = "[redacted]"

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

// ReduceRoute reduces a route template the runner already emitted, such as
// /orders/{id}, to the shape a report may keep. Reduce cannot do this job: it
// parses the input as a URL, which escapes the braces of a template, so the
// template would come back as /orders/%7Bid%7D. This walks the segments instead.
// A template segment ({id}, :id, [id]) and the TokenSegment are already reduced
// and kept as written. A segment that looks minted, or that holds anything
// outside a plain path character set, becomes TokenSegment, so a value written
// into a route cannot survive. The origin, query and fragment are dropped, the
// same as Reduce, so a route that somehow carries an address reduces to its
// path. Anything that reduces to no path at all is the empty string.
func ReduceRoute(route string) string {
	if route == "" {
		return ""
	}
	path := route
	if i := strings.Index(path, "://"); i >= 0 {
		rest := path[i+3:]
		slash := strings.IndexByte(rest, '/')
		if slash < 0 {
			return ""
		}
		path = rest[slash:]
	}
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if path == "" {
		return ""
	}
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if segment == "" || segment == TokenSegment || isRouteParam(segment) {
			continue
		}
		if looksMinted(segment) || !plainRouteSegment.MatchString(segment) {
			segments[i] = TokenSegment
		}
	}
	return strings.Join(segments, "/")
}

// plainRouteSegment is the character set a literal route segment may use. A
// segment outside it, with a space, a plus, an at sign or any other symbol, is
// treated as a value rather than as part of the route's shape.
var plainRouteSegment = regexp.MustCompile(`^[A-Za-z0-9._~%-]+$`)

// isRouteParam reports whether a segment is a route parameter: {name}, :name or
// [name]. The name is letters, digits and underscores only, so a value wrapped in
// braces does not pass as a parameter.
func isRouteParam(segment string) bool {
	if len(segment) > 2 && segment[0] == '{' && segment[len(segment)-1] == '}' {
		return plainParamName.MatchString(segment[1 : len(segment)-1])
	}
	if len(segment) > 2 && segment[0] == '[' && segment[len(segment)-1] == ']' {
		return plainParamName.MatchString(segment[1 : len(segment)-1])
	}
	if len(segment) > 1 && segment[0] == ':' {
		return plainParamName.MatchString(segment[1:])
	}
	return false
}

var plainParamName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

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

// Reduce returns the shape of a URL or path that a report may keep: the path and
// the parameter names, with no scheme, host or port, whether the input was
// absolute or relative. Input that cannot be read as a web address reduces to the
// empty string, which records nothing.
func Reduce(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}

	// Only a web address is kept at all. A mailto, data or javascript address has
	// no path a report could meaningfully keep, and its body can hold anything.
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}

	// The origin is dropped, for absolute input too. A host can itself be
	// sensitive: a tenant's subdomain, or a signed storage host whose name is the
	// credential. A report keeps the path and the parameter names, and nothing that
	// says which host the address was on.
	escaped := u.EscapedPath()
	if escaped == "" {
		escaped = "/"
	}
	segments := strings.Split(escaped, "/")
	for i, segment := range segments {
		if looksMinted(segment) || containsRedacted(segment) || namesSomebody(segment) {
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
		if !looksMinted(name) && !containsRedacted(name) && plainName.MatchString(name) {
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
	return path + query
}

// urlToken is a URL-looking token in free text: an absolute http or https
// address, or a path that starts with a slash. A token may hold an apostrophe,
// so it is cut only at a space, a double quote or an angle bracket. It must match
// the pattern in runner/src/observe.ts, which the scrub golden table holds the two to.
var urlToken = regexp.MustCompile(`https?://[^\s"<>]+|/[^\s"<>]*`)

// trailingChars are the characters a URL-looking token may end with without them
// being part of the address: a closing quote, a backtick, and the punctuation a
// sentence may end with. They are cut off the token, the core is reduced, and
// the run is put back unchanged, so the result never depends on how many
// apostrophes appeared before the token. A closing bracket or brace is only
// peeled when the text before it has no unmatched opening one, so the secret
// marker [redacted] and a brace wrapped segment such as {482913} keep their
// closing character.
const trailingChars = "' ,.:;)]`}"

// peelTrailing peels the trailing run of trailingChars from token one character
// at a time from the end. A ']' is peeled only when the text before it has no
// unmatched '[' (count of '[' in the remaining text is not greater than count
// of ']' in it), and a '}' only when it has no unmatched '{' in the same way.
// All other trailing characters peel unconditionally.
func peelTrailing(token string) (core, trail string) {
	end := len(token)
	for end > 0 {
		c := token[end-1]
		if strings.IndexByte(trailingChars, c) < 0 {
			break
		}
		if c == ']' || c == '}' {
			open, closing := "[", "]"
			if c == '}' {
				open, closing = "{", "}"
			}
			remaining := token[:end-1]
			if strings.Count(remaining, open) > strings.Count(remaining, closing) {
				break
			}
		}
		end--
	}
	return token[:end], token[end:]
}

// ScrubText reduces every URL-looking token inside free text with Reduce, and
// leaves the rest of the text as it is. The trailing run of characters that
// surround an address but are not part of it is cut off the token, the core is
// reduced, and the run is put back unchanged, so the quoting around an address
// never depends on how many apostrophes appeared before it. The engine holds no
// secrets, so the runner's scrub is the one that removes a value a sign in
// minted.
func ScrubText(text string) string {
	var b strings.Builder
	last := 0
	for _, loc := range urlToken.FindAllStringIndex(text, -1) {
		start, end := loc[0], loc[1]
		token := text[start:end]
		core, trail := peelTrailing(token)
		b.WriteString(text[last:start])
		b.WriteString(Reduce(core))
		b.WriteString(trail)
		last = end
	}
	b.WriteString(text[last:])
	return b.String()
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
//
// The check runs four ways, and a text is minted if any of them has the shape:
// as written, with its wrapping punctuation stripped, percent-decoded, and
// decoded then stripped. Wrapping punctuation is not part of the shape, so a
// value wrapped in brackets or quotes is still minted, and a route word wrapped
// in them is still a route word. Decoding means a value escaped into a path,
// such as %28482913%29, is still a six digit code. The original text is checked
// as well as the stripped one, so a token ending in '_', '-' or '=' keeps its
// length: the stripped form of a 20 character token ending in '_' is 19.
func looksMinted(text string) bool {
	if mintedShape(text) || mintedShape(trimNonAlnum(text)) {
		return true
	}
	decoded := text
	if d, err := url.PathUnescape(text); err == nil {
		decoded = d
	}
	return mintedShape(decoded) || mintedShape(trimNonAlnum(decoded))
}

// mintedShape is whether text, as given, is a UUID, a long hex run, a JWT, a run
// of six or more digits, or a run of twenty or more characters that mixes
// letters and digits.
func mintedShape(text string) bool {
	if uuidShape.MatchString(text) || hexShape.MatchString(text) ||
		jwtShape.MatchString(text) || digitsShape.MatchString(text) {
		return true
	}
	return utf8.RuneCountInString(text) >= 20 && letters.MatchString(text) && digits.MatchString(text)
}

// namesSomebody reports what an email address, a handle or a full name puts into an
// address: an at sign, a comma or a space, as written or escaped, and escaped again when
// the address is part of another. Other escapes stay, or every page of a site that is
// not in Latin letters would be one page. It must agree with namesSomebody in
// runner/src/observe.ts.
func namesSomebody(segment string) bool { return somebody.MatchString(segment) }

var somebody = regexp.MustCompile(`(?i)[@, ]|%(?:25)*(?:40|2c|20)`)

// Public is a reduced address for a place that anybody can read, such as a comment on a
// pull request. Every escaped segment leaves too, because a name in other letters is one.
func Public(reduced string) string {
	path, query, _ := strings.Cut(reduced, "?")
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if strings.Contains(segment, "%") {
			segments[i] = TokenSegment
		}
	}
	if query != "" {
		query = "?" + query
	}
	return strings.Join(segments, "/") + query
}

// date is a day inside a longer name, as in a record named after somebody's birthday.
var date = regexp.MustCompile(`(?:^|\D)\d{4}-\d{2}-\d{2}(?:\D|$)`)

var onlyDigits = regexp.MustCompile(`^\d+$`)

// Page is a reduced address without what names one record, so that all records of a kind
// are one page: /orders/12 is /orders/:id. A name in plain letters cannot be told from a
// word of the route, so it stays.
func Page(reduced string) string {
	path, _, _ := strings.Cut(Public(reduced), "?")
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if segment == TokenSegment || onlyDigits.MatchString(segment) || looksMinted(segment) ||
			namesSomebody(segment) || date.MatchString(segment) {
			segments[i] = ":id"
		}
	}
	return strings.Join(segments, "/")
}

// plainName is a parameter as a program calls it. Any other can hold a value.
var plainName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// trimNonAlnum strips leading and trailing characters that are not ASCII letters
// or digits, so wrapping punctuation around a segment cannot hide or fake a
// minted value.
func trimNonAlnum(text string) string {
	start := 0
	for start < len(text) && !isAlnum(text[start]) {
		start++
	}
	end := len(text)
	for end > start && !isAlnum(text[end-1]) {
		end--
	}
	return text[start:end]
}

// containsRedacted reports whether text holds the secret marker in its raw form,
// in its percent-encoded form, or after percent-decoding, without regard to
// letter case. A path segment or a parameter name that holds it becomes
// :token whole. When the text cannot be unescaped, the original text is used.
func containsRedacted(text string) bool {
	raw := strings.ToLower(secretMark)
	encoded := strings.ToLower(encodeComponent(secretMark))
	haystacks := []string{strings.ToLower(text)}
	if decoded, err := url.PathUnescape(text); err == nil {
		haystacks = append(haystacks, strings.ToLower(decoded))
	}
	for _, hay := range haystacks {
		if strings.Contains(hay, raw) || strings.Contains(hay, encoded) {
			return true
		}
	}
	return false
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
