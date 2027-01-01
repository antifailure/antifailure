package env

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// gateDoc tells the runner which proxy its browser has to use.
//
// The browser runs beside af, outside the environment, so for a long time the egress
// rules did not apply to it: a page that linked to github.com opened the real one,
// and the report said that nothing had left. Every connection the browser opens now
// goes to the environment's sidecar, which decides for it as it does for a service.
// Being a proxy, it is asked again for each redirect, window, socket and worker,
// which a check inside the browser is not.
type gateDoc struct {
	Pages string `json:"pages,omitempty"`
	// Seen asks for the addresses with an id as well. See seenAddresses.
	Seen bool `json:"seen,omitempty"`
	// Proxy is a loopback address. Every program on the machine can open it, and one
	// that used it would reach the allowed hosts, change what the mocks hold and be
	// written down as the browser. So it asks for a name and a password, new for each
	// run, that travel to the runner on its standard input and nowhere else.
	Proxy    string `json:"proxy"`
	Username string `json:"username"`
	Password string `json:"password"`
	// Own are the addresses the application itself answers on, each a host and a
	// port. The browser goes to these directly and to nothing else, so another port
	// of this machine or a neighbouring name is asked about like any other place.
	Own []string `json:"own"`
}

// openBrowserGate listens for the runner's browser. When nothing can carry its
// connections the gate still exists and closes them, because a browser without one
// would be a browser without rules.
func (o *Orchestrator) openBrowserGate(ctx context.Context, job jobDocument) (*gateDoc, func(), error) {
	if job.BaseURL == "" || (job.Surface != "" && job.Surface != "web") {
		return nil, func() {}, nil
	}
	envID := job.envID
	if envID == "" {
		envID = o.envID
	}
	rt, noRuntime := o.newRuntime(ctx)
	closeRuntime := func() {
		if noRuntime == nil {
			_ = rt.Close()
		}
	}
	username, password, err := gateSecret()
	if err != nil {
		closeRuntime()
		return nil, nil, err
	}
	o.opts.Redactor.Register(password)
	g := &browserGate{
		own: ownOrigins(ctx, rt, envID, job.BaseURL), username: username, password: password,
		open: func(ctx context.Context) (io.ReadWriteCloser, error) {
			if noRuntime != nil {
				return nil, noRuntime
			}
			carrier, ok := rt.(provider.BrowserTunneler)
			if !ok {
				return nil, errNoTunnel(rt.Name())
			}
			return carrier.BrowserTunnel(ctx, envID)
		},
		complain: once(func(err error) { o.browser.cannotCarry(o.opts.Redactor.String(err.Error())) }),
		stranger: once(func(error) {
			o.progress("another program on this machine used the test browser's proxy with a wrong password, and was refused")
		}),
	}
	address, stop, err := g.serve(ctx)
	if err != nil {
		closeRuntime()
		return nil, nil, err
	}
	return &gateDoc{Proxy: "http://" + address, Username: username, Password: password, Own: g.own}, func() {
		stop()
		closeRuntime()
	}, nil
}

// gateSecret makes the name and the password one run's browser says to the gate.
func gateSecret() (username, password string, err error) {
	raw := make([]byte, 48)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(raw[:16]), hex.EncodeToString(raw[16:]), nil
}

// once says the first thing it is told and no more. A page asks many times.
func once(say func(error)) func(error) {
	var first sync.Once
	return func(err error) { first.Do(func() { say(err) }) }
}

type errNoTunnel string

func (e errNoTunnel) Error() string {
	return "the " + string(e) + " runtime cannot carry a browser's connections to its egress sidecar"
}

// ownOrigins are the addresses the environment publishes its services on, each a
// host and a port. A page that calls its own api on another port is calling the
// application.
func ownOrigins(ctx context.Context, rt provider.Runtime, envID, base string) []string {
	addresses := []string{base}
	if rt != nil {
		if status, err := rt.Status(ctx, envID); err == nil {
			for _, s := range status.Services {
				addresses = append(addresses, s.URL)
			}
		}
	}
	var out []string
	for _, a := range addresses {
		u, err := url.Parse(a)
		if err != nil || u.Hostname() == "" {
			continue
		}
		port := u.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		if port == "" {
			continue
		}
		host := strings.ToLower(u.Hostname())
		same := []string{host}
		// Names of one place, and an application may use any. A browser already takes
		// localhost for both addresses.
		if host == "127.0.0.1" || host == "localhost" || host == "::1" {
			same = []string{"127.0.0.1", "localhost", "::1"}
		}
		for _, h := range same {
			if origin := net.JoinHostPort(h, port); !slices.Contains(out, origin) {
				out = append(out, origin)
			}
		}
	}
	return out
}

