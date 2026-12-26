package local

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// readyAgainst runs the readiness check on a port where answer handles each
// connection. The container runs for the first `alive` questions and has exited
// with 7 after them.
func readyAgainst(t *testing.T, alive int32, health string, answer func(net.Conn)) error {
	t.Helper()
	var asked atomic.Int32
	fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/c1/json": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if asked.Add(1) <= alive {
				_, _ = w.Write([]byte(`{"Id":"c1","State":{"Running":true,"Status":"running"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"Id":"c1","State":{"Running":false,"Status":"exited","ExitCode":7}}`))
		},
	}, fakes.BehaviorAnswer)
	r, err := New(Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go answer(conn)
		}
	}()
	s := provider.ServiceSpec{Name: "web", Kind: "web", Port: 8080, HealthPath: health}
	return r.waitReady(context.Background(), s, "c1", ln.Addr().(*net.TCPAddr).Port, 1500*time.Millisecond, func(string) {})
}

// dockerWithNothingBehindIt is what a published port does on Linux while the
// container does not listen: the connection is accepted and then closed.
func dockerWithNothingBehindIt(conn net.Conn) { _ = conn.Close() }

func TestWaitReady_AnAcceptedConnectionIsNotAnAnswer(t *testing.T) {
	requireCode(t, readyAgainst(t, 1<<30, "", dockerWithNothingBehindIt), aferrors.AFRUN004)
}

// The service that crashed: it runs when it is asked first, and has exited when
// its port is tried.
func TestWaitReady_AServiceThatExitsWhileItIsAskedHasNotStarted(t *testing.T) {
	requireCode(t, readyAgainst(t, 1, "", dockerWithNothingBehindIt), aferrors.AFRUN005)
	requireCode(t, readyAgainst(t, 1, "", func(conn net.Conn) {
		defer func() { _ = conn.Close() }()
		_, _ = conn.Read(make([]byte, 1024))
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	}), aferrors.AFRUN005)
}

func TestWaitReady_AServiceThatIsNotHTTPIsReadyWhenItHoldsTheConnection(t *testing.T) {
	// It ends an HTTP request it cannot read, and waits for its own clients.
	waits := func(conn net.Conn) {
		defer func() { _ = conn.Close() }()
		n, _ := conn.Read(make([]byte, 1024))
		if n == 0 {
			return
		}
	}
	require.NoError(t, readyAgainst(t, 1<<30, "", waits))
	greets := func(conn net.Conn) {
		_, _ = io.WriteString(conn, "220 mail ready\r\n")
		_ = conn.Close()
	}
	require.NoError(t, readyAgainst(t, 1<<30, "", greets))
	requireCode(t, readyAgainst(t, 1<<30, "/health", waits), aferrors.AFRUN004)
}
