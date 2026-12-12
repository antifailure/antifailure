package mockpack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"regexp"
	"sort"
	"strings"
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
	// such as a token, an email address or a signed URL parameter.
	Patterns int
}

// maxBodyBytes is the largest response a route keeps. A larger one is usually
// a file or a listing, and a cut JSON document is not a fixture at all.
const maxBodyBytes = 256 << 10

// secretPlaceholder replaces a credential. It is a word rather than an empty
// value, so a reader of the fixture can see that something was removed.
const secretPlaceholder = "REDACTED"

// secretFragments mark a field name as holding a credential when they appear
// anywhere in the normalized name, so access_token, clientSecret and
// x-api-token are all caught.
var secretFragments = []string{
	"token", "secret", "password", "passwd", "apikey", "authorization", "cookie",
	"credential", "privatekey", "signature", "bearer", "sessionid", "jwt",
}

// secretNames mark a field name as a credential only when they are the whole
// normalized name. "key" and "auth" appear inside too many innocent names to
// match them as fragments.
var secretNames = map[string]bool{
	"key": true, "accesskey": true, "secretkey": true, "clientkey": true, "auth": true,
}

// personalNames replace a string value by field name, with a value that is
// obviously fake. A field named just "name" is not here: model names and bucket
// names are called that.
var personalNames = map[string]string{
	"email": "user@example.test", "emailaddress": "user@example.test", "mail": "user@example.test",
	"phone": "+15555550100", "phonenumber": "+15555550100", "mobile": "+15555550100", "tel": "+15555550100",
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
// the value it removed.
type valueRule struct {
	re          *regexp.Regexp
	replacement string
}

var valueRules = []valueRule{
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`), secretPlaceholder},
	{regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`), "REDACTED.JWT"},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}`), secretPlaceholder},
	{regexp.MustCompile(`\b(?:sk|pk|rk)_(?:live|test)_[A-Za-z0-9]{8,}`), secretPlaceholder},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), secretPlaceholder},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}|\bgithub_pat_[A-Za-z0-9_]{20,}`), secretPlaceholder},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), secretPlaceholder},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{3,}`), "Bearer REDACTED"},
	{regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`), "user@example.test"},
}

// urlPattern finds a URL inside free text. A query string runs to whitespace or
// the quote that closes it.
var urlPattern = regexp.MustCompile(`https?://[^\s"'<>]+`)

// Shapes that identify a path segment as a record id rather than a name.
var (
	uuidSegment  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	hexSegment   = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	digitSegment = regexp.MustCompile(`^[0-9]{8,}$`)
)

// Sanitize returns the response body with credentials and personal data
// removed, and counts what it replaced. A JSON body keeps its structure, a text
// body keeps its text, and a type that is neither returns nothing, because
// there is no safe way to keep it.
//
// The field name is checked before the value, so a credential is removed even
// when the value would not match any pattern. The patterns then run over every
// remaining string, so a token in a field called note is removed too.
func Sanitize(contentType string, body []byte) ([]byte, Redactions) {
	var report Redactions
	switch kindOf(contentType, body) {
	case kindJSON:
		if !json.Valid(body) {
			return []byte(redactText(string(body), &report)), report
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		var value any
		if err := dec.Decode(&value); err != nil {
			return []byte(redactText(string(body), &report)), report
		}
		clean, err := marshalCompact(redactValue(value, &report))
		if err != nil {
			return nil, report
		}
		return clean, report
	case kindText:
		return []byte(redactText(string(body), &report)), report
	}
	return nil, report
}

// bodyKind says how a response body is kept.
type bodyKind int

const (
	kindUnknown bodyKind = iota
	kindJSON
	kindText
)

// kindOf reads a response's content type. Only JSON and text are kept. A
// text/plain body that is valid JSON is kept as JSON, because a provider that
// labels its JSON as plain text is still returning JSON.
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
	case strings.HasPrefix(mediaType, "text/"),
		mediaType == "application/xml",
		mediaType == "application/x-www-form-urlencoded":
		return kindText
	}
	return kindUnknown
}

// redactValue walks a decoded JSON value and sanitizes every string in it.
func redactValue(v any, report *Redactions) any {
	switch value := v.(type) {
	case map[string]any:
		for name, inner := range value {
			value[name] = redactField(name, inner, report)
		}
		return value
	case []any:
		for i, inner := range value {
			value[i] = redactValue(inner, report)
		}
		return value
	case string:
		return redactText(value, report)
	}
	return v
}

