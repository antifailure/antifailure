package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func readAnswer(reader *bufio.Reader, method string) (int, string, error) {
	resp, err := http.ReadResponse(reader, &http.Request{Method: method})
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), err
}

// raw opens a connection on which the bytes of a request are the next thing to write.
func (r *spelledRig) raw(t *testing.T, way string) net.Conn {
	t.Helper()
	inside := &tls.Config{ServerName: spelledHost, RootCAs: r.roots, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}
	tunnel := func(port string) net.Conn {
		conn := dialTo(t, r.explicit)
		_, err := fmt.Fprintf(conn, "CONNECT %s:%s HTTP/1.1\r\nHost: %s:%s\r\n\r\n", spelledHost, port, spelledHost, port)
		require.NoError(t, err)
		head, err := readHead(conn)
		require.NoError(t, err)
		require.Contains(t, head, "200")
		return conn
	}
	var conn net.Conn
	switch way {
	case "proxy":
		conn = dialTo(t, r.explicit)
	case "connect":
		conn = tls.Client(tunnel("443"), inside)
	case "connect to port 8443":
		conn = tls.Client(tunnel("8443"), inside)
	case "connect to a plain port":
		conn = tunnel("80")
	case "transparent":
		conn = dialTo(t, r.openHTTP)
	case "inspected":
		conn = tls.Client(dialTo(t, r.openTLS), inside)
	default:
		t.Fatalf("no way in called %q", way)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func (r *spelledRig) lines() []record {
	return slices.DeleteFunc(r.decisions(), func(rec record) bool { return rec.Event != "decision" })
}

// oddHosts are names that no way in may judge, because something behind the policy could
// read each as another name. The first ones are what net/http makes the blocked name of.
var oddHosts = []string{
	"\uff41" + spelledHost[1:], strings.Replace(spelledHost, ".", "\u3002", 1), "api\u00ad" + spelledHost[3:],
	"[" + spelledHost + "]", spelledHost + "..", "." + spelledHost, "b\u00fccher.test", "api%2e" + spelledHost[4:],
	"127.1", "0x7f.0.0.1", "2130706433", "010.0.0.5", "1.2.3.4.5", "[127.0.0.1]", "[::1", "::1", "[fe80::1%25eth0]", "[2001:db8::5]x", "[2001:db8::5]80", "0x7f000001", "1.2.3.0x4",
	spelledHost + ":0", spelledHost + ":99999", spelledHost + ":x", spelledHost + ":80:80", spelledHost + "@other.test", "a b.test",
	strings.Repeat("a", 64) + ".test", strings.Repeat("abc.", 64) + "test",
}

// askHost sends one request that names a host, and returns the status and the names that
// were looked up. A status of 0 is a connection that was closed without an answer.
func (r *spelledRig) askHost(t *testing.T, way, host string) (int, []string) {
	t.Helper()
	var mu sync.Mutex
	var names []string
	r.resolve = func(_ context.Context, name string) ([]net.IP, error) {
		mu.Lock()
		defer mu.Unlock()
		if ip := net.ParseIP(name); ip != nil {
			return []net.IP{ip}, nil // as the real one does, without asking anybody
		}
		names = append(names, name)
		return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
	}
	first := func(answer string) int {
		status := 0
		_, _ = fmt.Sscan(answer, &status)
		return status
	}
	status := 0
	switch way {
	case "http2":
		conn := tls.Client(dialTo(t, r.openTLS), &tls.Config{ServerName: spelledHost, RootCAs: r.roots, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2"}})
		status = first(askRawH2(t, conn, "https", host, "/ok"))
	case "h2c":
		status = first(askRawH2(t, dialTo(t, r.openHTTP), "http", host, "/ok"))
	case "a tunnel":
		conn := dialTo(t, r.explicit)
		_, err := fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: a.test\r\n\r\n", host)
		require.NoError(t, err)
		head, err := readHead(conn)
		require.NoError(t, err)
		status = first(strings.TrimPrefix(head, "HTTP/1.1 "))
		_ = conn.Close()
	case "a handshake", "a stream":
		address := r.openTLS
		if way == "a stream" {
			address = frontDoor(t, r.serveStream(schema.StreamProtocol{Name: "probe", Port: 443}))
		}
		raw := dialTo(t, address)
		conn := tls.Client(raw, &tls.Config{ServerName: host, InsecureSkipVerify: true}) //nolint:gosec // only the name it sends matters
		_ = conn.HandshakeContext(t.Context())
		_ = raw.Close()
	default:
		conn := r.raw(t, way)
		target := "/ok"
		header := host
		if way == "proxy" {
			target, header = "http://"+host+"/ok", "a.test"
		}
		_, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", target, header)
		require.NoError(t, err)
		status, _, err = readAnswer(bufio.NewReader(conn), "GET")
		require.NoError(t, err)
	}
	mu.Lock()
	defer mu.Unlock()
	return status, names
}

// The table for names: what is judged is what is dialed. An odd name is refused on every
// way in before the policy is asked and before anything looks it up.
func TestAHostIsJudgedAndDialedAsOneName(t *testing.T) {
	rules := func() []schema.EgressRule {
		return []schema.EgressRule{
			{Host: "*", Mode: schema.ModeBlock, Paths: []string{"/never"}},
			{Host: "*.test", Mode: schema.ModeAllow},
			{Host: spelledHost, Mode: schema.ModeBlock},
			{Host: "2001:db8::5", Mode: schema.ModeBlock},
		}
	}
	ways := append(slices.Clone(keptDoors), "a tunnel")
	for _, way := range ways {
		t.Run(way, func(t *testing.T) {
			rig := newSpelledRigWith(t, schema.ModeAllow, append(rules(), schema.EgressRule{Host: spelledHost, Mode: schema.ModeAllow, Paths: []string{"/never"}})...)
			for _, host := range oddHosts {
				if (way == "proxy" || way == "a tunnel") && strings.Contains(host, "@") {
					continue // net/http takes that for a user, and the host behind it is judged
				}
				before := len(rig.lines())
				status, names := rig.askHost(t, way, host)
				if status != 400 || len(names) > 0 || len(rig.service.take()) > 0 {
					t.Errorf("%-28q answered %d, looked up %q", host, status, names)
				}
				for _, rec := range rig.lines()[before:] {
					if (rec.Method != http.MethodConnect || way == "a tunnel") && (rec.Allowed || rec.Reason != unclearHost) {
						t.Errorf("%-28q was judged as %q: %s", host, rec.Host, rec.Reason)
					}
				}
			}
			for _, host := range []string{
				spelledHost, strings.ToUpper(spelledHost), spelledHost + ".", spelledHost + ":", spelledHost + ":80",
				"[2001:db8::5]", "[2001:db8::5]:80", "[2001:DB8:0::5]",
			} {
				status, names := rig.askHost(t, way, host)
				if way == "a tunnel" {
					// Opened to read the requests in it, or refused.
					require.Contains(t, []int{200, 403}, status, "%q", host)
				} else {
					require.Equal(t, 403, status, "%q", host)
				}
				require.Empty(t, names, "%q", host)
			}
			if way == "a tunnel" {
				return
			}
			for _, host := range []string{"a_b.other.test", "xn--bcher-kva.test", "other.test"} {
				_, names := rig.askHost(t, way, host)
				require.Equal(t, []string{host}, names, "a plain name is dialed as it is judged")
				require.True(t, rig.waitFor(t, func(rec record) bool { return rec.Method == "GET" && rec.Host == host }).Allowed)
			}
		})
	}
	for _, way := range []string{"a handshake", "a stream"} {
		t.Run(way, func(t *testing.T) {
			rig := newSpelledRigWith(t, schema.ModeAllow, schema.EgressRule{Host: spelledHost, Mode: schema.ModeBlock},
				schema.EgressRule{Host: "*.test:443", Mode: schema.ModeAllow})
			for _, host := range []string{oddHosts[0], oddHosts[1], oddHosts[2], "127.1", "b\u00fccher.test"} {
				before := len(rig.lines())
				_, names := rig.askHost(t, way, host)
				require.Empty(t, names, "%q was looked up", host)
				require.Eventually(t, func() bool { return len(rig.lines()) == before+1 }, 5*time.Second, time.Millisecond, "%q", host)
				require.Equal(t, unclearHost, rig.lines()[before].Reason)
			}
		})
	}
}

// A full name ends in a dot, and is the same name without it: for the policy, for the
// dial, and for the service.
func TestAFullNameIsSentWithoutItsDot(t *testing.T) {
	rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow}, schema.EgressRule{Mode: schema.ModeBlock, Paths: []string{"/never"}})
	for _, way := range keptDoors {
		status, names := rig.askHost(t, way, spelledHost+".")
		require.Equal(t, 200, status, way)
		require.Equal(t, []string{spelledHost}, names, way)
		rig.service.mu.Lock()
		require.Equal(t, spelledHost, rig.service.host, way)
		rig.service.mu.Unlock()
	}
}

// The scheme in an address says which port is dialed, so it says which one is judged.
func TestAnAddressWithHTTPSIsJudgedOnItsPort(t *testing.T) {
	rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow}, schema.EgressRule{Host: spelledHost + ":443", Mode: schema.ModeBlock})
	for target, want := range map[string]int{"http://" + spelledHost + "/ok": 200, "https://" + spelledHost + "/ok": 403, "http://" + spelledHost + ":443/ok": 403} {
		conn := rig.raw(t, "proxy")
		_, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: a.test\r\nConnection: close\r\n\r\n", target)
		require.NoError(t, err)
		status, _, err := readAnswer(bufio.NewReader(conn), "GET")
		require.NoError(t, err)
		require.Equal(t, want, status, target)
	}
}

func TestAHostHasOneForm(t *testing.T) {
	for named, want := range map[string][2]string{
		"API.Example.com.:8080":  {"api.example.com", "api.example.com:8080"},
		"[2001:DB8:0::5]:80":     {"2001:db8::5", "[2001:db8::5]:80"},
		"[2001:db8:0:0:0:0:0:5]": {"2001:db8::5", "[2001:db8::5]"},
		"10.0.0.5:":              {"10.0.0.5", "10.0.0.5"},
	} {
		host, _, header, ok := plainHost(named, 80)
		require.True(t, ok, named)
		require.Equal(t, want, [2]string{host, header}, named)
	}
}
