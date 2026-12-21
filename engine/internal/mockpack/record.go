package mockpack

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Recording is one response observed on the wire, reduced to what a fixture
// keeps. It holds the method, the path without its query string and the
// response. There is no field for request headers, request bodies or query
// values, so a fixture built from recordings cannot carry them. The structural
// test in record_test.go holds that line.
type Recording struct {
	Method      string
	Path        string
	Status      int
	ContentType string
	Body        []byte
	// Truncated is set when the capture stopped before the response ended.
	Truncated bool
	// Omitted is set when the response had a body the sidecar did not keep,
	// because its type or its encoding is one a fixture cannot hold. The
	// pack says so rather than answering with an empty body and no reason.
	Omitted bool
}

// Redactions counts what Sanitize replaced, by kind. It never records a value,
// so the report can be logged without repeating what it removed.
type Redactions struct {
	// Secrets is the number of credentials replaced: a value under a secret
	// field name, or a secret-shaped query parameter.
	Secrets int
	// Personal is the number of personal data fields replaced by name.
	Personal int
	// Patterns is the number of secret or personal shapes found in free text,
	// such as a token, an email address, a URL credential or a signed URL
	// parameter.
	Patterns int
}

// maxBodyBytes is the largest response a route keeps. A larger one is usually
// a file or a listing, and a cut JSON document is not a fixture at all.
const maxBodyBytes = 256 << 10

// secretPlaceholder replaces a credential. It is a word rather than an empty
// value, so a reader of the fixture can see that something was removed.
const secretPlaceholder = "REDACTED"

// placeholderEmail replaces an email address. The email rule matches it too,
// so ScanPack must not read it as a leak. The scan compares a value with its
// own sanitized form, and this value is unchanged by the sanitizer.
const placeholderEmail = "user@example.test"

// placeholderPhone replaces a phone number. The phone rule matches it too,
// so ScanPack must not read it as a leak.
const placeholderPhone = "+15555550100"

// secretEndings mark a normalized field name as a credential when it ends in
// one of them, so access_token, clientSecret, idempotency_key and api_key are
// all caught. The list is a deliberate superset: a name that merely ends in
// key is treated as a credential.
var secretEndings = []string{
	"key", "token", "tokens", "secret", "password", "passphrase", "pwd", "otp",
	"auth", "authorization", "credential", "credentials", "signature", "session",
	"cookie", "bearer", "jwt", "dsn",
}

// secretFragments mark a field name as a credential when they appear anywhere
// in it. They are kept from the earlier rule, so names such as sessionid and
// clientToken keep matching.
var secretFragments = []string{
	"token", "secret", "password", "passwd", "apikey", "authorization", "cookie",
	"credential", "privatekey", "signature", "bearer", "sessionid", "jwt",
}

// innocentKeyNames end in key but name a key that is not a credential.
var innocentKeyNames = map[string]bool{
	"publickey": true, "primarykey": true, "foreignkey": true, "sortkey": true,
	"partitionkey": true, "cachekey": true, "keyname": true, "keyid": true,
	"keytype": true,
}

// personalNames replace a string value by field name, with a value that is
// obviously fake. A field named just "name" is not here: model names and bucket
// names are called that.
var personalNames = map[string]string{
	"email": placeholderEmail, "emailaddress": placeholderEmail, "mail": placeholderEmail,
	"phone": placeholderPhone, "phonenumber": placeholderPhone, "mobile": placeholderPhone, "tel": placeholderPhone,
	"firstname": "Test", "givenname": "Test",
	"lastname": "User", "familyname": "User", "surname": "User",
	"fullname": "Test User", "displayname": "Test User",
	"address": "1 Example Street", "street": "1 Example Street",
	"streetaddress": "1 Example Street", "addressline1": "1 Example Street",
	"ip": "192.0.2.1", "ipaddress": "192.0.2.1",
	"ssn": secretPlaceholder, "dob": secretPlaceholder,
	"birthdate": secretPlaceholder, "dateofbirth": secretPlaceholder,
}

// valueRule is one shape found anywhere in a string value, whatever the field
// it sits in. The replacement is fixed per rule, so the output never depends on
// the value it removed, and a replacement matches its own rule's output.
type valueRule struct {
	re          *regexp.Regexp
	replacement string
	// mixed makes a match count only when it holds both a letter and a digit,
	// so a long plain word is not taken for a credential.
	mixed bool
}

var valueRules = []valueRule{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`), secretPlaceholder, false},
	{regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), "REDACTED.JWT", false},
	{regexp.MustCompile(`\bsk[-_][A-Za-z0-9_-]{8,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\b(?:pk|rk)_(?:live|test)_[A-Za-z0-9]{8,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\bwhsec_[A-Za-z0-9_]{8,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), secretPlaceholder, false},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}|\bgithub_pat_[A-Za-z0-9_]{20,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\bya29\.[0-9A-Za-z_-]{10,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\bglpat-[0-9A-Za-z_-]{10,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\bnpm_[A-Za-z0-9]{20,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\bshpat_[0-9A-Za-z]{10,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{16,}`), secretPlaceholder, false},
	{regexp.MustCompile(`\bkey-[A-Za-z0-9]{20,}`), secretPlaceholder, false},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{3,}`), "Bearer REDACTED", false},
	{regexp.MustCompile(`(?i)\bbasic\s+[A-Za-z0-9+/]{8,}={0,2}`), "Basic REDACTED", false},
	{regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`), secretPlaceholder, false},
	{regexp.MustCompile(`[A-Za-z0-9+/_-]{32,}={0,2}`), secretPlaceholder, true},
	// phoneValueRule matches common phone number formats in free text. It comes
	// after the hex/base64 rules so a long alphanumeric token is not half eaten,
	// but before the email rule. A bare 7+ digit number without separators or a
	// leading plus (such as a unix timestamp or amount) does not match.
	{regexp.MustCompile(`(?:\+[0-9][0-9().\-\s]{5,}[0-9]|\(\d{3}\)\s?\d{3}[-.\s]\d{4}|\b\d{3}[-.\s]\d{3}[-.\s]\d{4}\b)`), placeholderPhone, false},
	{regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`), placeholderEmail, false},
}

// skipMatch reports whether a value-rule match is left as it is. A mixed rule
// needs a letter and a digit in the match, and a UUID is a record id, not a
// credential, so it is never removed by a mixed rule.
func skipMatch(rule valueRule, m string) bool {
	if !rule.mixed {
		return false
	}
	return !hasLetterAndDigit(m) || uuidSegment.MatchString(m)
}

// urlPattern finds a URL of any scheme inside free text. It runs to whitespace
// or the quote that closes it.
var urlPattern = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)

// placeholderSegment matches the capture placeholders the path sanitizer and
// templatePath produce. Only these are exempt from the path scan.
var placeholderSegment = regexp.MustCompile(`^\{(?:tok|id)\d*\}$`)

// Shapes that identify a path segment as a record id rather than a name.
var (
	uuidSegment  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	hexSegment   = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	digitSegment = regexp.MustCompile(`^[0-9]{8,}$`)
)

// jsonMemberPattern matches a JSON-style member: a double quote, optional
// whitespace, and a colon. It is used to decide whether a parse failure on a
// value starting with { or [ should be replaced whole (it names a member) or
// fall through to text sanitization (brace placeholder text like {request.email}
// must come back verbatim).
var jsonMemberPattern = regexp.MustCompile(`"\s*:`)

// xmlTagPattern matches a tag-shaped string: < followed by a letter or
// underscore, then any chars except < or >, then >. It is used to decide whether
// a parse failure on a value starting with < should be replaced whole (it looks
// like an XML tag) or fall through to text sanitization (a string like <3 you
// must stay unchanged).
var xmlTagPattern = regexp.MustCompile(`<[A-Za-z_][^<>]*>`)

// bracePlaceholder is the strict grammar of the brace placeholders the pack and
// the mock engine itself emit and read: {id}, {id2}, {id:cus_}, {tok1}, {num:18},
// {json:now}, {json:name|1}, {request.email} and {items}. It is derived from
// templatePath, the engine's placeholder readers in mockpack.go and
// TestBuildPack_BracePlaceholdersComeBackVerbatim. Anything else in braces is
// not a placeholder, so a brace that does not match it marks a structure.
var bracePlaceholder = regexp.MustCompile(`^\{(?:id\d*(?::[A-Za-z0-9_]{0,24})?|tok\d*|num:[A-Za-z0-9_]{1,24}|json:[a-z_][a-z0-9_]{0,24}(?:\|[0-9]{1,3})?|request\.[a-z_][a-z0-9_]{0,40}|items)\}`)

// tagOpening matches the start of a tag: a less-than sign, then an optional
// slash, question mark or bang, then a letter or underscore. "<3 you", "a < b",
// "<=" and "<2" do not match, so ordinary text with a less-than sign is kept.
var tagOpening = regexp.MustCompile(`<[/?!]?[\p{L}_]`)

const (
	hexChars    = "0123456789abcdefABCDEF"
	digitChars  = "0123456789"
	tokenChars  = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-"
	base64Chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/="
	letterChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
)

// maxNestDepth bounds recursive sanitization of nested documents inside strings.
// When depth reaches this limit, a structured-looking value is replaced whole.
const maxNestDepth = 8

// maxXMLAttrs bounds the attributes of one element, not counting namespace
// declarations. An element with more is refused whole, so renaming repeated
// attribute names stays cheap.
const maxXMLAttrs = 1000

// crossGapWorkBudget bounds the work crossesGap may do. It counts steps
// (each gap examined, each own span examined, each finding examined), not
// time. A document that needs more is treated as a leak, fail closed.
var crossGapWorkBudget = 20_000_000

// countXMLAttrs counts the attributes of an element that are not namespace
// declarations, which are dropped from the output.
func countXMLAttrs(attrs []xml.Attr) int {
	n := 0
	for _, a := range attrs {
		if a.Name.Space == "xmlns" || (a.Name.Space == "" && a.Name.Local == "xmlns") {
			continue
		}
		n++
	}
	return n
}

// sanitizer carries the counts and the key numbering of one sanitizing run. The
// deadline and the step count let the token and attribute loops stop a run that
// has gone past its time, long before the outer timer in Sanitize fires.
type sanitizer struct {
	report   Redactions
	keySeq   int
	depth    int
	deadline time.Time
	steps    int
	stopped  bool
	// renames counts the iterations of the attribute rename loop, so a test can
	// check that renaming stays linear in the attributes.
	renames int
	// clock reads the time that tick compares with the deadline. Nil means the
	// wall clock. A test sets it to control when a run is past its time.
	clock func() time.Time
	// noEncoding marks a probe run, which checks structure and text only and never
	// checks encodings again. That keeps the encoding check from recursing.
	noEncoding bool
}

// tick counts one step of a run and reports whether the run may go on. The clock
// is read on the first step and on every 64th, so the check stays cheap. Once
// the deadline has passed, every later call reports false. A zero deadline is
// never reached.
func (s *sanitizer) tick() bool {
	s.steps++
	if s.stopped {
		return false
	}
	if (s.steps == 1 || s.steps%64 == 0) && !s.deadline.IsZero() && s.now().After(s.deadline) {
		s.stopped = true
	}
	return !s.stopped
}

// now returns the time tick compares with the deadline: the clock field when a
// test set one, and the wall clock otherwise.
func (s *sanitizer) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// leaks reports whether a string still holds a credential or personal shape. It
// is read-only, and a value that already reads as a placeholder is not a leak,
// so sanitized output is not flagged when it is checked again. A credential
// name whose value does not start with the placeholder is a leak, and so is a
// URL with userinfo or a sensitive parameter, and a value-rule match that is
// not its own replacement.
func leaks(s string) bool {
	probe := &sanitizer{}
	if urlPattern.ReplaceAllStringFunc(s, probe.urlText) != s {
		return true
	}
	for _, rule := range valueRules {
		for _, m := range rule.re.FindAllString(s, -1) {
			if skipMatch(rule, m) {
				continue
			}
			if m != rule.replacement {
				return true
			}
		}
	}
	spans, _ := credentialValues(s)
	for _, span := range spans {
		value := s[span[0]:span[1]]
		skipped := skipValueLead(value)
		// A value that runs to the end of its line in markup, such as REDACTED</note>
		// left by the sanitizer itself, is the placeholder followed by closing tags.
		if placeholderTail.MatchString(skipped) {
			continue
		}
		first := firstToken(skipped)
		if first != "" && first != secretPlaceholder {
			return true
		}
		// The placeholder followed by more words on the same value, such as
		// REDACTED hunter2, is not ours: the sanitizer replaces a value to the end
		// of its line, so it never leaves words after the placeholder.
		if first == secretPlaceholder {
			if rest := skipped[len(first):]; rest != "" && isSpaceByte(rest[0]) && strings.TrimSpace(rest) != "" {
				return true
			}
		}
	}
	// A named element whose text is a credential or a personal value is a leak,
	// the same as elementValues would replace it.
	return len(secretElementSpans(s)) > 0
}

// firstToken returns the part of a value before the first quote, separator or
// space, which is the part a credential replacement covers.
func firstToken(value string) string {
	if i := strings.IndexAny(value, "\"', ;&}]\t"); i >= 0 {
		return value[:i]
	}
	return value
}

// placeholderTail matches the placeholder followed only by closing tags and
// spaces. A credential value runs to the end of its line, so a placeholder that
// sits before closing markup on the same line reads as this, and is not a leak.
var placeholderTail = regexp.MustCompile("^" + regexp.QuoteMeta(secretPlaceholder) + `(?:\s*</[A-Za-z_][A-Za-z0-9_.:-]*\s*>)*\s*$`)

// sseFieldPrefixes are the server-sent event field names that can open a value
// on the line after its credential name, such as "password:" followed by a
// "data:" line. Only one of them is skipped in a value.
var sseFieldPrefixes = []string{"data:", "event:", "id:", "retry:"}

// skipValueLead returns a credential value without its leading run of things
// that are not the value itself: the two-character escapes \n, \r and \t,
// whitespace, and one server-sent event field prefix. The first token of what is
// left is the value, so "password:" followed by "data: SECRET" reads as SECRET
// and a raw secret after the run is still a leak.
func skipValueLead(value string) string {
	prefixed := false
	for {
		switch {
		case len(value) >= 2 && value[0] == '\\' && strings.IndexByte("ntr", value[1]) >= 0:
			value = value[2:]
		case value != "" && isSpaceByte(value[0]):
			value = value[1:]
		case !prefixed && sseFieldPrefixLen(value) > 0:
			value = value[sseFieldPrefixLen(value):]
			prefixed = true
		default:
			return value
		}
	}
}

// sseFieldPrefixLen returns the length of the server-sent event field prefix that
// value starts with, or 0 when it starts with none.
func sseFieldPrefixLen(value string) int {
	for _, prefix := range sseFieldPrefixes {
		if strings.HasPrefix(value, prefix) {
			return len(prefix)
		}
	}
	return 0
}

// Sanitize returns the response body with credentials and personal data
// removed, and counts what it replaced. JSON keeps its structure, and a string
// inside JSON that is itself JSON is sanitized as JSON. Plain text, XML, form
// bodies, server-sent events and newline-delimited JSON are kept line by line or
// node by node. A type that is none of these returns nothing, and so does a body
// that cannot be parsed as its type, because there is no safe way to keep it.
//
// The field name is checked before the value, so a credential is removed even
// when the value would not match any pattern. The patterns then run over every
// remaining string, whatever its field name.
func Sanitize(contentType string, body []byte) ([]byte, Redactions) {
	return sanitizeBounded(contentType, body, sanitizeTimeout, time.Now)
}

// sanitizeBounded is Sanitize with the limit and the clock as arguments, so a
// test can force either order of a worker that has finished and a limit that has
// passed. A result is kept only when the run ended before its deadline: when the
// worker and the timer are both ready, which one select takes is a coin flip,
// and the limit must not depend on it.
func sanitizeBounded(contentType string, body []byte, limit time.Duration, now func() time.Time) ([]byte, Redactions) {
	type result struct {
		out    []byte
		report Redactions
	}
	// The deadline is read here, not in the worker, so the worker never reads
	// sanitizeTimeout, which a test may change while a run is still going.
	deadline := now().Add(limit)
	done := make(chan result, 1)
	go func() {
		out, report := sanitizeWith(&sanitizer{deadline: deadline}, contentType, body)
		done <- result{out, report}
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case r := <-done:
		if now().After(deadline) {
			return nil, Redactions{}
		}
		return r.out, r.report
	case <-timer.C:
		// Fail closed: a body that cannot be sanitized in time is dropped whole.
		// The worker finishes on its own; its result is discarded.
		return nil, Redactions{}
	}
}

// sanitizeTimeout bounds one Sanitize call. A body that takes longer is dropped,
// so a crafted body cannot hold the recorder. It is a variable so a test can
// shorten it.
var sanitizeTimeout = 2 * time.Second * sanitizeSlowdown

// sanitizeWith is the work of Sanitize, without the time limit. The caller sets
// the deadline of s, which the token and attribute loops check.
func sanitizeWith(s *sanitizer, contentType string, body []byte) ([]byte, Redactions) {
	var out []byte
	ok := false
	switch kindOf(contentType, body) {
	case kindJSON:
		out, ok = s.jsonDocument(body)
	case kindText:
		out, ok = []byte(s.nested(string(body))), true
	case kindXML:
		if !s.noEncoding && xmlRawSplitHit(body, s.encodedHit) {
			out, ok = nil, false
			break
		}
		out, ok = s.xmlDocument(body)
		// A document whose text, split over several elements, still reads as a
		// credential is dropped whole, the same as an unreadable body.
		if ok && xmlSplitLeaks(string(out), !s.noEncoding) {
			out, ok = nil, false
		}
	case kindForm:
		out, ok = s.formBody(body)
	case kindSSE:
		out, ok = s.sseBody(body)
	case kindNDJSON:
		out, ok = s.ndjsonBody(body)
	}
	if !ok {
		return nil, s.report
	}
	return out, s.report
}

// bodyKind says how a response body is kept.
type bodyKind int

const (
	kindUnknown bodyKind = iota
	kindJSON
	kindText
	kindXML
	kindForm
	kindSSE
	kindNDJSON
)

// kindOf reads a response's content type. A text/plain body that is valid JSON
// is kept as JSON, because a provider that labels its JSON as plain text is
// still returning JSON. Anything not listed here is unknown, and is dropped.
func kindOf(contentType string, body []byte) bodyKind {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return kindUnknown
	}
	switch {
	case mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"):
		return kindJSON
	case mediaType == "text/plain":
		if json.Valid(body) {
			return kindJSON
		}
		return kindText
	case mediaType == "application/xml" || mediaType == "text/xml" || strings.HasSuffix(mediaType, "+xml"):
		return kindXML
	case mediaType == "application/x-www-form-urlencoded":
		return kindForm
	case mediaType == "text/event-stream":
		return kindSSE
	case mediaType == "application/x-ndjson", mediaType == "application/ndjson",
		mediaType == "application/jsonl", mediaType == "application/x-jsonlines":
		return kindNDJSON
	}
	return kindUnknown
}

