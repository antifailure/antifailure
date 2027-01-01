package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/stretchr/testify/require"
)

const createInterruptName = "af-db-createinterrupt01"

// createDaemon fakes a daemon that is still creating a container after the
// client has given up on the create request. The container becomes visible
// appearAfter after the create request arrives; a negative appearAfter means it
// never appears.
type createDaemon struct {
	appearAfter     time.Duration
	createdAt       atomic.Int64 // UnixNano of the create request; 0 before it
	arrived         chan struct{}
	release         chan struct{} // closed at cleanup so no create handler outlives the test
	arrivedOnce     sync.Once
	inspects        atomic.Int64
	postCreateDel   atomic.Int64 // DELETE requests received after the create request
	deletesRemoving atomic.Int64 // DELETE requests answered 204 (container removed)
}

func newCreateDaemon(appearAfter time.Duration) *createDaemon {
	return &createDaemon{appearAfter: appearAfter, arrived: make(chan struct{}), release: make(chan struct{})}
}

// appeared reports whether the container is visible to the daemon yet.
func (d *createDaemon) appeared() bool {
	created := d.createdAt.Load()
	if d.appearAfter < 0 || created == 0 {
		return false
	}
	return time.Since(time.Unix(0, created)) >= d.appearAfter
}

func (d *createDaemon) routes(t *testing.T) map[string]http.HandlerFunc {
	t.Helper()
	return map[string]http.HandlerFunc{
		"POST /containers/create*": func(w http.ResponseWriter, r *http.Request) {
			// Hold the create open until the client gives up, as an interrupted
			// request does.
			d.createdAt.Store(time.Now().UnixNano())
			d.arrivedOnce.Do(func() { close(d.arrived) })
			select {
			case <-r.Context().Done():
			case <-d.release:
			}
		},
		"GET /containers/" + createInterruptName + "/json": func(w http.ResponseWriter, r *http.Request) {
			d.inspects.Add(1)
			if !d.appeared() {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"No such container: ` + createInterruptName + `"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":    "abc123",
				"Name":  "/" + createInterruptName,
				"State": map[string]any{"Status": "created"},
			})
		},
		"DELETE /containers/" + createInterruptName: func(w http.ResponseWriter, r *http.Request) {
			if d.createdAt.Load() != 0 {
				d.postCreateDel.Add(1)
			}
			if !d.appeared() {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"No such container: ` + createInterruptName + `"}`))
				return
			}
			d.deletesRemoving.Add(1)
			w.WriteHeader(http.StatusNoContent)
		},
		"GET /images/*": func(w http.ResponseWriter, r *http.Request) {
			// Image inspect for ensureImage: a valid image, so nothing is pulled.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":     "sha256:fake-image-id",
				"Config": map[string]any{},
			})
		},
	}
}

// setCreateSettleVars shortens the package wait settings for one test and
// restores them at the end. Tests that call it must not run in parallel.
func setCreateSettleVars(t *testing.T, poll, limit time.Duration) {
	t.Helper()
	oldPoll, oldLimit := createSettlePoll, createSettleLimit
	createSettlePoll, createSettleLimit = poll, limit
	t.Cleanup(func() {
		createSettlePoll, createSettleLimit = oldPoll, oldLimit
	})
}

func newCreateProvider(t *testing.T, d *createDaemon) *Provider {
	t.Helper()
	fakes.NewFakeDocker(t, d.routes(t), fakes.BehaviorAnswer)
	// Registered after the fake daemon, so it runs before the daemon closes and
	// lets a create handler that is still waiting return.
	t.Cleanup(func() { close(d.release) })
	p, err := New(Options{Version: 17, Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestCreateInterrupted_LateContainerIsRemovedBeforeTheCallerReturns(t *testing.T) {
	setCreateSettleVars(t, 10*time.Millisecond, 3*time.Second)
	d := newCreateDaemon(300 * time.Millisecond)
	p := newCreateProvider(t, d)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := p.startWithRetry(ctx, createInterruptName, "postgres:17-alpine", map[string]string{}, nil, nil, 0, "")
		errCh <- err
	}()

	select {
	case <-d.arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the create request never arrived")
	}
	cancel()

	var err error
	select {
	case err = <-errCh:
	case <-time.After(10 * time.Second):
		t.Fatal("startWithRetry did not return")
	}

	require.Error(t, err)
	require.Contains(t, err.Error(), "db.docker: create the container "+createInterruptName)
	require.ErrorIs(t, err, context.Canceled)
	require.GreaterOrEqual(t, d.deletesRemoving.Load(), int64(1),
		"the late container must be removed before the caller returns")
}

func TestCreateInterrupted_ContainerThatNeverAppearsIsNotDeletedAndReturnsWithinTheLimit(t *testing.T) {
	setCreateSettleVars(t, 10*time.Millisecond, 300*time.Millisecond)
	d := newCreateDaemon(-1)
	p := newCreateProvider(t, d)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := p.startWithRetry(ctx, createInterruptName, "postgres:17-alpine", map[string]string{}, nil, nil, 0, "")
		errCh <- err
	}()

	select {
	case <-d.arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the create request never arrived")
	}
	start := time.Now()
	cancel()

	var err error
	select {
	case err = <-errCh:
	case <-time.After(10 * time.Second):
		t.Fatal("startWithRetry did not return")
	}
	elapsed := time.Since(start)

	require.Error(t, err)
	require.Contains(t, err.Error(), "db.docker: create the container "+createInterruptName)
	require.Less(t, elapsed, 2*time.Second, "the poll must stop at the limit")
	require.Greater(t, d.inspects.Load(), int64(1), "the cleanup must have polled for the container")
	require.Equal(t, int64(0), d.postCreateDel.Load(),
		"no container appeared, so no delete may be sent after the create")
}

func TestCreateInterrupted_AContainerThatAppearsFourSecondsLateIsStillRemoved(t *testing.T) {
	// The limit stays at the real default. Only the poll is shortened, so the
	// test proves the window is wide enough for a container that shows up after
	// the old 3 second limit.
	setCreateSettleVars(t, 10*time.Millisecond, createSettleLimit)
	d := newCreateDaemon(4 * time.Second)
	p := newCreateProvider(t, d)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		_, err := p.startWithRetry(ctx, createInterruptName, "postgres:17-alpine", map[string]string{}, nil, nil, 0, "")
		errCh <- err
	}()

	select {
	case <-d.arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the create request never arrived")
	}
	cancel()

	var err error
	select {
	case err = <-errCh:
	case <-time.After(20 * time.Second):
		t.Fatal("startWithRetry did not return")
	}

	require.Error(t, err)
	require.Contains(t, err.Error(), "db.docker: create the container "+createInterruptName)
	require.ErrorIs(t, err, context.Canceled)
	require.GreaterOrEqual(t, d.deletesRemoving.Load(), int64(1),
		"the container that appeared after the old 3 second window must still be removed before the caller returns")
}

func TestCreateInterrupted_ACreateThatWasNeverSentDoesNotWait(t *testing.T) {
	setCreateSettleVars(t, 10*time.Millisecond, createSettleLimit)
	d := newCreateDaemon(-1)
	p := newCreateProvider(t, d)

	// Cancelled before the call, so the request is never sent and the create
	// cannot finish later. The call must return at once with the canceled error.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	errCh := make(chan error, 1)
	go func() {
		_, err := p.startWithRetry(ctx, createInterruptName, "postgres:17-alpine", map[string]string{}, nil, nil, 0, "")
		errCh <- err
	}()

	var err error
	select {
	case err = <-errCh:
	case <-time.After(10 * time.Second):
		t.Fatal("startWithRetry did not return")
	}
	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, elapsed, 2*time.Second, "a create that was never sent must not wait for a container")
}

func TestCreateInterrupted_OrdinaryCreateFailureDoesNotPollForAContainer(t *testing.T) {
	setCreateSettleVars(t, 10*time.Millisecond, 3*time.Second)
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"POST /containers/create*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"daemon refused the create"}`))
		},
		"GET /images/*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":     "sha256:fake-image-id",
				"Config": map[string]any{},
			})
		},
	}, fakes.BehaviorAnswer)
	p, err := New(Options{Version: 17, Clock: clock.New()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })

	start := time.Now()
	_, err = p.startWithRetry(context.Background(), createInterruptName, "postgres:17-alpine", map[string]string{}, nil, nil, 0, "")
	elapsed := time.Since(start)

	require.Error(t, err)
	require.Contains(t, err.Error(), "db.docker: create the container "+createInterruptName)
	require.Less(t, elapsed, 2*time.Second)
	for _, req := range fd.Requests() {
		require.False(t, strings.HasPrefix(req, "GET /containers/"+createInterruptName),
			"an ordinary failure must not inspect the container: %v", fd.Requests())
	}
}
