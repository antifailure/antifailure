package airgap

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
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
		if len(via) > hops || !sameOrigin(next.URL, via[0].URL) {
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
	return r.StatusCode/100 == 3 && err == nil && sameOrigin(to, r.Request.URL) &&
		to.RequestURI() != r.Request.URL.RequestURI()
}

func sameOrigin(a, b *url.URL) bool {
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

// NoAnswer is why a request got no answer, without the address it was sent to.
// An address the application chose can hold a token, in its parameters or after
// the #, and an error ends in a report. A redirect whose address cannot be read
// fails before any rule for redirects is asked, with that address in its text.
func NoAnswer(err error) error {
	var asked *url.Error
	if errors.As(err, &asked) {
		err = asked.Err
	}
	if err != nil && strings.HasPrefix(err.Error(), "failed to parse Location header") {
		return errors.New("the answer was a redirect to an address that could not be read")
	}
	return err
}