// xmlCharData returns the character data of a well-formed document twice: the
// tokens joined with nothing between them, and joined with one space. A secret
// split over several elements, such as password: <b>value</b>, reads as one
// string in either form. It reports false when the document does not parse.
func xmlCharData(doc string) (joined, spaced string, ok bool) {
	dec := xml.NewDecoder(strings.NewReader(doc))
	var parts []string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", "", false
		}
		if cd, isCharData := tok.(xml.CharData); isCharData {
			parts = append(parts, string(cd))
		}
	}
	return strings.Join(parts, ""), strings.Join(parts, " "), true
}

// attrGapSkipsRule reports whether detector 1 (valueRules) should skip an
// attribute-adjacent gap for this rule. It returns true only for the generic
// shapes that unrelated attribute values join into: rule.mixed, the phone
// replacement, or the 32+ hex rule. Prefix-anchored token rules (sk_, AKIA,
// ghp_, JWT, bearer, private key...) and the email rule are NOT skipped, so
// they are still checked across attribute gaps.
func attrGapSkipsRule(rule valueRule) bool {
	if rule.mixed {
		return true
	}
	if rule.replacement == placeholderPhone {
		return true
	}
	if strings.HasPrefix(rule.re.String(), `\b[0-9a-fA-F]{32,}`) {
		return true
	}
	return false
}

// crossesGap reports whether any finding in text spans one of the run boundaries.
// A finding [a,b) spans gap [lo,hi) when:
//   - for value shapes: a < lo && b > hi
//   - for credential name+separator spans: a < lo && b >= hi (b = valueStart)
//   - for secret-named elements: open < lo && closeEnd > hi (open/closeEnd include tags)
//
// For detector 1 (valueRules), an email that ONE run holds is cleaned in place
// and must disappear from the check. To do that, ownSpans collects only
// email-rule findings (matches of rules whose replacement == placeholderEmail)
// from each single run. After shifting to joined-text coordinates, the own spans
// are MASKED: every byte inside every own span is set to 0 (byte 0 is in no token
// class). The email rule then runs over the MASKED text with NO overlap exemption:
// any crossing email finding in the masked text fails (still subject to
// skipGap/attrGapSkipsRule and the gap search).
//
// EVERY OTHER value rule (prefix-anchored token rules, bearer, basic, private key,
// jwt, hex, mixed, phone) reads the UNMASKED `text` and has NO exemption: any
// crossing finding fails (keep skipGap/attrGapSkipsRule behavior for attribute
// gaps and the gap search/spend exactly as now). This means a token that starts
// inside an email (its tld or local part) and continues into the next run is found;
// an ordinary document where digits of an email and neighbouring words join into a
// 32+ character token is replaced whole, which is safe.
//
// Detector 2 (urlPattern) gets NO own-span exemption and NO attribute-gap skip:
// a credential URL finding crossing any gap, including gaps next to attribute
// runs, fails the value (a URL without credentials is not a finding, so ordinary
// attribute URLs are unaffected).
// Detector 3 (credential name+separator) stays as it was: any span that crosses
// a boundary fails.
// Detector 4 (secret-named and personal-named elements): the tags of an element
// whose text is a credential, written as escaped tags in sibling runs, join into
// <name>text</name> in the joined text; the span from its opening tag to its
// closing tag fails when it crosses a gap (rows AX1, AX2).
func crossesGap(text string, runs []string, attr []bool, sep string, tick func() bool) bool {
	// Build gaps and run start offsets from runs and separator.
	// runOffsets[i] = start offset of runs[i] in the joined text.
	// gaps[i] = [end of runs[i], end of runs[i] + len(sep)] for i < len(runs)-1.
	var gaps [][2]int
	var runOffsets []int
	offset := 0
	for i := 0; i < len(runs); i++ {
		runOffsets = append(runOffsets, offset)
		if i < len(runs)-1 {
			offset += len(runs[i])
			gaps = append(gaps, [2]int{offset, offset + len(sep)})
			offset += len(sep)
		} else {
			offset += len(runs[i])
		}
	}

	// Work budget: each examined gap, own span, or finding costs 1.
	work := 0
	spend := func(n int) bool {
		work += n
		// The deadline of the run stops this work too, not only the budget, so
		// a worker whose caller has given up does not go on to the budget.
		if tick != nil && !tick() {
			return false
		}
		return work <= crossGapWorkBudget
	}

	// Helper: compute "own" spans for detector 1 (valueRules) on a single run.
	// Returns spans [start, end) in the run's local coordinates.
	// Only email-rule findings (replacement == placeholderEmail) are collected,
	// so only the email rule gets the in-place exemption.
	ownSpans := func(run string) [][2]int {
		var spans [][2]int
		for _, rule := range valueRules {
			if rule.replacement != placeholderEmail {
				continue
			}
			for _, m := range rule.re.FindAllStringIndex(run, -1) {
				if skipMatch(rule, run[m[0]:m[1]]) {
					continue
				}
				if run[m[0]:m[1]] == rule.replacement {
					continue
				}
				spans = append(spans, [2]int{m[0], m[1]})
			}
		}
		return spans
	}

	// Collect all own spans shifted to joined-text coordinates.
	var own [][2]int
	for i, run := range runs {
		for _, sp := range ownSpans(run) {
			own = append(own, [2]int{sp[0] + runOffsets[i], sp[1] + runOffsets[i]})
		}
	}

	// Count the own spans once for the work budget.
	if !spend(len(own)) {
		return true // budget exhausted = leak
	}

	// Mask the own email spans in the text: set every byte inside every own span to 0.
	// Byte 0 is in no token class, so value-rule matches cannot cross a masked span.
	masked := []byte(text)
	for _, sp := range own {
		for i := sp[0]; i < sp[1] && i < len(masked); i++ {
			masked[i] = 0
		}
	}
	maskedText := string(masked)

	// Helper: should this gap be skipped for detector 1?
	// Gap i sits between runs[i] and runs[i+1]; skip when attr[i] || attr[i+1].
	skipGap := func(i int) bool {
		if i < 0 || i >= len(attr) {
			return false
		}
		return attr[i] || attr[i+1]
	}

	// Detector 1a: EMAIL rule runs on MASKED text.
	// Only the email rule (replacement == placeholderEmail) uses the masked text.
	for _, rule := range valueRules {
		if rule.replacement != placeholderEmail {
			continue
		}
		for _, m := range rule.re.FindAllStringIndex(maskedText, -1) {
			if skipMatch(rule, maskedText[m[0]:m[1]]) {
				continue
			}
			if maskedText[m[0]:m[1]] == rule.replacement {
				continue
			}
			// Finding [m[0], m[1]) spans a gap when a < lo && b > hi.
			// gaps is sorted and non-overlapping. Find first gap with lo > a.
			a, b := m[0], m[1]
			gi := sort.Search(len(gaps), func(i int) bool { return gaps[i][0] > a })
			for ; gi < len(gaps) && gaps[gi][1] < b; gi++ {
				if !spend(1) {
					return true // budget exhausted = leak
				}
				// Skip gaps adjacent to attribute runs only for generic shapes
				// that unrelated attribute values join into.
				if skipGap(gi) && attrGapSkipsRule(rule) {
					continue
				}
				return true
			}
		}
	}

	// Detector 1b: ALL OTHER value rules run on UNMASKED text.
	// NO overlap exemption: any crossing finding fails.
	for _, rule := range valueRules {
		if rule.replacement == placeholderEmail {
			continue // already handled on masked text
		}
		for _, m := range rule.re.FindAllStringIndex(text, -1) {
			if skipMatch(rule, text[m[0]:m[1]]) {
				continue
			}
			if text[m[0]:m[1]] == rule.replacement {
				continue
			}
			// Finding [m[0], m[1]) spans a gap when a < lo && b > hi.
			// gaps is sorted and non-overlapping. Find first gap with lo > a.
			a, b := m[0], m[1]
			gi := sort.Search(len(gaps), func(i int) bool { return gaps[i][0] > a })
			for ; gi < len(gaps) && gaps[gi][1] < b; gi++ {
				if !spend(1) {
					return true // budget exhausted = leak
				}
				// Skip gaps adjacent to attribute runs only for generic shapes
				// that unrelated attribute values join into.
				if skipGap(gi) && attrGapSkipsRule(rule) {
					continue
				}
				return true
			}
		}
	}

	// Detector 2: urlPattern matches in joined text
	probe := &sanitizer{}
	for _, m := range urlPattern.FindAllStringIndex(text, -1) {
		if probe.urlText(text[m[0]:m[1]]) != text[m[0]:m[1]] {
			a, b := m[0], m[1]
			// Finding spans a gap when a < lo && b > hi.
			gi := sort.Search(len(gaps), func(i int) bool { return gaps[i][0] > a })
			if gi < len(gaps) && gaps[gi][1] < b {
				if !spend(1) {
					return true // budget exhausted = leak
				}
				// NO skipGap for detector 2: a credential URL crossing any gap fails.
				// A URL without credentials is not a finding, so ordinary attribute URLs
				// are unaffected.
				return true
			}
		}
	}

	// Detector 3: credential scan (keyValueMatch) - unchanged logic.
	// Any credential name+separator span that crosses a boundary fails.
	for ns, ne, vs, _, ok := keyValueMatch(text, 0); ok; ns, ne, vs, _, ok = keyValueMatch(text, vs) {
		if isSecretName(normalizeName(text[ns:ne])) {
			// span is [ns, vs) for credential name+separator
			// spans a gap when ns < lo && vs >= hi.
			gi := sort.Search(len(gaps), func(i int) bool { return gaps[i][0] > ns })
			if !spend(1) {
				return true // budget exhausted = leak
			}
			if gi < len(gaps) && gaps[gi][1] <= vs {
				// Found a gap that this credential span crosses.
				return true
			}
		}
		// Do NOT cap or consume matches; a name inside an earlier value is still examined.
	}

	// Detector 4: secret-named elements (secretElementSpans).
	// A secret-named element written as escaped tags in sibling runs (rows AX1, AX2).
	for _, sp := range secretElementSpans(text) {
		// Extend the span to include the opening and closing tags.
		open := strings.LastIndexByte(text[:sp.start], '<')
		if open < 0 {
			open = sp.start
		}
		closeIdx := strings.IndexByte(text[sp.end:], '>')
		closeEnd := sp.end
		if closeIdx >= 0 {
			closeEnd = sp.end + closeIdx + 1
		}
		// Element crosses a gap when open < gap.lo && closeEnd > gap.hi.
		gi := sort.Search(len(gaps), func(i int) bool { return gaps[i][0] > open })
		for ; gi < len(gaps) && gaps[gi][1] < closeEnd; gi++ {
			if !spend(1) {
				return true // budget exhausted = leak
			}
			// A crossing element fails.
			return true
		}
	}

	// Detector 5: credential opening tags that span across sibling runs.
	// Catches escaped credential tags across siblings when the value contains < or >,
	// when the closing tag is missing, and when the opening tag has a quoted attribute with >.
	// A credential tag followed by sibling text always fails (fail closed).
	for _, tagInfo := range credentialOpenTagEnds(text) {
		if !spend(1) {
			return true // budget exhausted = leak
		}
		s := tagInfo[0] // start of '<'
		e := tagInfo[1] // end of opening tag (just after '>')
		nameLen := tagInfo[2]
		name := text[s+1 : s+1+nameLen]

		// Look for the closing tag case-insensitively without shifting offsets.
		closeTag := "</" + name + ">"
		c, scanned := indexFoldASCII(text, closeTag, e)
		if !spend(1 + scanned/32) {
			return true // budget exhausted = leak
		}

		// Check if the whole element [s, c+len(closeTag)) sits in one run (no gap inside)
		handledInPlace := false
		if c >= 0 {
			closeEnd := c + len(closeTag)
			// Find first gap with lo > s
			gi := sort.Search(len(gaps), func(i int) bool { return gaps[i][0] > s })
			// Check if any gap lies inside [s, closeEnd)
			noGapInside := true
			for ; gi < len(gaps) && gaps[gi][1] < closeEnd; gi++ {
				// gap [lo, hi) is inside [s, closeEnd) if s < lo && hi < closeEnd
				// Actually the condition is: gap.lo > s && gap.hi < closeEnd
				if gaps[gi][0] > s && gaps[gi][1] < closeEnd {
					noGapInside = false
					break
				}
			}
			if noGapInside {
				handledInPlace = true
			}
		}

		if handledInPlace {
			continue // whole element in one run, skip
		}

		// Check if a gap lies inside the opening tag itself (s < lo && hi < e)
		gi := sort.Search(len(gaps), func(i int) bool { return gaps[i][0] > s })
		if gi < len(gaps) && gaps[gi][1] < e {
			if !spend(1) {
				return true
			}
			return true // fail closed: gap inside opening tag
		}

		// Check if some gap has lo >= e (text of another run follows the opening tag)
		gi = sort.Search(len(gaps), func(i int) bool { return gaps[i][0] >= e })
		if gi < len(gaps) {
			if !spend(1) {
				return true
			}
			return true // fail closed: credential opening tag followed by sibling run
		}

		// No gap follows the tag at all - skip
	}

	return false
}

