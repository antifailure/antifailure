package main

// Forward mode: the ingress forwarder, which publishes a web service on the
// host's loopback.
//
// THE FAILURE THIS REPLACES. The local runtime used to build a second image for
// this, FROM alpine with `RUN apk add --no-cache socat`, the first time any
// environment published a port. That build had the same three defects the
// sidecar's did: the inspect in front of it read every daemon error as
// absence, nothing bounded it, and its stream was drained in silence while it
// pulled a base image from Docker Hub and then a package from an Alpine
// mirror. And unlike the sidecar, nothing could ever publish it away, because
// the package fetch is inside the build.
//
// socat was doing four things here: accept on a port, dial a name, copy both
// ways, and pass a half close through. The standard library does all four, and
// this binary is already on the machine, fetched or compiled, before any
// service starts. So the forwarder is this binary with two flags, and the
// first af up reaches no package mirror at all.
//
// The forwarder takes traffic from the host. It looks up the service
// on each call, so it can find a new address after a restart and spread
// requests across several instances. The egress policy is for calls in
// the other direction.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// forwardDialTimeout bounds one dial to the service. A service that is not
// listening refuses at once; this is for one whose packets go nowhere, which
// would otherwise hold the accepted connection open with nothing behind it.
// A variable only so a test can measure the bound in milliseconds.
var forwardDialTimeout = 10 * time.Second

// forwarder accepts connections and relays each one to target.
type forwarder struct {
	target string
	// timeout bounds one lookup and dial together.
	timeout time.Duration
	// within is the environment's own network. When it is set, the target's
	// name is looked up as an absolute name and only an address inside it is
	// dialed. A zero prefix dials the target as given.
	within netip.Prefix
	// lookup resolves the target's host. A field so a test can stand in for
	// a resolver that answers from outside the environment.
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// dial is how the target is reached. A field so a test can observe that
	// every connection dials afresh rather than reusing one resolution.
	dial func(ctx context.Context, network, address string) (net.Conn, error)
	logf func(format string, args ...any)
}

// newForwarder is the forwarder forwardMode runs, with the bounded dialer.
func newForwarder(target string, logf func(format string, args ...any)) *forwarder {
	d := &net.Dialer{Timeout: forwardDialTimeout}
	return &forwarder{target: target, timeout: forwardDialTimeout, dial: d.DialContext, logf: logf, lookup: lookupHost}
}

// lookupHost resolves a host through the container's resolver.
func lookupHost(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// forwardMode runs the forwarder until its listener fails. within, when it is
// not empty, is the environment's network: the only range the target is
// dialed in.
func forwardMode(listen, target, within string) error {
	if listen == "" || target == "" {
		return errors.New("-forward-listen and -forward-to are both required, and neither may be empty")
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		return fmt.Errorf("-forward-to %q is not a host and port: %w", target, err)
	}
	var prefix netip.Prefix
	if within != "" {
		p, err := netip.ParsePrefix(within)
		if err != nil {
			return fmt.Errorf("-forward-within %q is not an address range: %w", within, err)
		}
		prefix = p.Masked()
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	f := newForwarder(target, log.Printf)
	f.within = prefix
	log.Printf("af-proxy forward: listening on %s, forwarding to %s", ln.Addr(), target)
	return f.serve(ln)
}

// serve accepts until the listener is closed.
//
// An accept error other than a closed listener is retried with a growing pause
// rather than returned, because the usual one is a process out of file
// descriptors under a burst of connections, and exiting would take down a
// service's only address over a condition that clears when those connections
// end.
func (f *forwarder) serve(ln net.Listener) error {
	pause := 5 * time.Millisecond
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			f.logf("af-proxy forward: accepting on %s: %v", ln.Addr(), err)
			time.Sleep(pause)
			if pause < time.Second {
				pause *= 2
			}
			continue
		}
		pause = 5 * time.Millisecond
		go f.handle(c)
	}
}

// handle relays one accepted connection to the target.
func (f *forwarder) handle(client net.Conn) {
	defer func() { _ = client.Close() }()
	upstream, err := f.dialTarget()
	if err != nil {
		// Logged, and the client's connection closed with nothing sent. That
		// is what socat did, and it is what a client reads as the service not
		// being up yet, which is exactly what it is.
		f.logf("af-proxy forward: %s to %s: %v", client.RemoteAddr(), f.target, err)
		return
	}
	defer func() { _ = upstream.Close() }()
	relay(client, upstream)
}

// dialTarget connects to the target for one accepted connection.
//
// Without a network to stay inside, the target is dialed as given. With one,
// the name is looked up as an absolute name and only an address inside the
// environment's network is dialed. The forwarder is bound before its service
// is created, so for the whole of a build, a dependency wait and a migration
// the name is one the environment does not know yet. A plain lookup would then
// go on to the host's resolvers with the host's search domains, and a machine
// of the same name on the host's network would be handed a request meant for
// the environment. Refusing instead closes the connection, which a client
// reads as a service that is not up yet, which is what it is.
func (f *forwarder) dialTarget() (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), f.timeout)
	defer cancel()
	if !f.within.IsValid() {
		return f.dial(ctx, "tcp", f.target)
	}
	host, port, err := net.SplitHostPort(f.target)
	if err != nil {
		return nil, err
	}
	// The engine can correct the port without giving up the host socket.
	// Only the number can change. The name and subnet stay fixed.
	if b, err := os.ReadFile("/af-forward-port"); err == nil {
		if n, err := strconv.ParseUint(string(b), 10, 16); err == nil && n > 0 {
			port = string(b)
		}
	}
	var addrs []netip.Addr
	if a, perr := netip.ParseAddr(host); perr == nil {
		addrs = []netip.Addr{a}
	} else {
		if !strings.HasSuffix(host, ".") {
			host += "."
		}
		if addrs, err = f.lookup(ctx, host); err != nil {
			return nil, err
		}
	}
	var last error
	for _, a := range addrs {
		a = a.Unmap()
		if !f.within.Contains(a) {
			continue
		}
		c, derr := f.dial(ctx, "tcp", net.JoinHostPort(a.String(), port))
		if derr == nil {
			return c, nil
		}
		last = derr
	}
	if last != nil {
		return nil, last
	}
	return nil, fmt.Errorf("no address on the environment's network %s yet", f.within)
}

// relay copies in both directions until both have ended.
func relay(client, upstream net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		halfCopy(upstream, client)
	}()
	go func() {
		defer wg.Done()
		halfCopy(client, upstream)
	}()
	wg.Wait()
}

// halfCopy copies src into dst until src ends.
//
// A clean end of src is passed on as a half close of dst, so the other
// direction keeps flowing: a client that sends a request and closes its
// writing side still receives the whole answer. Anything else, a reset or a
// write to a peer that has gone, closes both connections, because a relay that
// failed in one direction has nothing left to wait for in the other, and
// leaving it open would hold a connection to the service for as long as the
// service is willing to wait.
func halfCopy(dst, src net.Conn) {
	_, err := io.Copy(dst, src)
	if err == nil {
		if cw, ok := dst.(interface{ CloseWrite() error }); ok && cw.CloseWrite() == nil {
			return
		}
	}
	_ = dst.Close()
	_ = src.Close()
}
