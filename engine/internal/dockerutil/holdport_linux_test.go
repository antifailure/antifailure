package dockerutil_test

import (
	"context"
	"io"
	"net"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
)

// evenPort is free, and even, because Linux gives outgoing connections even
// ports first.
func evenPort(t *testing.T) netip.AddrPort {
	t.Helper()
	for range 200 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		at := ln.Addr().(*net.TCPAddr).AddrPort()
		at = netip.AddrPortFrom(at.Addr(), at.Port()&^1)
		require.NoError(t, ln.Close())
		if ln, err = net.Listen("tcp", at.String()); err == nil {
			require.NoError(t, ln.Close())
			return at
		}
	}
	t.Fatal("no even port was free")
	return netip.AddrPort{}
}

// refusesClients asks often enough to be given the port itself, if nobody holds it.
func refusesClients(t *testing.T, at netip.AddrPort) {
	t.Helper()
	for range 50_000 {
		fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
		require.NoError(t, err)
		err = syscall.Connect(fd, &syscall.SockaddrInet4{Port: int(at.Port()), Addr: at.Addr().As4()})
		require.NoError(t, syscall.Close(fd))
		require.ErrorIs(t, err, syscall.ECONNREFUSED)
	}
}

func TestAHeldPortIsNotGivenToAClient(t *testing.T) {
	// Without the hold the client gets the port of the server it looks for. Go's
	// own dialer notices and tries again, and other clients do not, so the kernel is
	// asked directly.
	at := evenPort(t)
	taken := false
	for until := time.Now().Add(20 * time.Second); !taken && time.Now().Before(until); {
		fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
		require.NoError(t, err)
		if syscall.Connect(fd, &syscall.SockaddrInet4{Port: int(at.Port()), Addr: at.Addr().As4()}) == nil {
			taken = true
			_, err := net.Listen("tcp", at.String())
			require.ErrorIs(t, err, syscall.EADDRINUSE, "and the server cannot have it back")
		}
		require.NoError(t, syscall.Close(fd))
	}
	if !taken {
		t.Skip("this kernel did not give the port away in 20 seconds, so holding it proves nothing here")
	}

	at = evenPort(t)
	release := dockerutil.HoldPorts(t.Context(), at)
	refusesClients(t, at)
	_, err := net.Listen("tcp", at.String())
	require.ErrorIs(t, err, syscall.EADDRINUSE)

	release()
	ln, err := net.Listen("tcp", at.String())
	require.NoError(t, err, "the server has its port back at once")
	release()
	require.NoError(t, ln.Close(), "and a second release closes nothing of anybody else")
}

func isFree(at netip.AddrPort) bool {
	ln, err := net.Listen("tcp", at.String())
	return err == nil && ln.Close() == nil
}

func busyPort(t *testing.T) (net.Listener, netip.AddrPort) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	return ln, ln.Addr().(*net.TCPAddr).AddrPort()
}

// A database that is stopped closes the connections of its clients. The kernel
// keeps them for a minute, and Docker gets the port all the same.
func TestAPortIsHeldRightAfterItsServerClosedAConnection(t *testing.T) {
	ln, at := busyPort(t)
	c, err := net.Dial("tcp", at.String())
	require.NoError(t, err)
	served, err := ln.Accept()
	require.NoError(t, err)
	require.NoError(t, served.Close())
	_, err = c.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)
	require.NoError(t, c.Close())
	require.NoError(t, ln.Close())
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	require.NoError(t, err)
	err = syscall.Bind(fd, &syscall.SockaddrInet4{Port: int(at.Port()), Addr: at.Addr().As4()})
	require.NoError(t, syscall.Close(fd))
	require.ErrorIs(t, err, syscall.EADDRINUSE, "the closed connection is still there")

	before := time.Now()
	release := dockerutil.HoldPorts(t.Context(), at)
	require.Less(t, time.Since(before), 500*time.Millisecond)
	require.False(t, isFree(at))
	refusesClients(t, at)
	release()
	require.True(t, isFree(at))
}

// Docker can answer a stop before it has let go of the port.
func TestPortsAreHeldWhenTheCallReturns(t *testing.T) {
	first, a := busyPort(t)
	second, b := busyPort(t)
	time.AfterFunc(200*time.Millisecond, func() { _, _ = first.Close(), second.Close() })
	release := dockerutil.HoldPorts(t.Context(), a, b)
	defer release()
	require.False(t, isFree(a))
	require.False(t, isFree(b))
	c, err := net.Dial("tcp", a.String())
	if err == nil {
		_ = c.Close()
	}
	require.ErrorIs(t, err, syscall.ECONNREFUSED, "it is the hold that has it, not the server")
}

func TestAPortOfSomebodyElseIsWaitedForOnlyShortly(t *testing.T) {
	first, a := busyPort(t)
	_, b := busyPort(t)
	before := time.Now()
	release := dockerutil.HoldPorts(t.Context(), a, b)
	took := time.Since(before)
	require.Greater(t, took, 900*time.Millisecond)
	require.Less(t, took, 1900*time.Millisecond, "one second for both together")
	c, err := net.Dial("tcp", a.String())
	require.NoError(t, err, "whoever has the port keeps it")
	require.NoError(t, c.Close())
	require.NoError(t, first.Close())
	require.Eventually(t, func() bool { return !isFree(a) }, 5*time.Second, 20*time.Millisecond, "and it is taken later")
	release()
	require.True(t, isFree(a))
}

func TestAStoppedRunDoesNotWaitForAPort(t *testing.T) {
	ln, at := busyPort(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	before := time.Now()
	release := dockerutil.HoldPorts(ctx, at)
	require.Less(t, time.Since(before), 500*time.Millisecond)

	// Released before the port was ever free, it takes nothing afterwards.
	release()
	require.Less(t, time.Since(before), time.Second, "and letting go does not wait for the port")
	require.NoError(t, ln.Close())
	time.Sleep(50 * time.Millisecond)
	require.True(t, isFree(at))
}