// crossBoundaryLeak reports whether the original pre-redaction character data
// runs, when joined or spaced, read as a credential or personal value that
// crosses a run boundary. A leak held by one run is cleaned in place; only a
// finding that crosses a run boundary fails the whole value (rows AA, W, X, Y,
// AT). Detector 3 of crossesGap covers a run that ends in a credential name
// before another run, including a name inside an earlier value.
// attr marks whether each run is an attribute value. For detector 1
// (valueRules), an attribute-adjacent gap is skipped only for generic shapes
// that unrelated attribute values join into: mixed rules, the phone replacement,
// and the 32+ hex rule (see attrGapSkipsRule). Prefix-anchored token rules and
// the email rule are still checked across attribute gaps. Detector 2 (URL) has
// NO attribute-gap skip: a credential URL crossing any gap fails.
// When attr marks at least one attribute run, the character-data runs are also
// checked alone, because an attribute value between two text runs must not hide
// a split between the text runs (row AY1). The scan twin gets it for free.
// tick is called before each check; nil means unlimited. A false tick returns
// true = fail closed.
func crossBoundaryLeak(runs []string, attr []bool, tick func() bool) bool {
	if len(runs) < 2 {
		return false
	}
	// When there are attribute runs, also check the text-only runs alone.
	// This prevents attribute values between two text runs from hiding a
	// text-only split that would leak.
	hasAttr := false
	for _, a := range attr {
		if a {
			hasAttr = true
			break
		}
	}
	if hasAttr {
		var textOnly []string
		for i, run := range runs {
			if !attr[i] {
				textOnly = append(textOnly, run)
			}
		}
		if len(textOnly) >= 2 {
			if crossBoundaryLeak(textOnly, nil, tick) {
				return true
			}
		}
	}
	// Check joined and spaced for findings that cross boundaries.
	for _, sep := range []string{"", " "} {
		if tick != nil && !tick() {
			return true
		}
		text := strings.Join(runs, sep)
		if crossesGap(text, runs, attr, sep, tick) {
			return true
		}
	}
	return false
}

// xmlSplitLeaks reports whether an XML document, as written, still holds a
// credential or personal shape: in its raw text, or in its character data joined
// and spaced. A document whose character data cannot be read is reported, because
// its content cannot be checked. Placeholders are clean, as leaks() reads them.
func xmlSplitLeaks(doc string, enc bool) bool {
	if leaks(doc) {
		return true
	}
	joined, spaced, ok := xmlCharData(doc)
	if !ok {
		return true
	}
	// The sanitizer's own placeholders are removed first. Otherwise a placeholder
	// that sits against other text, such as Test followed by user@example.test,
	// would read as one new value that no part of the document holds.
	placeholders := strings.NewReplacer(secretPlaceholder, "", placeholderEmail, "", placeholderPhone, "")
	hidden := func(string) bool { return false }
	if enc {
		hidden = hiddenByEncoding
	}
	for _, t := range []string{joined, spaced} {
		t = placeholders.Replace(t)
		if leaks(t) || hidden(t) {
			return true
		}
	}
	return false
}

// xmlRawSplitHit reports whether the character data of an XML body, read joined
// and spaced, is hidden by an encoding, such as a percent escape or a format
// character inside a name split over elements. hidden is the encoding check to
// use. Such a body is dropped before it is sanitized. Plain splits are not dropped
// here: the sanitizer joins them and replaces them in place.
func xmlRawSplitHit(body []byte, hidden func(string) bool) bool {
	joined, spaced, ok := xmlCharData(string(body))
	if !ok {
		return false
	}
	return hidden(joined) || hidden(spaced)
}

// jsonDocument sanitizes a JSON document and returns it compact. It reports
// false when the bytes are not one JSON value.
func (s *sanitizer) jsonDocument(body []byte) ([]byte, bool) {
	if !json.Valid(body) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	clean, err := marshalCompact(s.value(v))
	if err != nil {
		return nil, false
	}
	return clean, true
}

// value walks a decoded JSON value and sanitizes every string in it.
func (s *sanitizer) value(v any) any {
	switch value := v.(type) {
	case map[string]any:
		return s.object(value)
	case []any:
		for i := range value {
			value[i] = s.value(value[i])
		}
		return value
	case string:
		return s.str(value)
	}
	return v
}

// str sanitizes a JSON string. A string that holds a JSON object or array is
// sanitized as that structure, so a credential inside a JSON document carried
// as a string is removed as a field, not only as text. It also handles XML
// nested in a JSON string.
func (s *sanitizer) str(v string) any {
	return s.nested(v)
}

// object sanitizes the members of a JSON object. A member name that holds a
// credential or personal shape is renamed REDACTED_KEY_n, and a name that
// collides with another is given a numeric suffix.
func (s *sanitizer) object(m map[string]any) map[string]any {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make(map[string]any, len(m))
	keys := make(map[string]string, len(m))
	for _, name := range names {
		key := s.memberName(name, out)
		keys[name] = key
		out[key] = s.field(name, m[name])
	}
	s.applySiblings(m, keys, out)
	return out
}

// siblingNameKeys are member names that hold the name of a credential or a
// personal field in a sibling member, such as {"name":"PASSWORD","value":"x"}.
var siblingNameKeys = map[string]bool{
	"name": true, "key": true, "header": true, "field": true, "variable": true,
	"param": true, "parameter": true, "property": true, "setting": true,
}

// siblingValueKeys are member names that hold the value a name member names.
var siblingValueKeys = map[string]bool{
	"value": true, "val": true, "content": true, "data": true, "text": true, "string": true,
}

// siblingRule reads the name members of one JSON object. A name member whose
// string value is a credential name makes the value members take the credential
// placeholder, whatever their type. A name member whose string value is a
// personal field name makes the string value members take that field's
// replacement. A credential name wins over a personal one. The bool reports
// whether the replacement is for a credential, and ok is false when no name
// member names either kind of field.
func siblingRule(m map[string]any) (replacement string, secret, ok bool) {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !siblingNameKeys[normalizeName(name)] {
			continue
		}
		value, isString := m[name].(string)
		if !isString {
			continue
		}
		named := normalizeName(value)
		if isSecretName(named) {
			return secretPlaceholder, true, true
		}
		if personal, isPersonal := personalReplacement(named); isPersonal && !ok {
			replacement, ok = personal, true
		}
	}
	return replacement, false, ok
}

// applySiblings replaces the value members that a sibling name member names, as
// siblingRule reads them. keys maps each original member name to the name it
// keeps in out. A value already holding the replacement is left alone, and every
// replacement is counted.
func (s *sanitizer) applySiblings(m map[string]any, keys map[string]string, out map[string]any) {
	replacement, secret, ok := siblingRule(m)
	if !ok {
		return
	}
	for name, key := range keys {
		if !siblingValueKeys[normalizeName(name)] {
			continue
		}
		if _, isString := m[name].(string); !secret && !isString {
			continue
		}
		if current, _ := out[key].(string); current == replacement {
			continue
		}
		out[key] = replacement
		if secret {
			s.report.Secrets++
		} else {
			s.report.Personal++
		}
	}
}

// siblingMismatch reports whether a value member that a sibling name member names
// is not what applySiblings leaves. A credential value must be the placeholder,
// whatever its type. A personal value that is a string must be the replacement,
// and any other type is left as it is.
func siblingMismatch(child any, replacement string, secret bool) bool {
	current, isString := child.(string)
	if secret {
		return current != secretPlaceholder
	}
	return isString && current != replacement
}

// memberName returns the name a member keeps in the output, given the names
// already taken in out.
func (s *sanitizer) memberName(name string, out map[string]any) string {
	key := name
	if leaks(name) {
		s.keySeq++
		s.report.Patterns++
		key = fmt.Sprintf("REDACTED_KEY_%d", s.keySeq)
	}
	base := key
	for n := 2; ; n++ {
		if _, taken := out[key]; !taken {
			return key
		}
		key = fmt.Sprintf("%s_%d", base, n)
	}
}

// field decides what a single object member becomes. The name is checked
// first, so a credential or a personal field is replaced whatever its value
// looks like.
func (s *sanitizer) field(name string, v any) any {
	if v == nil {
		return nil
	}
	key := normalizeName(name)
	if isSecretName(key) && !isUsageCount(key, v) {
		s.report.Secrets++
		switch v.(type) {
		case json.Number, bool:
			return nil
		default:
			return secretPlaceholder
		}
	}
	if replacement, ok := personalReplacement(key); ok {
		if out, done := s.personal(v, replacement); done {
			return out
		}
	}
	return s.value(v)
}

// personal replaces a personal value with its placeholder. A string becomes the
// placeholder, a number is removed, and each string in an array is replaced.
// The bool is false when the value is none of these, and then the caller keeps
// walking it.
func (s *sanitizer) personal(v any, replacement string) (any, bool) {
	switch value := v.(type) {
	case string:
		s.report.Personal++
		return replacement, true
	case json.Number:
		s.report.Personal++
		return nil, true
	case []any:
		for i := range value {
			if out, done := s.personal(value[i], replacement); done {
				value[i] = out
			} else {
				value[i] = s.value(value[i])
			}
		}
		return value, true
	case map[string]any:
		// Every value under a personal name is personal, however its inner keys
		// are named, so an address object is replaced leaf by leaf. Member names
		// are also sanitized, so an object keyed by an email or phone does not
		// keep the raw value as a key.
		names := make([]string, 0, len(value))
		for name := range value {
			names = append(names, name)
		}
		sort.Strings(names)
		out := make(map[string]any, len(value))
		for _, name := range names {
			key := s.memberName(name, out)
			if outChild, done := s.personal(value[name], replacement); done {
				out[key] = outChild
			} else {
				out[key] = s.value(value[name])
			}
		}
		return out, true
	}
	return nil, false
}

// personalSuffixes replace a personal field whose normalized name ends in the
// suffix, so mobile_phone, home_telephone and client_ip are caught as phone and
// address fields are. Matching is by suffix and not by fragment, so a name such
// as zip or ship is not taken for an address.
var personalSuffixes = []struct{ suffix, replacement string }{
	{"email", placeholderEmail}, {"emails", placeholderEmail},
	{"phone", placeholderPhone}, {"phones", placeholderPhone}, {"mobile", placeholderPhone},
	{"cell", placeholderPhone},
	{"firstname", "Test"}, {"givenname", "Test"},
	{"lastname", "User"}, {"familyname", "User"}, {"surname", "User"},
	{"fullname", "Test User"}, {"displayname", "Test User"},
	{"address", "1 Example Street"}, {"street", "1 Example Street"},
	{"ipaddress", "192.0.2.1"}, {"clientip", "192.0.2.1"}, {"remoteip", "192.0.2.1"},
	{"userip", "192.0.2.1"}, {"sourceip", "192.0.2.1"},
	{"birthday", secretPlaceholder}, {"birthdate", secretPlaceholder},
}

// personalReplacement returns the placeholder for a personal field name, and
// false when the name is not personal.
func personalReplacement(key string) (string, bool) {
	if replacement, ok := personalNames[key]; ok {
		return replacement, true
	}
	// The longest matching suffix wins, so ip_address takes the IP placeholder
	// rather than the street one.
	best := -1
	replacement := ""
	for _, p := range personalSuffixes {
		if strings.HasSuffix(key, p.suffix) && len(p.suffix) > best {
			best = len(p.suffix)
			replacement = p.replacement
		}
	}
	return replacement, best >= 0
}

