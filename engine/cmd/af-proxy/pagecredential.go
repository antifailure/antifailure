package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// What a page carried to a provider's sandbox.
//
// The sidecar replaces a service's credential under a sandbox rule and gives the
// browser none. A page can still have one: an application that hands its own secret
// key to its front end sends it from there, and it reaches the provider as it is. So
// a request of the browser's under a sandbox rule is recorded as carrying one, as
// carrying none, or as one the sidecar could not tell. The value is never recorded.
const (
	carriedYes     = "yes"
	carriedNo      = "no"
	carriedUnknown = "unknown"
)

// notePageCredential records what a page carried, under a sandbox rule only. It
// leaves the body as it found it.
func (p *proxy) notePageCredential(rec *record, req *http.Request, d policy.Decision) {
	if p.parent == nil || d.Mode != schema.ModeSandbox {
		return
	}
	rec.Credential = pageCredential(req)
}

// pageCredential answers no only when every part of the request where a credential
// can be was read and understood. Whatever was not is unknown.
func pageCredential(req *http.Request) string {
	seen, understood := false, true
	see := func(value string) {
		switch judgeCredential(value) {
		case carriedYes:
			seen = true
		case carriedUnknown:
			understood = false
		}
	}
	answer := func() string {
		switch {
		case seen:
			return carriedYes
		case understood:
			return carriedNo
		}
		return carriedUnknown
	}
	for name, values := range req.Header {
		name = strings.ToLower(name)
		for _, v := range values {
			switch {
			case name == "authorization":
				for _, part := range authorizationParts(v) {
					see(part)
				}
			// Algolia issues search keys for pages and admin keys for servers, and
			// nothing in either says which it is.
			case name == "x-algolia-api-key":
				understood = understood && v == ""
			case keyHeader(name):
				see(v)
			}
		}
	}
	fields := func(raw string) bool {
		values, err := url.ParseQuery(raw)
		for name, vs := range values {
			for _, v := range vs {
				if keyField(name, v) {
					see(v)
				}
			}
		}
		return err == nil
	}
	understood = fields(req.URL.RawQuery) && understood

	if req.Body == nil || req.Body == http.NoBody {
		return answer()
	}
	mediaType, params, _ := mime.ParseMediaType(req.Header.Get("Content-Type"))
	// A gRPC body is a stream in both directions, and waiting for its end would hold
	// up the answer it is waiting for.
	if strings.HasPrefix(mediaType, "application/grpc") {
		understood = false
		return answer()
	}
	const most = 8 << 20
	data, err := io.ReadAll(io.LimitReader(req.Body, most))
	req.Body = readCloser{io.MultiReader(bytes.NewReader(data), req.Body), req.Body}
	if len(data) == 0 && err == nil {
		return answer()
	}
	if encoding := strings.TrimSpace(req.Header.Get("Content-Encoding")); err != nil || len(data) == most ||
		(encoding != "" && !strings.EqualFold(encoding, "identity")) {
		understood = false
		return answer()
	}
	switch {
	case mediaType == "application/x-www-form-urlencoded":
		understood = fields(string(data)) && understood
	case mediaType == "application/json", strings.HasSuffix(mediaType, "+json"):
		understood = walkJSON(data, see) && understood
	case mediaType == "multipart/form-data":
		understood = walkMultipart(data, params["boundary"], see) && understood
	default:
		understood = false
	}
	return answer()
}

const (
	// jsonDeepest and jsonMost bound a walk through a page's JSON. What is past them
	// was not looked at.
	jsonDeepest = 64
	jsonMost    = 200_000
)

// walkJSON shows every string whose name says it is a key, however deep it is, and
// reports whether it saw the whole document.
func walkJSON(data []byte, see func(string)) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	// names holds, for each object or array that is open, the field being read.
	type level struct {
		object, value bool
		field         string
	}
	var open []level
	for count := 0; ; count++ {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return len(open) == 0 && count > 0
		}
		if err != nil || count > jsonMost || len(open) > jsonDeepest {
			return false
		}
		top := len(open) - 1
		if delim, ok := token.(json.Delim); ok {
			if delim == '}' || delim == ']' {
				open = open[:top]
				if top--; top >= 0 {
					open[top].value = false
				}
				continue
			}
			open = append(open, level{object: delim == '{'})
			// A list under a key's name is a list of keys.
			if delim == '[' && top >= 0 {
				open[top+1].field = open[top].field
			}
			continue
		}
		text, isText := token.(string)
		if top < 0 {
			continue
		}
		if open[top].object && !open[top].value {
			open[top].field, open[top].value = text, true
			continue
		}
		// Any object may have a field called key.
		if name := open[top].field; isText && !strings.EqualFold(name, "key") && keyField(name, text) {
			see(text)
		}
		open[top].value = false
	}
}

