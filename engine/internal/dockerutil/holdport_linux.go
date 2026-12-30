package dockerutil

import (
	"net/netip"
	"sync"
	"syscall"
	"time"
)

// holdFor is how long HoldPort waits for Docker to let go of the port. The
// answer to a stop can arrive before the port is free.
const holdFor = 10 * time.Second

// HoldPort keeps the port of a stopped container for that container, and returns
// what gives it back.
//
// Nothing else does. A second run that asks for a free port in that moment gets
// this one, and the container cannot start again. So can a client that retries
// the stopped server: Linux takes the ports of outgoing connections from the
// range ours are in, and the client is then connected to itself.
//
// The socket does not listen, so clients are refused at once, as they are by a
// server that is down. If this process dies the port is free. A port that
// somebody else has is left alone, and StartAgain still waits for it.
func HoldPort(addr netip.AddrPort) (release func()) {
	fd, held := bindOnly(addr)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for until := time.Now().Add(holdFor); !held; fd, held = bindOnly(addr) {
			if !time.Now().Before(until) {
				return
			}
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		<-stop
		_ = syscall.Close(fd)
	}()
	return sync.OnceFunc(func() {
		close(stop)
		<-done
	})
}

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
	if err := syscall.Bind(fd, to); err != nil {
		_ = syscall.Close(fd)
		return 0, false
	}
	return fd, true
}
