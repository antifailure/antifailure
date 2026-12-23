package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"sync"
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
func (p *proxy) inspectTLS(conn net.Conn, br *bufio.Reader, sni string) {
	leaf, err := p.ca.leaf(sni)
	if err != nil {
		p.emit(record{
			Event: "decision", Method: http.MethodConnect, Host: sni, Port: 443, TLS: true,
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
			return
		}
		// A client that pins its own certificate lands here. It is reported as
		// its own thing rather than as a policy refusal, because the fix is a
		// rule change and not a code change, and calling it blocked would send
		// somebody to the wrong line of the manifest.
		p.emit(record{
			Event: "decision", Method: http.MethodConnect, Host: sni, Port: 443, TLS: true,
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
		p.serveInspectedH2(server, sni)
		return
	}

	// One connection can carry many requests, and each is decided on its own.
	// A client that keeps a connection open to an allowed path and then asks
	// for a refused one must be refused for the second, which is exactly what
	// a host level tunnel cannot do.
	reader := bufio.NewReader(server)
	for {
		_ = server.SetReadDeadline(time.Now().Add(120 * time.Second))
		req, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		_ = server.SetReadDeadline(time.Time{})

		host := sni
		if req.Host != "" {
			host, _ = splitHostPort(req.Host, 443)
		}
		if !p.serveInspected(server, req, host) {
			return
		}
	}
}

// serveInspected decides one request read from inside a terminated connection
// and reports whether the connection should stay open.
func (p *proxy) serveInspected(w net.Conn, req *http.Request, host string) bool {
	started := time.Now()
	preq := policy.Request{Host: host, Port: 443, Method: req.Method, Path: req.URL.Path, TLS: true}
	d := p.engine.Evaluate(preq)

	rec := record{
		Event: "decision", Method: req.Method, Host: host, Port: 443, Path: req.URL.Path,
		TLS: true, Mode: string(d.Mode), Rule: d.RuleHost, Reason: d.Reason(),
		Allowed: d.Allowed(), Via: "inspect",
	}
	if refuseNestedTunnel(&rec, req.Method) {
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		writeRawForbidden(w, rec.Reason+"\n")
		return false
	}
	p.notePageCredential(&rec, req, d)
	// The tripwire runs before anything is forwarded, in every mode. A
	// credential that can act on production must not reach an environment
	// running unreviewed code against a copy of production data.
	if found, scanErr := p.tripwire(req, host); scanErr != nil {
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

	if d.Mode == schema.ModeCapture {
		// The record is emitted after the capture rather than before it, so
		// that a capture this build refuses is logged as the refusal it was.
		// Emitting the 200 first and then refusing produced a decision log
		// that disagreed with the response the application received.
		p.capture(w, req, preq, d, &rec)
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		return false
	}

	if d.Mode == schema.ModeSynth {
		p.serveSynth(w, req, host, &rec)
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		return false
	}

	if d.Mode == schema.ModeMock {
		p.serveMock(w, req, host, &rec)
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		return false
	}

	if d.Mode == schema.ModeEmulate {
		// This is the path that carries the whole claim. The client believed
		// it was talking to the provider over TLS, the certificate it checked
		// was issued for the provider's own name by the authority this
		// environment installed, and the answer came from a container beside
		// it. Nothing in the application knows.
		p.serveEmulated(w, req, host, d, &rec)
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		return false
	}
	if !d.Allowed() {
		rec.Status = http.StatusForbidden
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		writeRefusalRaw(w, d, preq)
		// Closed rather than kept open. A refusal is the end of what this
		// connection was for, and leaving it open invites the client to retry
		// on it forever.
		return false
	}

	outbound := req.Clone(req.Context())
	outbound.RequestURI = ""
	outbound.URL.Scheme = "https"
	outbound.URL.Host = host
	for _, h := range hopByHop {
		outbound.Header.Del(h)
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

	resp, err := p.transport.RoundTrip(outbound)
	if err != nil {
		rec.Error = err.Error()
		rec.Status = http.StatusBadGateway
		rec.Duration = time.Since(started).String()
		p.emit(rec)
		writeRawError(w, http.StatusBadGateway, "Antifailure could not reach "+host+": "+err.Error())
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	p.recordResponse(d, host, req.Method, req.URL.Path, resp)

	rec.Status = resp.StatusCode
	// Written with Write rather than by hand, so that chunked encoding,
	// trailers, and connection semantics are the standard library's problem
	// and not a source of subtle corruption in somebody's API response.
	if err := resp.Write(w); err != nil {
		rec.Error = err.Error()
		p.emit(rec)
		return false
	}
	rec.Bytes = resp.ContentLength
	if rec.Bytes < 0 {
		rec.Bytes = 0
	}
	rec.Duration = time.Since(started).String()
	p.emit(rec)
	return !resp.Close && !req.Close
}

// refuseNestedTunnel refuses a CONNECT sent inside a connection this sidecar is
// reading, and reports whether it did. The rules decided about the outer host. A
// tunnel inside it would lead somewhere they never saw.
func refuseNestedTunnel(rec *record, method string) bool {
	if method != http.MethodConnect {
		return false
	}
	rec.Mode, rec.Allowed, rec.Status = string(schema.ModeBlock), false, http.StatusForbidden
	rec.Reason = "This request asked for a tunnel inside a connection that is already inspected, which is refused."
	return true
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
