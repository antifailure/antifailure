package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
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
		destinations: &outside, internal: p.internal, resolve: p.resolve, synth: p.synth,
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

// refusesInside answers a browser that asked for a name only the services know, and
// reports whether it did. It is not a decision about the outside, so it is not
// counted as one.
func (p *proxy) refusesInside(w http.ResponseWriter, r *http.Request) bool {
	target := r.URL.Host
	if r.Method == http.MethodConnect {
		target = r.Host
	}
	host, _ := splitHostPort(target, 0)
	if p.parent == nil || net.ParseIP(strings.Trim(host, "[]")) != nil || !p.internal.has(host) {
		return false
	}
	w.Header().Set("X-Antifailure-Decision", "inside")
	http.Error(w, fmt.Sprintf(
		"%s is a name only the services inside this environment know. A page has to use the application's public address.", host),
		http.StatusForbidden)
	return true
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
