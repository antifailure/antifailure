package main

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // a websocket is agreed on with it
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/livekey"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Reading inside TLS is what capture, mock, sandbox, and any rule naming a
// path require, and it is done only where one of those applies.
//
// The rest is tunnelled untouched. That is not laziness: terminating a
// connection means presenting a certificate, and a client that pins its own
// will refuse it. A tunnel works for every client; inspection works for the
// ones that trust the environment's certificate, which is every client in the
// environment because the certificate is injected into it. Doing it only where
// the policy needs it keeps the blast radius of that difference small, and
// makes the failure mode of a pinning client a rule the user can change rather
// than a mystery.
//
// The authority is generated per environment and lives as long as it does.
// A shared one would mean a certificate that outlives the thing it was for,
// sitting in a trust store on somebody's laptop.

// certAuthority signs a certificate per host, on demand.
type certAuthority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey

	mu    sync.Mutex
	cache map[string]*tls.Certificate
}

func newCertAuthority(certPEM, keyPEM string) (*certAuthority, error) {
	if certPEM == "" || keyPEM == "" {
		return nil, errors.New("no environment certificate was provided")
	}
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		return nil, errors.New("the environment certificate is not PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parsing the environment certificate: %w", err)
	}
	keyBlock, _ := pem.Decode([]byte(keyPEM))
	if keyBlock == nil {
		return nil, errors.New("the environment key is not PEM")
	}
	key, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parsing the environment key: %w", err)
	}
	return &certAuthority{cert: cert, key: key, cache: map[string]*tls.Certificate{}}, nil
}

// leaf returns a certificate for one host, signing it the first time.
func (a *certAuthority) leaf(host string) (*tls.Certificate, error) {
	a.mu.Lock()
	if c, ok := a.cache[host]; ok {
		a.mu.Unlock()
		return c, nil
	}
	a.mu.Unlock()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host, Organization: []string{"Antifailure environment"}},
		// Backdated by an hour so that a container whose clock is behind the
		// host's does not reject a certificate issued a moment ago, which is
		// a genuinely common failure and an utterly baffling one.
		NotBefore:   now.Add(-time.Hour),
		NotAfter:    now.Add(30 * 24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, a.cert, &key.PublicKey, a.key)
	if err != nil {
		return nil, err
	}
	out := &tls.Certificate{
		Certificate: [][]byte{der, a.cert.Raw},
		PrivateKey:  key,
		Leaf:        tmpl,
	}
	a.mu.Lock()
	a.cache[host] = out
	a.mu.Unlock()
	return out, nil
}

// GenerateAuthority makes a new environment authority.
//
// Exported so the engine can call it: the authority is created on the host,
// written into the sidecar, and injected into every service's trust store, and
// having one implementation means the certificate the sidecar signs with and
// the certificate the services trust cannot drift apart.
func GenerateAuthority(envID string, now time.Time) (certPEM, keyPEM string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			// Named for the environment, so somebody who finds one in a trust
			// store knows exactly what it was for and that it should not be
			// there any more.
			CommonName:   "Antifailure " + envID,
			Organization: []string{"Antifailure environment authority"},
		},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(30 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		// One level. This signs leaves and nothing else, so it cannot be used
		// to mint another authority.
		MaxPathLen:     0,
		MaxPathLenZero: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", err
	}
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM, nil
}

