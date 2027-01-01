package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/stretchr/testify/require"
)

// TestStartFailure_CleanupDoesNotHangOnDeadDaemon tests that when starting a
// database container, if ContainerStart fails, the removal of the created
// container does not hang on a dead daemon.
//
// Without the fix, this would hang forever because the cleanup uses
// context.WithoutCancel with no deadline against a daemon that accepts the
// connection but never answers.
func TestStartFailure_CleanupDoesNotHangOnDeadDaemon(t *testing.T) {
	// Fake daemon: container create succeeds, start fails (500), and all
	// other paths (including the inspect that remove does first) hang.
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/json": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("[]"))
		},
		"POST /containers/create*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "c1"})
		},
		"PUT /containers/*": func(w http.ResponseWriter, _ *http.Request) {
			// The pg_hba.conf that goes in between the create and the start.
			w.WriteHeader(http.StatusOK)
		},
		"POST /containers/*/start": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"message":"container start failed"}`))
		},
		"DELETE /containers/test-db": func(w http.ResponseWriter, r *http.Request) {
			// Initial remove of test-db (not found) - return 404
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "No such container"})
		},
		"GET /images/*": func(w http.ResponseWriter, r *http.Request) {
			// Image inspect for ensureImage - return a valid image so it doesn't pull
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"Id":     "sha256:fake-image-id",
				"Config": map[string]interface{}{},
			})
		},
	}, fakes.BehaviorHang) // everything else (inspect, remove of created container) hangs

	// Create a Provider with the fake daemon.
	p, err := New(Options{Version: 17, Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })

	// Use a cancellable context. Run the function in a goroutine, cancel
	// after create succeeds (detected by watching fd.Requests), so that
	// cleanup runs with a cancelled parent (InterruptWait).
	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		_, err := p.startWithRetry(ctx, "test-db", "postgres:17-alpine", map[string]string{}, nil, nil, 0, "")
		errCh <- err
	}()

	// Wait for start to be called, then cancel to simulate the interrupt.
	// Not on create: the fake records a request before its answer reaches
	// the client, so a cancel on seeing create could land while create was
	// still in flight, and the call then failed at create, before the start
	// and the cleanup this test is about. A loaded CI runner did exactly
	// that. By the time start is asked for, the container exists, so the
	// cleanup runs against it with a cancelled parent either way: start
	// fails with its 500 or with the cancel, and both are a start failure.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		reqs := fd.Requests()
		for _, req := range reqs {
			if strings.HasPrefix(req, "POST /containers/") && strings.HasSuffix(strings.SplitN(req, "?", 2)[0], "/start") {
				cancel()
				goto waitResult
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("Requests received: %v", fd.Requests())
	t.Fatal("timed out waiting for container start")

waitResult:
	t.Logf("Requests received: %v", fd.Requests())
	select {
	case err := <-errCh:
		require.Error(t, err)
		require.Contains(t, err.Error(), "db.docker: start the container")
	case <-time.After(dockerutil.InterruptWait + 2*time.Second):
		t.Fatal("startWithRetry did not return within the interrupt wait plus two seconds")
	}
}

// A container that did not get its pg_hba.conf would follow the golden's, which
// may let everybody in. It must never start, and it must not stay behind.
func TestAContainerWithoutItsAccessRulesNeverStarts(t *testing.T) {
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/json": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("[]"))
		},
		"POST /containers/create*": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "c1"})
		},
		"PUT /containers/*": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"the copy failed"}`))
		},
		"POST /containers/c1/start": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
		"DELETE /containers/test-db": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "No such container"})
		},
		"DELETE /containers/c1": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
		"GET /images/*": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "sha256:fake-image-id", "Config": map[string]any{}})
		},
	}, fakes.BehaviorHang)
	p, err := New(Options{Version: 17, Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })

	_, err = p.startWithRetry(context.Background(), "test-db", "postgres:17-alpine", map[string]string{}, nil, nil, 0, "")
	require.ErrorContains(t, err, "the copy failed")
	asked := strings.Join(fd.Requests(), "\n")
	require.NotContains(t, asked, "/start")
	require.Contains(t, asked, "DELETE /containers/c1")
}
