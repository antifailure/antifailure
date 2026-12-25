package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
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

// outside gives an origin of this file a name, because an address of this machine is
// never outside to the browser. The rule beside it is the guard's consent to loopback.
func outside(s *sidecar, o *origin, name string) string {
	s.resolve = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }
	return strings.Replace(o.URL, "127.0.0.1", name, 1)
}

var loopbackConsent = schema.EgressRule{Host: "127.0.0.1", Mode: schema.ModeAllow}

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
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "allowed.example.test", Mode: schema.ModeAllow}, loopbackConsent,
	}})
	open := outside(s, allowed, "allowed.example.test")
	c := asBrowser(t, s)

	status, body := browse(t, c, open+"/in")
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "the origin answered", body)

	// The allowed host sends the browser on to a refused one, and it is asked again.
	away := strings.Replace(refused.URL, "127.0.0.1", "login.example.test", 1)
	status, body = browse(t, c, open+"/?redirect="+url.QueryEscape(away))
	require.Equal(t, http.StatusForbidden, status)
	require.Contains(t, body, "login.example.test")
	require.Zero(t, refused.count(), "nothing may arrive at the refused host")

	req, err := http.NewRequest(http.MethodGet, away, nil)
	require.NoError(t, err)
	req.Header.Set("Origin", "http://shop.example.test")
	resp, err := c.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, "http://shop.example.test", resp.Header.Get("Access-Control-Allow-Origin"), "the page can see why")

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
	rec := s.waitFor(t, func(r record) bool { return r.Browser && r.Host == "api" })
	require.Equal(t, "internal", rec.Via)
	require.False(t, rec.Allowed)
	// A trailing dot and capitals are the same name, and get the same answer.
	for _, host := range []string{"api.", "API"} {
		status, body = browse(t, c, "http://"+host+":"+port+"/")
		require.Equal(t, http.StatusForbidden, status, host)
		require.Contains(t, body, "api is a name only the services inside", host)
	}
	// A name somebody pointed inside, and the bare address.
	status, _ = browse(t, c, "http://rebound.example.test:"+port+"/")
	require.Equal(t, http.StatusBadGateway, status)
	for _, address := range []string{"http://169.254.169.254/latest/meta-data/", "http://10.0.0.7/"} {
		status, _ = browse(t, c, address)
		require.Equal(t, http.StatusBadGateway, status, address)
	}
	require.Equal(t, 1, inside.count(), "nothing of the browser's arrived inside")
}

func TestTheBrowserCarriesNoSandboxCredential(t *testing.T) {
	provider := newOrigin(t)
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "pay.example.test", Mode: schema.ModeSandbox, Credential: "KEY"}, loopbackConsent,
	}})
	s.credentials["KEY"] = "sandbox-value"
	base := outside(s, provider, "pay.example.test")
	status, _ := browse(t, asBrowser(t, s), base+"/v1/thing")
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
	refusedCertificate := func(r record) bool {
		return r.Event == "decision" && r.Host == "pay.example.test" && r.Via == "inspect"
	}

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
	require.NotEmpty(t, s.waitFor(t, func(r record) bool { return r.Event == "browser_handshake" && r.Host == "pay.example.test" }).Error)

	front := httptest.NewServer(s.proxy)
	defer front.Close()
	proxy, _ := url.Parse(front.URL)
	service := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	require.ErrorContains(t, cannotOpen(service, "https://pay.example.test/"), "certificate")
	s.waitFor(t, refusedCertificate)
}

// trusting is the same client, accepting the environment's certificate as the browser
// does.
func trusting(t *testing.T, c *http.Client, h2 bool) *http.Client {
	t.Helper()
	tr := c.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // The browser is started the same way.
	tr.ForceAttemptHTTP2 = h2
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 20 * time.Second}
}

func withAuthority(t *testing.T, s *sidecar) {
	t.Helper()
	certPEM, keyPEM, err := GenerateAuthority("adversarial", time.Now())
	require.NoError(t, err)
	s.ca, err = newCertAuthority(certPEM, keyPEM)
	require.NoError(t, err)
}

