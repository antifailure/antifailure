package datastore_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dockerclient "github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/datastore/clickhouse"
	"github.com/antifailure/antifailure/engine/internal/datastore/mysql"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
)

// between stands in front of the real Docker for the first of two runs and puts the two in
// one order. The port of the first run is taken when it starts its container, and free
// again right after. The second run, which asks through secondRun, then starts that
// container, and asks for its port only when the first has cleaned up.
type between struct {
	docker http.Handler
	second func()

	once             sync.Once
	mu               sync.Mutex
	port             string
	started, cleaned chan struct{}
	err              error
}

func (b *between) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/containers/create"):
		body, err := io.ReadAll(r.Body)
		var made struct{ Labels map[string]string }
		if err == nil {
			err = json.Unmarshal(body, &made)
		}
		b.mu.Lock()
		b.err, b.port = err, made.Labels[dockerutil.LabelHostPort]
		b.mu.Unlock()
		r.Body = io.NopCloser(strings.NewReader(string(body)))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
		first := false
		b.once.Do(func() { first = true })
		if !first {
			break
		}
		b.mu.Lock()
		port := b.port
		b.mu.Unlock()
		taken, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			http.Error(w, err.Error(), http.StatusTeapot)
			return
		}
		refused := httptest.NewRecorder()
		b.docker.ServeHTTP(refused, r)
		_ = taken.Close()
		b.second()
		wait(b.started)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(refused.Code)
		_, _ = w.Write(refused.Body.Bytes())
		return
	case r.Method == http.MethodDelete:
		b.docker.ServeHTTP(w, r)
		signal(b.cleaned)
		return
	case looksForTheServer(r):
		// It starts over, so it has cleaned up, or saw that there was nothing to.
		select {
		case <-b.started:
			signal(b.cleaned)
		default:
		}
	}
	b.docker.ServeHTTP(w, r)
}

// secondRun is Docker for the second run.
func (b *between) secondRun(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
		b.docker.ServeHTTP(w, r)
		signal(b.started)
		return
	case looksForTheServer(r):
		select {
		case <-b.started:
			wait(b.cleaned)
		default:
		}
	}
	b.docker.ServeHTTP(w, r)
}

// looksForTheServer is a look by name. One at a container that is known goes by its id.
func looksForTheServer(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/containers/af-test-")
}

func signal(c chan struct{}) {
	defer func() { _ = recover() }() // It was closed before.
	close(c)
}

func wait(c chan struct{}) {
	select {
	case <-c:
	case <-time.After(time.Minute):
	}
}

type server struct{ url, id string }

type ensure func(ctx context.Context, name string) (server, error)

// eachStore runs a test against the real Docker for MySQL and for ClickHouse. The server
// has a name of its own and is removed afterwards.
func eachStore(t *testing.T, run func(t *testing.T, cli *dockerclient.Client, docker http.Handler, ensure ensure, name string)) {
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set, and this needs a server of its own")
	}
	cli, err := dockerutil.Client()
	if err == nil {
		_, err = cli.Ping(t.Context(), dockerclient.PingOptions{})
	}
	if err != nil && os.Getenv("AF_REQUIRE_DOCKER") == "" {
		t.Skipf("skipped: Docker does not answer: %v", err)
	}
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	socket, err := dockerclient.ParseHostURL(cli.DaemonHost())
	require.NoError(t, err)
	docker := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) { r.Out.URL.Scheme, r.Out.URL.Host = "http", "docker" },
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			address := socket.Host
			if socket.Scheme == "unix" {
				address = socket.Host + socket.Path
			}
			return (&net.Dialer{}).DialContext(ctx, socket.Scheme, address)
		}},
	}

	for store, ensure := range map[string]ensure{
		"mysql": func(ctx context.Context, name string) (server, error) {
			s, err := mysql.EnsureLocalServer(ctx, mysql.LocalServerOptions{Name: name})
			return server{s.URL.Reveal(), s.ContainerRef}, err
		},
		"clickhouse": func(ctx context.Context, name string) (server, error) {
			s, err := clickhouse.EnsureLocalServer(ctx, clickhouse.LocalServerOptions{Name: name})
			return server{s.URL.Reveal(), s.ContainerRef}, err
		},
	} {
		t.Run(store, func(t *testing.T) {
			name := fmt.Sprintf("af-test-%s-%d", store, time.Now().UnixNano())
			t.Cleanup(func() {
				_, err := cli.ContainerRemove(context.Background(), name,
					dockerclient.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
				require.NoError(t, err)
			})
			run(t, cli, docker, ensure, name)
		})
	}
}

