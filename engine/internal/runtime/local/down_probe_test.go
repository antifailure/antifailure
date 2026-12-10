package local

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/stretchr/testify/require"
)

// TestDown_ReportsADeadDaemonInsteadOfWaiting tests that Down returns
// AF-RUN-002 quickly when the daemon is dead, instead of waiting forever on
// the label sweep.
func TestDown_ReportsADeadDaemonInsteadOfWaiting(t *testing.T) {
	// Shorten the probe wait for the test.
	runtimeProbeWait = 300 * time.Millisecond
	defer func() { runtimeProbeWait = 10 * time.Second }()

	// Fake daemon: everything hangs (BehaviorHang), so the ping will hang
	// until the timeout.
	_ = fakes.NewFakeDocker(t, nil, fakes.BehaviorHang)

	r, err := New(Options{Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	ctx := context.Background()
	start := time.Now()
	_, err = r.Down(ctx, "test-env")
	elapsed := time.Since(start)

	// Must return its error in well under 3 seconds (300ms probe + slack).
	require.Less(t, elapsed, 3*time.Second, "Down must return promptly when daemon is dead")
	require.Error(t, err)
	// The error should be AF-RUN-002.
	require.Contains(t, err.Error(), "AF-RUN-002")
	require.Contains(t, err.Error(), "could not be reached")
}

// TestDown_StillSweepsWhenTheDaemonAnswers tests that when the daemon answers
// the ping, Down proceeds to sweep containers and networks.
func TestDown_StillSweepsWhenTheDaemonAnswers(t *testing.T) {
	// Fake daemon: ping succeeds, container list returns empty, network list returns empty.
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /_ping": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"Status":"OK"}`))
		},
		"GET /containers/json*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]interface{}{})
		},
		"GET /networks*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]interface{}{})
		},
	}, fakes.BehaviorAnswer) // unmatched routes return 404

	r, err := New(Options{Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	ctx := context.Background()
	td, err := r.Down(ctx, "test-env")
	require.NoError(t, err)
	require.Equal(t, 0, td.Removed)
	require.Empty(t, td.Pending)

	// Verify the fake saw the expected calls: ping, container list, network list.
	reqs := fd.Requests()
	require.Contains(t, reqs, "GET /_ping")
	require.Contains(t, reqs, "GET /containers/json")
	require.Contains(t, reqs, "GET /networks")
}