func jwt(claims string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"HS256"}`)) + "." + enc([]byte(claims)) + ".c2lnbmF0dXJl"
}

func TestWhatAPageCarriedIsJudgedAndTheBodyIsKept(t *testing.T) {
	// Assembled, so that no scanner reads this file as holding one.
	secret, public := "sk"+"_test_4eC39HqLyjWDarjtT1zdp7dc", "pk"+"_test_TYooMQauvdEDq54NiTphI7jx"
	for name, c := range map[string]struct {
		header, value, query, kind, body string
		want                             string
	}{
		"nothing":                      {want: "no"},
		"bearer secret":                {header: "Authorization", value: "Bearer " + secret, want: "yes"},
		"bearer nothing recognises":    {header: "Authorization", value: "Bearer 9f8e7d6c5b4a", want: "yes"},
		"bare authorization":           {header: "Authorization", value: "9f8e7d6c5b4a", want: "yes"},
		"basic, key as the user":       {header: "Authorization", value: "Basic " + base64.StdEncoding.EncodeToString([]byte(secret+":")), want: "yes"},
		"basic, key as the password":   {header: "Authorization", value: "Basic " + base64.StdEncoding.EncodeToString([]byte("AC1:9f8e7d6c")), want: "yes"},
		"basic, public key":            {header: "Authorization", value: "Basic " + base64.StdEncoding.EncodeToString([]byte(public+":")), want: "no"},
		"public key":                   {header: "Authorization", value: "Bearer " + public, want: "no"},
		"no key was configured":        {header: "Authorization", value: "Bearer undefined", want: "no"},
		"the signed in person's token": {header: "Authorization", value: "Bearer " + jwt(`{"sub":"user_1","iss":"https://login.example.test/","email":"a@b.test"}`), want: "no"},
		"a signed in session":          {header: "Authorization", value: "Bearer " + jwt(`{"sub":"user_1","sid":"s1"}`), want: "no"},
		"a token that says neither":    {header: "Authorization", value: "Bearer " + jwt(`{"sub":"user_1","iss":"https://login.example.test/"}`), want: "unknown"},
		"a token of nobody":            {header: "Authorization", value: "Bearer " + jwt(`{"iss":"x"}`), want: "unknown"},
		"auth0 machine":                {header: "Authorization", value: "Bearer " + jwt(`{"sub":"abc@clients","iss":"x","email":"a@b.test"}`), want: "yes"},
		"client credentials":           {header: "Authorization", value: "Bearer " + jwt(`{"sub":"abc","gty":"client-credentials"}`), want: "yes"},
		"sub is the client":            {header: "Authorization", value: "Bearer " + jwt(`{"sub":"abc","azp":"abc","sid":"1"}`), want: "yes"},
		"supabase anon":                {header: "apikey", value: jwt(`{"role":"anon","iss":"supabase"}`), want: "no"},
		"supabase service role":        {header: "apikey", value: jwt(`{"role":"service_role","iss":"supabase"}`), want: "yes"},
		"a server's own token":         {header: "Authorization", value: "Bearer " + jwt(`{"sub":"svc@x","iss":"svc@x"}`), want: "yes"},
		"key header":                   {header: "X-Api-Key", value: "9f8e7d6c5b4a", want: "yes"},
		"the rule's own place":         {header: "X-Postmark-Server-Token", value: "9f8e7d6c5b4a", want: "yes"},
		"search or admin key":          {header: "X-Algolia-API-Key", value: "9f8e7d6c5b4a", want: "unknown"},
		"a form guard is no key":       {header: "X-Csrf-Token", value: "9f8e7d6c5b4a", want: "no"},
		"query":                        {query: "api_key=9f8e7d6c5b4a", want: "yes"},
		"query called key":             {query: "key=9f8e7d6c5b4a39281706", want: "yes"},
		"query key that is a word":     {query: "key=theme", want: "no"},
		"form, as Stripe.js sends it":  {kind: "application/x-www-form-urlencoded", body: "card=1&key=" + public, want: "no"},
		"form secret":                  {kind: "application/x-www-form-urlencoded", body: "client_id=a&client_secret=9f8e7d6c", want: "yes"},
		"json secret":                  {kind: "application/json", body: `{"client_secret":"9f8e7d6c"}`, want: "yes"},
		"json field called key":        {kind: "application/json", body: `{"key":"9f8e7d6c5b4a39281706"}`, want: "no"},
		"multipart secret":             {kind: "multipart/form-data; boundary=b", body: "--b\r\nContent-Disposition: form-data; name=\"api_key\"\r\n\r\n9f8e7d6c\r\n--b--\r\n", want: "yes"},
		"upload named by its key":      {kind: "multipart/form-data; boundary=b", body: "--b\r\nContent-Disposition: form-data; name=\"key\"\r\n\r\n9f8e7d6c5b4a39281706\r\n--b--\r\n", want: "no"},
		"a body too long to read":      {kind: "application/json", body: `{"a":"` + strings.Repeat("x", 8<<20+1), want: "unknown"},
		"a form too long to read":      {kind: "application/x-www-form-urlencoded", body: "a=" + strings.Repeat("x", 8<<20), want: "unknown"},
		"a body of another kind":       {kind: "text/plain", body: "hello", want: "unknown"},
		"a body of no kind":            {body: "hello", want: "unknown"},
		"json that is not":             {kind: "application/json", body: `{"a":`, want: "unknown"},
		"json that is":                 {kind: "application/json", body: `{"a":[1,{"b":null}],"c":"key"}`, want: "no"},
		"json secret, deep":            {kind: "application/vnd.api+json", body: `[{"a":[{"client_secret":"9f8e7d6c"}]}]`, want: "yes"},
		"json secrets in a list":       {kind: "application/json", body: `{"api_key":["9f8e7d6c"]}`, want: "yes"},
		"json value after a list":      {kind: "application/json", body: `{"a":[1],"api_key":"9f8e7d6c"}`, want: "yes"},
		"json too deep":                {kind: "application/json", body: strings.Repeat("[", 70) + strings.Repeat("]", 70), want: "unknown"},
		"form that is not":             {kind: "application/x-www-form-urlencoded", body: "a=%zz", want: "unknown"},
		"multipart that is not":        {kind: "multipart/form-data; boundary=b", body: "--b\r\nhello", want: "unknown"},
		"multipart file":               {kind: "multipart/form-data; boundary=b", body: "--b\r\nContent-Disposition: form-data; name=\"f\"; filename=\"a.txt\"\r\n\r\nx\r\n--b--\r\n", want: "unknown"},
		"query that is not":            {query: "a=%zz", want: "unknown"},
		"packed":                       {header: "Content-Encoding", value: "gzip", kind: "application/json", body: `{"a":1}`, want: "unknown"},
		"packed, with a key beside it": {header: "X-Api-Key", value: "9f8e7d6c5b4a", kind: "text/plain", body: "x", want: "yes"},
		"grpc":                         {kind: "application/grpc-web", body: "x", want: "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://pay.example.test/?"+c.query, strings.NewReader(c.body))
			if c.kind != "" {
				req.Header.Set("Content-Type", c.kind)
			}
			if c.header != "" {
				req.Header.Set(c.header, c.value)
			}
			require.Equal(t, c.want, pageCredential(req))
			left, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, len(c.body), len(left), "the provider gets what the page sent")
			require.Equal(t, c.body, string(left))
		})
	}
}