// isUsageCount reports whether a value under a secret-looking name is only a
// count of tokens, such as prompt_tokens in a usage block. Those are numbers a
// client reads, and a null there would be a new wrong shape rather than a
// removed secret.
func isUsageCount(key string, v any) bool {
	_, isNumber := v.(json.Number)
	return isNumber && strings.HasSuffix(key, "tokens")
}

// isSecretName reports whether a normalized name holds a credential. The name
// must not be on the innocent list, and must either end in a secret ending or
// contain a secret fragment.
func isSecretName(key string) bool {
	if innocentKeyNames[key] {
		return false
	}
	for _, ending := range secretEndings {
		if strings.HasSuffix(key, ending) {
			return true
		}
	}
	for _, fragment := range secretFragments {
		if strings.Contains(key, fragment) {
			return true
		}
	}
	return false
}

// normalizeName folds a field name, lowercases it and drops the separators, so
// that access_token, access-token, accessToken and access.token all read as one
// name. The fold removes format characters and maps fullwidth letters to ASCII
// (foldEncoding), so a name with a zero width space or fullwidth letters reads
// as the plain name it spells.
func normalizeName(name string) string {
	lower := strings.ToLower(foldEncoding(name))
	return strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(lower)
}

// text removes credentials and personal data from free text. URLs run first,
// so that a URL's userinfo and sensitive parameters are handled as URL parts.
// The name and value rule runs next, and the shape rules then catch anything
// else in the text.
func (s *sanitizer) text(in string) string {
	out := urlPattern.ReplaceAllStringFunc(in, s.urlText)
	out = s.keyValues(out)
	out = s.elementValues(out)
	for _, rule := range valueRules {
		out = rule.re.ReplaceAllStringFunc(out, func(match string) string {
			if skipMatch(rule, match) {
				return match
			}
			s.report.Patterns++
			return rule.replacement
		})
	}
	return out
}

// bracesAllPlaceholders reports whether every brace in s starts a placeholder
// the pack emits or reads (bracePlaceholder). A string with no brace is true. A
// brace that starts anything else, such as {password:x}, {unknown} or a lone {,
// makes it false.
func bracesAllPlaceholders(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '{' && !bracePlaceholder.MatchString(s[i:]) {
			return false
		}
	}
	return true
}

// structuredMarkers reports whether a value that failed to parse holds a marker
// of a document rather than text: a JSON-style member, a brace that is not a
// placeholder, or a tag opening.
func structuredMarkers(trimmed string) bool {
	return jsonMemberPattern.MatchString(trimmed) || !bracesAllPlaceholders(trimmed) || tagOpening.MatchString(trimmed)
}

// looksStructuredAfterFailedParse reports whether a trimmed value that failed to
// parse as JSON or XML should be replaced whole or fall through to text
// sanitization. A value starting with { or [, or with a double quote, is replaced
// whole when structuredMarkers holds. Brace placeholder text like {request.email}
// and {num:18} comes back verbatim, and so does a string like [note] see page 3.
// A value starting with < is replaced whole when it holds a tag-shaped string
// (xmlTagPattern) or a tag opening, so a string like <3 you stays unchanged. The
// check switches on the first byte of the trimmed value.
func looksStructuredAfterFailedParse(trimmed string) bool {
	if len(trimmed) == 0 {
		return false
	}
	switch trimmed[0] {
	case '{', '[', '"':
		return structuredMarkers(trimmed)
	case '<':
		return xmlTagPattern.MatchString(trimmed) || tagOpening.MatchString(trimmed)
	}
	return false
}

// embeddedMarker stands in for an embedded document while the text before it is
// checked. It is a plain word, so a credential name that takes it as its value
// removes it along with the document.
const embeddedMarker = "EMBEDDEDDOC"

// embeddedOpener matches the start of a JSON object or array inside a string:
// an opening brace or bracket followed by a quote, a brace, a bracket or, for an
// object, a closing brace.
var embeddedOpener = regexp.MustCompile(`\{\s*["{\[}]|\[\s*["{\[]`)

// embeddedStart returns the smallest index in v of a tag opening or of a
// JSON-looking opener, or -1 when v has neither.
func embeddedStart(v string) int {
	start := -1
	if loc := tagOpening.FindStringIndex(v); loc != nil {
		start = loc[0]
	}
	if loc := embeddedOpener.FindStringIndex(v); loc != nil && (start < 0 || loc[0] < start) {
		start = loc[0]
	}
	return start
}

// percentEscape matches one percent-encoded byte.
var percentEscape = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

// lenientPercent decodes nothing itself. It writes every percent sign that does
// not start a valid escape as %25, so url.PathUnescape never fails on a stray
// sign. Without it, one bad sign after a real escape would hide the rest.
func lenientPercent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && (i+2 < len(s) && isHexByte(s[i+1]) && isHexByte(s[i+2])) {
			b.WriteByte('%')
			continue
		}
		if s[i] == '%' {
			b.WriteString("%25")
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// isHexByte reports whether c is a hexadecimal digit.
func isHexByte(c byte) bool {
	return strings.IndexByte(hexChars, c) >= 0
}

// percentDecoded returns s with its percent escapes decoded, or s itself when it
// holds none. A stray percent sign is kept as it is.
func percentDecoded(s string) string {
	if !percentEscape.MatchString(s) {
		return s
	}
	d, err := url.PathUnescape(lenientPercent(s))
	if err != nil {
		// lenientPercent leaves no sign that PathUnescape rejects, so this is not
		// reached. If it were, the value is kept and probed as it is.
		return s
	}
	return d
}

// foldEncoding returns s with the format characters removed (zero width space,
// zero width joiner, word joiner, byte order mark and the like) and the fullwidth
// forms U+FF01 to U+FF5E folded to their ASCII letters. Bytes that are not UTF-8
// are kept as they are, so the result is never longer than s.
func foldEncoding(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if size == 1 && r == utf8.RuneError {
			b.WriteByte(s[i])
			i++
			continue
		}
		i += size
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		b.WriteRune(r)
	}
	return b.String()
}

// encodingDecodings returns the forms a value takes once one layer of encoding
// is removed: its folded form (foldEncoding), and that folded form with its
// percent escapes and entities decoded. The second form covers a value that has
// only escapes or only entities, because folding leaves such a value as it is.
// A form equal to the value is left out. Each form returned is shorter than the
// value, so probing one always ends.
func encodingDecodings(s string) []string {
	var out []string
	add := func(d string) {
		if d != s {
			out = append(out, d)
		}
	}
	folded := foldEncoding(s)
	add(folded)
	add(html.UnescapeString(percentDecoded(folded)))
	return out
}

// hiddenByEncoding reports whether a value holds a credential or personal shape
// only once one of its encodings is removed: percent escapes such as
// password%3A%20x, HTML entities such as &#112;assword, format characters such as
// a zero width space inside a name, or fullwidth letters. Up to three layers are
// peeled, so a double-encoded value is found too. Each decoded form is probed by
// the sanitizer's own nested check, and a form that still holds a percent escape
// is decoded again before it is probed. The value itself is never changed here.
func hiddenByEncoding(in string) bool {
	hidden, _ := hiddenByEncodingCount(in, nil)
	return hidden
}

// hiddenByEncodingCount is hiddenByEncoding with its probe count, and an
// optional tick that is read before each probe. A false tick, or a value that
// needs more probes than maxEncodingProbes, or a form that still has a layer
// left at maxEncodingDepth, is held as hidden, so the check fails closed.
func hiddenByEncodingCount(in string, tick func() bool) (bool, int) {
	type form struct {
		text  string
		depth int
	}
	queue := []form{{in, 0}}
	seen := map[string]bool{in: true}
	probes := 0
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		decodings := encodingDecodings(cur.text)
		if cur.depth >= maxEncodingDepth && len(decodings) > 0 {
			return true, probes
		}
		for _, d := range decodings {
			if seen[d] {
				continue
			}
			seen[d] = true
			// Defensive bound: no input found by search reaches the probe budget, since
			// the decodings of one form mostly repeat forms already seen.
			if probes >= maxEncodingProbes || (tick != nil && !tick()) {
				return true, probes
			}
			probes++
			probe := &sanitizer{noEncoding: true}
			_ = probe.nested(d)
			// Defensive: the probe's own text pass applies the rules leaks checks, so
			// leaks(d) adds no hit the probe would miss.
			if leaks(d) || probe.report.Secrets+probe.report.Personal+probe.report.Patterns > 0 {
				return true, probes
			}
			queue = append(queue, form{d, cur.depth + 1})
		}
	}
	return false, probes
}

// maxEncodingProbes bounds the probes one encoding check makes, and
// maxEncodingDepth bounds how many layers of encoding it peels.
const (
	maxEncodingProbes = 32
	maxEncodingDepth  = 3
)

// encodedHit reports whether the encodings of v hide a credential, within the
// run's step budget. A probe run never checks encodings, so it reports false.
func (s *sanitizer) encodedHit(v string) bool {
	if s.noEncoding {
		return false
	}
	hidden, _ := hiddenByEncodingCount(v, s.tick)
	return hidden
}

// textChecked sanitizes v as text, unless its encodings hide a credential, in
// which case the whole value is replaced.
func (s *sanitizer) textChecked(v string) string {
	if s.encodedHit(v) {
		s.report.Patterns++
		return secretPlaceholder
	}
	return s.text(v)
}

// tagPattern matches one tag, for the split-text check.
var tagPattern = regexp.MustCompile(`<[^<>]*>`)

// splitLeaks reports whether text still holds a credential or personal shape
// once its tags are removed. It reads the text two ways, joined (tags removed)
// and spaced (tags replaced by a space), with the sanitizer's own placeholders
// removed first. A credential split across markup, such as pass<b>word: S</b>,
// is caught this way. hidden is the encoding check to use.
func splitLeaks(text string, hidden func(string) bool) bool {
	placeholders := strings.NewReplacer(secretPlaceholder, "", placeholderEmail, "", placeholderPhone, "")
	for _, t := range []string{tagPattern.ReplaceAllString(text, ""), tagPattern.ReplaceAllString(text, " ")} {
		t = placeholders.Replace(t)
		if leaks(t) || hidden(t) {
			return true
		}
	}
	return false
}

// namedElement matches an element with text that holds no tag: the open name,
// the inner text, and the close name. The names are compared in code, because
// RE2 has no backreferences.
var namedElement = regexp.MustCompile(`<([A-Za-z_][A-Za-z0-9_.:-]*)(?:\s[^<>]*)?>([^<>]*)</([A-Za-z_][A-Za-z0-9_.:-]*)\s*>`)

// elementSpan is the inner text of a named element that holds a credential or a
// personal value, with the text that replaces it.
type elementSpan struct {
	start, end  int
	replacement string
}

// credentialOpenTagEnd scans the text for opening tags of credential-named
// elements. It returns a slice of [3]int{start, end, nameLen} for each such
// opening tag, where start is the offset of '<', end is the offset just after
// the closing '>' of the opening tag (or len(text) if no closing '>' is
// found), and nameLen is the length of the tag name (so the name is
// text[start+1:start+1+nameLen]). Closing tags (</...) are ignored.
func credentialOpenTagEnds(text string) [][3]int {
	var results [][3]int
	i := 0
	for i < len(text) {
		// Find next '<'
		lt := strings.IndexByte(text[i:], '<')
		if lt < 0 {
			break
		}
		lt += i
		// Check if it's a closing tag or declaration
		if lt+1 < len(text) && (text[lt+1] == '/' || text[lt+1] == '?' || text[lt+1] == '!') {
			i = lt + 1
			continue
		}
		// Check if followed by letter or underscore
		if lt+1 >= len(text) {
			i = lt + 1
			continue
		}
		c := text[lt+1]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '_' {
			i = lt + 1
			continue
		}
		// Read tag name up to whitespace, '/', or '>'
		nameStart := lt + 1
		nameEnd := nameStart
		for nameEnd < len(text) {
			ch := text[nameEnd]
			if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\f' || ch == '\r' || ch == '/' || ch == '>' {
				break
			}
			nameEnd++
		}
		if nameEnd == nameStart {
			i = lt + 1
			continue
		}
		name := text[nameStart:nameEnd]
		normalized := normalizeName(name)
		// Check if it's a credential or personal element
		isCred := isSecretName(normalized)
		_, isPersonal := personalReplacement(normalized)
		if !isCred && !isPersonal {
			i = nameEnd
			continue
		}
		// Scan forward to find the closing '>' of the opening tag,
		// skipping quoted attribute values
		tagEnd := nameEnd
		inSingle := false
		inDouble := false
		for tagEnd < len(text) {
			ch := text[tagEnd]
			if ch == '\'' && !inDouble {
				inSingle = !inSingle
			} else if ch == '"' && !inSingle {
				inDouble = !inDouble
			} else if ch == '>' && !inSingle && !inDouble {
				tagEnd++ // include the '>'
				break
			}
			tagEnd++
		}
		// tagEnd is now the offset just after the '>', or len(text) if not found
		results = append(results, [3]int{lt, tagEnd, nameEnd - nameStart})
		i = tagEnd
	}
	return results
}

// secretElementSpans returns the inner text of each element whose name is a
// credential or a personal field, such as <password>x</password> or
// <Email>a@b.example.test</Email>. Blank text and text that is already the replacement are
// left out, so sanitized output is not reported again.
func secretElementSpans(in string) []elementSpan {
	var spans []elementSpan
	for _, m := range namedElement.FindAllStringSubmatchIndex(in, -1) {
		open, closing := in[m[2]:m[3]], in[m[6]:m[7]]
		if !strings.EqualFold(open, closing) {
			continue
		}
		inner := in[m[4]:m[5]]
		if strings.TrimSpace(inner) == "" {
			continue
		}
		key := normalizeName(open)
		replacement := secretPlaceholder
		if !isSecretName(key) {
			personal, ok := personalReplacement(key)
			if !ok {
				continue
			}
			replacement = personal
		}
		if inner == replacement || inner == secretPlaceholder {
			continue
		}
		spans = append(spans, elementSpan{start: m[4], end: m[5], replacement: replacement})
	}
	return spans
}

