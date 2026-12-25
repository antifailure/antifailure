package policy

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// ParseRequest turns a method and a URL into a request the engine can decide.
//
// It lives here rather than beside a caller because more than one thing now
// asks the policy about a hypothetical request: the command line, and the MCP
// server on behalf of a model. Two parsers would eventually disagree about
// what "api.stripe.com/v1" means, and the one that disagreed would be
// answering a different question than the one it was asked.
//
// The error is a plain one, deliberately. This package is compiled into the
// sidecar image and has no dependencies beyond the standard library and the
// schema, which is what lets the sidecar and af net explain share a decision
// rather than reimplement it. Callers that want a coded error wrap this one.
//
// It is strict about the URL because a typo that parsed as a relative path
// would be explained against an empty host, and the answer would be
// confidently wrong rather than obviously wrong.
func ParseRequest(method, raw string) (Request, error) {
	var req Request
	method, err := ParseMethod(method, raw)
	if err != nil {
		return req, err
	}

	if !strings.Contains(raw, "://") {
		// A bare host is what people type, so accept it rather than refusing
		// on a technicality, and assume the scheme the environment mostly
		// speaks.
		raw = "https://" + raw
	}
	// secret.ParseURL, and the address redacted below, because the caller
	// passes these errors on and a URL is where people put a token.
	u, err := secret.ParseURL(raw)
	if err != nil {
		return req, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return req, fmt.Errorf("the scheme %q is not http or https", u.Scheme)
	}
	if u.Hostname() == "" {
		return req, fmt.Errorf("%q names no host", secret.RedactURL(raw))
	}
	// A pattern is not a destination, and matching its star as a literal label
	// answers for a host no request can carry.
	if strings.Contains(u.Hostname(), "*") {
		return req, fmt.Errorf("%q is a pattern, and a request goes to one host", u.Hostname())
	}

	req.Host = u.Hostname()
	req.Method = method
	req.TLS = u.Scheme == "https"
	req.Path = u.EscapedPath()
	if req.Path == "" {
		req.Path = "/"
	}
	if p := u.Port(); p != "" {
		n, convErr := strconv.Atoi(p)
		if convErr != nil || n <= 0 || n > 65535 {
			return req, fmt.Errorf("the port %q is not valid", p)
		}
		req.Port = n
	}
	return req, nil
}

// ParseMethod returns method in upper case, or says why it is not a method.
//
// raw is the address given with it, read to tell a reader who passed the two
// the other way round that they did, and to refuse an address that is itself
// a method such as GET, because no host is called that.
//
// The refusal never repeats what it refused. The commonest thing to find in
// the method's place is the address, given first, and the address is where a
// password or a token is: "af net explain" printed one whole, upper cased, to
// the terminal and to any build log, because only the address was redacted.
func ParseMethod(method, raw string) (string, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	raw = strings.ToUpper(strings.TrimSpace(raw))
	if commonMethods[raw] {
		return "", errors.New("the address is a method such as GET or POST, and no host is called that, so the two look the wrong way round")
	}
	if methodShaped(method) {
		return method, nil
	}
	if methodShaped(raw) {
		return "", errors.New("the method is not an HTTP method such as GET or POST, and the address is one, so the two look the wrong way round")
	}
	return "", errors.New("the method is not an HTTP method, which is one word such as GET or POST")
}

// methodShaped is ValidMethod without the dot and the #. RFC 9110 lets a
// method hold both, but no registered method does, and a host name, an IP
// address or an address with a fragment holds one and is otherwise a token.
// Accepting them took "api.example.com GET" for the method API.EXAMPLE.COM
// sent to a host called GET.
func methodShaped(method string) bool {
	return ValidMethod(method) && !strings.ContainsAny(method, ".#")
}

// commonMethods are the methods of RFC 9110 and PATCH. One in the address's
// place is a method given second, never a host.
var commonMethods = map[string]bool{
	"GET": true, "HEAD": true, "POST": true, "PUT": true, "DELETE": true,
	"CONNECT": true, "OPTIONS": true, "TRACE": true, "PATCH": true,
}

// ValidMethod reports whether method is one a request can carry: a token, as
// RFC 9110 defines a method, made of letters, digits and the marks
// !#$%&'*+-.^_`|~ and nothing else. Go's net/http holds a request to the same
// rule when it sends one and when it reads one, so a method outside it is not
// one the sidecar can be asked about.
//
// The rule is also what keeps a credential in an address from being printed
// as a method. Every part of an address that can carry one is introduced by a
// character a token cannot hold: the scheme ends in a colon, the user
// information in an @, the path starts with a slash and the query with a
// question mark. ParseMethod also refuses a dot and a #, which a bare host
// holds.
func ValidMethod(method string) bool {
	if method == "" {
		return false
	}
	for i := 0; i < len(method); i++ {
		c := method[i]
		if ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') {
			continue
		}
		if !strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)) {
			return false
		}
	}
	return true
}
