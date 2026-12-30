package dockerutil_test

import (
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
	release := dockerutil.HoldPort(at)
	for range 50_000 {
		fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
		require.NoError(t, err)
		err = syscall.Connect(fd, &syscall.SockaddrInet4{Port: int(at.Port()), Addr: at.Addr().As4()})
		require.NoError(t, syscall.Close(fd))
		require.ErrorIs(t, err, syscall.ECONNREFUSED)
	}
	_, err := net.Listen("tcp", at.String())
	require.ErrorIs(t, err, syscall.EADDRINUSE)

	release()
	ln, err := net.Listen("tcp", at.String())
	require.NoError(t, err, "the server has its port back at once")
	release()
	require.NoError(t, ln.Close(), "and a second release closes nothing of anybody else")
}

// Docker can answer a stop before it has let go of the port.
func TestAPortIsHeldAsSoonAsItIsFree(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	at := ln.Addr().(*net.TCPAddr).AddrPort()
	release := dockerutil.HoldPort(at)
	c, err := net.Dial("tcp", at.String())
	require.NoError(t, err, "whoever has the port keeps it")
	require.NoError(t, c.Close())
	require.NoError(t, ln.Close())
	require.Eventually(t, func() bool {
		ln, err := net.Listen("tcp", at.String())
		if err == nil {
			_ = ln.Close()
		}
		return err != nil
	}, 5*time.Second, 20*time.Millisecond)
	release()
	ln, err = net.Listen("tcp", at.String())
	require.NoError(t, err)
	require.NoError(t, ln.Close())

	// Released before the port was ever free, it takes nothing afterwards.
	ln, err = net.Listen("tcp", at.String())
	require.NoError(t, err)
	dockerutil.HoldPort(at)()
	require.NoError(t, ln.Close())
	time.Sleep(50 * time.Millisecond)
	ln, err = net.Listen("tcp", at.String())
	require.NoError(t, err)
	require.NoError(t, ln.Close())
}