// inspectTLS terminates a connection, applies the policy to each request
// inside it, and forwards what is allowed.
func (p *proxy) inspectTLS(conn net.Conn, br *bufio.Reader, sni string, port int) {
	leaf, err := p.ca.leaf(sni)
	if err != nil {
		p.emit(record{
			Event: "decision", Method: http.MethodConnect, Host: sni, Port: port, TLS: true,
			Mode: "block", Allowed: false, Via: "inspect",
			Reason: "The environment certificate could not be issued for this host.",
			Error:  err.Error(),
		})
		return
	}

	server := tls.Server(&prefixedConn{Conn: conn, r: br}, &tls.Config{
		Certificates: []tls.Certificate{*leaf},
		MinVersion:   tls.VersionTLS12,
		// Offered in preference order, and the negotiated protocol decides
		// how the connection is read below. Naming none of them left the
		// negotiated protocol empty, which every gRPC client refuses outright:
		// HTTP/2 over TLS is negotiated with ALPN, gRPC is HTTP/2, so a
		// terminator that selects no protocol is one gRPC will not talk to.
		NextProtos: []string{"h2", "http/1.1"},
	})
	_ = server.SetDeadline(time.Now().Add(30 * time.Second))
	if err := server.Handshake(); err != nil {
		// The test browser hangs up on a certificate it does not know, and comes back
		// to accept it. That is nobody's refusal, and counting it would report every
		// mocked host as one the rules forgot.
		if p.parent != nil {
			p.emit(record{Event: "browser_handshake", Host: sni, Port: 443, TLS: true, Via: "inspect", Error: err.Error(),
				Reason: "The test browser ended the TLS handshake. It does this once for each certificate it does not know, and then comes back."})
			return
		}
		// A client that pins its own certificate lands here. It is reported as
		// its own thing rather than as a policy refusal, because the fix is a
		// rule change and not a code change, and calling it blocked would send
		// somebody to the wrong line of the manifest.
		p.emit(record{
			Event: "decision", Method: http.MethodConnect, Host: sni, Port: port, TLS: true,
			Mode: "block", Allowed: false, Via: "inspect",
			Reason: "This client refused the environment certificate, which usually means it pins " +
				"its own. Set this host to allow so that its traffic is tunnelled rather than inspected.",
			Error: err.Error(),
		})
		return
	}
	_ = server.SetDeadline(time.Time{})
	defer func() { _ = server.Close() }()

	// The reader follows the handshake. Negotiating h2 and then reading
	// HTTP/1.1 anyway would be worse than negotiating nothing, because the
	// client would have committed to HTTP/2 and every frame it sent would be
	// misparsed as a request line.
	if server.ConnectionState().NegotiatedProtocol == "h2" {
		p.serveInspectedH2(server, sni, port)
		return
	}

	p.serveRequests(server, bufio.NewReader(server), door{host: sni, port: port, tls: true, via: "inspect"})
}

// door is the way a connection came in, for the HTTP/1.1 requests read from it.
type door struct {
	// host is where a request goes that carries no Host header. It is empty when only
	// the header can say.
	host string
	// port is the one the client dialed, whatever a Host header adds to the name.
	port int
	tls  bool
	via  string
}

func (d door) scheme() string {
	if d.tls {
		return "https"
	}
	return "http"
}

// authority is the address to dial for a host that sentHost let through.
func (d door) authority(host string) string {
	if (d.tls && d.port == 443) || (!d.tls && d.port == 80) {
		return urlHost(host)
	}
	return net.JoinHostPort(host, strconv.Itoa(d.port))
}

