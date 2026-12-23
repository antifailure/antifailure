package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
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

func pageCredential(req *http.Request) string {
	found := carriedNo
	see := func(value string) {
		switch judgeCredential(value) {
		case carriedYes:
			found = carriedYes
		case carriedUnknown:
			if found == carriedNo {
				found = carriedUnknown
			}
		}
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
				if v != "" && found == carriedNo {
					found = carriedUnknown
				}
			case keyHeader(name):
				see(v)
			}
		}
	}
	fields := func(values url.Values) {
		for name, vs := range values {
			for _, v := range vs {
				if keyField(name, v) {
					see(v)
				}
			}
		}
	}
	fields(req.URL.Query())

	mediaType, params, _ := mime.ParseMediaType(req.Header.Get("Content-Type"))
	// A gRPC body is a stream in both directions, and its credentials are headers.
	if req.Body == nil || strings.HasPrefix(mediaType, "application/grpc") {
		return found
	}
	const most = 8 << 20
	data, err := io.ReadAll(io.LimitReader(req.Body, most))
	req.Body = readCloser{io.MultiReader(bytes.NewReader(data), req.Body), req.Body}
	if err != nil || len(data) == most {
		if found == carriedNo {
			return carriedUnknown
		}
		return found
	}
	switch mediaType {
	case "application/x-www-form-urlencoded":
		if values, err := url.ParseQuery(string(data)); err == nil {
			fields(values)
		}
	case "application/json":
		var object map[string]any
		if json.Unmarshal(data, &object) == nil {
			for name, v := range object {
				// Any JSON object may have a field called key.
				if s, ok := v.(string); ok && !strings.EqualFold(name, "key") && keyField(name, s) {
					see(s)
				}
			}
		}
	case "multipart/form-data":
		reader := multipart.NewReader(bytes.NewReader(data), params["boundary"])
		for {
			part, err := reader.NextPart()
			if err != nil {
				break
			}
			// An upload to storage calls the name of the file its key.
			if value, err := io.ReadAll(part); err == nil && !strings.EqualFold(part.FormName(), "key") && keyField(part.FormName(), string(value)) {
				see(string(value))
			}
		}
	}
	return found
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
	if personsToken(value) {
		return carriedNo
	}
	return carriedYes
}

// personsToken is whether a value is a signed token issued to the person at the
// page, or to anybody, rather than to the application.
func personsToken(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return false
	}
	var claims struct {
		Role any `json:"role"`
		Sub  any `json:"sub"`
		Iss  any `json:"iss"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return false
	}
	switch claims.Role {
	case "service_role":
		return false
	case "anon", "authenticated":
		return true
	}
	sub, _ := claims.Sub.(string)
	// A server signs a token for itself with itself as the subject.
	return sub != "" && claims.Sub != claims.Iss
}
