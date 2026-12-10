package local

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/stretchr/testify/require"
)

// TestServiceForwarder_CleanupDoesNotHangOnDeadDaemon tests that when creating
// a service forwarder, if NetworkConnect or ContainerStart fails, the removal
// of the half-created container does not hang on a dead daemon.
//
// Without the fix, this would hang forever because the cleanup uses
// context.WithoutCancel with no deadline against a daemon that accepts the
// connection but never answers.
func TestServiceForwarder_CleanupDoesNotHangOnDeadDaemon(t *testing.T) {
	// Fake daemon: container create succeeds, network connect fails (500),
	// and all other paths (including the inspect that RemoveContainer does
	// first) hang.
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"POST /containers/create*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "c1"})
		},
		"POST /networks/*": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"message":"network connect failed"}`))
		},
	}, fakes.BehaviorHang) // everything else (inspect, remove) hangs

	// Create a Runtime with the fake daemon.
	r, err := New(Options{Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	// Build a minimal ServiceSpec for a web service.
	spec := provider.EnvSpec{EnvID: "test-env"}
	s := provider.ServiceSpec{Name: "web", Port: 8080, Kind: "web"}
	nets := networks{inner: "fake-inner", edge: "fake-edge"}

	// Use a context with a short timeout so it expires after create+connect
	// but before cleanup. CleanupContext will then use InterruptWait (2s).
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	err = r.createIngress(ctx, spec, s, nets, "test-ingress", 12345)
	elapsed := time.Since(start)

	// Debug: print all requests received
	t.Logf("Requests received: %v", fd.Requests())

	// Must return its error in under 15 seconds (CleanupWait=10s + slack).
	require.Less(t, elapsed, 15*time.Second, "createIngress must return promptly when context is cancelled")
	require.Error(t, err)
	require.Contains(t, err.Error(), "attaching the forwarder")
}

// TestServiceForwarder_CleanupDoesNotHangOnDeadDaemon_StartFail tests that when
// creating a service forwarder, if ContainerStart fails, the removal does not hang.
func TestServiceForwarder_CleanupDoesNotHangOnDeadDaemon_StartFail(t *testing.T) {
	// Fake daemon: container create succeeds, network connect succeeds,
	// container start fails (500), and all other paths hang.
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"POST /containers/create*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "c1"})
		},
		"POST /networks/*": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]string{})
		},
		"POST /containers/*/start": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"message":"container start failed"}`))
		},
	}, fakes.BehaviorHang) // everything else (inspect, remove) hangs

	r, err := New(Options{Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	spec := provider.EnvSpec{EnvID: "test-env"}
	s := provider.ServiceSpec{Name: "web", Port: 8080, Kind: "web"}
	nets := networks{inner: "fake-inner", edge: "fake-edge"}

	// Use a cancellable context. Run the function in a goroutine, cancel
	// after start is called (detected by watching fd.Requests), so that
	// cleanup runs with a cancelled parent (InterruptWait=2s).
	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		err := r.createIngress(ctx, spec, s, nets, "test-ingress", 12345)
		errCh <- err
	}()

	// Wait for start to be called.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		reqs := fd.Requests()
		for _, req := range reqs {
			if strings.HasPrefix(req, "POST /containers/") && strings.HasSuffix(req, "/start") {
				// Start called, now cancel to simulate interrupt.
				time.Sleep(10 * time.Millisecond)
				cancel()
				goto waitResult
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for container start")

waitResult:
	select {
	case err := <-errCh:
		require.Error(t, err)
		require.Contains(t, err.Error(), "starting the forwarder")
	case <-time.After(5 * time.Second):
		t.Fatal("createIngress did not return within 5 seconds")
	}
}