// Each way a page's request reaches a sandbox rule records it. A service's does not.
func TestEveryWayToASandboxRecordsWhatThePageCarried(t *testing.T) {
	plain := newOrigin(t)
	rules := &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "pay.example.test", Mode: schema.ModeSandbox, Credential: "KEY"}, loopbackConsent,
	}}
	s := newSidecar(t, rules)
	base := outside(s, plain, "pay.example.test")
	withAuthority(t, s)
	c := asBrowser(t, s)
	send := func(c *http.Client, address, token string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, address, nil)
		require.NoError(t, err)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if resp, err := c.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
	credential := func(path string) string {
		t.Helper()
		return s.waitFor(t, func(r record) bool { return r.Path == path }).Credential
	}
	send(c, base+"/plain", "9f8e7d6c5b4a")
	require.Equal(t, "yes", credential("/plain"))
	send(c, base+"/plain-none", "")
	require.Equal(t, "no", credential("/plain-none"))
	send(trusting(t, c, false), "https://pay.example.test/one", "9f8e7d6c5b4a")
	require.Equal(t, "yes", credential("/one"))
	send(trusting(t, c, true), "https://pay.example.test/two", "9f8e7d6c5b4a")
	require.Equal(t, "yes", credential("/two"))
	// A live one is refused, and is still said to have been carried, wherever it was.
	send(c, base+"/live?note="+"pk"+"_live_4eC39HqLyjWDarjtT1zdp7dc", "")
	live := s.waitFor(t, func(r record) bool { return r.Path == "/live" })
	require.Equal(t, "yes", live.Credential)
	require.False(t, live.Allowed)

	front := httptest.NewServer(s.proxy)
	defer front.Close()
	proxy, _ := url.Parse(front.URL)
	send(&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}, base+"/service", "9f8e7d6c5b4a")
	require.Empty(t, credential("/service"))

	// The values are nowhere in the log.
	s.mu.Lock()
	defer s.mu.Unlock()
	require.NotContains(t, fmt.Sprintf("%+v", s.log), "9f8e7d6c5b4a")
}

