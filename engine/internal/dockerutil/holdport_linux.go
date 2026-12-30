package dockerutil

import (
	"context"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

// holdFor is how long HoldPorts goes on trying for a port that is not free. The
// answer to a stop can arrive before the port is free. holdWait is how much of
// that the caller waits, because a port somebody else has may never be.
const (
	holdFor  = 10 * time.Second
	holdWait = time.Second
)

// HoldPorts keeps the ports of a stopped container for that container, and returns
// what gives them back. When it returns they are held, except for one that was not
// free within holdWait or before ctx ended. That one is taken if it becomes free
// within holdFor.
//
// Nothing else keeps them. A second run that asks for a free port in that moment
// gets this one, and the container cannot start again. So can a client that retries
// the stopped server: Linux takes the ports of outgoing connections from the
// range ours are in, and the client is then connected to itself.
//
// The sockets do not listen, so clients are refused at once, as they are by a
// server that is down. If this process dies the ports are free. A port that
// somebody else has is left alone, and StartAgain still waits for it.
func HoldPorts(ctx context.Context, addrs ...netip.AddrPort) (release func()) {
	stop, held := make(chan struct{}), make(chan struct{}, len(addrs))
	var holders sync.WaitGroup
	for _, addr := range addrs {
		holders.Go(func() { hold(addr, held, stop) })
	}
	limit := time.NewTimer(holdWait)
	defer limit.Stop()
wait:
	for range addrs {
		select {
		case <-held:
		case <-limit.C:
			break wait
		case <-ctx.Done():
			break wait
		}
	}
	return sync.OnceFunc(func() {
		close(stop)
		holders.Wait()
	})
}

func hold(addr netip.AddrPort, held chan<- struct{}, stop <-chan struct{}) {
	fd, ok := bindOnly(addr)
	for until := time.Now().Add(holdFor); !ok; fd, ok = bindOnly(addr) {
		if !time.Now().Before(until) {
			return
		}
		select {
		case <-stop:
			return
		case <-time.After(5 * time.Millisecond):
		}
	}
	held <- struct{}{}
	<-stop
	_ = syscall.Close(fd)
}

// bindOnly takes a port away from everybody else.
//
// Connections to a server that has stopped stay in the kernel for a minute, and
// they refuse the port to a socket without SO_REUSEADDR. Docker sets it, so Docker
// would get the port and we would not. Once the port is ours the option goes
// again, because two sockets that both have it can share a port.
func bindOnly(addr netip.AddrPort) (fd int, ok bool) {
	family := syscall.AF_INET6
	var to syscall.Sockaddr = &syscall.SockaddrInet6{Port: int(addr.Port()), Addr: addr.Addr().As16()}
	if addr.Addr().Is4() {
		family, to = syscall.AF_INET, &syscall.SockaddrInet4{Port: int(addr.Port()), Addr: addr.Addr().As4()}
	}
	fd, err := syscall.Socket(family, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return 0, false
	}
	err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	if err == nil {
		err = syscall.Bind(fd, to)
	}
	if err == nil {
		err = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 0)
	}
	if err != nil {
		_ = syscall.Close(fd)
		return 0, false
	}
	return fd, true
}