// walkMultipart does the same for a form with parts. A file is not looked into.
func walkMultipart(data []byte, boundary string, see func(string)) bool {
	reader := multipart.NewReader(bytes.NewReader(data), boundary)
	whole := true
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return whole
		}
		if err != nil {
			return false
		}
		value, err := io.ReadAll(part)
		if err != nil {
			return false
		}
		if part.FileName() != "" {
			whole = false
			continue
		}
		// An upload to storage calls the name of the file its key.
		if !strings.EqualFold(part.FormName(), "key") && keyField(part.FormName(), string(value)) {
			see(string(value))
		}
	}
}

type readCloser struct {
	io.Reader
	io.Closer
}

// keyHeader is whether a header is where a provider reads its key. The rule's own
// places, which applySandbox writes, are among them.
func keyHeader(name string) bool {
	switch name {
	case "x-api-key", "api-key", "apikey", "x-auth-token", "x-access-token", "private-token", "x-auth-key":
		return true
	}
	for _, end := range []string{"-api-key", "-apikey", "-access-token", "-server-token", "-auth-token", "-secret-key", "-secret", "-subscription-key"} {
		if strings.HasSuffix(name, end) {
			return true
		}
	}
	return false
}

// keyField is whether a query or body field holds a key. "key" by itself is a common
// word, so what it holds has to look like one.
func keyField(name, value string) bool {
	switch strings.ToLower(strings.ReplaceAll(name, "-", "_")) {
	case "api_key", "apikey", "api_token", "api_secret", "access_token", "auth_token", "client_secret", "secret", "secret_key", "private_key":
		return true
	case "key":
		return len(value) >= 16 && !strings.ContainsAny(value, "/ ") && strings.ContainsAny(value, "0123456789")
	}
	return false
}

// authorizationParts are the values in an Authorization header. In a Basic login the
// secret is the password, or the user when there is no password, as Stripe has it.
func authorizationParts(v string) []string {
	scheme, rest, ok := strings.Cut(strings.TrimSpace(v), " ")
	if !ok {
		return []string{v}
	}
	if !strings.EqualFold(scheme, "basic") {
		return []string{rest}
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rest))
	if err != nil {
		return []string{rest}
	}
	user, password, _ := strings.Cut(string(raw), ":")
	if password == "" {
		return []string{user}
	}
	return []string{password}
}

// publicKeys are how the keys begin that a provider issues for a page to carry.
var publicKeys = []string{"pk_test_", "pk.", "sb_publishable_", "phc_"}

// judgeCredential is whether a value is one a page should not have.
func judgeCredential(value string) string {
	value = strings.TrimSpace(value)
	switch strings.ToLower(value) {
	// What a page sends when it was given no key.
	case "", "undefined", "null", "none", "bearer":
		return carriedNo
	}
	for _, p := range publicKeys {
		if strings.HasPrefix(value, p) {
			return carriedNo
		}
	}
	return judgeToken(value)
}

// judgeToken tells a signed token of a person's from one of a machine's by what it
// says about itself. Most say neither, and then nobody can tell. A value that is no
// such token is a key.
func judgeToken(value string) string {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return carriedYes
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return carriedYes
	}
	var claims map[string]any
	if json.Unmarshal(payload, &claims) != nil {
		return carriedYes
	}
	text := func(name string) string { s, _ := claims[name].(string); return s }
	sub, role := text("sub"), text("role")
	switch {
	case role == "service_role", role == "supabase_admin",
		text("gty") == "client-credentials", text("grant_type") == "client_credentials",
		strings.HasSuffix(sub, "@clients"), strings.HasSuffix(text("email"), ".gserviceaccount.com"),
		sub != "" && (sub == text("client_id") || sub == text("azp") || sub == text("iss")):
		return carriedYes
	case role == "anon":
		// Issued for pages.
		return carriedNo
	case sub == "":
		return carriedUnknown
	}
	// What only a person who signed in has.
	for _, name := range []string{"email", "preferred_username", "given_name", "nonce", "auth_time", "amr", "sid", "session_id"} {
		if claims[name] != nil {
			return carriedNo
		}
	}
	if role == "authenticated" {
		return carriedNo
	}
	return carriedUnknown
}