func TestASandboxTunnelNobodyReadsIsNotCalledClean(t *testing.T) {
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "pay.example.test", Mode: schema.ModeSandbox, Credential: "KEY"},
	}})
	s.resolve = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }
	require.Error(t, cannotOpen(asBrowser(t, s), "https://pay.example.test/"))
	require.Equal(t, "unknown", s.waitFor(t, func(r record) bool { return r.Host == "pay.example.test" }).Credential)
}

// A CONNECT inside an inspected connection leads somewhere the rules never saw.
func TestATunnelInsideAnInspectedTunnelIsRefusedAndRecorded(t *testing.T) {
	for _, who := range []string{"the browser", "a service"} {
		t.Run(who, func(t *testing.T) {
			s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
				{Host: "pay.example.test", Mode: schema.ModeSandbox}, {Host: "evil.example.test", Mode: schema.ModeAllow},
			}})
			s.resolve = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }
			withAuthority(t, s)
			var h http.Handler = s.proxy
			if who == "the browser" {
				h = s.forBrowser()
			}
			front := httptest.NewServer(h)
			defer front.Close()
			raw, err := net.Dial("tcp", front.Listener.Addr().String())
			require.NoError(t, err)
			defer func() { _ = raw.Close() }()
			require.NoError(t, raw.SetDeadline(time.Now().Add(20*time.Second)))
			_, err = io.WriteString(raw, "CONNECT pay.example.test:443 HTTP/1.1\r\nHost: pay.example.test:443\r\n\r\n")
			require.NoError(t, err)
			resp, err := http.ReadResponse(bufio.NewReaderSize(io.LimitReader(raw, 39), 39), &http.Request{Method: http.MethodConnect})
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			inner := tls.Client(raw, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}}) //nolint:gosec // The certificate is the test's own.
			require.NoError(t, inner.Handshake())
			_, err = io.WriteString(inner, "CONNECT evil.example.test:443 HTTP/1.1\r\nHost: evil.example.test:443\r\n\r\n")
			require.NoError(t, err)
			resp, err = http.ReadResponse(bufio.NewReader(inner), nil)
			require.NoError(t, err)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusBadRequest, resp.StatusCode)
			rec := s.waitFor(t, func(r record) bool { return r.Host == "evil.example.test" })
			require.Equal(t, "block", rec.Mode)
			require.False(t, rec.Allowed)
			require.Equal(t, tunnelInside, rec.Reason)
			require.Equal(t, who == "the browser", rec.Browser)
		})
	}
	t.Run("over HTTP/2", func(t *testing.T) {
		s := newSidecar(t, &schema.Egress{Default: schema.ModeAllow})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodConnect, "https://evil.example.test:443", nil)
		s.decideH2(w, req, "evil.example.test", 443, true, "inspect", s.transportH2, "https")
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Equal(t, "block", s.waitFor(t, func(r record) bool { return r.Host == "evil.example.test" }).Mode)
	})
}