// nested sanitizes a string value that may itself hold a structured document
// (JSON or XML). It is called at every point where free text is sanitized and
// the value could carry a document: JSON string values, form values, XML
// character data, XML attribute values, and plain-text bodies.
// A byte order mark is dropped first. If the trimmed value starts with { or [, it
// is parsed as JSON; if it starts with <, it is parsed as XML; if it starts with
// a double quote, it is parsed as a JSON string and its inner text is sanitized.
// On parse success the clean document is returned. On parse failure, the value
// is replaced whole with REDACTED when structuredMarkers holds for a { [ or "
// value (a JSON-style member, a brace that is not a placeholder, or a tag
// opening), and when looksStructuredAfterFailedParse holds for a < value;
// otherwise it falls through. A document that follows plain text is sanitized as
// a document after its prefix. Past maxNestDepth a structured-looking value is
// still replaced whole. Whatever is left is sanitized as free text, after a
// encoded form has been checked (hiddenByEncoding).
func (s *sanitizer) nested(v string) string {
	if !s.tick() {
		s.report.Patterns++
		return secretPlaceholder
	}
	// A byte order mark in front of a document is not part of the text, so it is
	// dropped before the structure is read.
	v = strings.ReplaceAll(v, "\ufeff", "")
	trimmed := strings.TrimSpace(v)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if s.depth >= maxNestDepth {
			s.report.Patterns++
			return secretPlaceholder
		}
		s.depth++
		clean, ok := s.jsonDocument([]byte(trimmed))
		s.depth--
		if ok {
			return string(clean)
		}
		// Parse failed. Replace whole only if it looks like it names a JSON member.
		if looksStructuredAfterFailedParse(trimmed) {
			s.report.Patterns++
			return secretPlaceholder
		}
		return s.textChecked(v)
	}
	if strings.HasPrefix(trimmed, "<") {
		if s.depth >= maxNestDepth {
			s.report.Patterns++
			return secretPlaceholder
		}
		// An encoded name split over elements is dropped before the walk, the same as
		// a top-level XML body.
		if xmlRawSplitHit([]byte(trimmed), s.encodedHit) {
			s.report.Patterns++
			return secretPlaceholder
		}
		s.depth++
		clean, ok := s.xmlWalk([]byte(trimmed), true)
		s.depth--
		if ok {
			// A secret split over several elements survives the element walk, so the
			// output is checked as text too, and replaced whole when it still leaks.
			if xmlSplitLeaks(string(clean), !s.noEncoding) {
				s.report.Patterns++
				return secretPlaceholder
			}
			return string(clean)
		}
		// Parse failed. Replace whole only if it looks like an XML tag.
		if looksStructuredAfterFailedParse(trimmed) {
			s.report.Patterns++
			return secretPlaceholder
		}
		return s.textChecked(v)
	}
	if strings.HasPrefix(trimmed, `"`) {
		if s.depth >= maxNestDepth {
			s.report.Patterns++
			return secretPlaceholder
		}
		// A JSON string that holds a JSON string, such as "{\"password\":\"x\"}",
		// is decoded once, sanitized as its inner text and encoded again.
		var decoded string
		if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
			s.depth++
			inner := s.nested(decoded)
			s.depth--
			if inner == decoded {
				// Redundant when nested(decoded) found nothing hidden; kept so v is checked as written. No known input depends on it.
				return s.textChecked(v)
			}
			clean, err := marshalCompact(inner)
			if err != nil {
				s.report.Patterns++
				return secretPlaceholder
			}
			return string(clean)
		}
		// Not a valid JSON string. Replace whole only if it holds a document marker.
		if looksStructuredAfterFailedParse(trimmed) {
			s.report.Patterns++
			return secretPlaceholder
		}
	}
	// A document that follows plain text, such as note {"password":"x"} or
	// data: <user>...</user>, is sanitized as a document. The prefix is checked
	// as text with a marker in place of the document, so a credential name that
	// takes the document as its value (password: {...}) swallows the whole value.
	// An encoded credential is checked before a document that follows it, so the
	// prefix cannot keep the encoded value when the document is split off.
	if s.encodedHit(v) {
		s.report.Patterns++
		return secretPlaceholder
	}
	if i := embeddedStart(v); i > 0 {
		// A credential split across the markup of the prefix and the document, such as
		// pass<b>word: S</b>, is read with the tags removed.
		if splitLeaks(v, s.encodedHit) {
			s.report.Patterns++
			return secretPlaceholder
		}
		prefix, rest := v[:i], v[i:]
		masked := s.text(prefix + embeddedMarker)
		if !strings.HasSuffix(masked, embeddedMarker) {
			return strings.ReplaceAll(masked, embeddedMarker, "")
		}
		// rest starts with a delimiter, so nested takes a structural branch here
		// and cannot come back to this one.
		return strings.TrimSuffix(masked, embeddedMarker) + s.nested(rest)
	}
	return s.text(v)
}

// elementValues replaces the text of each named element that is a credential or
// a personal field, such as <password>x</password>. The spans are replaced last
// first, so the offsets of the earlier spans still hold.
func (s *sanitizer) elementValues(in string) string {
	spans := secretElementSpans(in)
	for i := len(spans) - 1; i >= 0; i-- {
		span := spans[i]
		s.report.Patterns++
		in = in[:span.start] + span.replacement + in[span.end:]
	}
	return in
}

// keyValues replaces the value of every name that is a credential by name, in
// text, such as "password: value" or "x-api-token=value".
func (s *sanitizer) keyValues(in string) string {
	var b strings.Builder
	last := 0
	spans, _ := credentialValues(in)
	for _, span := range spans {
		s.report.Patterns++
		b.WriteString(in[last:span[0]])
		b.WriteString(secretPlaceholder)
		last = span[1]
	}
	b.WriteString(in[last:])
	return b.String()
}

// credentialValues returns the spans of the values that belong to credential
// names in text, as start and end offsets, and how many bytes of text it read.
// A value runs to the end of its line. A plain name is scanned again inside its
// value, so a credential name that follows it on the same line is still found.
//
// The scan is a single left-to-right pass. strings.IndexAny jumps to each ':' or
// '=', so the whole text is not handed to a regex. Matches use the same
// leftmost-first, non-overlapping rules as FindAll: each next search starts at
// the previous match end. A name is [A-Za-z][A-Za-z0-9_.-]{1,60}, greedy up to
// 61 characters total; a separator is ["']?\s*[:=]\s*, with \s = [ \t\n\f\r];
// the value starts at the end of the optional trailing ["']?. A credential's
// value is cut at the end of its line, the end of a line is searched for only
// once, and matches inside that value are skipped, so the scan reads each byte
// of text a bounded number of times however many names share a line. It
// returns that count so a test can check the work rather than the time: an
// earlier scan read every name's value to the end of its line, and a long line
// of name=value pairs made it quadratic.
func credentialValues(in string) (spans [][2]int, scanned int) {
	consumed := 0 // matches that start before this offset sit inside a value
	lineEnd := -1 // end of the line the last value ran to, when it is still valid
	pos := 0
	for {
		start, nameEnd, valueStart, read, ok := keyValueMatch(in, pos)
		scanned += read
		if !ok {
			return spans, scanned
		}
		pos = valueStart
		if start < consumed {
			continue
		}
		if !isSecretName(normalizeName(in[start:nameEnd])) {
			continue
		}
		if lineEnd < valueStart {
			end := len(in)
			if i := strings.IndexAny(in[valueStart:], "\r\n"); i >= 0 {
				end = valueStart + i
			}
			scanned += end - valueStart
			lineEnd = end
		}
		spans = append(spans, [2]int{valueStart, lineEnd})
		consumed = lineEnd
	}
}

// keyValueMatch finds one match of the old key-value pattern at or after pos.
// It returns the name start (match start and group 1 start), the name end
// (group 1 end), the value start (group 3 end, where the value begins), how many
// bytes of in it read, and whether any match exists. The pattern is:
//
//	name   [A-Za-z][A-Za-z0-9_.-]{1,60}   2 to 61 characters, greedy
//	sep    ["']?\s*[:=]\s*                \s is [ \t\n\f\r]
//	quote  ["']?
//
// The next search starts at valueStart.
func keyValueMatch(in string, pos int) (nameStart, nameEnd, valueStart, scanned int, ok bool) {
	const maxName = 61
	n := len(in)
	for {
		p := strings.IndexAny(in[pos:], ":=")
		if p < 0 {
			return 0, 0, 0, scanned + n - pos, false
		}
		scanned += p + 1
		p += pos

		// Walk back over the separator's leading ["']?\s*: the \s* sits against
		// [:=], and at most one quote sits against the name.
		separatorStart := p
		for separatorStart > 0 && isSpaceByte(in[separatorStart-1]) {
			separatorStart--
		}
		if separatorStart > 0 && (in[separatorStart-1] == '"' || in[separatorStart-1] == '\'') {
			separatorStart--
		}

		// Walk back over the name run. A run longer than maxName starts at the
		// leftmost position that still leaves a valid match, and a name must
		// begin with a letter and hold at least two characters.
		runEnd := separatorStart
		runStart := runEnd
		for runStart > 0 && isNameByte(in[runStart-1]) {
			runStart--
		}
		scanned += p - runStart
		start := runStart
		if start < runEnd-maxName {
			start = runEnd - maxName
		}
		for start <= runEnd-2 {
			scanned++
			if isLetterByte(in[start]) {
				// Walk forward over the separator's trailing \s* and the final
				// ["']?. The value starts right after them.
				valueStart := p + 1
				for valueStart < n && isSpaceByte(in[valueStart]) {
					valueStart++
				}
				if valueStart < n && (in[valueStart] == '"' || in[valueStart] == '\'') {
					valueStart++
				}
				return start, runEnd, valueStart, scanned + valueStart - p - 1, true
			}
			start++
		}
		pos = p + 1
	}
}

// isSpaceByte reports whether c is one of the ASCII whitespace characters Go's
// regexp treats as \s: [ \t\n\f\r].
func isSpaceByte(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\f', '\r':
		return true
	}
	return false
}

// isNameByte reports whether c is one of [A-Za-z0-9_.-].
func isNameByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '_' || c == '.' || c == '-'
}

// isLetterByte reports whether c is one of [A-Za-z].
func isLetterByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// indexFoldASCII finds the first occurrence of sub (an ASCII string) in
// s[from:] comparing bytes case-insensitively for ASCII letters only (A-Z vs
// a-z), without changing any offsets. It returns the absolute index (or -1)
// and how many bytes of s it scanned.
func indexFoldASCII(s, sub string, from int) (idx int, scanned int) {
	if from < 0 {
		from = 0
	}
	if from >= len(s) {
		return -1, 0
	}
	if len(sub) == 0 {
		return from, 0
	}
	for i := from; i <= len(s)-len(sub); i++ {
		scanned++
		match := true
		for j := 0; j < len(sub); j++ {
			sc := s[i+j]
			tc := sub[j]
			if sc != tc {
				// Case-insensitive for ASCII letters only
				if (sc >= 'A' && sc <= 'Z' && tc >= 'a' && tc <= 'z' && sc+32 == tc) ||
					(sc >= 'a' && sc <= 'z' && tc >= 'A' && tc <= 'Z' && sc-32 == tc) {
					continue
				}
				match = false
				break
			}
		}
		if match {
			return i, scanned
		}
	}
	return -1, scanned
}

// urlText sanitizes one URL of any scheme. It always removes userinfo, such as
// user:pass@, and replaces the value of each sensitive parameter in the query
// and in the fragment, including a URL that has no query string.
func (s *sanitizer) urlText(raw string) string {
	scheme, rest, _ := strings.Cut(raw, "://")
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	authority, tail := rest[:end], rest[end:]
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
		s.report.Patterns++
	}
	head, fragment, hasFragment := strings.Cut(tail, "#")
	base, query, hasQuery := strings.Cut(head, "?")
	host, _, _ := strings.Cut(authority, ":")
	if cleaned := SanitizeHostPath(host, base); cleaned != base {
		s.report.Patterns++
		base = cleaned
	}
	out := scheme + "://" + authority + base
	if hasQuery {
		out += "?" + s.params(query)
	}
	if hasFragment {
		out += "#" + s.params(fragment)
	}
	return out
}

// params replaces the value of every sensitive name in a query string or a
// fragment, and keeps the rest, so the fixture still shows what was asked for.
func (s *sanitizer) params(q string) string {
	parts := strings.Split(q, "&")
	for i, pair := range parts {
		name, _, hasValue := strings.Cut(pair, "=")
		if hasValue && isSensitiveParam(name) {
			parts[i] = name + "=" + secretPlaceholder
			s.report.Patterns++
		}
	}
	return strings.Join(parts, "&")
}

// isSensitiveParam reports whether a query parameter or fragment name carries a
// credential. The "sig" fragment covers signature as well as the short
// signed-URL forms.
func isSensitiveParam(name string) bool {
	decoded, err := url.QueryUnescape(name)
	if err != nil {
		decoded = name
	}
	lower := strings.ToLower(decoded)
	for _, fragment := range []string{
		"token", "key", "secret", "sig", "password", "auth", "credential",
		"x-amz-", "expires", "code",
	} {
		if strings.Contains(lower, fragment) {
			return true
		}
	}
	return false
}

// xmlLevel is one open element of an XML document. secret says the element is
// inside a credential, and personal holds the placeholder of the personal field
// it is inside, or is empty. Both are inherited from the parent element.
type xmlLevel struct {
	secret   bool
	personal string
}