// serveRequests reads one connection request by request and decides each on its own.
//
// A client that keeps a connection open to an allowed path and then asks for a refused
// one must be refused for the second, which is exactly what a tunnel cannot do. The
// plain and the inspected way both come through here, so neither can miss a request or a
// mode that the other one has.
//
// One reader says where a request ends, and only what it read is sent on, written anew.
// So a length that two readers would take differently has one meaning by the time it
// reaches a service.
func (p *proxy) serveRequests(conn net.Conn, buffered *bufio.Reader, d door) {
	limit := &headLimit{r: buffered}
	reader := bufio.NewReader(limit)
	wait := 30 * time.Second
	for {
		limit.left = maxRequestHead
		_ = conn.SetReadDeadline(time.Now().Add(wait))
		req, err := http.ReadRequest(reader)
		if err != nil {
			if !clientLeft(err) {
				p.refuseUnread(conn, d, d.host, http.MethodGet, unreadableRequest, err)
			}
			return
		}
		_ = conn.SetReadDeadline(time.Time{})
		limit.left = -1
		wait = 120 * time.Second

		// The name comes from the Host header and the port does not.
		//
		// The client dialed the port of this door: the name it wrote in the header is a
		// claim about where it wanted to go, and the port it wrote there is a claim about
		// nothing at all. Taking the port from the header let a client pick both the port
		// the sidecar dialed upstream and the port the policy was evaluated against, so
		// Host: allowed.example.com:6379 opened a raw socket to somebody's Redis through a
		// rule whose author had written down a web API, and a rule scoped to :80 could be
		// stepped around by naming any other number.
		if req.Host == "" {
			req.Host = d.host
		}
		if req.Host == "" {
			p.refuseUnread(conn, d, "", req.Method, noHostHeader, nil)
			return
		}
		host, _, header, ok := p.sentHost(req.Host, d.port, d.tls, req.Method, d.via)
		if !ok {
			writeRawError(conn, http.StatusBadRequest, unclearHost)
			return
		}
		req.Host = header
		if !plainHeaders(req.Header) {
			p.refuseUnread(conn, d, host, req.Method, unreadableRequest, nil)
			return
		}
		if p.refusesTunnel(req.Method, host, d) {
			writeRawError(conn, http.StatusBadRequest, tunnelInside)
			return
		}
		if isWebSocket(req.Header) && req.Body != nil && req.Body != http.NoBody {
			// What follows would be read as the body by one side and as the socket by the
			// other.
			p.refuseUnread(conn, d, host, req.Method, unreadableRequest, nil)
			return
		}
		if !p.serveRequest(conn, reader, req, host, d) {
			return
		}
	}
}

const (
	unreadableRequest = "Antifailure could not read this request, so it was not sent on. " +
		"It is not valid HTTP/1.1, or its length can be read in more than one way."
	noHostHeader = "Antifailure could not tell which host this request was for, because it carried no Host header."
	tunnelInside = "Antifailure does not open a tunnel for a CONNECT on a connection that is already to a service."
)

// plainHeaders reports whether every header has a name that HTTP allows. The reader lets
// "Transfer-Encoding : chunked" through as a header of another name, and a service that
// drops the space would end the body somewhere else.
func plainHeaders(h http.Header) bool {
	for name := range h {
		for i := 0; i < len(name); i++ {
			if c := name[i]; c <= ' ' || c >= 0x7f || strings.IndexByte("()<>@,;:\\\"/[]?={}", c) >= 0 {
				return false
			}
		}
	}
	return true
}

// maxRequestHead is the most a request line and its headers may take together, which is
// what net/http allows on the other ways in.
const maxRequestHead = 1 << 20

var errHeadTooLong = errors.New("the request line and the headers are too long")

// headLimit stops reading when a request head is too long, so that one client cannot fill
// the memory of the sidecar. A left of less than nothing is no limit, for a body.
type headLimit struct {
	r    io.Reader
	left int
}

func (l *headLimit) Read(buf []byte) (int, error) {
	if l.left == 0 {
		return 0, errHeadTooLong
	}
	if l.left > 0 && len(buf) > l.left {
		buf = buf[:l.left]
	}
	n, err := l.r.Read(buf)
	if l.left > 0 {
		l.left -= n
	}
	return n, err
}

// errSwitched is an answer of 101 to a request that asked for no other protocol.
var errSwitched = errors.New("the service changed to another protocol, which nobody asked for")

// roundTrip sends a request and takes no answer that would make a tunnel of the
// connection, because nobody could read what goes through it.
func roundTrip(tr *http.Transport, r *http.Request) (*http.Response, error) {
	resp, err := tr.RoundTrip(r)
	if err == nil && resp.StatusCode == http.StatusSwitchingProtocols {
		_ = resp.Body.Close()
		return nil, errSwitched
	}
	return resp, err
}

