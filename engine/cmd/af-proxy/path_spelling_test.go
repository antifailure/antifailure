package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A rule for a path has to hold however the path is spelled, and it is the real
// sidecar that has to hold it, so each spelling here is written onto a socket and
// read back from the log and from what arrived at the provider.

const spelledHost = "api.pathrules.test"

// oneCharge are spellings every service reads as /v1/charges or as something under it,
// so the rule for that path decides.
var oneCharge = []string{
	"/v1/charges", "/v1/charges/", "/v1/charges/ch_1", "/v1/%63harges", "/v1%2Fcharges", "/v1/charges//ch_1",
}

// unclearCharge are spellings only some services read that way. Nothing here can know
// which service this is, so the request is refused.
var unclearCharge = []string{
	"//v1/charges", "/v1//charges", "///v1///charges//",
	"/./v1/charges", "/v1/./charges", "/x/../v1/charges", "/v1/x/../charges", "/../v1/charges",
	"/%2e/v1/charges", "/x/%2e%2e/v1/charges", "/x/%252e%252e/v1/charges",
	"/v1/%2563harges", "/v1%252Fcharges", "/%2Fv1/charges",
	"/v1%5Ccharges", "/x/..%5Cv1/charges",
	"/v1;a=b/charges", "/v1/charges;a=b", "/v1/charges%3Ba", "/x/..;/v1/charges",
	"/x//../v1/charges", "/v1//../charges",
	"/v1;a%2Fb/charges", "/v1/charges;%2F..%2Fpublic", "/v1/q%252Fw/../%2563harges", "/v1/q%2Fw/../charges",
	"/v1/charges/../customers",
	"/v1;%2Fx/charges", "//host/v1/charges", "/%5Chost/v1/charges", "/v1/charges%3Fx", "/v1/charges%23x",
}

// casedCharge differ from the rule's path in letter case alone, which many services
// ignore.
var casedCharge = []string{"/V1/charges", "/v1/Charges/ch_1", "/v1/%43harges"}

// otherPaths are not under the rule in any reading, and have to stay allowed. The odd
// ones are here because an odd path is not a reason to refuse anything.
var otherPaths = []string{
	"/", "/v1/customers", "/v1/chargesheet", "/v2/charges", "/charges",
	"/v1//customers", "/V1/Customers", "/files/a%2Fb", "/files/a;b", "/..hidden/x", "/files/100%25", "/v1/charge%73heet",
}

// realService is the provider outside, and remembers the request line exactly as it came.
type realService struct {
	mu    sync.Mutex
	asked []string
	host  string
	heads []http.Header
	// answer replaces the usual answer when it returns true.
	answer func(http.ResponseWriter, *http.Request) bool
}

func (o *realService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	o.asked = append(o.asked, r.RequestURI)
	o.host = r.Host
	o.heads = append(o.heads, r.Header.Clone())
	o.mu.Unlock()
	if o.answer != nil && o.answer(w, r) {
		return
	}
	_, _ = io.WriteString(w, "the provider answered")
}

func (o *realService) takeHeads() []http.Header {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := o.heads
	o.heads = nil
	return out
}

func (o *realService) take() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := o.asked
	o.asked = nil
	return out
}

// spelledRig is one policy with a way in for each kind of client.
type spelledRig struct {
	*sidecar
	service *realService
	ways    map[string]func(t *testing.T, target string) string

	roots                       *x509.CertPool
	explicit, openHTTP, openTLS string
	mu                          sync.Mutex
	addresses                   []string
}

// dialed are the addresses the sidecar opened connections to since the last call.
func (r *spelledRig) dialed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.addresses
	r.addresses = nil
	return out
}

func newSpelledRig(t *testing.T, rules ...schema.EgressRule) *spelledRig {
	t.Helper()
	return newSpelledRigWith(t, schema.ModeBlock, rules...)
}

