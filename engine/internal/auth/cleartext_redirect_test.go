package auth_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/auth"
)

// Where a credential may travel after the first request.
//
// The far end chooses where a redirect goes, and net/http carries the
// Authorization header to any address on the same host whatever its scheme. A
// control plane behind a proxy that has dropped the forwarded scheme believes
// its own address is plain HTTP, and when it redirected to that address the
// personal token followed in the clear.

// redirectWire answers every request itself, so nothing that uses it reaches a
// network, and keeps what it was asked to carry.
type redirectWire struct {
	mu    sync.Mutex
	seen  []*http.Request
	reply func(n int, req *http.Request) (*http.Response, error)
}

func (w *redirectWire) RoundTrip(req *http.Request) (*http.Response, error) {
	w.mu.Lock()
	w.seen = append(w.seen, req)
	n := len(w.seen)
	w.mu.Unlock()
	return w.reply(n, req)
}

func (w *redirectWire) requests() []*http.Request {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]*http.Request(nil), w.seen...)
}

func redirectAnswer(req *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func redirectTo(req *http.Request, status int, location string) *http.Response {
	res := redirectAnswer(req, status, ``)
	res.Header.Set("Location", location)
	return res
}

// redirectedOnce answers the first request with a redirect and every later one
// as a control plane that accepted it would.
func redirectedOnce(status int, location string) *redirectWire {
	return &redirectWire{reply: func(n int, req *http.Request) (*http.Response, error) {
		if n == 1 {
			return redirectTo(req, status, location), nil
		}
		return redirectAnswer(req, http.StatusOK,
			`{"login":"ada","access_token":"afu_granted","provider":"anthropic","token":"aft_minted"}`), nil
	}}
}

// redirectClientOn is the real client with only its transport replaced, so the
// redirect policy NewClient installs is the one under test.
func redirectClientOn(base string, w *redirectWire) *auth.Client {
	c := auth.NewClient(base)
	c.HTTP.Transport = w
	return c
}

func TestABearerTokenDoesNotFollowARedirectToPlainHTTP(t *testing.T) {
	ctx := context.Background()
	calls := map[string]struct {
		status int
		call   func(*auth.Client) error
	}{
		"whoami": {http.StatusFound, func(c *auth.Client) error {
			_, err := c.Whoami(ctx, "afu_personal_token")
			return err
		}},
		"logout": {http.StatusTemporaryRedirect, func(c *auth.Client) error {
			return c.Revoke(ctx, "afu_personal_token")
		}},
		// No bearer token on this one. What a 307 would carry into the clear
		// is the body, which is the device code, and what would come back the
		// same way is the token it is traded for.
		"the device code on its way to be traded": {http.StatusTemporaryRedirect, func(c *auth.Client) error {
			_, err := c.Poll(ctx, auth.Start{DeviceCode: "the-device-code", Interval: 1, ExpiresIn: 60},
				func(time.Duration) {}, nil)
			return err
		}},
		"a provider key on its way up": {http.StatusPermanentRedirect, func(c *auth.Client) error {
			_, err := c.SetProviderKey(ctx, "afu_personal_token", "anthropic", "sk-ant-the-key")
			return err
		}},
		"an engine token on its way down": {http.StatusTemporaryRedirect, func(c *auth.Client) error {
			_, err := c.CreateEngineToken(ctx, "afu_personal_token", "ci")
			return err
		}},
	}
	// The last is there because the rule is https, which is not the same rule
	// as anything but http.
	locations := map[string]string{
		"the same host":                 "http://cp.example.test/elsewhere",
		"the same host on another port": "http://cp.example.test:8080/elsewhere",
		"another host":                  "http://other.example.test/elsewhere",
		"a scheme that is not http":     "ftp://cp.example.test/elsewhere",
	}
	for name, tc := range calls {
		for where, location := range locations {
			t.Run(name+" sent on to "+where, func(t *testing.T) {
				w := redirectedOnce(tc.status, location)
				err := tc.call(redirectClientOn("https://cp.example.test", w))

				seen := w.requests()
				require.Len(t, seen, 1, "the redirect was followed, and a second request left for %s", location)
				require.Equal(t, "https", seen[0].URL.Scheme)
				require.Error(t, err)
				require.Contains(t, err.Error(), "not https")
				require.NotContains(t, err.Error(), "afu_personal_token")
				require.NotContains(t, err.Error(), "sk-ant-the-key")
				require.NotContains(t, err.Error(), "the-device-code")
			})
		}
	}
}

// The refusal is of plain HTTP, not of redirects. A control plane that moves a
// route and stays on TLS is followed as it always was, token and all.
func TestARedirectThatStaysOnTLSIsFollowed(t *testing.T) {
	w := redirectedOnce(http.StatusTemporaryRedirect, "https://cp.example.test/v2/whoami")
	id, err := redirectClientOn("https://cp.example.test", w).Whoami(context.Background(), "afu_personal_token")

	require.NoError(t, err)
	require.Equal(t, "ada", id.Login)
	seen := w.requests()
	require.Len(t, seen, 2)
	require.Equal(t, "/v2/whoami", seen[1].URL.Path)
	require.Equal(t, "Bearer afu_personal_token", seen[1].Header.Get("Authorization"))
}

// A control plane under development answers on this machine over plain HTTP.
// Its redirects stay on this machine too, under either of its two names, and a
// refusal of everything that is not https would have ended local development.
func TestARedirectOnThisMachineIsFollowedOverPlainHTTP(t *testing.T) {
	for base, location := range map[string]string{
		"http://localhost:3000": "http://127.0.0.1:3000/v2/whoami",
		"http://127.0.0.1:3000": "http://localhost:3000/v2/whoami",
	} {
		w := redirectedOnce(http.StatusTemporaryRedirect, location)
		id, err := redirectClientOn(base, w).Whoami(context.Background(), "afu_personal_token")

		require.NoError(t, err, base)
		require.Equal(t, "ada", id.Login, base)
		require.Len(t, w.requests(), 2, base)
	}
}

// This machine is where a request may begin in plain HTTP, not a licence to
// carry on in it: a redirect from here to plain HTTP on another machine is the
// same step down as one from TLS.
func TestARedirectOffThisMachineToPlainHTTPIsRefused(t *testing.T) {
	w := redirectedOnce(http.StatusTemporaryRedirect, "http://cp.example.test/v1/whoami")
	_, err := redirectClientOn("http://localhost:3000", w).Whoami(context.Background(), "afu_personal_token")

	require.Len(t, w.requests(), 1, "the redirect was followed")
	require.Error(t, err)
	require.Contains(t, err.Error(), "not https")
}

// The policy refuses the step down and nothing else. A request that left this
// machine over plain HTTP has already put its credential on the wire, so
// refusing its redirects would protect nothing, and whether such a request may
// be sent at all is not the policy's decision.
//
// That stays true when the redirect passes through TLS on its way: what
// decides is how the request began, because that is when the credential was
// first exposed.
//
// Asked of the client itself, because what is under test is its redirect
// policy and not which addresses the calls built on it accept.
func TestARequestThatBeganOverPlainHTTPIsFollowedAsBefore(t *testing.T) {
	for name, hops := range map[string][]string{
		"straight on":   {"http://cp.internal.test/v2/whoami"},
		"by way of TLS": {"https://cp.internal.test/v1/whoami", "http://cp.internal.test/v2/whoami"},
	} {
		w := &redirectWire{reply: func(n int, req *http.Request) (*http.Response, error) {
			if n <= len(hops) {
				return redirectTo(req, http.StatusTemporaryRedirect, hops[n-1]), nil
			}
			return redirectAnswer(req, http.StatusOK, `{"login":"ada"}`), nil
		}}
		c := redirectClientOn("http://cp.internal.test", w)

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, c.BaseURL+"/v1/whoami", nil)
		require.NoError(t, err, name)
		res, err := c.HTTP.Do(req)

		require.NoError(t, err, name)
		require.NoError(t, res.Body.Close(), name)
		require.Equal(t, http.StatusOK, res.StatusCode, name)
		require.Len(t, w.requests(), len(hops)+1, name)
	}
}

// A client with a redirect policy of its own no longer has net/http's limit of
// ten, so the policy has to keep one. A control plane that redirects to itself
// without end is asked ten times and no more.
func TestARedirectLoopIsStoppedAfterTenRequests(t *testing.T) {
	w := &redirectWire{reply: func(n int, req *http.Request) (*http.Response, error) {
		if n > 20 {
			return nil, errors.New("the loop was still being followed after twenty requests")
		}
		return redirectTo(req, http.StatusTemporaryRedirect, "https://cp.example.test/again"), nil
	}}
	_, err := redirectClientOn("https://cp.example.test", w).Whoami(context.Background(), "afu_personal_token")

	require.Error(t, err)
	require.Len(t, w.requests(), 10)
}