// openSocket sends a request for a websocket, and takes a 101 only when it agrees to that
// one.
func openSocket(tr *http.Transport, r *http.Request) (*http.Response, error) {
	resp, err := tr.RoundTrip(r)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		return resp, err
	}
	// RFC 6455 names SHA-1 here. It proves that the service read the key, and no more.
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11")) //nolint:gosec // the protocol asks for it
	if !isWebSocket(resp.Header) || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		_ = resp.Body.Close()
		return nil, errSwitched
	}
	return resp, nil
}

// clientLeft reports whether reading ended because there was nothing more to read.
func clientLeft(err error) bool {
	var network net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.ErrClosedPipe) ||
		errors.As(err, &network)
}

// refusesTunnel reports, and logs, a CONNECT inside a connection that is already to a
// service. HTTP/1.1 and HTTP/2 both ask here, and each writes the answer in its own way.
func (p *proxy) refusesTunnel(method, host string, d door) bool {
	if method != http.MethodConnect {
		return false
	}
	p.emit(record{
		Event: "decision", Method: method, Host: host, Port: d.port, TLS: d.tls,
		Mode: string(schema.ModeBlock), Reason: tunnelInside, Status: http.StatusBadRequest, Via: d.via,
	})
	return true
}

// refuseUnread answers 400 to something no rule can decide, and logs it.
func (p *proxy) refuseUnread(conn net.Conn, d door, host, method, reason string, err error) {
	rec := record{
		Event: "decision", Method: method, Host: host, Port: d.port, TLS: d.tls,
		Mode: string(schema.ModeBlock), Reason: reason, Status: http.StatusBadRequest, Via: d.via,
	}
	if errors.Is(err, errHeadTooLong) {
		rec.Reason, rec.Status = "Antifailure did not read this request to its end, because "+err.Error()+".", http.StatusRequestHeaderFieldsTooLarge
	} else if err != nil {
		// Only what kind of fault it was: the text quotes what the client sent.
		rec.Error = "malformed request"
	}
	p.emit(rec)
	writeRawError(conn, rec.Status, rec.Reason)
}

// clientBody is the body of a request as it is read off the connection.
type clientBody struct {
	io.ReadCloser
	// goAhead is called before the first read, for a client that waits to be asked.
	goAhead func()
	once    sync.Once
	ended   atomic.Bool
	// trailer is filled in when the body has ended. A stream is sent on while it is read,
	// so this is the first moment its trailers can be looked through.
	trailer func() http.Header
	found   atomic.Pointer[[]livekey.Finding]
}

// errLiveCredential ends a request whose trailers carry a live credential. The transport
// drops the connection instead of finishing the request, so they are never sent.
var errLiveCredential = errors.New("the trailers of this request carry a live credential")

func (b *clientBody) Read(buf []byte) (int, error) {
	if b.goAhead != nil {
		b.once.Do(b.goAhead)
	}
	n, err := b.ReadCloser.Read(buf)
	if errors.Is(err, io.EOF) {
		b.ended.Store(true)
		if found := livekey.ScanHeaders(b.trailer()); len(found) > 0 {
			b.found.Store(&found)
			return n, errLiveCredential
		}
	}
	return n, err
}

// liveCredentials is the tripwire, and looks through the trailers too when it has read the
// body to its end.
func (p *proxy) liveCredentials(req *http.Request, host string) ([]livekey.Finding, error) {
	found, err := p.tripwire(req, host)
	if len(found) == 0 && errors.Is(err, errLiveCredential) {
		return livekey.ScanHeaders(req.Trailer), nil
	}
	if err != nil || len(found) > 0 {
		return found, err
	}
	return livekey.ScanHeaders(req.Trailer), nil
}

// countedBody counts the bytes of an answer.
type countedBody struct {
	io.ReadCloser
	n int64
}

func (b *countedBody) Read(buf []byte) (int, error) {
	n, err := b.ReadCloser.Read(buf)
	b.n += int64(n)
	return n, err
}

