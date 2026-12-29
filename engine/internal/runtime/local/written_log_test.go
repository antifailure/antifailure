package local

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

// lateDaemon is a Docker daemon whose log gets its last line only at the read number
// arrives, while the sidecar says at once that it wrote two.
type lateDaemon struct {
	arrives int64
	running bool
	failed  bool
	reads   atomic.Int64
	asked   atomic.Int64
}

func (d *lateDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(status int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
	switch path := r.URL.Path; {
	case strings.HasSuffix(path, "/logs"):
		log := `{"event":"decision","at":"2026-01-02T03:04:05Z","seq":1,"host":"first.example.test"}` + "\n"
		if d.reads.Add(1) >= d.arrives {
			log += `{"event":"decision","at":"2026-01-02T03:04:06Z","seq":2,"host":"last.example.test"}` + "\n"
		}
		_, _ = io.WriteString(w, log)
	case strings.HasSuffix(path, "/exec"):
		d.asked.Add(1)
		reply(http.StatusCreated, `{"Id":"status"}`)
	case strings.HasSuffix(path, "/exec/status/start"):
		// Closed with a question still unread, a connection is reset and the answer lost.
		_, _ = io.Copy(io.Discard, r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"+
			`{"version":1,"env":"e1","instance":"0123456789abcdef0123456789abcdef","sequence":2,"failed":%t,"active":0,"work":2}`+"\r\n", d.failed)
	case strings.HasSuffix(path, "/exec/status/json"):
		reply(http.StatusOK, `{"ID":"status","Running":false,"ExitCode":0}`)
	default:
		reply(http.StatusOK, fmt.Sprintf(`{"Id":"proxy","State":{"Running":%t}}`, d.running))
	}
}

// quickClock is over any wait at once, and time passes by it.
type quickClock struct {
	clock.Clock
	now time.Time
}

func (c *quickClock) Now() time.Time { return c.now }
func (c *quickClock) After(d time.Duration) <-chan time.Time {
	c.now = c.now.Add(d)
	done := make(chan time.Time, 1)
	done <- c.now
	return done
}

func (d *lateDaemon) runtime(t *testing.T) *Runtime {
	t.Helper()
	server := httptest.NewServer(d)
	t.Cleanup(server.Close)
	cli, err := client.New(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithAPIVersion("1.44"))
	require.NoError(t, err)
	return &Runtime{cli: cli, clock: &quickClock{Clock: clock.New(), now: time.Unix(0, 0)}}
}

func hostsOf(decisions []Decision) []string {
	hosts := []string{}
	for _, d := range decisions {
		hosts = append(hosts, d.Host)
	}
	return hosts
}

func TestTheLastDecisionIsNotMissing(t *testing.T) {
	both := []string{"first.example.test", "last.example.test"}
	readers := map[string]func(*Runtime) ([]Decision, error){
		"a check":  func(r *Runtime) ([]Decision, error) { return r.Decisions(t.Context(), "e1", -1) },
		"a replay": func(r *Runtime) ([]Decision, error) { return r.ReplayDecisions(t.Context(), "e1") },
	}
	for name, read := range readers {
		t.Run(name+" waits for a line that is late", func(t *testing.T) {
			d := &lateDaemon{arrives: 4, running: true}
			got, err := read(d.runtime(t))
			require.NoError(t, err)
			require.Equal(t, both, hostsOf(got))
			require.EqualValues(t, 4, d.reads.Load())
		})
		t.Run(name+" is told when the line never comes", func(t *testing.T) {
			got, err := read((&lateDaemon{arrives: 1 << 40, running: true}).runtime(t))
			require.ErrorContains(t, err, "wrote 2 lines and its log ends at line 1")
			require.Nil(t, got)
		})
		t.Run(name+" is told when the sidecar could not write", func(t *testing.T) {
			_, err := read((&lateDaemon{arrives: 1, running: true, failed: true}).runtime(t))
			require.Error(t, err)
		})
	}

	t.Run("a sidecar that has ended is not asked", func(t *testing.T) {
		d := &lateDaemon{arrives: 1}
		got, err := d.runtime(t).Decisions(t.Context(), "e1", -1)
		require.NoError(t, err)
		require.Equal(t, both, hostsOf(got))
		require.Zero(t, d.asked.Load())
	})
	t.Run("somebody who only looks does not wait", func(t *testing.T) {
		d := &lateDaemon{arrives: 1 << 40, running: true}
		got, err := d.runtime(t).Decisions(t.Context(), "e1", 200)
		require.NoError(t, err)
		require.Equal(t, both[:1], hostsOf(got))
		require.Zero(t, d.asked.Load())
	})
}

func TestTheWaitForALineEndsWithTheRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := writtenLog(ctx, clock.New(), 1, func() (string, error) { return "", nil })
	require.ErrorIs(t, err, context.Canceled)
}

func TestTheLastNumberedLineOfASidecarLog(t *testing.T) {
	for body, want := range map[string]uint64{
		"":                                      0,
		"started\n":                             0,
		`{"seq":1}` + "\n" + `{"seq":2}` + "\n": 2,
		`{"seq":1}` + "\r\n" + "a line of the program\n\n": 1,
		`{"seq":1}` + "\n" + `{"seq":2`:                    1,
		`{"seq":7}`:                                        7,
	} {
		require.Equal(t, want, lastWritten(body), "%q", body)
	}
}