// redactField decides what a single object member becomes. The name is checked
// first, so a credential or a personal field is replaced whatever its value
// looks like.
func redactField(name string, v any, report *Redactions) any {
	key := normalizeName(name)
	if v == nil {
		return nil
	}
	if isSecretName(key) && !isUsageCount(key, v) {
		report.Secrets++
		switch v.(type) {
		case json.Number, bool:
			return nil
		default:
			return secretPlaceholder
		}
	}
	if replacement, ok := personalNames[key]; ok {
		if _, isString := v.(string); isString {
			report.Personal++
			return replacement
		}
	}
	return redactValue(v, report)
}

// isUsageCount reports whether a value under a secret-looking name is only a
// count of tokens, such as prompt_tokens in a usage block. Those are numbers a
// client reads, and a null there would be a new wrong shape rather than a
// removed secret.
func isUsageCount(key string, v any) bool {
	_, isNumber := v.(json.Number)
	return isNumber && strings.HasSuffix(key, "tokens")
}

func isSecretName(key string) bool {
	if secretNames[key] {
		return true
	}
	for _, fragment := range secretFragments {
		if strings.Contains(key, fragment) {
			return true
		}
	}
	return false
}

// normalizeName lowercases a field name and drops the separators, so that
// access_token, access-token and accessToken all read as one name.
func normalizeName(name string) string {
	lower := strings.ToLower(name)
	return strings.NewReplacer("-", "", "_", "").Replace(lower)
}

// redactText removes credentials and personal data from free text. The URL
// step runs first so that the query parameters of a signed URL are handled as
// parameters, and the value patterns then catch anything else in the text.
func redactText(s string, report *Redactions) string {
	s = redactSignedURLs(s, report)
	for _, rule := range valueRules {
		s = rule.re.ReplaceAllStringFunc(s, func(string) string {
			report.Patterns++
			return rule.replacement
		})
	}
	return s
}

// redactSignedURLs replaces the value of every sensitive query parameter in a
// URL, and keeps the rest of the URL, so the fixture still shows what was asked
// for without the credential that authorised it.
func redactSignedURLs(s string, report *Redactions) string {
	return urlPattern.ReplaceAllStringFunc(s, func(raw string) string {
		base, query, hasQuery := strings.Cut(raw, "?")
		if !hasQuery {
			return raw
		}
		query, fragment, hasFragment := strings.Cut(query, "#")
		params := strings.Split(query, "&")
		for i, pair := range params {
			name, _, hasValue := strings.Cut(pair, "=")
			if !hasValue {
				continue
			}
			if isSensitiveParam(name) {
				params[i] = name + "=" + secretPlaceholder
				report.Patterns++
			}
		}
		out := base + "?" + strings.Join(params, "&")
		if hasFragment {
			out += "#" + fragment
		}
		return out
	})
}

// isSensitiveParam reports whether a query parameter carries a credential. The
// "sig" fragment covers signature as well as the short signed-URL forms.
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

// BuildPack turns recordings of one host into a pack that answers the same
// requests with the same responses. Each route is literal, so a recorded body
// that happens to contain brace text comes back as it was recorded.
//
// The warnings say in plain words what was kept less of than was recorded: a
// body that was dropped, a type that was not kept, and a repeated request whose
// later recordings were left out. An error means the host is not a bare name or
// that no recording could be turned into a route.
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
		path, _, _ := strings.Cut(rec.Path, "?")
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
	return pack, warnings, nil
}

// fillAnswer sets a route's response from a recording and returns warnings for
// anything that could not be kept. A route with no body is left bodyless and is
// not literal, because Parse refuses a literal route with nothing to answer.
func fillAnswer(route *Route, rec Recording, label string) []string {
	if len(rec.Body) == 0 && !rec.Truncated {
		return nil
	}
	if rec.Truncated || len(rec.Body) > maxBodyBytes {
		return []string{fmt.Sprintf(
			"%s: the recorded body was cut short or is over 256 KiB, so no body was kept", label)}
	}
	kind := kindOf(rec.ContentType, rec.Body)
	if kind == kindUnknown {
		what := fmt.Sprintf("the recorded type %q", mediaTypeOf(rec.ContentType))
		if rec.ContentType == "" {
			what = "a response with no content type"
		}
		return []string{fmt.Sprintf("%s: %s is binary or not one a fixture can hold, so no body was kept", label, what)}
	}
	clean, _ := Sanitize(rec.ContentType, rec.Body)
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

	if mediaType := mediaTypeOf(rec.ContentType); mediaType != "application/json" {
		route.Headers = map[string]string{
			"Content-Type": strings.NewReplacer("\r", "", "\n", "").Replace(rec.ContentType),
		}
	}
	return nil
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