// isWebSocket reports whether a request asks to turn the connection into a websocket.
//
// It is the one upgrade that is passed on. After any other, such as h2c or TLS, the
// connection would carry requests that nobody decides. A service that is not asked to
// upgrade answers in HTTP/1.1, as RFC 9110 has it.
func isWebSocket(h http.Header) bool {
	if !strings.EqualFold(strings.TrimSpace(h.Get("Upgrade")), "websocket") {
		return false
	}
	for _, line := range h.Values("Connection") {
		for _, token := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}
	return false
}

// sentPath is the path of a request as the service will get it, still encoded. The
// policy needs it like that: decoded, an encoded slash looks like any other.
//
// It reports false for an address with no slash after its scheme, such as
// "https:v1/charges", which net/url keeps whole and calls opaque. Go would put it on the
// request line as it stands and each service would make its own path of it, so it is
// refused before the policy is asked. Every way into the proxy goes through here.
func (p *proxy) sentPath(r *http.Request, host string, port int, isTLS bool, via string) (string, bool) {
	if r.URL.Opaque == "" {
		return r.URL.EscapedPath(), true
	}
	p.emit(record{
		Event: "decision", Method: r.Method, Host: host, Port: port,
		Path: policy.QuotePath(r.URL.Scheme + ":" + r.URL.Opaque), TLS: isTLS, Mode: string(schema.ModeBlock),
		Reason: opaqueAddress, Status: http.StatusBadRequest, Via: via,
	})
	return "", false
}

const opaqueAddress = "The address of this request has no slash before its path, so there is no telling " +
	"which path the service would read. Send a path that starts with a slash."

// insideModes are the modes answered inside the environment. Every way in looks them up
// here, so a mode is served on all of them or on none.
var insideModes = map[schema.Mode]func(*proxy, io.Writer, *http.Request, policy.Request, policy.Decision, *record){
	schema.ModeCapture: func(p *proxy, w io.Writer, r *http.Request, preq policy.Request, d policy.Decision, rec *record) {
		p.capture(w, r, preq, d, rec)
	},
	schema.ModeSynth: func(p *proxy, w io.Writer, r *http.Request, preq policy.Request, _ policy.Decision, rec *record) {
		p.serveSynth(w, r, preq.Host, rec)
	},
	schema.ModeMock: func(p *proxy, w io.Writer, r *http.Request, preq policy.Request, _ policy.Decision, rec *record) {
		p.serveMock(w, r, preq.Host, rec)
	},
	// This is the mode that carries the whole claim. The client believed it was talking to
	// the provider, over TLS the certificate it checked was issued for the provider's own
	// name by the authority this environment installed, and the answer came from a
	// container beside it. Nothing in the application knows.
	schema.ModeEmulate: func(p *proxy, w io.Writer, r *http.Request, preq policy.Request, d policy.Decision, rec *record) {
		p.serveEmulated(w, r, preq.Host, d, rec)
	},
}

