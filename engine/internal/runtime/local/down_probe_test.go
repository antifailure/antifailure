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

// Every af up and af down asks whose environment it is first, so a daemon that
// accepts and never answers must not hold them.
func TestCheckOwner_ReportsADeadDaemonInsteadOfWaiting(t *testing.T) {
	runtimeProbeWait = 300 * time.Millisecond
	defer func() { runtimeProbeWait = 10 * time.Second }()
	_ = fakes.NewFakeDocker(t, nil, fakes.BehaviorHang)

	r, err := New(Options{Clock: clock.New(), Owner: &dockerutil.Owner{Hash: "ours"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.ErrorContains(t, r.CheckOwner(ctx, "test-env"), "AF-RUN-002")
	require.NoError(t, ctx.Err(), "it waited until the caller gave up")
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

// leftoverHelperDaemon is a daemon holding what a chaos run killed between a
// network_delay helper's create and its remove leaves for one environment: the
// helper, and the database branch, which carries the same environment label.
// A request to remove the helper is answered with helperRemove, so a test can
// make the daemon refuse it.
func leftoverHelperDaemon(t *testing.T, helperRemove int) *fakes.FakeDocker {
	t.Helper()
	labelled := func(kind string) map[string]string {
		return dockerutil.Managed(kind, "test-env", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	}
	held := map[string]map[string]string{
		"helper-id": labelled(dockerutil.KindNetem),
		"branch-id": labelled(dockerutil.KindBranch),
	}
	return fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /_ping": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		},
		"GET /containers/json*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "branch-id", "Labels": held["branch-id"]},
				{"Id": "helper-id", "Labels": held["helper-id"]},
			})
		},
		"GET /containers/*": func(w http.ResponseWriter, r *http.Request) {
			id := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/v1.47"), "/containers/"), "/json")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id": id, "Config": map[string]any{"Labels": held[id]},
			})
		},
		"DELETE /containers/*": func(w http.ResponseWriter, r *http.Request) {
			if helperRemove == http.StatusNoContent {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(helperRemove)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "the helper would not stop"})
		},
		"GET /networks*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]any{})
		},
	}, fakes.BehaviorAnswer)
}

// removals is every container removal a fake daemon was asked for, in order.
func removals(fd *fakes.FakeDocker) []string {
	var out []string
	for _, req := range fd.Requests() {
		if id, ok := strings.CutPrefix(req, "DELETE /containers/"); ok {
			out = append(out, id)
		}
	}
	return out
}

// A network_delay fault runs a short lived helper inside its target's network
// namespace and labels it as the environment's, so that a run killed between
// the helper's create and its remove leaves something teardown can find. Down
// decides what to remove by kind, and with the helper's kind left out of that
// list the helper was found, skipped without a word and left on the daemon for
// good. The database branch carries the same environment label and still
// belongs to the database provider, so it is the one thing here that must stay.
func TestDown_RemovesANetworkHelperAFaultLeftBehindAndLeavesTheDatabaseBranch(t *testing.T) {
	fd := leftoverHelperDaemon(t, http.StatusNoContent)

	r, err := New(Options{Clock: clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	td, err := r.Down(context.Background(), "test-env")
	require.NoError(t, err)
	require.Empty(t, td.Pending)
	require.Equal(t, []string{"helper-id"}, removals(fd),
		"the helper goes with its environment, and the database branch is the database provider's to remove")
	require.Equal(t, 1, td.Removed)
}

// A helper the daemon will not remove is reported, the way a service that will
// not die is. Skipping the helper was silent, and a removal that failed
// silently would be the same leak with an attempt in front of it: af down would
// exit successfully, naming nothing it could not remove, with the helper still
// on the daemon.
func TestDown_ReportsANetworkHelperItCouldNotRemove(t *testing.T) {
	fd := leftoverHelperDaemon(t, http.StatusInternalServerError)

	r, err := New(Options{Clock: clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	td, err := r.Down(context.Background(), "test-env")
	require.NoError(t, err, "one container that will not go must not stop the rest of the teardown")
	require.Equal(t, []string{"helper-id"}, removals(fd))
	require.Equal(t, 0, td.Removed)
	require.Len(t, td.Pending, 1)
	require.Equal(t, "container", td.Pending[0].Kind)
	require.Equal(t, "helper-id", td.Pending[0].ID)
	require.Contains(t, td.Pending[0].Reason, "the helper would not stop")
}

func TestReaderLog(t *testing.T) {
	fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/json*": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"Id": "testweb", "Labels": map[string]string{dockerutil.LabelKind: dockerutil.KindService, dockerutil.LabelService: "web"}}})
		},
		"GET /containers/testweb/json*": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"testweb","Config":{"Env":["DATABASE_URL=postgres://user:fictional-only@db/app"]}}`))
		},
		"GET /containers/testweb/logs*": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("started fictional-only\n")) },
	}, fakes.BehaviorAnswer)
	r, err := New(Options{Clock: clock.New()})
	require.NoError(t, err)
	defer r.Close()
	lines, err := r.Logs(t.Context(), "test-env", "web", 1)
	require.NoError(t, err)
	require.Len(t, lines, 1)
	require.Contains(t, lines[0].Text, "started")
	require.NotContains(t, lines[0].Text, "fictional-only")
}
