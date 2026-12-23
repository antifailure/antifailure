package env

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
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
	// Own are the hosts the application itself answers on, which are not outside.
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
	address, stop, err := serveBrowserGate(ctx, open, complain)
	if err != nil {
		if noRuntime == nil {
			_ = rt.Close()
		}
		return nil, nil, err
	}
	if noRuntime != nil {
		return &gateDoc{Proxy: "http://" + address, Own: ownHosts(ctx, nil, envID, job.BaseURL)}, stop, nil
	}
	return &gateDoc{Proxy: "http://" + address, Own: ownHosts(ctx, rt, envID, job.BaseURL)}, func() {
		stop()
		_ = rt.Close()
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

// ownHosts are the hosts the environment publishes its services on. A page that
// calls its own api on another address is calling the application.
func ownHosts(ctx context.Context, rt provider.Runtime, envID, base string) []string {
	addresses := []string{base}
	if rt != nil {
		if status, err := rt.Status(ctx, envID); err == nil {
			for _, s := range status.Services {
				addresses = append(addresses, s.URL)
			}
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, a := range addresses {
		u, err := url.Parse(a)
		if err != nil || u.Hostname() == "" {
			continue
		}
		if host := strings.ToLower(u.Hostname()); !seen[host] {
			seen[host] = true
			out = append(out, host)
		}
	}
	return out
}

// serveBrowserGate accepts connections on loopback and joins each to one that open
// makes. Stopping it ends the connections that are still open and waits for them.
func serveBrowserGate(
	ctx context.Context, open func(context.Context) (io.ReadWriteCloser, error), complain func(error),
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
				carry(ctx, conn, open, complain)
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
	ctx context.Context, browser net.Conn, open func(context.Context) (io.ReadWriteCloser, error), complain func(error),
) {
	defer func() { _ = browser.Close() }()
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
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_, _ = io.Copy(sidecar, browser)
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