// xmlWalk sanitizes an XML document or fragment by re-emitting its token stream.
// When fragment is false (top-level document), it behaves exactly as xmlDocument did:
// text outside the root sets outsideText and causes the walk to fail at the end.
// When fragment is true:
//   - Character data at stack depth zero (outside any element) is sanitized as a
//     normal text run (s.nested(text)) and does NOT set outsideText.
//   - An end tag with no open element (stack empty) is rejected by the decoder
//     before the case runs, so no special handling is needed.
//
// A credential-named element has its text replaced, and a credential-named
// attribute has its value replaced. A personal-named element or attribute has
// its text replaced by the personal placeholder, the same as a personal JSON
// field. Comments, processing instructions and directives are dropped, because a
// DTD can hold a secret. Namespace prefixes are dropped too, so the output is
// well formed without the declarations.
func (s *sanitizer) xmlWalk(body []byte, fragment bool) ([]byte, bool) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var buf bytes.Buffer
	enc := xml.NewEncoder(&buf)
	var stack []xmlLevel
	// names holds the name each open element was emitted under, so its end tag
	// matches its start tag even when the name was replaced.
	var names []string
	sawElement := false
	outsideText := false
	// pending is the character data of the current run. Adjacent character data
	// is one run: a comment, a CDATA section or a processing instruction between
	// two pieces does not end it. The run is handled whole when the next start or
	// end tag comes, or at the end, while the stack still holds the element the
	// text belongs to.
	var pending strings.Builder
	hasPending := false
	// origRuns keeps the original pre-redaction character data of each run that
	// is sanitized with s.nested (the default case and fragment depth-zero branch).
	// After the walk ends, crossBoundaryLeak checks whether the joined or spaced
	// runs still read as a credential.
	var origRuns []string
	// attr marks whether each run in origRuns is an attribute value.
	// Attribute values are not read as value shapes across gaps, because
	// unrelated attribute values (numbers) would join into a phone shape.
	var attr []bool
	// splitChecked guards the fragment-mode raw check at depth zero: it runs once
	// per walk, before the first run at depth zero is sanitized.
	splitChecked := false
	flush := func() bool {
		if !hasPending {
			return true
		}
		run := pending.String()
		pending.Reset()
		hasPending = false
		// Record every non-blank run once, right after the run text is read and
		// before the switch that branches on level.secret / level.personal /
		// default / depth-zero fragment. Secret-named and personal-named runs are
		// recorded too, because they may hold a credential name whose value sits
		// in the next run (rows Y2, Y3).
		if strings.TrimSpace(run) != "" {
			origRuns = append(origRuns, run)
			attr = append(attr, false)
		}
		var level xmlLevel
		if len(stack) > 0 {
			level = stack[len(stack)-1]
		}
		if len(stack) == 0 && strings.TrimSpace(run) != "" {
			if fragment {
				// raw tag-pattern check of the whole fragment (rows T1,T2,T5)
				if !splitChecked {
					splitChecked = true
					if splitLeaks(string(body), s.encodedHit) {
						return false
					}
				}
				// In fragment mode, text outside any element is sanitized as a
				// normal text run and does not cause a failure.
				text := s.nested(run)
				return enc.EncodeToken(xml.CharData(text)) == nil
			}
			// Text outside the root is not kept in place. A body with elements
			// that has it is dropped at the end, since it cannot be checked here.
			outsideText = true
			return true
		}
		switch {
		case level.secret:
			if strings.TrimSpace(run) != "" {
				s.report.Secrets++
				run = secretPlaceholder
			}
		case level.personal != "":
			if strings.TrimSpace(run) != "" {
				s.report.Personal++
				run = level.personal
			}
		default:
			text := s.nested(run)
			run = text
		}
		return enc.EncodeToken(xml.CharData(run)) == nil
	}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			if !flush() {
				return nil, false
			}
			// After the final flush, check whether the original runs, joined or
			// spaced, still leak a credential split across markup boundaries.
			if crossBoundaryLeak(origRuns, attr, s.tick) {
				return nil, false
			}
			break
		}
		if err != nil {
			return nil, false
		}
		if !s.tick() {
			return nil, false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if !flush() {
				return nil, false
			}
			sawElement = true
			if countXMLAttrs(t.Attr) > maxXMLAttrs {
				return nil, false
			}
			// A child of a credential or personal element is inside it, so it
			// inherits the flag and the placeholder.
			var level xmlLevel
			if len(stack) > 0 {
				level = stack[len(stack)-1]
			}
			name := normalizeName(t.Name.Local)
			level.secret = level.secret || isSecretName(name)
			if replacement, ok := personalReplacement(name); ok && level.personal == "" {
				level.personal = replacement
			}
			stack = append(stack, level)
			// An element name that leaks is replaced by a numbered key, as a JSON
			// member name is. The end tag reuses the name emitted here.
			emitted := t.Name.Local
			if leaks(emitted) {
				s.keySeq++
				s.report.Patterns++
				emitted = fmt.Sprintf("REDACTED_KEY_%d", s.keySeq)
			}
			names = append(names, emitted)
			attrs := make([]xml.Attr, 0, len(t.Attr))
			used := map[string]bool{}
			// next holds, per base name, the next numeric suffix to try, so renaming
			// k repeated names costs k steps rather than a rescan of every suffix.
			next := map[string]int{}
			for _, a := range t.Attr {
				if !s.tick() {
					return nil, false
				}
				if a.Name.Space == "xmlns" || (a.Name.Space == "" && a.Name.Local == "xmlns") {
					continue
				}
				// Record the original attribute value (non-blank) before sanitization.
				if strings.TrimSpace(a.Value) != "" {
					origRuns = append(origRuns, a.Value)
					attr = append(attr, true)
				}
				attrName := a.Name.Local
				if leaks(attrName) {
					s.keySeq++
					s.report.Patterns++
					attrName = fmt.Sprintf("REDACTED_KEY_%d", s.keySeq)
				}
				// Two attributes can end with one name once the prefixes are dropped,
				// such as a:id and b:id, so a repeat gets a numeric suffix.
				base := attrName
				n := next[base]
				if n < 2 {
					n = 2
				}
				for used[attrName] {
					s.renames++
					attrName = fmt.Sprintf("%s_%d", base, n)
					n++
				}
				next[base] = n
				used[attrName] = true
				attrs = append(attrs, xml.Attr{
					Name:  xml.Name{Local: attrName},
					Value: s.xmlAttr(a.Name.Local, a.Value),
				})
			}
			if err := enc.EncodeToken(xml.StartElement{Name: xml.Name{Local: emitted}, Attr: attrs}); err != nil {
				return nil, false
			}
		case xml.EndElement:
			if !flush() {
				return nil, false
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			emitted := t.Name.Local
			if len(names) > 0 {
				emitted = names[len(names)-1]
				names = names[:len(names)-1]
			}
			if err := enc.EncodeToken(xml.EndElement{Name: xml.Name{Local: emitted}}); err != nil {
				return nil, false
			}
		case xml.CharData:
			// Character data joins the pending run; it is handled by flush.
			pending.Write(t)
			hasPending = true
		}
		// Comments, processing instructions and directives are dropped, and they
		// do not end a run of character data.
	}
	if sawElement && outsideText {
		return nil, false
	}
	if err := enc.Flush(); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

// xmlDocument sanitizes an XML document by re-emitting its token stream.
// It is a thin wrapper around xmlWalk with fragment=false.
func (s *sanitizer) xmlDocument(body []byte) ([]byte, bool) {
	return s.xmlWalk(body, false)
}

// xmlAttr sanitizes one attribute value by its name, then by its text. The
// value is also checked for nested JSON or XML documents.
func (s *sanitizer) xmlAttr(name, value string) string {
	key := normalizeName(name)
	if isSecretName(key) {
		s.report.Secrets++
		return secretPlaceholder
	}
	if replacement, ok := personalReplacement(key); ok {
		s.report.Personal++
		return replacement
	}
	return s.nested(value)
}

// formBody sanitizes an application/x-www-form-urlencoded body, field by field,
// and keeps the order of the fields. It reports false when a field cannot be
// decoded.
func (s *sanitizer) formBody(body []byte) ([]byte, bool) {
	var out []string
	for _, part := range strings.Split(string(body), "&") {
		if part == "" {
			continue
		}
		rawName, rawValue, _ := strings.Cut(part, "=")
		name, err := url.QueryUnescape(rawName)
		if err != nil {
			return nil, false
		}
		value, err := url.QueryUnescape(rawValue)
		if err != nil {
			return nil, false
		}
		key := name
		if leaks(name) {
			s.keySeq++
			s.report.Patterns++
			key = fmt.Sprintf("REDACTED_KEY_%d", s.keySeq)
		}
		out = append(out, url.QueryEscape(key)+"="+url.QueryEscape(s.formField(name, value)))
	}
	return []byte(strings.Join(out, "&")), true
}

// formField sanitizes one form value by its field name, then by its text. A
// usage count such as prompt_tokens=12 is kept, as it is in JSON. The value is
// also checked for nested JSON or XML documents.
func (s *sanitizer) formField(name, value string) string {
	key := normalizeName(name)
	usageCount := strings.HasSuffix(key, "tokens") && allOf(value, digitChars)
	if isSecretName(key) && !usageCount {
		s.report.Secrets++
		return secretPlaceholder
	}
	if replacement, ok := personalReplacement(key); ok {
		s.report.Personal++
		return replacement
	}
	return s.nested(value)
}

// sseBody sanitizes a text/event-stream body. Each event is one block, and the
// data lines of a block are read together, as the protocol reads them, so a
// JSON document split over several data lines is still sanitized as JSON.
func (s *sanitizer) sseBody(body []byte) ([]byte, bool) {
	blocks := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n\n")
	for i, block := range blocks {
		blocks[i] = s.sseBlock(block)
	}
	return []byte(strings.Join(blocks, "\n\n")), true
}

// sseBlock sanitizes one event. Its data lines become one line of sanitized
// JSON, or the sanitized text of each line when the data is not JSON.
func (s *sanitizer) sseBlock(block string) string {
	var out []string
	var data []string
	at := -1
	for _, line := range strings.Split(block, "\n") {
		payload, isData := strings.CutPrefix(line, "data:")
		if !isData {
			out = append(out, strings.NewReplacer("\r", "", "\n", "").Replace(s.nested(line)))
			continue
		}
		if at < 0 {
			at = len(out)
			out = append(out, "")
		}
		data = append(data, strings.TrimPrefix(payload, " "))
	}
	if at < 0 {
		return strings.Join(out, "\n")
	}
	rebuilt := append([]string{}, out[:at]...)
	for _, line := range s.sseData(data) {
		rebuilt = append(rebuilt, "data: "+line)
	}
	rebuilt = append(rebuilt, out[at+1:]...)
	return strings.Join(rebuilt, "\n")
}

// sseData sanitizes the joined data of one event. JSON becomes one compact line.
// Data that starts like JSON but does not parse is replaced whole, since its
// shape cannot be checked. [DONE], the end marker of a streamed completion, is
// kept as it is.
func (s *sanitizer) sseData(payloads []string) []string {
	joined := strings.Join(payloads, "\n")
	trimmed := strings.TrimSpace(joined)
	switch {
	case trimmed == "[DONE]":
		return []string{trimmed}
	case strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "["):
		if clean, ok := s.jsonDocument([]byte(trimmed)); ok {
			return []string{string(clean)}
		}
		s.report.Patterns++
		return []string{secretPlaceholder}
	}
	// Any other payload is sanitized whole, so a document split over lines, or an
	// XML or text value, is read as one value. Its result is written back one data
	// line per line.
	return strings.Split(s.nested(joined), "\n")
}

// ndjsonSplit reports whether a line of a newline-delimited body opens a JSON
// document that it does not close. Such a body may be one document split over
// lines, which a line-by-line read cannot sanitize.
func ndjsonSplit(body []byte) bool {
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && !json.Valid([]byte(trimmed)) {
			return true
		}
	}
	return false
}

// ndjsonBody sanitizes a newline-delimited JSON body one line at a time. When a
// line opens a document it does not close, the body is read as one document
// instead: it is kept only when the whole body is one JSON value, and otherwise
// the body is dropped.
func (s *sanitizer) ndjsonBody(body []byte) ([]byte, bool) {
	if ndjsonSplit(body) {
		return s.jsonDocument(body)
	}
	lines := strings.Split(string(body), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			lines[i] = ""
		case strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "["):
			clean, ok := s.jsonDocument([]byte(trimmed))
			if !ok {
				return nil, false
			}
			lines[i] = string(clean)
		default:
			lines[i] = s.nested(line)
		}
	}
	return []byte(strings.Join(lines, "\n")), true
}

// BuildPack turns recordings of one host into a pack that answers the same
// requests with the same responses. Each route is literal, so a recorded body
// that happens to contain brace text comes back as it was recorded.
//
// Every path is sanitized again here, and every answer goes through Sanitize.
// The finished pack is then scanned by ScanPack, and a pack that still holds a
// value to remove is not returned at all.
//
// The warnings say in plain words what was kept less of than was recorded: a
// body that was dropped, a type that was not kept, and a repeated request whose
// later recordings were left out. An error means the host is not a bare name,
// that no recording could be turned into a route, or that the pack still holds a
// value that must not be written. The error names field paths only, never a
// value.
func BuildPack(host string, recs []Recording) (Pack, []string, error) {
	host = strings.ToLower(host)
	if err := checkHost(host); err != nil {
		return Pack{}, nil, err
	}

	type shape struct {
		method, path string
		status       int
	}
	type kept struct {
		shape
		rec     Recording
		dropped int
	}
	var warnings []string
	byShape := map[shape]*kept{}
	var order []*kept

	for _, rec := range recs {
		method := strings.ToUpper(strings.TrimSpace(rec.Method))
		path := SanitizeHostPath(host, rec.Path)
		label := strings.TrimSpace(method + " " + path)
		switch {
		case method == "":
			warnings = append(warnings, "a recording with no method was left out")
			continue
		case !strings.HasPrefix(path, "/"):
			warnings = append(warnings, fmt.Sprintf("%s was left out because its path does not start with a slash", label))
			continue
		case rec.Status < 100 || rec.Status > 999:
			warnings = append(warnings, fmt.Sprintf("%s was left out because it has no valid status", label))
			continue
		}

		templated := templatePath(path)
		key := shape{method: method, path: templated, status: rec.Status}
		if existing, ok := byShape[key]; ok {
			existing.dropped++
			continue
		}
		k := &kept{shape: key, rec: rec}
		byShape[key] = k
		order = append(order, k)
	}

	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i].shape, order[j].shape
		if a.path != b.path {
			return a.path < b.path
		}
		if a.method != b.method {
			return a.method < b.method
		}
		return a.status < b.status
	})

	routes := make([]Route, 0, len(order))
	for _, k := range order {
		route := Route{Method: k.method, Path: k.path, Status: k.status}
		warnings = append(warnings, fillAnswer(&route, k.rec, k.method+" "+k.path)...)
		routes = append(routes, route)
		if k.dropped > 0 {
			warnings = append(warnings, fmt.Sprintf(
				"%s %s with status %d was recorded %d times, so the first was kept and %d later %s dropped",
				k.method, k.path, k.status, k.dropped+1, k.dropped, plural(k.dropped, "recording was", "recordings were")))
		}
	}

	if len(routes) == 0 {
		return Pack{}, warnings, errors.New("no recording could be turned into a route, so there is no pack to write")
	}

	pack := Pack{
		Name:   strings.ReplaceAll(host, ".", "-") + "-recorded",
		Hosts:  []string{host},
		Routes: routes,
		Description: fmt.Sprintf(
			"Recorded from %s and sanitized. Only the method, path and response were kept, never the request headers, request body or query values.",
			host),
	}
	if leaked := ScanPack(pack); len(leaked) > 0 {
		return Pack{}, warnings, fmt.Errorf(
			"the pack built from the recordings still holds a value that must not be written, at %s", strings.Join(leaked, ", "))
	}
	return pack, warnings, nil
}

