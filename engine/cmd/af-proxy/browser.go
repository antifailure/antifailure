package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The browser that tests an environment, under the environment's own rules.
//
// The browser runs on the machine af runs on, where nothing sends its requests
// here. So a page that linked to github.com opened the real github.com, the test
// typed into its sign in form, and the report said that nothing had left. The
// engine now gives the browser a proxy, and each connection the browser opens to
// it is carried here by an exec of this binary in -browser mode, which joins it
// to the socket below. What answers is the proxy the services already have: the
// same policy, the same mocks, the same log.
//
// A socket in this container's own filesystem, and not a port, because every
// service in the environment can reach a port, and a service that arrived here
// would be recorded as the browser.
const browserSocket = "/tmp/af-browser.sock"

// browserDrain is how long an answer may still arrive after the browser hung up.
const browserDrain = 5 * time.Second

// forBrowser is this proxy as the browser meets it. It shares the policy, the
// mocks, the address guard and the log, and differs in two things.
//
// It holds no sandbox credential. A real person's browser does not have one, so a
// page that forgets its key has to fail here as it would for them, and a page from
// somewhere else must not be able to spend it. The live credential check still runs.
//
// It does not reach the environment's own services, by name or by address. A
// person cannot open http://api:4000 either, and a page that asks for it is broken.
func (p *proxy) forBrowser() *proxy {
	outside := *p.destinations
	outside.local = nil
	b := &proxy{
		parent: p, engine: p.engine, envID: p.envID, ca: p.ca,
		mocks: p.mocks, emulators: p.emulators, limits: p.limits,
		destinations: &outside, internal: p.internal, resolve: p.resolve, synth: p.synth, words: p.words,
		transport:    newForwardTransport(nil),
		transportH2:  newForwardTransport(h2ALPN()),
		transportH2C: newForwardTransport(h2cPriorKnowledge()),
	}
	b.transport.DialContext = b.dialGuarded
	b.transportH2.DialContext = b.dialGuarded
	b.transportH2C.DialContext = b.dialGuarded
	return b
}

// emulatorTransport reaches an emulator, which is inside the environment, so the
// browser's own guard would refuse it.
func (p *proxy) emulatorTransport() *http.Transport {
	if p.parent != nil {
		return p.parent.transport
	}
	return p.transport
}

// refusesInside answers a browser that asked for a place that is not outside, and
// reports whether it did.
//
// A name only the services know is written down as a case of its own, because it is
// nowhere outside and no rule is missing. An address of the machine the browser runs on is: the
// application's own addresses never come here, so this is a page reaching for
// something else that listens there, a database console or a Docker port. No rule
// opens it, because loopback to this sidecar is the sidecar.
func (p *proxy) refusesInside(w http.ResponseWriter, r *http.Request) bool {
	if p.parent == nil {
		return false
	}
	target, tls, port := r.URL.Host, false, 80
	if r.Method == http.MethodConnect {
		target, tls, port = r.Host, true, 443
	} else if r.URL.Scheme == "https" {
		tls, port = true, 443
	}
	// Read as the way in reads it. A name it cannot read is refused there.
	bare, port, _, ok := plainHost(target, port)
	if !ok {
		return false
	}
	ip := net.ParseIP(bare)
	if bare == "localhost" || strings.HasSuffix(bare, ".localhost") || ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		where := net.JoinHostPort(bare, strconv.Itoa(port))
		rec := record{
			Event: "decision", Method: r.Method, Host: where, Port: port, Path: r.URL.Path, TLS: tls, Mode: string(schema.ModeBlock),
			Status: http.StatusForbidden, Via: "proxy",
			Reason: where + " is on the machine the test browser runs on and is not an address of the application, so a page may not reach it. No rule opens it.",
		}
		p.emit(rec)
		w.Header().Set("X-Antifailure-Decision", string(schema.ModeBlock))
		p.letPageRead(w.Header(), r)
		http.Error(w, rec.Reason, http.StatusForbidden)
		return true
	}
	if ip != nil || !p.internal.has(bare) {
		return false
	}
	reason := fmt.Sprintf("%s is a name only the services inside this environment know. A page has to use the application's public address.", bare)
	p.emit(record{
		Event: "decision", Method: r.Method, Host: bare, Port: port, Path: r.URL.Path, TLS: tls, Mode: string(schema.ModeBlock),
		Status: http.StatusForbidden, Via: "internal", Reason: reason,
	})
	w.Header().Set("X-Antifailure-Decision", string(schema.ModeBlock))
	p.letPageRead(w.Header(), r)
	http.Error(w, reason, http.StatusForbidden)
	return true
}

// letPageRead lets the page that asked see that it was refused, and so the test that
// watches the page. Without it a refused call to a plain http address looks like a
// call that failed for a reason nobody can name.
func (p *proxy) letPageRead(h http.Header, r *http.Request) {
	if origin := r.Header.Get("Origin"); p.parent != nil && origin != "" {
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")
	}
}

// dropOurHeaders takes the names this sidecar answers with off somebody else's answer.
// The runner reads them to tell a refusal from an answer, and only the sidecar may
// say that something was refused.
func dropOurHeaders(h http.Header) {
	for name := range h {
		if strings.HasPrefix(http.CanonicalHeaderKey(name), "X-Antifailure-") {
			delete(h, name)
		}
	}
}

// serveBrowser answers the browser on a socket until the listener is closed.
func (p *proxy) serveBrowser(path string) (net.Listener, error) {
	listener, err := listenPrivate(path)
	if err != nil {
		return nil, err
	}
	b := p.forBrowser()
	srv := &http.Server{
		Handler: b, ConnState: b.evidenceConnections(),
		ReadHeaderTimeout: 20 * time.Second, IdleTimeout: 90 * time.Second,
	}
	go func() { _ = srv.Serve(listener) }()
	return listener, nil
}

// browserMode joins standard input and output to the running sidecar's socket. It
// ends when the sidecar has said everything, or soon after the browser hung up, so
// that no process stays behind for a connection nobody holds.
func browserMode(path string, in io.Reader, out io.Writer) error {
	var dialer net.Dialer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	go func() {
		_, _ = io.Copy(conn, in)
		if c, ok := conn.(*net.UnixConn); ok {
			_ = c.CloseWrite()
		}
		_ = conn.SetReadDeadline(time.Now().Add(browserDrain))
	}()
	_, err = io.Copy(out, conn)
	if os.IsTimeout(err) {
		return nil
	}
	return err
}