func newSpelledRigWith(t *testing.T, otherwise schema.Mode, rules ...schema.EgressRule) *spelledRig {
	t.Helper()
	for i := range rules {
		if rules[i].Host == "" {
			rules[i].Host = spelledHost
		}
	}
	o := &realService{}
	plain := httptest.NewUnstartedServer(o)
	plain.Config.Protocols = new(http.Protocols)
	plain.Config.Protocols.SetHTTP1(true)
	plain.Config.Protocols.SetUnencryptedHTTP2(true)
	plain.Start()
	t.Cleanup(plain.Close)

	certPEM, keyPEM, err := GenerateAuthority("spelled-origin", time.Now())
	require.NoError(t, err)
	originCA, err := newCertAuthority(certPEM, keyPEM)
	require.NoError(t, err)
	leaf, err := originCA.leaf(spelledHost)
	require.NoError(t, err)
	originRoots := x509.NewCertPool()
	require.True(t, originRoots.AppendCertsFromPEM([]byte(certPEM)))
	secure := httptest.NewUnstartedServer(o)
	secure.TLS = &tls.Config{Certificates: []tls.Certificate{*leaf}, MinVersion: tls.VersionTLS12}
	secure.EnableHTTP2 = true
	secure.StartTLS()
	t.Cleanup(secure.Close)

	s := newSidecar(t, &schema.Egress{Default: otherwise, Rules: rules})
	s.transport = newForwardTransport(nil) // the one that ships, not the one of newSidecar
	envRoots := environmentCA(t, s)
	pointSidecarAt(t, s, secure.Listener.Addr().String(), originRoots)
	secureDial := s.transport.DialContext
	rig := &spelledRig{sidecar: s, service: o, roots: envRoots}
	for _, tr := range []*http.Transport{s.transport, s.transportH2, s.transportH2C} {
		tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, _ := net.SplitHostPort(address)
			if host == spelledHost {
				rig.mu.Lock()
				rig.addresses = append(rig.addresses, address)
				rig.mu.Unlock()
				if port != "80" {
					address = net.JoinHostPort(host, "443")
				}
			}
			if port == "80" {
				_, plainPort, _ := net.SplitHostPort(plain.Listener.Addr().String())
				return s.dialGuarded(ctx, network, net.JoinHostPort(host, plainPort))
			}
			return secureDial(ctx, network, address)
		}
	}
	s.credentials["PATH_KEY"] = "sk_test_path"
	s.emulators = map[string]emulatorRoute{"local": {Address: plain.Listener.Addr().String()}}
	s.mocks = mockpack.New([]mockpack.Pack{{
		Name: "charges", Hosts: []string{spelledHost},
		Routes: []mockpack.Route{{Method: "GET", Path: "/v1/charges", Status: 200, Body: json.RawMessage(`{"mocked":true}`)}},
	}})

	explicit := httptest.NewServer(s.proxy)
	t.Cleanup(explicit.Close)
	openHTTP := frontDoor(t, s.serveTransparentHTTP)
	openTLS := frontDoor(t, s.serveTransparentTLS)
	inside := &tls.Config{ServerName: spelledHost, RootCAs: envRoots, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}

	rig.explicit, rig.openHTTP, rig.openTLS = explicit.Listener.Addr().String(), openHTTP, openTLS
	rig.ways = map[string]func(*testing.T, string) string{
		"proxy": func(t *testing.T, target string) string {
			if strings.HasPrefix(target, "/") {
				target = "http://" + spelledHost + target
			}
			return askRaw(t, dialTo(t, explicit.Listener.Addr().String()), target)
		},
		"connect": func(t *testing.T, target string) string {
			conn := dialTo(t, explicit.Listener.Addr().String())
			_, err := fmt.Fprintf(conn, "CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\n\r\n", spelledHost, spelledHost)
			require.NoError(t, err)
			line, err := readHead(conn)
			require.NoError(t, err)
			require.Contains(t, line, "200")
			return askRaw(t, tls.Client(conn, inside), target)
		},
		"transparent": func(t *testing.T, target string) string {
			return askRaw(t, dialTo(t, openHTTP), target)
		},
		"inspected": func(t *testing.T, target string) string {
			return askRaw(t, tls.Client(dialTo(t, openTLS), inside), target)
		},
		"http2": func(t *testing.T, target string) string {
			tr := &http.Transport{
				TLSClientConfig:   &tls.Config{RootCAs: envRoots, MinVersion: tls.VersionTLS12},
				ForceAttemptHTTP2: true, DisableKeepAlives: true,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "tcp", openTLS)
				},
			}
			defer tr.CloseIdleConnections()
			if !strings.HasPrefix(target, "/") {
				h2 := inside.Clone()
				h2.NextProtos = []string{"h2"}
				return askRawH2(t, tls.Client(dialTo(t, openTLS), h2), "https", spelledHost, target)
			}
			decoded, err := url.PathUnescape(target)
			require.NoError(t, err)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+spelledHost, nil)
			require.NoError(t, err)
			req.URL.Path, req.URL.RawPath = decoded, target
			require.Equal(t, target, req.URL.RequestURI(), "the client would send another spelling")
			resp, err := tr.RoundTrip(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			require.Equal(t, 2, resp.ProtoMajor)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			return string(body)
		},
	}
	return rig
}

