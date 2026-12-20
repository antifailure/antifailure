package local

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
	// Create a cancellable context BEFORE the fake docker, so the network
	// connect handler can cancel it before writing its 500 response. This
	// ensures the cleanup always runs after cancellation, making the test
	// deterministic.
	ctx, cancel := context.WithCancel(context.Background())

	// Fake daemon: container create succeeds, network connect fails (500),
	// and all other paths (including the inspect that RemoveContainer does
	// first) hang. The network connect handler cancels the context before
	// responding, so the cleanup runs with a cancelled parent (InterruptWait).
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"POST /containers/create*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "c1"})
		},
		"POST /networks/*": func(w http.ResponseWriter, r *http.Request) {
			cancel()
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

	start := time.Now()
	err = r.createIngress(ctx, spec, s, nets, "test-ingress", 12345, "10.89.0.0/24")
	elapsed := time.Since(start)

	// Debug: print all requests received
	t.Logf("Requests received: %v", fd.Requests())

	// Must return its error in under InterruptWait plus two seconds.
	require.Less(t, elapsed, dockerutil.InterruptWait+2*time.Second, "createIngress must return promptly when context is cancelled")
	require.Error(t, err)
	require.Contains(t, err.Error(), "attaching the forwarder")
}

// TestServiceForwarder_CleanupDoesNotHangOnDeadDaemon_StartFail tests that when
// creating a service forwarder, if ContainerStart fails, the removal does not hang.
func TestServiceForwarder_CleanupDoesNotHangOnDeadDaemon_StartFail(t *testing.T) {
	// Create a cancellable context BEFORE the fake docker, so the container
	// start handler can cancel it before writing its 500 response. This ensures
	// the cleanup always runs after cancellation, making the test deterministic.
	ctx, cancel := context.WithCancel(context.Background())

	// Fake daemon: container create succeeds, network connect succeeds,
	// container start fails (500), and all other paths hang. The container
	// start handler cancels the context before responding, so the cleanup runs
	// with a cancelled parent (InterruptWait).
	// The create route is more specific (longer prefix) than the wide route,
	// so it will match first deterministically.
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
		"POST /containers/*": func(w http.ResponseWriter, r *http.Request) {
			// Match container start: path is /containers/{id}/start
			if strings.HasSuffix(r.URL.Path, "/start") {
				cancel()
				w.WriteHeader(http.StatusInternalServerError)
				w.Write([]byte(`{"message":"container start failed"}`))
				return
			}
			// Other container ops (inspect, remove) fall through to BehaviorHang.
			// The create route wins for /containers/create because its prefix is longer.
		},
	}, fakes.BehaviorHang) // everything else (inspect, remove) hangs

	r, err := New(Options{Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	spec := provider.EnvSpec{EnvID: "test-env"}
	s := provider.ServiceSpec{Name: "web", Port: 8080, Kind: "web"}
	nets := networks{inner: "fake-inner", edge: "fake-edge"}

	start := time.Now()
	err = r.createIngress(ctx, spec, s, nets, "test-ingress", 12345, "10.89.0.0/24")
	elapsed := time.Since(start)

	// Debug: print all requests received
	t.Logf("Requests received: %v", fd.Requests())

	// Must return its error in under InterruptWait plus two seconds.
	require.Less(t, elapsed, dockerutil.InterruptWait+2*time.Second, "createIngress must return promptly when context is cancelled")
	require.Error(t, err)
	require.Contains(t, err.Error(), "starting the forwarder")
}