// through sends what follows in the test through h, and answers how to end that.
func through(t *testing.T, h http.Handler) (end func()) {
	t.Helper()
	before := os.Getenv("DOCKER_HOST")
	front := httptest.NewServer(h)
	t.Cleanup(front.Close)
	t.Setenv("DOCKER_HOST", "tcp"+strings.TrimPrefix(front.URL, "http"))
	t.Setenv("DOCKER_TLS_VERIFY", "")
	return func() { t.Setenv("DOCKER_HOST", before) }
}

func TestTwoRunsWhereThePortOfTheFirstIsTaken(t *testing.T) {
	eachStore(t, func(t *testing.T, _ *dockerclient.Client, docker http.Handler, ensure ensure, name string) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		var second server
		var secondErr error
		done := make(chan struct{})
		b := &between{docker: docker, started: make(chan struct{}), cleaned: make(chan struct{})}
		b.second = func() {
			// The first run has its connection already.
			through(t, http.HandlerFunc(b.secondRun))
			go func() {
				defer close(done)
				second, secondErr = ensure(ctx, name)
			}()
		}
		through(t, b)

		first, err := ensure(ctx, name)
		require.NoError(t, err)
		require.NoError(t, b.err)
		select {
		case <-done:
		case <-ctx.Done():
			require.FailNow(t, "the second run did not end, or never began")
		}
		require.NoError(t, secondErr)
		require.True(t, first == second, "the two do not agree on the server")
	})
}

// killed is Docker for a run that dies when it starts its container. Nothing it asks for
// from then on arrives, so it cleans nothing up.
type killed struct {
	between
	failed bool // The start came to Docker, and failed on a taken port.
	dead   atomic.Bool
}

func (k *killed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !k.dead.Load() && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start") {
		if k.failed {
			k.second = func() {}
			signal(k.started)
			k.between.ServeHTTP(httptest.NewRecorder(), r)
		}
		k.dead.Store(true)
	}
	if k.dead.Load() {
		http.Error(w, `{"message":"the run is dead"}`, http.StatusInternalServerError)
		return
	}
	k.between.ServeHTTP(w, r)
}

func TestARunThatDiedWhileItMadeTheServer(t *testing.T) {
	for when, failed := range map[string]bool{"before the start": false, "after a start that failed": true} {
		t.Run(when, func(t *testing.T) {
			eachStore(t, func(t *testing.T, cli *dockerclient.Client, docker http.Handler, ensure ensure, name string) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
				defer cancel()
				dies := &killed{failed: failed, between: between{
					docker: docker, started: make(chan struct{}), cleaned: make(chan struct{})}}
				end := through(t, dies)
				_, err := ensure(ctx, name)
				require.ErrorContains(t, err, "the run is dead")
				end()
				left, err := cli.ContainerInspect(ctx, name, dockerclient.ContainerInspectOptions{})
				require.NoError(t, err)
				require.False(t, left.Container.State.Running)

				got, err := ensure(ctx, name)
				require.NoError(t, err)
				require.NotEmpty(t, got.url)
			})
		})
	}
}

// What a server holds is the masked copies of every project on the machine, so it is
// used again and never made anew.
func TestAnOldServerIsUsedAgain(t *testing.T) {
	eachStore(t, func(t *testing.T, cli *dockerclient.Client, _ http.Handler, ensure ensure, name string) {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
		defer cancel()
		old, err := ensure(ctx, name)
		require.NoError(t, err)
		stop := func() {
			_, err := cli.ContainerStop(ctx, name, dockerclient.ContainerStopOptions{})
			require.NoError(t, err)
		}
		offItsNetwork := func() {
			_, err := cli.NetworkDisconnect(ctx, "bridge", dockerclient.NetworkDisconnectOptions{Container: name})
			require.NoError(t, err)
		}
		again := func(when string) {
			got, err := ensure(ctx, name)
			require.NoError(t, err, when)
			require.True(t, old == got, "%s: another server or another address", when)
		}

		stop()
		again("after a stop")

		stop()
		u, err := url.Parse(old.url)
		require.NoError(t, err)
		var taken net.Listener
		require.Eventually(t, func() bool {
			taken, err = net.Listen("tcp", u.Host)
			return err == nil
		}, 15*time.Second, 100*time.Millisecond)
		time.AfterFunc(2*time.Second, func() { _ = taken.Close() })
		again("while its port is taken for a moment")

		// As Docker 29.0 to 29.9 leaves it after a start that failed.
		offItsNetwork()
		again("running without a network")
		stop()
		offItsNetwork()
		again("stopped without a network")
	})
}
