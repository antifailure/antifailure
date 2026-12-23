package env

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"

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
	// Proxy is a loopback address. It asks for no password: it holds no credential,
	// and what it reaches is what the rules allow.
	Proxy string `json:"proxy"`
	// Own are the addresses the application itself answers on, each a host and a
	// port. The browser goes to these directly and to nothing else, so another port
	// of this machine or a neighbouring name is asked about like any other place.
	Own []string `json:"own"`
	// Typing says at which other hosts a test user may sign in. See typingRules.
	Typing []typingRule `json:"typing,omitempty"`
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
	complain := once(func(err error) {
		o.progress("the test browser could not reach anything outside the application, whatever the rules say: " +
			o.opts.Redactor.String(err.Error()))
	})
	rt, noRuntime := o.newRuntime(ctx)
	open := func(ctx context.Context) (io.ReadWriteCloser, error) {
		if noRuntime != nil {
			return nil, noRuntime
		}
		carrier, ok := rt.(provider.BrowserTunneler)
		if !ok {
			return nil, errNoTunnel(rt.Name())
		}
		return carrier.BrowserTunnel(ctx, envID)
	}
	own := ownOrigins(ctx, rt, envID, job.BaseURL)
	closeRuntime := func() {
		if noRuntime == nil {
			_ = rt.Close()
		}
	}
	address, stop, err := serveBrowserGate(ctx, own, open, complain)
	if err != nil {
		closeRuntime()
		return nil, nil, err
	}
	return &gateDoc{Proxy: "http://" + address, Own: own, Typing: typingRules(o.opts.Manifest)}, func() {
		stop()
		closeRuntime()
	}, nil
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
		if origin := net.JoinHostPort(strings.ToLower(u.Hostname()), port); port != "" && !slices.Contains(out, origin) {
			out = append(out, origin)
		}
	}
	return out
}

// serveBrowserGate accepts connections on loopback and joins each to one that open
// makes. Stopping it ends the connections that are still open and waits for them.
func serveBrowserGate(
	ctx context.Context, own []string, open func(context.Context) (io.ReadWriteCloser, error), complain func(error),
) (string, func(), error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	var carrying sync.WaitGroup
	carrying.Add(1)
	go func() {
		defer carrying.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			carrying.Add(1)
			go func() {
				defer carrying.Done()
				carry(ctx, conn, own, open, complain)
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
func carry(
	ctx context.Context, browser net.Conn, own []string, open func(context.Context) (io.ReadWriteCloser, error), complain func(error),
) {
	defer func() { _ = browser.Close() }()
	hangUp := context.AfterFunc(ctx, func() { _ = browser.Close() })
	defer hangUp()
	// Nothing is opened until the browser says something. It keeps spare connections.
	said := bufio.NewReader(browser)
	head, target := tunnelRequest(said)
	if len(head) == 0 {
		return
	}
	if slices.Contains(own, target) {
		// Requests the runner makes outside a page do not read the browser's list of
		// addresses that go directly, so they are let through here.
		open = func(ctx context.Context) (io.ReadWriteCloser, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", target)
		}
		head = nil
	}
	sidecar, err := open(ctx)
	if err != nil {
		if ctx.Err() == nil {
			complain(err)
		}
		return
	}
	var ended sync.Once
	end := func() { ended.Do(func() { _ = browser.Close(); _ = sidecar.Close() }) }
	defer end()
	stop := context.AfterFunc(ctx, end)
	defer stop()
	if head == nil {
		if _, err := io.WriteString(browser, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
	}
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_, _ = io.Copy(sidecar, io.MultiReader(bytes.NewReader(head), said))
		end()
	}()
	n, err := io.Copy(browser, sidecar)
	end()
	<-sent
	// An answer that never began is the entrance failing. One that was cut short is
	// what a page that moved on looks like.
	if err != nil && n == 0 && ctx.Err() == nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
		complain(err)
	}
}

// maxTunnelRequest bounds what is read before it is known where a connection goes.
const maxTunnelRequest = 64 << 10

// tunnelRequest reads the start of a connection. For a tunnel that is the whole
// request, and the address it asks for. For anything else it is the first bytes, and
// no address. What was read has to be sent on.
func tunnelRequest(from *bufio.Reader) (head []byte, target string) {
	const verb = "CONNECT "
	first, _ := from.Peek(len(verb))
	if string(first) != verb {
		head = append(head, first...)
		_, _ = from.Discard(len(first))
		return head, ""
	}
	for len(head) < maxTunnelRequest {
		line, err := from.ReadSlice('\n')
		head = append(head, line...)
		if err != nil {
			return head, ""
		}
		if target == "" {
			if words := strings.Fields(string(line)); len(words) > 1 {
				target = strings.ToLower(words[1])
			}
		}
		if len(bytes.TrimSpace(line)) == 0 {
			return head, target
		}
	}
	return head, ""
}