// serveRequest decides one request and reports whether the connection can carry another.
func (p *proxy) serveRequest(w net.Conn, reader *bufio.Reader, req *http.Request, host string, at door) bool {
	started := time.Now()
	path, ok := p.sentPath(req, host, at.port, at.tls, at.via)
	if !ok {
		writeRawError(w, http.StatusBadRequest, opaqueAddress)
		return false
	}
	preq := policy.Request{Host: host, Port: at.port, Method: req.Method, Path: path, TLS: at.tls}
	d := p.engine.Evaluate(preq)

	rec := record{
		Event: "decision", Method: req.Method, Host: host, Port: at.port, Path: req.URL.Path,
		TLS: at.tls, Mode: string(d.Mode), Rule: d.RuleHost, Reason: d.Reason(),
		Allowed: d.Allowed(), Via: at.via,
	}

	// The next request starts where this body ends, so the connection is used again only
	// when the body was read to its end.
	bodyRead := func() bool { return true }
	streamed := func() []livekey.Finding { return nil }
	if req.Body != nil && req.Body != http.NoBody {
		body := &clientBody{ReadCloser: req.Body, trailer: func() http.Header { return req.Trailer }}
		streamed = func() []livekey.Finding {
			if found := body.found.Load(); found != nil {
				return *found
			}
			return nil
		}
		if req.ProtoAtLeast(1, 1) && strings.EqualFold(strings.TrimSpace(req.Header.Get("Expect")), "100-continue") {
			body.goAhead = func() { _, _ = io.WriteString(w, "HTTP/1.1 100 Continue\r\n\r\n") }
		}
		req.Body, bodyRead = body, body.ended.Load
	}

	p.notePageCredential(&rec, req, d)
	// The tripwire runs before anything is forwarded, in every mode. A
	// credential that can act on production must not reach an environment
	// running unreviewed code against a copy of production data.
	if found, scanErr := p.liveCredentials(req, host); scanErr != nil {
		rec.Status = http.StatusForbidden
		rec.Allowed = false
		rec.Reason = "Credential inspection could not complete: " + scanErr.Error()
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		writeRawForbidden(w, "Antifailure refused a request it could not inspect for live credentials.")
		return false
	} else if len(found) > 0 {
		rec.Status = http.StatusForbidden
		rec.Allowed = false
		rec.Reason = "This request carries a live credential: " + livekey.Describe(found)
		if rec.Credential != "" {
			rec.Credential = carriedYes
		}
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		writeRawForbidden(w, refusalForLiveCredential(preq, found))
		return false
	}

	if answer, ok := insideModes[d.Mode]; ok {
		// The record is emitted after the answer rather than before it, so that a
		// capture this build refuses is logged as the refusal it was. Emitting the 200
		// first and then refusing produced a decision log that disagreed with the
		// response the application received.
		answer(p, w, req, preq, d, &rec)
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		return false
	}
	if !d.Allowed() {
		rec.Peer = peerIP(w.RemoteAddr().String())
		rec.Status = http.StatusForbidden
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		writeRefusalRaw(w, d, preq)
		// Closed rather than kept open. A refusal is the end of what this
		// connection was for, and leaving it open invites the client to retry
		// on it forever.
		return false
	}

	socket := isWebSocket(req.Header)
	if socket && d.Mode == schema.ModeSandbox {
		rec.Mode = string(schema.ModeBlock)
		rec.Allowed = false
		rec.Reason = socketInSandbox
		rec.Status = http.StatusForbidden
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		writeRawForbidden(w, "Antifailure refused this request.\n\n"+socketInSandbox+"\n")
		return false
	}

	outbound := req.Clone(req.Context())
	outbound.RequestURI = ""
	outbound.URL.Scheme = at.scheme()
	outbound.URL.Host = at.authority(host)
	// The map itself, because the trailers of a body are known only when it was read.
	outbound.Trailer = req.Trailer
	for _, h := range hopByHop {
		outbound.Header.Del(h)
	}
	if socket {
		outbound.Header.Set("Connection", "Upgrade")
		outbound.Header.Set("Upgrade", "websocket")
	}
	// Answered here, by the first read of the body.
	outbound.Header.Del("Expect")
	if len(outbound.Header.Values("User-Agent")) == 0 {
		// Present and empty is how net/http is told not to add its own.
		outbound.Header.Set("User-Agent", "")
	}
	if d.Mode == schema.ModeSandbox {
		// An application configured with a sandbox key is an application
		// somebody can misconfigure. Replacing it here is a mistake nobody
		// can make, because whatever the application sent is discarded before
		// the request leaves.
		applySandbox(outbound, host, p.credentials[d.Credential])
		rec.Substituted = p.credentials[d.Credential] != ""
	}

	if d.RateLimit != "" {
		// Shaped before the request leaves, not after. Waiting here is
		// truthful; refusing would look to the application exactly like the
		// host being down.
		if waited := p.limits.wait(d.RuleHost, d.RateLimit); waited > 0 {
			rec.WaitedMs = waited.Milliseconds()
			rec.Limit = describeRate(d.RateLimit)
		}
	}

	send := roundTrip
	if socket {
		send = openSocket
	}
	resp, err := send(p.transport, outbound)
	if found := streamed(); len(found) > 0 {
		if err == nil {
			_ = resp.Body.Close()
		}
		rec.Status = http.StatusForbidden
		rec.Allowed = false
		rec.Reason = "This request carries a live credential: " + livekey.Describe(found)
		if rec.Credential != "" {
			rec.Credential = carriedYes
		}
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		writeRawForbidden(w, refusalForLiveCredential(preq, found))
		return false
	}
	if err != nil {
		rec.Error = err.Error()
		rec.Status = http.StatusBadGateway
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		writeRawError(w, http.StatusBadGateway, "Antifailure could not reach "+host+": "+err.Error())
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	dropOurHeaders(resp.Header)
	rec.Status = resp.StatusCode
	if resp.StatusCode == http.StatusSwitchingProtocols {
		rec.Bytes = joinSocket(w, reader, resp)
		rec.Reason += " It opened a websocket, and nothing sent inside it was looked at."
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		return false
	}
	p.recordResponse(d, host, req.Method, req.URL.Path, resp)

	if !req.ProtoAtLeast(1, 1) {
		// A client of HTTP/1.0 knows no chunks, so the end of the connection ends the body.
		resp.Proto, resp.ProtoMajor, resp.ProtoMinor = "HTTP/1.0", 1, 0
		resp.TransferEncoding, resp.Trailer, resp.Close = nil, nil, true
	}
	if !bodyRead() || req.Close {
		resp.Close = true
	}
	body := &countedBody{ReadCloser: resp.Body}
	if resp.Body != http.NoBody {
		resp.Body = body
	}
	// Written with Write rather than by hand, so that chunked encoding,
	// trailers, and connection semantics are the standard library's problem
	// and not a source of subtle corruption in somebody's API response.
	err = resp.Write(w)
	rec.Bytes = body.n
	rec.Duration = time.Since(started).String()
	if found := streamed(); len(found) > 0 {
		// The service had begun to answer, so all that is left is to say so in the log and
		// to end the connection.
		rec.Allowed = false
		rec.Reason = "This request carries a live credential: " + livekey.Describe(found)
		p.emit(rec)
		return false
	}
	if err != nil {
		rec.Error = err.Error()
		p.emit(rec)
		return false
	}
	p.emit(rec)
	return !resp.Close
}

// socketInSandbox is why a sandbox rule opens no websocket.
const socketInSandbox = "This rule is sandbox, and the request opens a websocket, which Antifailure does not read " +
	"inside. A message in it could carry the application's own credential to the real provider, so it was refused. " +
	"Use block or allow for this host, or reach it with ordinary requests."

// joinSocket joins a client to a service that agreed to a websocket, and returns the
// bytes the client sent. The request that opened it was decided like any other.
func joinSocket(client net.Conn, reader *bufio.Reader, resp *http.Response) int64 {
	service, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		writeRawError(client, http.StatusBadGateway, "Antifailure could not open the websocket.")
		return 0
	}
	// Not with resp.Write, which reads the first byte of a body to see if there is one.
	var head bytes.Buffer
	head.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	_ = resp.Header.Write(&head)
	head.WriteString("\r\n")
	if _, err := client.Write(head.Bytes()); err != nil {
		return 0
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(client, service)
		_ = client.Close()
	}()
	sent, _ := io.Copy(service, reader)
	_ = service.Close()
	<-done
	return sent
}

// hopByHop are the headers that belong between two endpoints of a connection
// rather than to the request, and forwarding them is how a proxy ends up
// asking an origin to keep alive a connection that only makes sense here.
var hopByHop = []string{
	"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

// prefixedConn replays bytes already read from a connection.
//
// The TLS handshake was peeked at to find the server name, so those bytes are
// buffered and the real handshake has to see them again.
type prefixedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *prefixedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
