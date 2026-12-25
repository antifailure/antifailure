package airgap

import (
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