func dialTo(t *testing.T, address string) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", address)
	require.NoError(t, err)
	require.NoError(t, conn.SetDeadline(time.Now().Add(20*time.Second)))
	return conn
}

// readHead reads one response head and not a byte more, so TLS can begin after it.
func readHead(conn net.Conn) (string, error) {
	var b strings.Builder
	one := make([]byte, 1)
	for !strings.HasSuffix(b.String(), "\r\n\r\n") {
		if _, err := io.ReadFull(conn, one); err != nil {
			return "", err
		}
		b.WriteByte(one[0])
	}
	return b.String(), nil
}

// askRaw writes the request line itself, because a client library would tidy it.
func askRaw(t *testing.T, conn net.Conn, target string) string {
	t.Helper()
	defer func() { _ = conn.Close() }()
	_, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", target, spelledHost)
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.Status + "\n" + string(body)
}

// askRawH2 writes the frames itself, because a client library refuses to send a path
// that does not start with a slash.
func askRawH2(t *testing.T, conn net.Conn, scheme, authority, target string) string {
	t.Helper()
	return askH2Fields(t, conn, [][2]string{{":method", "GET"}, {":scheme", scheme}, {":authority", authority}, {":path", target}})
}

func askH2Fields(t *testing.T, conn net.Conn, fields [][2]string) string {
	t.Helper()
	defer func() { _ = conn.Close() }()
	_, err := io.WriteString(conn, http2.ClientPreface)
	require.NoError(t, err)
	fr := http2.NewFramer(conn, conn)
	require.NoError(t, fr.WriteSettings())
	var head bytes.Buffer
	enc := hpack.NewEncoder(&head)
	for _, f := range fields {
		require.NoError(t, enc.WriteField(hpack.HeaderField{Name: f[0], Value: f[1]}))
	}
	require.NoError(t, fr.WriteHeaders(http2.HeadersFrameParam{
		StreamID: 1, BlockFragment: head.Bytes(), EndStream: true, EndHeaders: true}))
	fr.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
	answer := ""
	for {
		f, err := fr.ReadFrame()
		require.NoError(t, err)
		switch f := f.(type) {
		case *http2.MetaHeadersFrame:
			answer = f.PseudoValue("status") + "\n"
		case *http2.DataFrame:
			answer += string(f.Data())
		case *http2.RSTStreamFrame:
			// net/http refused the request before any handler saw it.
			return "400 the stream was refused\n"
		}
		if h := f.Header(); h.StreamID == 1 && h.Flags.Has(http2.FlagDataEndStream) {
			return answer
		}
	}
}

// ask sends one spelling and returns the one decision it caused, what the provider was
// asked, and the answer.
func (r *spelledRig) ask(t *testing.T, way, target string) (record, []string, string) {
	t.Helper()
	r.service.take()
	decided := func() []record {
		var out []record
		for _, rec := range r.decisions() {
			if rec.Event == "decision" && rec.Method != http.MethodConnect {
				out = append(out, rec)
			}
		}
		return out
	}
	before := len(decided())
	body := r.ways[way](t, target)
	require.Eventually(t, func() bool { return len(decided()) == before+1 }, 5*time.Second, time.Millisecond,
		"one request, one line in the log")
	return decided()[before], r.service.take(), body
}

// arrived reports whether exactly this request, spelled as it was sent, reached the
// provider.
func arrived(got []string, target string) bool {
	return len(got) == 1 && got[0] == target
}

var spelledWays = []string{"proxy", "connect", "transparent", "inspected", "http2"}

// reportSpelling prints one line for each spelling, so that a red run is the table.
func reportSpelling(t *testing.T, target string, wrong []string) {
	t.Helper()
	if len(wrong) > 0 {
		t.Errorf("%-30s wrong through %s", target, strings.Join(wrong, ", "))
	}
}

