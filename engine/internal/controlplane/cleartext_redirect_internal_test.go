package controlplane

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// Where a token may travel after the first request.
//
// New refuses a plain HTTP address, and a redirect is an address the far end
// picks instead. net/http carries the Authorization header to any address on
// the same host whatever its scheme. A control plane behind a proxy that has
// dropped the forwarded scheme believes its own address is plain HTTP, and
// when it redirected to that address the engine's token followed in the clear.
//
// These are in the package rather than beside it because the policy rides on
// the clients New builds for itself, and a test that supplies Options.HTTP
// replaces exactly the thing being tested.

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
		return redirectAnswer(req, http.StatusOK, `{"env_id":"af-1","id":"art_1","token":"aft_minted"}`), nil
	}}
}

// tokenClientOn is the client New builds for production with only the
// transports replaced, so the redirect policy is the installed one.
func tokenClientOn(t *testing.T, base string, w *redirectWire) *Client {
	t.Helper()
	c, err := New(Options{BaseURL: base, Token: "aft_engine_token", Redactor: redact.New()})
	require.NoError(t, err)
	c.http.Transport = w
	c.upload.Transport = w
	return c
}

func TestAnEngineTokenDoesNotFollowARedirectToPlainHTTP(t *testing.T) {
	ctx := context.Background()
	calls := map[string]struct {
		status int
		call   func(*Client) error
	}{
		"a read": {http.StatusFound, func(c *Client) error {
			_, err := c.Pull(ctx, "af-1")
			return err
		}},
		"a batch of events": {http.StatusTemporaryRedirect, func(c *Client) error {
			_, err := c.Send(ctx, []Event{{ID: "evt_1", Type: "environment.ready", EnvID: "af-1"}})
			return err
		}},
		// The body is one that cannot be read twice, as a file being uploaded
		// is, and net/http does not repeat such a request for a 307. It does
		// follow a 302, as a GET with the same Authorization header.
		"a recording": {http.StatusFound, func(c *Client) error {
			_, err := c.UploadArtifact(ctx, ArtifactUpload{
				EnvID: "af-1", RunID: "run_1", Kind: "video", ContentType: "video/webm", Size: 4,
			}, io.LimitReader(strings.NewReader("webm"), 4))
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
				err := tc.call(tokenClientOn(t, "https://cp.example.test", w))

				seen := w.requests()
				require.Len(t, seen, 1, "the redirect was followed, and a second request left for %s", location)
				require.Equal(t, "https", seen[0].URL.Scheme)
				require.Error(t, err)
				require.Contains(t, err.Error(), "not https")
				require.NotContains(t, err.Error(), "aft_engine_token")
			})
		}
	}
}

// The refusal is of plain HTTP, not of redirects. A control plane that moves a
// route and stays on TLS is followed as it always was, token and all.
func TestARedirectThatStaysOnTLSIsFollowed(t *testing.T) {
	w := redirectedOnce(http.StatusTemporaryRedirect, "https://cp.example.test/v2/environments/af-1")
	env, err := tokenClientOn(t, "https://cp.example.test", w).Pull(context.Background(), "af-1")

	require.NoError(t, err)
	require.Equal(t, "af-1", env.EnvID)
	seen := w.requests()
	require.Len(t, seen, 2)
	require.Equal(t, "/v2/environments/af-1", seen[1].URL.Path)
	require.Equal(t, "Bearer aft_engine_token", seen[1].Header.Get("Authorization"))
}

// A control plane under development answers on this machine over plain HTTP,
// and New lets it. Its redirects stay on this machine too, under either of its
// two names, so they pass the same rule and local development keeps working.
func TestARedirectOnThisMachineIsFollowedOverPlainHTTP(t *testing.T) {
	for base, location := range map[string]string{
		"http://localhost:3000": "http://127.0.0.1:3000/v2/environments/af-1",
		"http://127.0.0.1:3000": "http://localhost:3000/v2/environments/af-1",
	} {
		w := redirectedOnce(http.StatusTemporaryRedirect, location)
		env, err := tokenClientOn(t, base, w).Pull(context.Background(), "af-1")

		require.NoError(t, err, base)
		require.Equal(t, "af-1", env.EnvID, base)
		require.Len(t, w.requests(), 2, base)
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
	_, err := tokenClientOn(t, "https://cp.example.test", w).Pull(context.Background(), "af-1")

	require.Error(t, err)
	require.Len(t, w.requests(), 10)
}

func workflowIdentityLookup(runner string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := map[string]string{
			identityURLVar:   runner,
			identityTokenVar: "the-runner-request-token",
		}[k]
		return v, ok
	}
}

