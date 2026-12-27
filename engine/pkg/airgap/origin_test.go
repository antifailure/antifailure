package airgap_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

func TestSameOriginClientNeverLeavesTheApplication(t *testing.T) {
	var outside, inside atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { outside.Add(1) }))
	defer other.Close()
	var app *httptest.Server
	app = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inside.Add(1)
		switch r.URL.Path {
		case "/out":
			http.Redirect(w, r, other.URL+"/latest/meta-data", http.StatusFound)
		case "/keep-method":
			http.Redirect(w, r, other.URL+"/", http.StatusTemporaryRedirect)
		case "/scheme":
			http.Redirect(w, r, "https://"+r.Host+"/", http.StatusFound)
		case "/host":
			// The same machine by another name, so the same port.
			http.Redirect(w, r, strings.Replace(app.URL, "127.0.0.1", "localhost", 1)+"/", http.StatusFound)
		case "/in-then-out":
			http.Redirect(w, r, "/out", http.StatusFound)
		case "/in":
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/full":
			http.Redirect(w, r, "http://"+r.Host+"/page", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		}
	}))
	defer app.Close()

	for _, tc := range []struct {
		path   string
		hops   int
		status int
		asked  int32
	}{
		{"/page", 5, 200, 1},
		{"/out", 5, 302, 1},
		{"/keep-method", 5, 307, 1},
		{"/scheme", 5, 302, 1},
		{"/host", 5, 302, 1},
		{"/in-then-out", 5, 302, 2},
		{"/in", 5, 200, 2},
		{"/full", 5, 200, 2},
		{"/loop", 5, 302, 6},
		{"/in", 0, 302, 1},
	} {
		inside.Store(0)
		c := airgap.SameOriginClient(airgap.SiteServiceProbe, 5*time.Second, tc.hops)
		resp, err := c.Post(app.URL+tc.path, "text/plain", strings.NewReader("signed"))
		require.NoError(t, err, tc.path)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, tc.status, resp.StatusCode, "%s with %d hops", tc.path, tc.hops)
		require.Equal(t, tc.asked, inside.Load(), "%s with %d hops", tc.path, tc.hops)
	}
	require.Zero(t, outside.Load(), "another server was asked")
}

func TestNoAnswerLeavesTheAddressAndTheAnswerOut(t *testing.T) {
	const token = "tok3nplanted"
	// raw answers every connection with these bytes and closes it.
	raw := func(answer string) string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_, _ = http.ReadRequest(bufio.NewReader(c))
				_, _ = io.WriteString(c, answer)
				_ = c.Close()
			}
		}()
		return "http://" + l.Addr().String()
	}
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	// Its port is free again once it is closed, and a server that starts after that
	// can be given it. So the table below asks for it after the last raw one.
	gone := func() string {
		s := httptest.NewServer(http.NotFoundHandler())
		s.Close()
		return s.URL
	}

	for name, tc := range map[string]struct{ url, want string }{
		"a redirect nobody can read": {raw("HTTP/1.1 302 Found\r\nLocation: http://%zz/?code=" + token + "\r\n\r\n"),
			"the answer was a redirect to an address that could not be read"},
		"a broken header":      {raw("HTTP/1.1 200 OK\r\nSet-Cookie " + token + "\r\n\r\n"), "the answer was not valid HTTP"},
		"a broken status line": {raw(token + "\r\n\r\n"), "the answer was not valid HTTP"},
		"no answer at all":     {raw(""), "the connection ended before the answer did"},
		"nobody listening":     {gone(), "connection refused"},
		"too slow":             {slow.URL, "no answer in time"},
		"a broken address":     {"http://%zz", "the address is not valid"},
	} {
		c := airgap.SameOriginClient(airgap.SiteServiceProbe, 500*time.Millisecond, 5)
		resp, err := c.Get(tc.url + "/?code=" + token)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.ErrorContains(t, err, token, "%s: without this the case proves nothing", name)
		require.ErrorContains(t, airgap.NoAnswer(err), tc.want, name)
		require.NotContains(t, airgap.NoAnswer(err).Error(), token, name)
	}
	require.NoError(t, airgap.NoAnswer(nil))
	require.EqualError(t, airgap.NoAnswer(errors.New(token)), "the request got no answer that could be read")
	require.ErrorIs(t, airgap.NoAnswer(&url.Error{Op: "Get", URL: token, Err: context.Canceled}), context.Canceled)
}