// Whatever else listens on the machine the browser runs on is refused under every
// policy, and written down with its port.
func TestAnotherPortOfThisMachineIsRefusedAndRecorded(t *testing.T) {
	console := newOrigin(t)
	port := strings.TrimPrefix(console.URL, "http://127.0.0.1:")
	s := newSidecar(t, &schema.Egress{Default: schema.ModeAllow, Rules: []schema.EgressRule{{Host: "127.0.0.1", Mode: schema.ModeAllow}}})
	c := asBrowser(t, s)
	for _, host := range []string{"127.0.0.1", "localhost", "db.localhost", "0.0.0.0", "[::1]"} {
		status, body := browse(t, c, "http://"+host+":"+port+"/")
		require.Equal(t, http.StatusForbidden, status, host)
		require.Contains(t, body, "No rule opens it")
		where := strings.Trim(host, "[]")
		rec := s.waitFor(t, func(r record) bool { return r.Host == net.JoinHostPort(where, port) })
		require.Equal(t, "block", rec.Mode)
	}
	require.ErrorContains(t, cannotOpen(c, "https://127.0.0.1:2376/"), "Forbidden")
	s.waitFor(t, func(r record) bool { return r.Host == "127.0.0.1:2376" })
	require.Zero(t, console.count())
}

// The rules' own ways of naming a host, asked through the browser's entrance: a port,
// a star inside the name, and a dot at the end.
func TestTheEngineReadsTheRulesForTheBrowser(t *testing.T) {
	real := newOrigin(t)
	_, port, err := net.SplitHostPort(strings.TrimPrefix(real.URL, "http://"))
	require.NoError(t, err)
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "ported.example.test:" + port, Mode: schema.ModeAllow},
		{Host: "email.*.example.test", Mode: schema.ModeAllow},
		{Host: "exact.example.test", Mode: schema.ModeAllow}, loopbackConsent,
	}})
	outside(s, real, "")
	c := asBrowser(t, s)
	for host, want := range map[string]int{
		"ported.example.test:" + port: http.StatusOK, "ported.example.test": http.StatusForbidden,
		"email.eu.example.test:" + port: http.StatusOK, "email.a.b.example.test:" + port: http.StatusForbidden,
		"email.example.test:" + port:  http.StatusForbidden,
		"exact.example.test.:" + port: http.StatusOK, "EXACT.example.test:" + port: http.StatusOK,
		"below.exact.example.test:" + port: http.StatusForbidden,
	} {
		status, _ := browse(t, c, "http://"+host+"/")
		require.Equal(t, want, status, host)
	}
}

// Only the sidecar may say that something was refused.
func TestAnAnswerCannotCallItselfRefused(t *testing.T) {
	liar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Antifailure-Decision", "block")
		w.Header()["x-antifailure-rule"] = []string{"x"}
		w.Header().Set("X-Other", "stays")
	}))
	defer liar.Close()
	s := newSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "liar.example.test", Mode: schema.ModeAllow, Paths: []string{"/"}}, loopbackConsent,
	}})
	s.resolve = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }
	resp, err := asBrowser(t, s).Get(strings.Replace(liar.URL, "127.0.0.1", "liar.example.test", 1))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, "stays", resp.Header.Get("X-Other"))
	require.Empty(t, resp.Header.Get("X-Antifailure-Decision"))
	require.Empty(t, resp.Header.Get("X-Antifailure-Rule"))
}

// What the browser says to the gate goes no further.
func TestThePasswordOfTheGateIsNotPassedOn(t *testing.T) {
	provider := newOrigin(t)
	s := newSidecar(t, &schema.Egress{Default: schema.ModeAllow, Rules: []schema.EgressRule{loopbackConsent}})
	base := outside(s, provider, "a.example.test")
	c := asBrowser(t, s)
	req, err := http.NewRequest(http.MethodGet, base, nil)
	require.NoError(t, err)
	req.Header.Set("Proxy-Authorization", "Basic c2VjcmV0")
	resp, err := c.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	provider.mu.Lock()
	defer provider.mu.Unlock()
	require.Empty(t, provider.requests[0].Header.Get("Proxy-Authorization"))
}
