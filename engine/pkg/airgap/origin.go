package airgap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// SameOriginClient is Client for an address that the code under test answers.
//
// The engine asks those addresses itself, on somebody's own machine or in their
// CI, and not from behind the environment's network rules. An ordinary client
// goes wherever a redirect says, so a page in a pull request could make the
// engine ask any address that machine can reach: a cloud machine's metadata, or
// a service on the private network.
//
// This one follows a redirect only to the scheme, host and port it was first
// sent to, and at most hops times. Any other redirect is the answer: the caller
// gets the 3xx itself, and nothing is asked of the place it names. With hops 0
// every first answer is the answer.
//
// Another place is any other scheme, name or port: https instead of http, a
// second port of the same machine, and localhost beside 127.0.0.1. Names are
// compared and not the addresses behind them, so this keeps a request at the
// name it was sent to and does not say what that name leads to.
func SameOriginClient(site Site, timeout time.Duration, hops int) *http.Client {
	c := Client(site, timeout)
	c.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) > hops || !SameOrigin(next.URL, via[0].URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return c
}

// LeadsInside reports whether an answer is a redirect to another address at the
// same place, which SameOriginClient would follow. One to the address that was
// asked is a loop and leads nowhere.
func LeadsInside(r *http.Response) bool {
	to, err := r.Location()
	return r.StatusCode/100 == 3 && err == nil && SameOrigin(to, r.Request.URL) &&
		to.RequestURI() != r.Request.URL.RequestURI()
}

// SameOrigin reports whether two addresses are at the same scheme, name and port.
func SameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) && portOf(a) == portOf(b)
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// NoAnswer is why a request got no answer, in words of our own.
//
// The text of the original error is not safe to report. It holds the address,
// which the application may have chosen with a token in it, and Go quotes an
// answer it cannot read, such as a broken header that is a cookie. So the kinds
// that are known get their words, and everything else one general sentence. A
// cancelled or late request can still be told with errors.Is.
func NoAnswer(err error) error {
	if err == nil {
		return nil
	}
	var asked *url.Error
	parsing := false
	if errors.As(err, &asked) {
		parsing = asked.Op == "parse"
		err = asked.Err
	}
	var late net.Error
	var name *net.DNSError
	text := err.Error()
	switch {
	case errors.Is(err, ErrSealed):
		// The guard's own words. They name the host and never a path.
		return err
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("the request was stopped: %w", context.Canceled)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("no answer in time: %w", context.DeadlineExceeded)
	case errors.As(err, &late) && late.Timeout():
		return errors.New("no answer in time")
	case errors.As(err, &name):
		return errors.New("the host name was not found")
	case WasRefused(err):
		return errors.New("connection refused")
	case WasReset(err):
		return errors.New("the connection was reset")
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return errors.New("the connection ended before the answer did")
	case parsing:
		return errors.New("the address is not valid")
	case strings.HasPrefix(text, "failed to parse Location header"):
		return errors.New("the answer was a redirect to an address that could not be read")
	case strings.Contains(text, "malformed"):
		return errors.New("the answer was not valid HTTP")
	}
	return errors.New("the request got no answer that could be read")
}

// WasRefused reports whether nothing listens at the address that was asked.
func WasRefused(err error) bool { return hasNumber(err, syscall.ECONNREFUSED, 10061) }

// WasReset reports whether the other side cut the connection.
func WasReset(err error) bool { return hasNumber(err, syscall.ECONNRESET, 10054) }

// hasNumber looks for a failure by the number that Unix gives it and the one that
// Windows gives it. On Windows, package syscall has the Unix names with numbers that
// the system never returns, so errors.Is does not find them there.
func hasNumber(err error, unix, windows syscall.Errno) bool {
	var code syscall.Errno
	return errors.As(err, &code) && (code == unix || code == windows)
}
