// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package auditsink

// A receiver that closed an idle connection, the way a real socket reports it.
//
// TestSyslogRetriesOnceOnAConnectionThatWentStaleWhileIdle closes the far end
// of a net.Pipe, and a pipe whose far end is closed fails the next write on the
// spot. A TCP connection does not. The receiver's close arrives as a FIN, the
// local kernel goes on accepting bytes for a connection it still considers
// half open, and the write that carries the next audit entry returns success.
// The refusal comes back afterwards as a reset, and it is the write AFTER that
// one which fails. So the retry the pipe test proves was never reached for the
// case it was written for: the entry after every idle period was reported as
// forwarded and was in nobody's SIEM.
//
// What a closed connection does say straight away is that there is nothing
// more to read, and that is the question this file's connection answers the
// way a socket does.

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// lingering is the sink's end of a connection that behaves like TCP once the
// receiver has gone: writes are accepted and go nowhere, and a read reports
// the end of the stream.
type lingering struct {
	net.Conn
	mu        sync.Mutex
	gone      bool
	swallowed int
}

func (l *lingering) Write(p []byte) (int, error) {
	l.mu.Lock()
	gone := l.gone
	if gone {
		l.swallowed++
	}
	l.mu.Unlock()
	if gone {
		return len(p), nil
	}
	return l.Conn.Write(p)
}

func (l *lingering) Read(p []byte) (int, error) {
	n, err := l.Conn.Read(p)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gone {
		return 0, io.EOF
	}
	return n, err
}

// receiverCloses is the receiver's idle timeout firing.
func (l *lingering) receiverCloses() {
	l.mu.Lock()
	l.gone = true
	l.mu.Unlock()
	// Whoever is reading hears the end of the stream, as a socket's reader does.
	_ = l.SetReadDeadline(time.Now())
}

func (l *lingering) lost() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.swallowed
}

func TestSyslogDoesNotWriteAnEntryIntoAConnectionTheReceiverClosed(t *testing.T) {
	t.Parallel()
	c := recordingSyslog(t)
	var mu sync.Mutex
	var held []*lingering
	s, err := NewSyslog(SyslogConfig{
		Address: "siem.acme.example:6514", Hostname: "runner-7", Now: at(forwarded),
		dial: func(ctx context.Context) (net.Conn, error) {
			conn, dialErr := c.dial(ctx)
			if dialErr != nil {
				return nil, dialErr
			}
			l := &lingering{Conn: conn}
			mu.Lock()
			held = append(held, l)
			mu.Unlock()
			return l, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	require.NoError(t, s.Write(licensed(t), entry()))
	require.Eventually(t, func() bool { return c.count() == 1 }, 5*time.Second, 5*time.Millisecond)

	mu.Lock()
	first := held[0]
	mu.Unlock()
	first.receiverCloses()
	// The idle time that follows. Nothing is written in it.
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	select {
	case <-conn.ended:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody was listening when the receiver closed the connection")
	}

	second := entry()
	second.Action = "environment.destroyed"
	require.NoError(t, s.Write(licensed(t), second))

	require.Zero(t, first.lost(),
		"the entry was written into a connection the receiver had already closed, and "+
			"reported as forwarded")
	require.Equal(t, 2, c.dialCount(), "the sink did not open a new connection")
	require.Eventually(t, func() bool { return c.count() == 2 }, 5*time.Second, 5*time.Millisecond,
		"the entry after the idle period never reached the receiver")
	require.Contains(t, c.taken()[1], "environment.destroyed")
}

func TestSyslogKeepsAConnectionTheReceiverStillHolds(t *testing.T) {
	t.Parallel()
	// The control. Asking whether the receiver has gone must not be what makes
	// it go: a connection that is merely quiet carries the next entry, and the
	// one after, without a second handshake.
	c := recordingSyslog(t)
	s := newCollectedSyslog(t, c)

	for range 3 {
		require.NoError(t, s.Write(licensed(t), entry()))
	}
	require.Eventually(t, func() bool { return c.count() == 3 }, 5*time.Second, 5*time.Millisecond)
	require.Equal(t, 1, c.dialCount(), "a live connection was abandoned and dialled again")
}