// sanitizeAnswer is the sanitizer fillAnswer uses. It is a variable only so a
// test can replace it with one that removes nothing, to prove that ScanPack
// stops a pack before it is returned.
var sanitizeAnswer = Sanitize

// fillAnswer sets a route's response from a recording and returns warnings for
// anything that could not be kept. A route with no body is left bodyless and is
// not literal, because Parse refuses a literal route with nothing to answer.
func fillAnswer(route *Route, rec Recording, label string) []string {
	mediaType := safeText(mediaTypeOf(rec.ContentType))
	if rec.Omitted {
		return []string{fmt.Sprintf(
			"%s: the recorded body was left out, because a fixture holds only uncompressed JSON and text; the recorded type was %q",
			label, mediaType)}
	}
	if len(rec.Body) == 0 && !rec.Truncated {
		return nil
	}
	if rec.Truncated || len(rec.Body) > maxBodyBytes {
		return []string{fmt.Sprintf(
			"%s: the recorded body was cut short or is over 256 KiB, so no body was kept", label)}
	}
	kind := kindOf(rec.ContentType, rec.Body)
	if kind == kindUnknown {
		what := fmt.Sprintf("the recorded type %q", mediaType)
		if rec.ContentType == "" {
			what = "a response with no content type"
		}
		return []string{fmt.Sprintf("%s: %s is binary or not one a fixture can hold, so no body was kept", label, what)}
	}
	clean, _ := sanitizeAnswer(rec.ContentType, rec.Body)
	if clean == nil {
		return []string{fmt.Sprintf(
			"%s: the recorded body could not be read as %s, so no body was kept", label, mediaType)}
	}
	if len(clean) == 0 {
		return nil
	}
	if kind == kindJSON {
		if !json.Valid(clean) {
			return []string{fmt.Sprintf("%s: the recorded body is not valid JSON, so no body was kept", label)}
		}
		route.Body = json.RawMessage(clean)
	} else {
		route.Text = string(clean)
	}
	route.Literal = true

	if mediaType != "application/json" {
		header := strings.NewReplacer("\r", "", "\n", "").Replace(rec.ContentType)
		value := safeText(header)
		const name = "Content-Type"
		if leaks(name) || leaks(value) {
			return []string{fmt.Sprintf("%s: the recorded %s header still holds a value that must not be kept, so it was left out", label, name)}
		}
		route.Headers = map[string]string{name: value}
	}
	return nil
}

// safeText runs the text rules over a string that is about to be shown or
// written, such as a media type in a warning.
func safeText(s string) string {
	probe := &sanitizer{}
	return probe.text(s)
}

// mediaTypeOf returns the lowercased media type without its parameters, or the
// raw value when it does not parse, so a warning can name what was recorded.
func mediaTypeOf(contentType string) string {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return contentType
	}
	return mediaType
}

// templatePath replaces each path segment that looks like a record id with a
// placeholder, so two recordings of one endpoint for two records become one
// route. The first id is {id}, the second {id2}, and so on.
func templatePath(path string) string {
	segments := strings.Split(path, "/")
	n := 0
	for i, seg := range segments {
		if !looksLikeIdentifier(seg) {
			continue
		}
		n++
		name := "id"
		if n > 1 {
			name = fmt.Sprintf("id%d", n)
		}
		segments[i] = "{" + name + "}"
	}
	return strings.Join(segments, "/")
}

func looksLikeIdentifier(seg string) bool {
	return uuidSegment.MatchString(seg) || hexSegment.MatchString(seg) || digitSegment.MatchString(seg)
}

// checkHost refuses anything that is not a bare host name. A pack matches its
// hosts exactly or by a leading wildcard, so a scheme, a path or a port would
// be a name that no request ever carries.
func checkHost(host string) error {
	switch {
	case host == "":
		return errors.New("a recording needs a host name, and none was given")
	case strings.Contains(host, "://"):
		return fmt.Errorf("host %q has a scheme in it; give the bare host name, such as api.example.test", host)
	case strings.ContainsAny(host, "/?#"):
		return fmt.Errorf("host %q has a path in it; give the bare host name", host)
	case strings.Contains(host, "*"):
		return fmt.Errorf("host %q is a wildcard; give one exact host name", host)
	case strings.Contains(host, ":"):
		return fmt.Errorf("host %q has a port in it; give the host name without the port", host)
	}
	for _, c := range host {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
		default:
			return fmt.Errorf("host %q has a character that cannot be in a host name", host)
		}
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// SanitizePath removes credentials and personal data from a request path that
// has no host to check it against. It is SanitizeHostPath with an empty host.
func SanitizePath(path string) string {
	return SanitizeHostPath("", path)
}

// SanitizeHostPath removes credentials and personal data from a request path.
// The query string and the fragment are dropped, because a fixture does not
// match on them. Each segment is URL-decoded and then checked. A segment that
// matches a value rule, or that is long and token-like, becomes a capture
// placeholder {tokN}, so the route still matches any value in that position.
// A UUID segment is left for templatePath, because it is the shape of a record
// id, not a credential.
//
// Some paths hold a credential as their whole tail. Everything after
// /services/ (Slack incoming webhooks), /webhook/ (Outlook and Teams) and
// /api/webhooks/<id>/ (Discord) is treated as secret, and so is every segment
// on a *.webhook.office.com host.
func SanitizeHostPath(host, path string) string {
	p := path
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	segs := strings.Split(p, "/")
	from := credentialPathStart(strings.ToLower(host), segs)
	n := 0
	for i, seg := range segs {
		if seg == "" {
			continue
		}
		if from >= 0 && i >= from {
			n++
			segs[i] = fmt.Sprintf("{tok%d}", n)
			continue
		}
		if needsTokenPlaceholder(seg) {
			n++
			segs[i] = fmt.Sprintf("{tok%d}", n)
		}
	}
	return strings.Join(segs, "/")
}

// Shapes of a Slack incoming webhook path: services/T<team>/B<bot>/<token>. The
// shape is looked for anywhere in the path, so a webhook behind a proxy prefix
// is still recognized.
var (
	slackTeamSegment = regexp.MustCompile(`^T[A-Za-z0-9]+$`)
	slackBotSegment  = regexp.MustCompile(`^B[A-Za-z0-9]+$`)
)

// credentialPathStart returns the index of the first segment that is secret by
// its place in the path or its host, or -1 when none is. The prefixes are
// matched without regard to case, and a versioned Discord path such as
// /api/v10/webhooks/ is matched as well as /api/webhooks/.
func credentialPathStart(host string, segs []string) int {
	if strings.HasSuffix(host, ".webhook.office.com") {
		return 1
	}
	at := -1
	consider := func(i int) {
		if at < 0 || i < at {
			at = i
		}
	}
	for i := 0; i+3 < len(segs); i++ {
		if strings.EqualFold(segs[i], "services") && slackTeamSegment.MatchString(segs[i+1]) && slackBotSegment.MatchString(segs[i+2]) {
			consider(i + 3)
		}
	}
	if len(segs) > 2 {
		switch strings.ToLower(segs[1]) {
		case "services", "webhook", "webhookb2":
			consider(2)
		case "api":
			for _, idx := range []int{2, 3} {
				if len(segs) > idx+1 && strings.ToLower(segs[idx]) == "webhooks" {
					consider(idx + 1)
				}
			}
		}
	}
	return at
}

// telegramSegment is a Telegram bot path segment, /bot<digits>:<token>. The
// token is checked as its own part too; this rule names the shape outright, so
// a short or unusual token after the colon is still removed.
var telegramSegment = regexp.MustCompile(`^bot\d+:[A-Za-z0-9_-]{10,}$`)

// segmentDelimiters separate the parts of a path segment that can each carry a
// credential, such as a token written after a colon or a dot.
const segmentDelimiters = ":.~@,;"

// isoDateSegment matches an ISO date segment (YYYY-MM-DD) so API version dates
// in paths are preserved and not treated as phone numbers.
var isoDateSegment = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// phoneSegmentShape matches a phone-shaped segment: optional plus, a digit, then
// at least 6 more phone-allowed characters. The digit count (at least 7) is
// checked separately.
var phoneSegmentShape = regexp.MustCompile(`^\+?[0-9][0-9().\-\s]{6,}$`)

// isPhoneLike reports whether a string looks like a phone number. A phone-shaped
// segment matches phoneSegmentShape with at least 7 digits total, and is not an
// ISO date (isoDateSegment) so API version dates such as 2024-06-20 in paths
// are preserved.
func isPhoneLike(s string) bool {
	if len(s) < 7 {
		return false
	}
	// ISO dates in paths must stay.
	if isoDateSegment.MatchString(s) {
		return false
	}
	// Must start with optional plus then a digit, followed by at least 6 more
	// phone-allowed characters.
	if !phoneSegmentShape.MatchString(s) {
		return false
	}
	// Count digits: need at least 7.
	digits := 0
	for _, c := range s {
		if c >= '0' && c <= '9' {
			digits++
		}
	}
	return digits >= 7
}

// segmentLeaks reports whether a path segment, as it arrives in the path, holds a
// credential or personal shape. The segment is URL-decoded, then split on the
// delimiters, and each part is checked on its own, so a token after a colon or
// a dot is seen as well as the whole segment. A UUID is a record id and is not a
// leak.
func segmentLeaks(seg string) bool {
	decoded, err := url.PathUnescape(seg)
	if err != nil {
		decoded = seg
	}
	if uuidSegment.MatchString(decoded) {
		return false
	}
	if telegramSegment.MatchString(decoded) {
		return true
	}
	if isPhoneLike(decoded) {
		return true
	}
	if isTokenLike(decoded) || leaks(decoded) || leaks(seg) {
		return true
	}
	parts := strings.FieldsFunc(decoded, func(r rune) bool {
		return strings.ContainsRune(segmentDelimiters, r)
	})
	for _, part := range parts {
		if isPhoneLike(part) {
			return true
		}
		if isTokenLike(part) || leaks(part) {
			return true
		}
	}
	return false
}

// needsTokenPlaceholder reports whether a path segment must not be kept as
// written. It is decoded first, so an encoded credential is seen too.
func needsTokenPlaceholder(seg string) bool {
	return segmentLeaks(seg)
}

// isTokenLike reports whether a segment looks like a token: at least 20 letters,
// digits, underscores and hyphens with both a letter and a digit, or a hex or
// base64 run of 24 characters or more.
func isTokenLike(s string) bool {
	n := len(s)
	switch {
	case n >= 24 && allOf(s, hexChars):
		return true
	case n >= 20 && allOf(s, tokenChars) && hasLetterAndDigit(s):
		return true
	case n >= 24 && allOf(s, base64Chars) && hasLetterAndDigit(s):
		return true
	}
	return false
}

// ScanPack returns the field paths of every string in a pack's routes that
// still holds a credential or personal shape, and every member named like a
// credential that still holds a value. The paths are JSON-pointer-like, such as
// /routes/0/body/access_token. The scan never returns a value. A member whose
// name is itself a credential shape is reported by position, so the name is
// not repeated either. An empty result means the pack is clean.
func ScanPack(p Pack) []string {
	var found []string
	for i, r := range p.Routes {
		base := fmt.Sprintf("/routes/%d", i)
		if pathLeaks(r.Path) {
			found = append(found, base+"/path")
		}
		for j, alias := range r.Aliases {
			if pathLeaks(alias) {
				found = append(found, fmt.Sprintf("%s/aliases/%d", base, j))
			}
		}
		headers := make([]string, 0, len(r.Headers))
		for name := range r.Headers {
			headers = append(headers, name)
		}
		sort.Strings(headers)
		for idx, name := range headers {
			if leaks(name) {
				// A header name that leaks is reported by position, so the name is
				// not repeated in the path.
				found = append(found, fmt.Sprintf("%s/headers/<name %d>", base, idx))
			}
			if leaks(r.Headers[name]) {
				found = append(found, base+"/headers/"+escapePointer(name))
			}
		}
		// Check text body: plain text, XML, or form.
		// The original condition (leaks(r.Text) || xmlTextLeaks) applies to EVERY
		// route text, and the kind-specific checks are IN ADDITION to it.
		contentType := contentTypeOf(r.Headers)
		kind := kindOf(contentType, []byte(r.Text))
		textLeaks := leaks(r.Text) || xmlTextLeaks(r.Headers, r.Text)
		if textLeaks {
			found = append(found, base+"/text")
		}
		switch kind {
		case kindJSON:
			// A route whose Content-Type reads as JSON, including text/plain that
			// holds valid JSON, keeps its payload in the text. The text is scanned as
			// the JSON it is, and text that does not parse is a finding.
			if r.Text != "" {
				if json.Valid([]byte(r.Text)) {
					found = append(found, scanBody(json.RawMessage(r.Text), base+"/text")...)
				} else if !textLeaks {
					found = append(found, base+"/text")
				}
			}
		case kindText:
			if nested := scanNested(r.Text, base+"/text", 0); nested != nil {
				found = append(found, nested...)
			}
		case kindXML:
			if xmlTextLeaks(r.Headers, r.Text) {
				found = append(found, base+"/text")
			}
		case kindSSE:
			found = append(found, scanSSE(r.Text, base+"/text")...)
		case kindNDJSON:
			// A body whose line opens a document it does not close is dropped by the
			// sanitizer, so it is a finding here.
			if ndjsonSplit([]byte(r.Text)) {
				found = append(found, base+"/text")
			}
			for _, line := range strings.Split(r.Text, "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				if nested := scanNested(line, base+"/text", 0); nested != nil {
					found = append(found, nested...)
				}
			}
		case kindForm:
			// Decode form fields and check each value with scanNested.
			for idx, part := range strings.Split(r.Text, "&") {
				if part == "" {
					continue
				}
				rawName, rawValue, _ := strings.Cut(part, "=")
				name, err := url.QueryUnescape(rawName)
				if err != nil {
					found = append(found, base+"/text")
					continue
				}
				value, err := url.QueryUnescape(rawValue)
				if err != nil {
					found = append(found, base+"/text")
					continue
				}
				fieldPath := base + "/text/" + escapePointer(name)
				if leaks(name) {
					// A field name that leaks is reported by its position, so the name is
					// not repeated in the path.
					fieldPath = fmt.Sprintf("%s/text/<field %d>", base, idx)
					found = append(found, fieldPath)
				}
				key := normalizeName(name)
				if isSecretName(key) && value != secretPlaceholder {
					found = append(found, fieldPath)
				}
				if replacement, ok := personalReplacement(key); ok && value != replacement {
					found = append(found, fieldPath)
				}
				if nested := scanNested(value, fieldPath, 0); nested != nil {
					found = append(found, nested...)
				}
			}
		}
		if len(r.Body) > 0 {
			found = append(found, scanBody(r.Body, base+"/body")...)
		}
	}
	return found
}