func TestAPathRuleHoldsForEverySpelling(t *testing.T) {
	for _, mode := range []schema.Mode{
		schema.ModeBlock, schema.ModeMock, schema.ModeCapture, schema.ModeSandbox, schema.ModeEmulate, schema.ModeSynth,
	} {
		t.Run(string(mode), func(t *testing.T) {
			rule := schema.EgressRule{Mode: mode, Paths: []string{"/v1/charges"}}
			switch mode {
			case schema.ModeSandbox:
				rule.Credential = "PATH_KEY"
			case schema.ModeEmulate:
				rule.Emulator = "local"
			}
			rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow}, rule)
			for _, target := range oneCharge {
				var wrong []string
				for _, way := range spelledWays {
					rec, asked, body := rig.ask(t, way, target)
					ok := rec.Mode == string(mode)
					switch mode {
					case schema.ModeSandbox:
						ok = ok && rec.Substituted && arrived(asked, target)
					case schema.ModeEmulate:
						ok = ok && rec.Emulator == "local" && arrived(asked, target)
					case schema.ModeMock:
						ok = ok && len(asked) == 0
						if !strings.HasSuffix(target, "ch_1") {
							ok = ok && strings.Contains(body, `"mocked"`)
						}
					default:
						ok = ok && len(asked) == 0
					}
					if !ok {
						wrong = append(wrong, way)
					}
				}
				reportSpelling(t, target, wrong)
			}
			for _, target := range append(casedCharge, unclearCharge...) {
				words := "in its plain form"
				if slices.Contains(casedCharge, target) {
					words = "differs only in letter case"
				}
				var wrong []string
				for _, way := range spelledWays {
					rec, asked, body := rig.ask(t, way, target)
					if rec.Mode != string(schema.ModeBlock) || rec.Allowed || rec.Rule != spelledHost || len(asked) != 0 ||
						!strings.Contains(rec.Reason, words) || !strings.Contains(body, words) {
						wrong = append(wrong, way)
					}
				}
				reportSpelling(t, target, wrong)
			}
			for _, target := range otherPaths {
				var wrong []string
				for _, way := range spelledWays {
					rec, asked, _ := rig.ask(t, way, target)
					if rec.Mode != string(schema.ModeAllow) || !arrived(asked, target) {
						wrong = append(wrong, way)
					}
				}
				reportSpelling(t, target, wrong)
			}
		})
	}
}

// The other direction: one path is open and the rest of the host is not.
func TestAnAllowedPathIsNotAWayToAnother(t *testing.T) {
	rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/v1/public"}})
	for _, target := range []string{
		"/v1/public/../charges", "/v1/public/%2e%2e/charges", "/v1/public/%252e%252e/charges",
		"/v1/public/..;/charges", "/v1/public/..%5Ccharges", "/v1/public/x/../../charges", "/v1/public/..%2Fcharges",
		"/v1/public/..;%2Fpublic/charges",
	} {
		var wrong []string
		for _, way := range spelledWays {
			rec, asked, _ := rig.ask(t, way, target)
			if rec.Allowed || len(asked) != 0 {
				wrong = append(wrong, way)
			}
		}
		reportSpelling(t, target, wrong)
	}
	for _, target := range []string{
		"/v1/public", "/v1/public/a", "/v1/public//a", "/v1/public/a%2Fb", "/v1/public/a/../b", "/v1/public/a;b", "/v1/public/a%5Cb",
	} {
		var wrong []string
		for _, way := range spelledWays {
			rec, asked, _ := rig.ask(t, way, target)
			if !rec.Allowed || !arrived(asked, target) {
				wrong = append(wrong, way)
			}
		}
		reportSpelling(t, target, wrong)
	}
}

// The refusal has to be enough to fix the client with.
func TestARefusedSpellingSaysWhatToSend(t *testing.T) {
	rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeMock, Paths: []string{"/v1/charges"}})
	rec, _, body := rig.ask(t, "inspected", "//v1/charges")
	require.Equal(t, "//v1/charges", rec.Path)
	for _, text := range []string{rec.Reason, body} {
		require.Contains(t, text, "The path //v1/charges can be read in more than one way")
		require.Contains(t, text, "the rule for "+spelledHost+" (allow)")
		require.Contains(t, text, "the rule for "+spelledHost+" with the path /v1/charges (mock)")
		require.Contains(t, text, "Send it in its plain form, such as /v1/charges.")
	}
}

// An address with no slash after its scheme goes out as it stands, and each service makes
// its own path of it. It is refused on every way in, in the open and beside a rule that
// allows everything, before the policy is asked.
func TestAnAddressWithoutASlashIsRefused(t *testing.T) {
	rig := newSpelledRig(t, schema.EgressRule{Mode: schema.ModeAllow},
		schema.EgressRule{Mode: schema.ModeAllow, Paths: []string{"/v1/charges"}})
	for _, way := range spelledWays {
		rec, asked, answer := rig.ask(t, way, "https:v1/charges\"<b>")
		require.Empty(t, asked, way)
		require.False(t, rec.Allowed, way)
		require.Equal(t, "block", rec.Mode, way)
		require.Equal(t, http.StatusBadRequest, rec.Status, way)
		require.Equal(t, "https:v1/charges%22%3Cb%3E", rec.Path, way)
		require.Equal(t, opaqueAddress, rec.Reason, way)
		require.True(t, strings.HasPrefix(answer, "400"), "%s answered %s", way, answer)
		require.Contains(t, answer, opaqueAddress, way)
	}
}