// The identity exchange carries a credential on both of its requests, the
// runner's request token and then the identity it is traded for, and it builds
// its own client, so it is covered separately.
func TestAWorkflowIdentityDoesNotFollowARedirectToPlainHTTP(t *testing.T) {
	lookup := workflowIdentityLookup("https://runner.example.test/idtoken?api-version=2")

	t.Run("the runner's request token", func(t *testing.T) {
		w := redirectedOnce(http.StatusFound, "http://runner.example.test/idtoken")
		client := identityClient()
		client.Transport = w

		token, err := TokenFromWorkflowIdentity(context.Background(), WorkflowIdentityOptions{
			Lookup: lookup, BaseURL: "https://cp.example.test", HTTP: client,
		})

		require.Len(t, w.requests(), 1, "the redirect was followed, and a second request carried the request token in the clear")
		require.Error(t, err)
		require.Contains(t, err.Error(), "not https")
		require.Empty(t, token)
	})

	t.Run("the identity", func(t *testing.T) {
		w := &redirectWire{reply: func(n int, req *http.Request) (*http.Response, error) {
			switch n {
			case 1:
				// The runner, answering with the signed statement.
				return redirectAnswer(req, http.StatusOK, `{"value":"the.signed.identity"}`), nil
			case 2:
				return redirectTo(req, http.StatusTemporaryRedirect, "http://cp.example.test"+EngineTokenPath), nil
			}
			return redirectAnswer(req, http.StatusOK, `{"token":"aft_minted"}`), nil
		}}
		client := identityClient()
		client.Transport = w

		token, err := TokenFromWorkflowIdentity(context.Background(), WorkflowIdentityOptions{
			Lookup: lookup, BaseURL: "https://cp.example.test", HTTP: client,
		})

		seen := w.requests()
		require.Len(t, seen, 2, "the redirect was followed, and a third request carried the identity in the clear")
		require.Equal(t, "https", seen[1].URL.Scheme)
		require.Error(t, err)
		require.Contains(t, err.Error(), "not https")
		require.Empty(t, token)
	})
}

// The tests above hand the exchange the client it would have built. This one
// hands it none, which is what the engine does, so that the client it builds
// for itself is the guarded one.
//
// That client's transport cannot be replaced from here, so the two ends are a
// server on this machine. The redirect names the same server by an address the
// rule does not count as this machine, the IPv4 address written as an IPv6
// one: a client that followed it would arrive at the same listener and be
// counted, and nothing leaves the machine either way.
func TestTheIdentityExchangeGuardsTheClientItBuildsForItself(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		paths = append(paths, req.Method+" "+req.URL.Path)
		n := len(paths)
		mu.Unlock()

		w.Header().Set("content-type", "application/json")
		switch {
		case req.URL.Path == "/idtoken":
			_, _ = io.WriteString(w, `{"value":"the.signed.identity"}`)
		case n == 2:
			own, err := url.Parse(srv.URL)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Location", "http://[::ffff:127.0.0.1]:"+own.Port()+EngineTokenPath)
			w.WriteHeader(http.StatusTemporaryRedirect)
		default:
			_, _ = io.WriteString(w, `{"token":"aft_minted"}`)
		}
	}))
	t.Cleanup(srv.Close)
	// The connections belong to a transport the whole process shares, and one
	// left idle would outlive the test.
	t.Cleanup(identityClient().CloseIdleConnections)

	token, err := TokenFromWorkflowIdentity(context.Background(), WorkflowIdentityOptions{
		Lookup: workflowIdentityLookup(srv.URL + "/idtoken?api-version=2"), BaseURL: srv.URL,
	})

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"GET /idtoken", "POST " + EngineTokenPath}, paths, "the redirect was followed")
	require.Error(t, err)
	require.Contains(t, err.Error(), "not https")
	require.Empty(t, token)
}