const (
	// gateItself is a host the gate answers and never passes on. The runner asks it
	// for something first, so that the browser knows the password before a page opens
	// a web socket, which cannot be asked for one.
	gateItself = "gate.antifailure.invalid"
	// gateAtOnce is how many connections are carried at one time. A browser opens 32
	// to a proxy for each of its contexts, and a run has a few of those.
	gateAtOnce = 512
	// gateLongest is how long one connection may last. It is far past any workflow.
	gateLongest = time.Hour
	// maxGateHead bounds what is read before it is known what a connection asks for.
	maxGateHead = 64 << 10
)

// browserGate is the proxy of one run's browser. It knows who may use it and which
// addresses are the application's. Everything else the sidecar decides.
type browserGate struct {
	own                []string
	username, password string
	open               func(context.Context) (io.ReadWriteCloser, error)
	// complain is told why nothing could carry a connection.
	complain func(error)
	// stranger is told when a wrong password was said. No password is how every
	// browser begins, so that is not told.
	stranger func(error)
}

// serve listens on loopback. Stopping it ends the connections that are still open and
// waits for them.
func (g *browserGate) serve(ctx context.Context) (string, func(), error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	var carrying sync.WaitGroup
	places := make(chan struct{}, gateAtOnce)
	carrying.Add(1)
	go func() {
		defer carrying.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			select {
			case places <- struct{}{}:
			default:
				_ = conn.Close()
				continue
			}
			carrying.Add(1)
			go func() {
				defer func() { <-places; carrying.Done() }()
				ctx, done := context.WithTimeout(ctx, gateLongest)
				defer done()
				g.carry(ctx, conn)
			}()
		}
	}()
	return ln.Addr().String(), func() {
		cancel()
		_ = ln.Close()
		carrying.Wait()
	}, nil
}

