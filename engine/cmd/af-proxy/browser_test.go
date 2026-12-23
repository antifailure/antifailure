package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// asBrowser starts the browser's entrance and returns a client that uses it the way
// the engine does: a proxy on loopback whose every connection is carried by
// browserMode to the socket.
func asBrowser(t *testing.T, s *sidecar) *http.Client {
	t.Helper()
	// Short, because a socket's path has a limit that a test's own folder exceeds.
	dir, err := os.MkdirTemp("/tmp", "afb")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "b.sock")
	entrance, err := s.serveBrowser(path)
	require.NoError(t, err)

	front, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() {
		for {
			c, err := front.Accept()
			if err != nil {
				return
			}
			go func() { _ = browserMode(path, c, c); _ = c.Close() }()
		}
	}()
	transport := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: front.Addr().String()}), DisableKeepAlives: true}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		_ = front.Close()
		_ = entrance.Close()
	})
	return &http.Client{Transport: transport, Timeout: 20 * time.Second}
}

func browse(t *testing.T, c *http.Client, address string) (int, string) {
	t.Helper()
	resp, err := c.Get(address)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// cannotOpen asks for an address and returns why there was no answer.
func cannotOpen(c *http.Client, address string) error {
	resp, err := c.Get(address)
	if err == nil {
		_ = resp.Body.Close()
	}
	return err
}

func TestTheBrowserIsHeldToTheRulesAndCounted(t *testing.T) {
	allowed, refused := newOrigin(t), newOrigin(t)
	// Two names for two origins, because both live on loopback.
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: hostOf(t, allowed.URL), Mode: schema.ModeAllow},
	}})
	s.resolve = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }
	c := asBrowser(t, s)

	status, body := browse(t, c, allowed.URL+"/in")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "the origin answered", body)

	// The allowed host sends the browser on to a refused one, and it is asked again.
	away := strings.Replace(refused.URL, "127.0.0.1", "login.example.test", 1)
	status, body = browse(t, c, allowed.URL+"/?redirect="+url.QueryEscape(away))
	require.Equal(t, http.StatusForbidden, status)
	require.Contains(t, body, "login.example.test")
	require.Zero(t, refused.count(), "nothing may arrive at the refused host")

	rec := s.waitFor(t, func(r record) bool { return r.Host == "login.example.test" })
	require.False(t, rec.Allowed)
	require.True(t, rec.Browser, "a reader has to be able to tell the browser from a service")
	require.True(t, s.waitFor(t, func(r record) bool { return r.Path == "/in" }).Browser)
}

func TestARefusedTunnelOfTheBrowsersSaysSoBeforeItOpens(t *testing.T) {
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock})
	require.ErrorContains(t, cannotOpen(asBrowser(t, s), "https://login.example.test/"), "Forbidden")
	rec := s.waitFor(t, func(r record) bool { return r.Host == "login.example.test" })
	require.Equal(t, http.MethodConnect, rec.Method)
	require.True(t, rec.Browser)
}

// The environment's own services, by name and by address, and the machine's
// credentials endpoint, under a policy that allows everything.
func TestTheBrowserIsNotLetIntoTheEnvironment(t *testing.T) {
	inside := newOrigin(t)
	_, port, err := net.SplitHostPort(strings.TrimPrefix(inside.URL, "http://"))
	require.NoError(t, err)
	s := newSidecar(t, &schema.Egress{Default: schema.ModeAllow})
	s.destinations = newDestinations(nil, "127.0.0.0/8", false)
	s.resolve = func(_ context.Context, name string) ([]net.IP, error) {
		if ip := net.ParseIP(name); ip != nil {
			return []net.IP{ip}, nil
		}
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	}

	// The control: a service may.
	front := httptest.NewServer(s.proxy)
	defer front.Close()
	proxy, _ := url.Parse(front.URL)
	service := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	status, _ := browse(t, service, "http://api:"+port+"/")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, 1, inside.count())

	c := asBrowser(t, s)
	status, body := browse(t, c, "http://api:"+port+"/")
	require.Equal(t, http.StatusForbidden, status)
	require.Contains(t, body, "api is a name only the services inside")
	// A trailing dot, a name somebody pointed inside, and the bare address.
	for _, host := range []string{"api.", "rebound.example.test"} {
		status, _ = browse(t, c, "http://"+host+":"+port+"/")
		require.Equal(t, http.StatusBadGateway, status, host)
	}
	for _, address := range []string{"http://169.254.169.254/latest/meta-data/", "http://10.0.0.7/"} {
		status, _ = browse(t, c, address)
		require.Equal(t, http.StatusBadGateway, status, address)
	}
	require.Equal(t, 1, inside.count(), "nothing of the browser's arrived inside")
}