// pathLeaks reports whether a route path holds a token-like segment or a
// segment the text rules would change. A capture placeholder is not a leak.
func pathLeaks(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || placeholderSegment.MatchString(seg) {
			continue
		}
		if segmentLeaks(seg) {
			return true
		}
	}
	return false
}

// scanBody walks a route body and returns the paths of what still holds a value.
func scanBody(raw json.RawMessage, at string) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return []string{at}
	}
	return scanValue(v, at)
}

// scanValue returns the paths under one decoded JSON value that still hold a
// credential or personal shape.
func scanValue(v any, at string) []string {
	return scanValueUnder(v, at, "", 0)
}

// scanNested checks a string value that may hold a nested document (JSON or XML)
// for leaks, mirroring the sanitizer's nested() method. It returns the field paths
// of any leaks found, or nil if clean. The depth parameter bounds recursion.
// A byte order mark is dropped first, and a double-quoted value is decoded once
// and its inner text checked. On parse failure, a { [ or " value is flagged when
// structuredMarkers holds, and a < value when looksStructuredAfterFailedParse
// holds; otherwise the value falls through. A document that follows plain text
// is checked as a document after its prefix. Past maxNestDepth a
// structured-looking value is still flagged. The value is finally checked as
// text, and in its encoded forms (hiddenByEncoding).
func scanNested(value, at string, depth int) []string {
	// The same byte order mark the sanitizer drops is dropped before the read.
	value = strings.ReplaceAll(value, "\ufeff", "")
	trimmed := strings.TrimSpace(value)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		if depth >= maxNestDepth {
			return []string{at}
		}
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		var nested any
		if err := dec.Decode(&nested); err == nil {
			found := scanValueUnder(nested, at, "", depth+1)
			// Text after the JSON value is not part of the structure, so it is
			// checked as text.
			if rest := trimmed[dec.InputOffset():]; leaks(rest) || hiddenByEncoding(rest) {
				found = append(found, at)
			}
			return found
		}
		// Parse failed. Flag as leak only if it looks like it names a JSON member.
		if looksStructuredAfterFailedParse(trimmed) {
			return []string{at}
		}
		if leaks(value) || hiddenByEncoding(value) {
			return []string{at}
		}
		return nil
	}
	if strings.HasPrefix(trimmed, "<") {
		if depth >= maxNestDepth {
			return []string{at}
		}
		// Walk XML with depth tracking. In scanNested, XML that starts with < is
		// always treated as fragment mode (text outside root is scanned, stray end tag is a finding).
		xmlLeaks, err := xmlDocLeaks(trimmed, at, depth+1, true)
		if err != nil {
			// XML parse failed. Flag as leak only if it looks like a tag.
			if looksStructuredAfterFailedParse(trimmed) {
				return []string{at}
			}
			if leaks(value) || hiddenByEncoding(value) {
				return []string{at}
			}
			return nil
		}
		if xmlLeaks != nil {
			return xmlLeaks
		}
		// XML parsed successfully with no leaks in structure. Check the value as
		// written, and its character data joined and spaced, for a secret split
		// over elements or text outside them.
		if xmlSplitLeaks(value, true) {
			return []string{at}
		}
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		if depth >= maxNestDepth {
			return []string{at}
		}
		var decoded string
		if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
			// The inner text of a JSON string is checked as the sanitizer checks it.
			if found := scanNested(decoded, at, depth+1); found != nil {
				return found
			}
		} else if looksStructuredAfterFailedParse(trimmed) {
			return []string{at}
		}
	}
	// Mirror of the embedded-document pass in nested: the prefix, with a marker
	// in place of the document, must not leak, and the document is checked as a
	// document.
	if hiddenByEncoding(value) {
		return []string{at}
	}
	if i := embeddedStart(value); i > 0 {
		if splitLeaks(value, hiddenByEncoding) {
			return []string{at}
		}
		prefix, rest := value[:i], value[i:]
		if leaks(prefix + embeddedMarker) {
			return []string{at}
		}
		if found := scanNested(rest, at, depth); found != nil {
			return found
		}
	}
	if leaks(value) {
		return []string{at}
	}
	return nil
}

// scanValueUnder is scanValue for a value that may sit under a personal field.
// repl is the placeholder of that field, or empty. Under a personal field every
// string must be the placeholder and every number must be gone, as the sanitizer
// leaves them. depth tracks nested document recursion.
func scanValueUnder(v any, at string, repl string, depth int) []string {
	switch value := v.(type) {
	case map[string]any:
		names := make([]string, 0, len(value))
		for name := range value {
			names = append(names, name)
		}
		sort.Strings(names)
		// A sibling name member names a credential or a personal field for the value
		// members beside it, which the sanitizer replaces (siblingRule).
		replacement, secret, hasSibling := siblingRule(value)
		var found []string
		for idx, name := range names {
			child := value[name]
			childPath := at + "/" + escapePointer(name)
			if leaks(name) {
				childPath = fmt.Sprintf("%s/<member %d>", at, idx)
				found = append(found, childPath)
			}
			key := normalizeName(name)
			if isSecretName(key) && child != nil && !isUsageCount(key, child) && !isRedacted(child) {
				found = append(found, childPath)
			}
			if hasSibling && siblingValueKeys[key] && siblingMismatch(child, replacement, secret) {
				found = append(found, childPath)
			}
			childRepl := repl
			if childRepl == "" {
				if replacement, ok := personalReplacement(key); ok {
					childRepl = replacement
				}
			}
			found = append(found, scanValueUnder(child, childPath, childRepl, depth)...)
		}
		return found
	case []any:
		var found []string
		for i, child := range value {
			found = append(found, scanValueUnder(child, fmt.Sprintf("%s/%d", at, i), repl, depth)...)
		}
		return found
	case json.Number:
		if repl != "" {
			return []string{at}
		}
	case string:
		if repl != "" && value != repl {
			return []string{at}
		}
		// Check for nested documents in string values.
		if nested := scanNested(value, at, depth); nested != nil {
			return nested
		}
	}
	return nil
}

// contentTypeOf returns the Content-Type header value from a header map, or
// empty string if not present.
func contentTypeOf(headers map[string]string) string {
	for name, value := range headers {
		if strings.EqualFold(name, "Content-Type") {
			return value
		}
	}
	return ""
}

// xmlDocLeaks walks an XML document or fragment string and returns the field paths
// of any leaks found, or nil if clean. It mirrors the sanitizer's xmlWalk logic
// but uses scanNested for character data and non-secret attribute values.
// depth tracks nested document recursion.
// fragment: when true, text outside the root is scanned as normal text (not flagged
// as "outside"), and a stray end tag at depth zero is a finding.
// Returns (leaks, parseError). parseError is non-nil if the XML failed to parse.
func xmlDocLeaks(text, at string, depth int, fragment bool) ([]string, error) {
	if depth >= maxNestDepth {
		return []string{at}, nil
	}
	dec := xml.NewDecoder(strings.NewReader(text))
	var stack []xmlLevel
	var found []string
	// origRuns collects the original pre-redaction character data runs and
	// attribute values for cross-boundary leak checking (rows AA, AT).
	var origRuns []string
	// attr marks whether each run in origRuns is an attribute value.
	// Attribute values are not read as value shapes across gaps, because
	// unrelated attribute values (numbers) would join into a phone shape.
	var attr []bool
	// elements counts the start tags, so a leaking element name is reported by
	// its position. outside is set by non-whitespace text outside the root (document mode only).
	elements := 0
	outside := false
	// pending is the character data of the current run, which is checked whole
	// when the next start or end tag comes or at the end, the same runs that the
	// sanitizer joins. Comments and other markup do not end a run.
	var pending strings.Builder
	hasPending := false
	flush := func() {
		if !hasPending {
			return
		}
		text := pending.String()
		pending.Reset()
		hasPending = false
		trimmed := strings.TrimSpace(text)
		if len(stack) == 0 {
			if trimmed != "" {
				if fragment {
					// In fragment mode, text outside any element is scanned as normal text.
					if nested := scanNested(text, at+"/text()", depth); nested != nil {
						found = append(found, nested...)
					}
				} else {
					outside = true
				}
			}
			return
		}
		level := stack[len(stack)-1]
		charPath := at + "/text()"
		switch {
		case level.secret:
			if trimmed != "" && trimmed != secretPlaceholder {
				found = append(found, charPath)
			}
		case level.personal != "":
			if trimmed != "" && trimmed != level.personal {
				found = append(found, charPath)
			}
		default:
			if nested := scanNested(text, charPath, depth); nested != nil {
				found = append(found, nested...)
			}
		}
		// Record non-blank run for cross-boundary check.
		if trimmed != "" {
			origRuns = append(origRuns, text)
			attr = append(attr, false)
		}
	}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			flush()
			// The sanitizer keeps no text outside the root of a document with elements.
			// In fragment mode this check is skipped; text outside is handled in flush.
			if !fragment && elements > 0 && outside {
				found = append(found, at+"/text()")
			}
			// Cross-boundary leak check (same as xmlWalk).
			if crossBoundaryLeak(origRuns, attr, nil) {
				found = append(found, at+"/<cross-run>")
			}
			return found, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			flush()
			elements++
			var level xmlLevel
			if len(stack) > 0 {
				level = stack[len(stack)-1]
			}
			name := normalizeName(t.Name.Local)
			level.secret = level.secret || isSecretName(name)
			if replacement, ok := personalReplacement(name); ok && level.personal == "" {
				level.personal = replacement
			}
			stack = append(stack, level)
			if leaks(t.Name.Local) {
				found = append(found, fmt.Sprintf("%s/<element %d>", at, elements))
			}
			// An element with more attributes than the sanitizer keeps is refused
			// whole there, so it is reported here and its attributes are not walked.
			attrs := t.Attr
			if countXMLAttrs(attrs) > maxXMLAttrs {
				found = append(found, at+"/<attributes>")
				attrs = nil
			}
			for idx, a := range attrs {
				if a.Name.Space == "xmlns" || (a.Name.Space == "" && a.Name.Local == "xmlns") {
					continue
				}
				// Record the original attribute value (non-blank) for cross-boundary check.
				if strings.TrimSpace(a.Value) != "" {
					origRuns = append(origRuns, a.Value)
					attr = append(attr, true)
				}
				key := normalizeName(a.Name.Local)
				// A leaking attribute name is reported by position, so the name is not
				// repeated in the path.
				attrPath := at + "/@" + escapePointer(a.Name.Local)
				if leaks(a.Name.Local) {
					attrPath = fmt.Sprintf("%s/<attribute %d>", at, idx)
					found = append(found, attrPath)
				}
				if isSecretName(key) && a.Value != secretPlaceholder {
					found = append(found, attrPath)
				}
				if replacement, ok := personalReplacement(key); ok && a.Value != replacement {
					found = append(found, attrPath)
				}
				if !isSecretName(key) {
					if nested := scanNested(a.Value, attrPath, depth); nested != nil {
						found = append(found, nested...)
					}
				}
			}
		case xml.EndElement:
			flush()
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			// Character data joins the pending run; flush checks it.
			pending.Write(t)
			hasPending = true
		case xml.Comment:
			// The sanitizer drops every comment, so any comment left in a route is
			// reported, whatever it says.
			found = append(found, at+"/comment()")
		case xml.Directive:
			// The sanitizer drops every directive, because a DTD can hold a secret.
			found = append(found, at+"/directive()")
		case xml.ProcInst:
			// The sanitizer drops every processing instruction.
			found = append(found, at+"/processing-instruction()")
		}
	}
}

// xmlTextLeaks reports whether a route's text, when its content type is XML,
// still holds a credential or personal value. It walks the document the way the
// sanitizer does: a secret or personal element's text must already be its
// placeholder, and so must a secret or personal attribute. A document that does
// not parse is reported, because its content cannot be checked.
func xmlTextLeaks(headers map[string]string, text string) bool {
	contentType := contentTypeOf(headers)
	if text == "" || kindOf(contentType, []byte(text)) != kindXML {
		return false
	}
	leaks, err := xmlDocLeaks(text, "", 0, false)
	if err != nil {
		// Unparsable XML in a route body is a leak.
		return true
	}
	// The text as written, and its character data joined and spaced, are checked
	// too, so a secret split over elements is caught.
	return len(leaks) > 0 || xmlSplitLeaks(text, true)
}

// scanSSE checks a text/event-stream body the way sseBody and sseBlock read it:
// CRLF is normalized, events are split on blank lines, and the data lines of an
// event are joined with a newline after one leading space is trimmed. Each data
// payload other than [DONE] is checked as a nested document, and every other line
// is checked as text. Paths name the event's text, never a value.
func scanSSE(text, at string) []string {
	var found []string
	for _, block := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		var data []string
		for _, line := range strings.Split(block, "\n") {
			payload, isData := strings.CutPrefix(line, "data:")
			if !isData {
				if nested := scanNested(line, at, 0); nested != nil {
					found = append(found, at)
				}
				continue
			}
			data = append(data, strings.TrimPrefix(payload, " "))
		}
		if len(data) == 0 {
			continue
		}
		payload := strings.Join(data, "\n")
		if payload == "[DONE]" {
			continue
		}
		if nested := scanNested(payload, at, 0); nested != nil {
			found = append(found, nested...)
		}
	}
	return found
}

// isRedacted reports whether a value is the placeholder a credential becomes.
func isRedacted(v any) bool {
	s, ok := v.(string)
	return ok && s == secretPlaceholder
}

// escapePointer escapes a name for use in a JSON pointer.
func escapePointer(s string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(s)
}

// hasLetterAndDigit reports whether a string holds both a letter and a digit.
func hasLetterAndDigit(s string) bool {
	return strings.ContainsAny(s, letterChars) && strings.ContainsAny(s, digitChars)
}

// allOf reports whether every character of s is in set, and whether s is not empty.
func allOf(s, set string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune(set, c) {
			return false
		}
	}
	return true
}

// marshalCompact writes JSON without the trailing newline an encoder adds, and
// without escaping the characters a fixture is likelier to contain as text.
func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