// carry joins one connection of the browser's to the sidecar, until either side is
// done. The browser never half closes one, so either end closing is the end.
func (g *browserGate) carry(ctx context.Context, browser net.Conn) {
	defer func() { _ = browser.Close() }()
	hangUp := context.AfterFunc(ctx, func() { _ = browser.Close() })
	defer hangUp()
	// Nothing is opened until the browser says something. It keeps spare connections.
	said := bufio.NewReader(browser)
	first, ok := readGateHead(said)
	if !ok {
		return
	}
	// Whoever opened the connection is asked once. Nobody else can speak on it.
	if !g.knows(first.credentials) {
		if first.credentials != "" {
			g.stranger(nil)
		}
		answerGate(browser, said, "407 Proxy Authentication Required", "Proxy-Authenticate: Basic realm=\"antifailure\"\r\n")
		return
	}
	if host, _, err := net.SplitHostPort(first.target); err == nil && host == gateItself {
		answerGate(browser, said, "204 No Content", "Access-Control-Allow-Origin: *\r\n")
		return
	}
	open, head := g.open, first.raw
	if first.tunnel && slices.Contains(g.own, first.target) {
		// Requests the runner makes outside a page do not read the browser's list of
		// addresses that go directly, so they are let through here.
		open = func(ctx context.Context) (io.ReadWriteCloser, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", first.target)
		}
		head = nil
	}
	var sidecar io.ReadWriteCloser
	var err error
	answers := io.Reader(nil)
	if first.tunnel && head != nil {
		sidecar, answers, err = tunnel(ctx, open, head)
		head = nil
	} else if sidecar, err = open(ctx); err == nil {
		answers = sidecar
	}
	if err != nil {
		if ctx.Err() == nil {
			g.complain(err)
			answerGate(browser, said, "502 Bad Gateway", "X-Antifailure-Decision: unavailable\r\n")
		}
		return
	}
	var ended sync.Once
	end := func() { ended.Do(func() { _ = browser.Close(); _ = sidecar.Close() }) }
	defer end()
	stop := context.AfterFunc(ctx, end)
	defer stop()
	if first.tunnel && slices.Contains(g.own, first.target) {
		if _, err := io.WriteString(browser, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
	}
	sent := make(chan struct{})
	var left atomic.Bool
	go func() {
		defer close(sent)
		_, _ = io.Copy(sidecar, io.MultiReader(bytes.NewReader(head), said))
		left.Store(true)
		end()
	}()
	n, err := io.Copy(browser, answers)
	if n == 0 && ctx.Err() == nil && !left.Load() && !first.tunnel {
		// An answer that never began is the entrance failing. One that was cut short
		// is what a page that moved on looks like.
		g.complain(cmp.Or(err, errNoAnswer))
		answerGate(browser, strings.NewReader(""), "502 Bad Gateway", "X-Antifailure-Decision: unavailable\r\n")
	}
	end()
	<-sent
}

var errNoAnswer = errors.New("the egress sidecar closed the connection without an answer")

// tunnel opens one to the sidecar and waits for its answer to begin. Nothing has been
// asked of anybody before that, so an entrance that ends without an answer, as an exec
// does on a busy machine, is tried once more.
func tunnel(ctx context.Context, open func(context.Context) (io.ReadWriteCloser, error), head []byte) (io.ReadWriteCloser, io.Reader, error) {
	var last error
	for range 2 {
		sidecar, err := open(ctx)
		if err != nil {
			return nil, nil, err
		}
		stop := context.AfterFunc(ctx, func() { _ = sidecar.Close() })
		answers := bufio.NewReader(sidecar)
		if _, err = sidecar.Write(head); err == nil {
			_, err = answers.Peek(1)
		}
		stop()
		if err == nil {
			return sidecar, answers, nil
		}
		_ = sidecar.Close()
		if last = err; errors.Is(err, io.EOF) {
			last = errNoAnswer
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, nil, last
}

// knows compares what was said with this run's name and password, in the same time
// whatever was said.
func (g *browserGate) knows(said string) bool {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(g.username+":"+g.password))
	return subtle.ConstantTimeCompare([]byte(said), []byte(want)) == 1
}

// answerGate says one thing and ends the connection. What the other side was still
// sending is read for a moment, because closing on it would take the answer back.
func answerGate(to net.Conn, rest io.Reader, status, header string) {
	_ = to.SetDeadline(time.Now().Add(2 * time.Second))
	_, err := io.WriteString(to, "HTTP/1.1 "+status+"\r\n"+header+"Content-Length: 0\r\nConnection: close\r\n\r\n")
	if c, ok := to.(*net.TCPConn); ok && err == nil {
		_ = c.CloseWrite()
		_, _ = io.Copy(io.Discard, io.LimitReader(rest, 1<<20))
	}
}

// gateHead is the start of a connection: the first request, and what it says about
// itself. raw has to be sent on.
type gateHead struct {
	raw         []byte
	tunnel      bool
	target      string
	credentials string
}

// readGateHead reads the first request's head, up to the empty line. One that is cut
// off or too long is not a browser's.
func readGateHead(from *bufio.Reader) (gateHead, bool) {
	var h gateHead
	for len(h.raw) < maxGateHead {
		line, err := from.ReadSlice('\n')
		h.raw = append(h.raw, line...)
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return h, false
		}
		if err != nil {
			continue
		}
		if len(bytes.TrimSpace(line)) == 0 {
			break
		}
	}
	lines := strings.Split(strings.TrimRight(string(h.raw), "\r\n"), "\n")
	words := strings.Fields(lines[0])
	if len(words) != 3 || !bytes.HasSuffix(h.raw, []byte("\n")) {
		return h, false
	}
	if h.tunnel = words[0] == http.MethodConnect; h.tunnel {
		h.target = strings.ToLower(words[1])
	} else if u, err := url.Parse(words[1]); err == nil && u.Host != "" {
		port := u.Port()
		if port == "" {
			port = "80"
		}
		h.target = net.JoinHostPort(strings.ToLower(u.Hostname()), port)
	}
	for _, line := range lines[1:] {
		if name, value, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "Proxy-Authorization") {
			h.credentials = strings.TrimSpace(value)
		}
	}
	return h, true
}
