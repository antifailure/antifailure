package main

import (
	"bufio"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// scopedConfig is a configuration file as a runtime writes one for an
// environment whose database is a Supabase branch, read back the way the
// sidecar reads it at start.
//
// The egress section is the one af init used to write, an allow for every
// Supabase project, because that is the manifest real repositories hold.
func scopedConfig(t *testing.T, egress string) *Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "proxy.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
  "egress": `+egress+`,
  "subnet": "172.30.0.0/24",
  "internal": ["web"],
  "env_id": "e1",
  "host_scopes": [{
    "platform": "Supabase",
    "hosts": ["ownownownownownownow.supabase.co"],
    "suffixes": [".supabase.co", ".supabase.in"],
    "origin": ["prodprodprodprodprod.supabase.co"]
  }]
}`), 0o600))
	cfg, err := loadConfig(path)
	require.NoError(t, err)
	return cfg
}

const wildcardAllow = `{"default":"block","rules":[{"host":"*.supabase.co","mode":"allow"}]}`

func TestTheSidecarCompilesTheHostScopesItWasGiven(t *testing.T) {
	t.Parallel()
	for name, egress := range map[string]string{
		"the wildcard af init used to write": wildcardAllow,
		"a default of allow":                 `{"default":"allow"}`,
		"a rule for every host":              `{"default":"block","rules":[{"host":"*","mode":"allow"}]}`,
	} {
		cfg := scopedConfig(t, egress)
		require.Len(t, cfg.HostScopes, 1, "the scopes were not read from the file")
		eng, err := cfg.engine()
		require.NoError(t, err)

		d := eng.Evaluate(policy.Request{Host: "prodprodprodprodprod.supabase.co", TLS: true, Path: "/"})
		require.Equal(t, schema.ModeBlock, d.Mode, "%s: production's project was let out", name)
		require.Contains(t, d.Reason(), "production")

		d = eng.Evaluate(policy.Request{Host: "ownownownownownownow.supabase.co", TLS: true, Path: "/"})
		require.Equal(t, schema.ModeAllow, d.Mode, "%s: the environment's own project was refused", name)
	}
}

// The same thing through the sidecar's real listeners rather than through the
// engine, on both of the ways a request arrives at the proxy port: a plain
// HTTP request, and the CONNECT a client sends before any TLS.
func TestAnotherSupabaseProjectIsRefusedOnTheWire(t *testing.T) {
	t.Parallel()
	cfg := scopedConfig(t, wildcardAllow)
	eng, err := cfg.engine()
	require.NoError(t, err)
	s := newSidecar(t, &cfg.Egress)
	s.engine = eng

	req, err := http.NewRequest(http.MethodGet, "http://prodprodprodprodprod.supabase.co/rest/v1/profiles", nil)
	require.NoError(t, err)
	resp := through(t, s, req)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Equal(t, "block", resp.Header.Get("X-Antifailure-Decision"))
	require.Equal(t, "*.supabase.co", resp.Header.Get("X-Antifailure-Rule"))
	text := body(t, resp)
	require.Contains(t, text, "the Supabase project this environment was branched from")
	require.Contains(t, text, "Write a rule naming prodprodprodprodprod.supabase.co exactly")

	// The tunnel is refused before a byte of TLS, so nothing is opened to the
	// other project at all.
	front := httptest.NewServer(s.proxy)
	t.Cleanup(front.Close)
	u, err := url.Parse(front.URL)
	require.NoError(t, err)
	conn, err := net.Dial("tcp", u.Host)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.Write([]byte("CONNECT siblingsiblingsiblin.supabase.co:443 HTTP/1.1\r\n" +
		"Host: siblingsiblingsiblin.supabase.co:443\r\n\r\n"))
	require.NoError(t, err)
	tunnel, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tunnel.Body.Close() })
	require.Equal(t, http.StatusForbidden, tunnel.StatusCode)

	refused := s.waitFor(t, func(r record) bool { return r.Host == "siblingsiblingsiblin.supabase.co" })
	require.Equal(t, "block", refused.Mode)
}

// testScopedSidecar confines a sidecar to own.platform.test. The domain is one that
// never resolves, so a tunnel that gets past the checks fails at the dial and
// nothing here opens a connection to anybody.
func testScopedSidecar(t *testing.T, egress *schema.Egress) *sidecar {
	t.Helper()
	s := newSidecar(t, egress)
	eng, err := policy.NewScoped(egress, []policy.Scope{{
		Platform: "Supabase", Hosts: []string{"own.platform.test"},
		Suffixes: []string{".platform.test"}, Shared: []string{".shared.test"},
		Origin: []string{"production.platform.test"},
	}})
	require.NoError(t, err)
	s.engine = eng
	return s
}

// openTunnel sends CONNECT for a host and, once the sidecar has answered 200,
// writes whatever the client says next.
func openTunnel(t *testing.T, s *sidecar, host string, say func(net.Conn)) {
	t.Helper()
	front := httptest.NewServer(s.proxy)
	t.Cleanup(front.Close)
	u, err := url.Parse(front.URL)
	require.NoError(t, err)
	conn, err := net.Dial("tcp", u.Host)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.Write([]byte("CONNECT " + host + ":443 HTTP/1.1\r\nHost: " + host + ":443\r\n\r\n"))
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	// A 200 to CONNECT has no body, and the connection it would close is the
	// tunnel, which the caller still writes into.
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "the tunnel for the environment's own host was not opened")
	say(conn)
}

func hello(serverName string) func(net.Conn) {
	return func(conn net.Conn) {
		// The handshake cannot finish, since nothing answers it. All that is
		// wanted is the ClientHello on the wire.
		go func() {
			_ = tls.Client(conn, &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12}).Handshake()
		}()
	}
}

// A tunnel the sidecar does not read inside is decided on the CONNECT line
// alone. A platform that serves every project from the same addresses picks
// the project from the TLS handshake, so a client could open the tunnel for
// its own project and ask for production's inside it. The handshake has to
// name the host the tunnel was opened for.
func TestATunnelForAScopedHostMustNameThatHostInItsHandshake(t *testing.T) {
	t.Parallel()
	refusal := "the TLS handshake inside it did not name that host"

	t.Run("another project named in the handshake", func(t *testing.T) {
		t.Parallel()
		s := testScopedSidecar(t, &schema.Egress{Default: schema.ModeBlock})
		openTunnel(t, s, "own.platform.test", hello("production.platform.test"))
		rec := s.waitFor(t, func(r record) bool { return r.Host == "own.platform.test" && r.Status != 0 })
		require.False(t, rec.Allowed)
		require.Equal(t, "block", rec.Mode)
		require.Equal(t, http.StatusForbidden, rec.Status)
		require.Contains(t, rec.Reason, refusal)
	})

	t.Run("something that is not a handshake", func(t *testing.T) {
		t.Parallel()
		s := testScopedSidecar(t, &schema.Egress{Default: schema.ModeBlock})
		openTunnel(t, s, "own.platform.test", func(conn net.Conn) {
			_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: production.platform.test\r\n\r\n"))
		})
		rec := s.waitFor(t, func(r record) bool { return r.Host == "own.platform.test" && r.Status != 0 })
		require.False(t, rec.Allowed)
		require.Contains(t, rec.Reason, refusal)
	})

	// The control. The same tunnel with the right name gets past the check,
	// and fails only where it must here: this domain does not resolve.
	t.Run("the host the tunnel was opened for", func(t *testing.T) {
		t.Parallel()
		s := testScopedSidecar(t, &schema.Egress{Default: schema.ModeBlock})
		openTunnel(t, s, "own.platform.test", hello("OWN.platform.test"))
		rec := s.waitFor(t, func(r record) bool { return r.Host == "own.platform.test" && (r.Status != 0 || r.Error != "") })
		require.NotContains(t, rec.Reason, refusal)
		require.Equal(t, "allow", rec.Mode)
		require.NotEmpty(t, rec.Error, "expected the dial to fail, since the name does not resolve")
	})

	// A host no scope governs is tunnelled as it always was, with no look at
	// its handshake.
	t.Run("a host outside every scope", func(t *testing.T) {
		t.Parallel()
		s := testScopedSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
			{Host: "elsewhere.invalid", Mode: schema.ModeAllow},
		}})
		openTunnel(t, s, "elsewhere.invalid", hello("production.platform.test"))
		rec := s.waitFor(t, func(r record) bool { return r.Host == "elsewhere.invalid" && (r.Status != 0 || r.Error != "") })
		require.NotContains(t, rec.Reason, refusal)
	})
}

// Where the sidecar does read inside TLS, the request is decided again on the
// Host it carries. A handshake for the environment's own project carrying a
// request for production's is refused as production's.
func TestAnInspectedRequestForAnotherProjectIsRefusedOnItsInnerHost(t *testing.T) {
	t.Parallel()
	s := testScopedSidecar(t, &schema.Egress{Default: schema.ModeBlock})
	req, err := http.NewRequest(http.MethodGet, "https://production.platform.test/rest/v1/profiles", nil)
	require.NoError(t, err)
	got := sendEmulated(t, s, req)
	require.Equal(t, http.StatusForbidden, got.status)
	require.Contains(t, got.body, "which is production")
}

// The two ways round a name. A host every project shares is nobody's own, and
// an address has no name for a scope to read, so both fall to the ordinary
// policy, whose default a manifest cannot set to anything but block.
func TestSharedHostsAndBareAddressesAreRefused(t *testing.T) {
	t.Parallel()
	s := testScopedSidecar(t, &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{
		{Host: "*.shared.test", Mode: schema.ModeAllow},
	}})
	for _, target := range []string{"pooler.shared.test:443", "104.18.38.10:443", "[2606:4700::6812:260a]:443"} {
		front := httptest.NewServer(s.proxy)
		t.Cleanup(front.Close)
		u, err := url.Parse(front.URL)
		require.NoError(t, err)
		conn, err := net.Dial("tcp", u.Host)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		_, err = conn.Write([]byte("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"))
		require.NoError(t, err)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.Equal(t, http.StatusForbidden, resp.StatusCode, target)
	}
}