func TestTheBrowserCarriesNoSandboxCredential(t *testing.T) {
	provider := newOrigin(t)
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: hostOf(t, provider.URL), Mode: schema.ModeSandbox, Credential: "KEY"},
	}})
	s.credentials["KEY"] = "sandbox-value"
	status, _ := browse(t, asBrowser(t, s), provider.URL+"/v1/thing")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, 1, provider.count())
	require.Empty(t, provider.lastAuth())
	require.False(t, s.waitFor(t, func(r record) bool { return r.Path == "/v1/thing" }).Substituted)
}

func TestAMockedHostAnswersTheBrowser(t *testing.T) {
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "pay.example.test", Mode: schema.ModeMock},
	}})
	pack, err := mockpack.Parse([]byte(`{"name":"pay","hosts":["pay.example.test"],"routes":[
		{"name":"page","method":"GET","path":"/checkout","status":200,"body":{"paid":true}}]}`))
	require.NoError(t, err)
	s.mocks = mockpack.New([]mockpack.Pack{pack})
	status, body := browse(t, asBrowser(t, s), "http://pay.example.test/checkout")
	require.Equal(t, http.StatusOK, status, body)
	require.Contains(t, body, "paid")
	rec := s.waitFor(t, func(r record) bool { return r.Host == "pay.example.test" })
	require.Equal(t, "mock", rec.Mode)
	require.True(t, rec.Browser)
}

// The process that carries a connection must not outlive it. The far side here
// never answers and never hangs up.
func TestCarryingAConnectionEndsWhenTheBrowserHangsUp(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "afb")
	require.NoError(t, err)
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "b.sock")
	l, err := listenPrivate(path)
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	held := make(chan net.Conn, 1)
	go func() {
		if c, err := l.Accept(); err == nil {
			held <- c
		}
	}()
	done := make(chan error, 1)
	go func() { done <- browserMode(path, strings.NewReader("hello"), io.Discard) }()
	defer func() { _ = (<-held).Close() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * browserDrain):
		t.Fatal("still carrying a connection nobody holds")
	}
}

// A browser first hangs up on a certificate it does not know. A service that does so
// has pinned its own, which is worth a line, and the browser has not.
func TestABrowserThatDoubtsTheCertificateIsNotARefusal(t *testing.T) {
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "pay.example.test", Mode: schema.ModeMock}, {Host: "after.example.test", Mode: schema.ModeMock},
	}})
	certPEM, keyPEM, err := GenerateAuthority("adversarial", time.Now())
	require.NoError(t, err)
	s.ca, err = newCertAuthority(certPEM, keyPEM)
	require.NoError(t, err)
	refusedCertificate := func(r record) bool { return r.Host == "pay.example.test" && r.Via == "inspect" }

	c := asBrowser(t, s)
	require.ErrorContains(t, cannotOpen(c, "https://pay.example.test/"), "certificate")
	// Only its tunnel is there. The next request's line comes after any of this one's.
	require.Error(t, cannotOpen(c, "https://after.example.test/"))
	s.waitFor(t, func(r record) bool { return r.Host == "after.example.test" })
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	for _, r := range s.log {
		require.False(t, refusedCertificate(r), "%+v", r)
	}
	s.mu.Unlock()

	front := httptest.NewServer(s.proxy)
	defer front.Close()
	proxy, _ := url.Parse(front.URL)
	service := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	require.ErrorContains(t, cannotOpen(service, "https://pay.example.test/"), "certificate")
	s.waitFor(t, refusedCertificate)
}
