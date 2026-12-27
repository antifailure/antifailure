package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// databaseRelays go to one fixed address each, and pass on only a connection
// that asks for the route's own database there. See database_opening.go.
// Everything after the opening is copied byte for byte: no credential is
// inspected and no certificate is changed.
type databaseRelays struct {
	listeners []net.Listener
	cancel    context.CancelFunc
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func (r *databaseRelays) closeListeners() {
	r.closeOnce.Do(func() {
		for _, listener := range r.listeners {
			_ = listener.Close()
		}
	})
}

func (r *databaseRelays) Close() {
	r.cancel()
	r.closeListeners()
	r.wg.Wait()
}

func (p *proxy) startDatabaseRelays(
	parent context.Context,
	listenHost string,
	routes []provider.DatabaseRoute,
	report func(error),
) (*databaseRelays, error) {
	pinned, err := provider.ResolveDatabaseRoutes(parent, routes)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	relays := &databaseRelays{cancel: cancel}
	// Bind every port before accepting any connection or announcing readiness.
	// A partial bind failure closes the listeners already created.
	for _, route := range pinned {
		listener, err := net.Listen("tcp", net.JoinHostPort(listenHost, strconv.Itoa(route.Port)))
		if err != nil {
			relays.Close()
			return nil, fmt.Errorf("binding database relay port %d: %w", route.Port, err)
		}
		relays.listeners = append(relays.listeners, listener)
	}
	context.AfterFunc(ctx, relays.closeListeners)
	for i, listener := range relays.listeners {
		route := pinned[i]
		relays.wg.Add(1)
		go func() {
			defer relays.wg.Done()
			for {
				client, err := listener.Accept()
				if err != nil {
					if ctx.Err() == nil && report != nil {
						report(fmt.Errorf("database relay port %d stopped: %w", route.Port, err))
					}
					return
				}
				relays.wg.Add(1)
				done := p.beginEvidenceWork()
				go func() {
					defer done()
					defer relays.wg.Done()
					p.relayDatabase(ctx, client, route)
				}()
			}
		}()
	}
	return relays, nil
}

func (p *proxy) relayDatabase(ctx context.Context, client net.Conn, route provider.DatabaseRoute) {
	defer func() { _ = client.Close() }()
	started := time.Now()
	host, port := upstreamPort(route)
	rec := record{
		Event: "decision", Method: "CONNECT", Host: host, Port: port,
		Mode: "allow", Allowed: true, Via: "transparent",
		HostOnly: true,
		Reason:   "the orchestrator selected this fixed database endpoint",
	}
	defer func() {
		rec.Duration = time.Since(started).String()
		p.emit(rec)
	}()
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	dial := p.databaseDial
	if dial == nil {
		dial = func(ctx context.Context, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", address)
		}
	}
	upstream, err := dial(dialCtx, route.Upstream)
	cancel()
	if err != nil {
		rec.Error = err.Error()
		return
	}
	defer func() { _ = upstream.Close() }()
	stop := context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = upstream.Close()
	})
	defer stop()
	_ = client.SetDeadline(time.Now().Add(databaseOpeningTimeout))
	_ = upstream.SetDeadline(time.Now().Add(databaseOpeningTimeout))
	sent, finished, err := openDatabase(client, upstream, route)
	rec.Bytes = sent
	if err != nil {
		rec.Error = err.Error()
		var refused *refusedDatabase
		if errors.As(err, &refused) {
			rec.Mode, rec.Allowed, rec.Reason, rec.Error = string(schema.ModeBlock), false, refused.reason, ""
			// The configured name, never the one the client sent.
			rec.Host = route.ServerName
			refuseDatabase(client, refused)
		}
		return
	}
	if finished {
		return
	}
	_ = client.SetDeadline(time.Time{})
	_ = upstream.SetDeadline(time.Time{})
	rec.Bytes += pipe(client, upstream)
}
