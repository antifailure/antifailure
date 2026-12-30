package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

const settleRef = "af-db-settletest01"

// settleDaemon fakes the two Docker API calls remove makes. deleteStatus and
// deleteBody answer DELETE /containers/{id}. inspectGone is the number of
// inspect calls that still find the container; later calls get 404.
type settleDaemon struct {
	deleteStatus int
	deleteBody   string
	inspectGone  int64 // inspect calls answered 200; -1 means never gone
	id           string
	broken       bool // every inspect call fails
	inspects     atomic.Int64
	deletes      atomic.Int64
}

func (d *settleDaemon) handler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/containers/"+settleRef):
		d.deletes.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(d.deleteStatus)
		_, _ = w.Write([]byte(d.deleteBody))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/containers/"+settleRef+"/json"):
		n := d.inspects.Add(1)
		if d.broken {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if d.inspectGone < 0 || n <= d.inspectGone {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":    cmp.Or(d.id, "abc123"),
				"Name":  "/" + settleRef,
				"State": map[string]any{"Status": "running", "Running": true},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No such container: ` + settleRef + `"}`))
	default:
		http.NotFound(w, r)
	}
}

// settleProvider starts a fake daemon with the given behavior and returns a
// Provider wired to it. The daemon and client are closed at test end.
func settleProvider(t *testing.T, d *settleDaemon) *Provider {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(d.handler))
	t.Cleanup(srv.Close)
	cli, err := client.New(client.WithHost(srv.URL), client.WithAPIVersion("1.47"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	return &Provider{cli: cli}
}

// setSettleVars shortens the package wait settings for one test and restores
// them when the test ends. Tests that call it must not run in parallel.
func setSettleVars(t *testing.T, poll, limit time.Duration) {
	t.Helper()
	oldPoll, oldLimit := removeSettlePoll, removeSettleLimit
	removeSettlePoll, removeSettleLimit = poll, limit
	t.Cleanup(func() {
		removeSettlePoll, removeSettleLimit = oldPoll, oldLimit
	})
}

const inProgressBody = `{"message":"removal of container ` + settleRef + ` is already in progress"}`

func TestRemoveSettle_InProgressReturnsOnlyOnceTheContainerIsGone(t *testing.T) {
	setSettleVars(t, 5*time.Millisecond, 10*time.Second)
	d := &settleDaemon{
		deleteStatus: http.StatusConflict,
		deleteBody:   inProgressBody,
		inspectGone:  3,
	}
	p := settleProvider(t, d)

	err := p.remove(context.Background(), settleRef)

	require.NoError(t, err)
	require.Equal(t, int64(1), d.deletes.Load())
	// Three inspects found the container, the fourth found it gone.
	require.GreaterOrEqual(t, d.inspects.Load(), int64(4),
		"remove must poll until inspect reports the container gone")
}

func TestRemoveSettle_InProgressNeverFinishingFailsWithStillThere(t *testing.T) {
	setSettleVars(t, 10*time.Millisecond, 300*time.Millisecond)
	d := &settleDaemon{
		deleteStatus: http.StatusConflict,
		deleteBody:   inProgressBody,
		inspectGone:  -1,
	}
	p := settleProvider(t, d)

	start := time.Now()
	err := p.remove(context.Background(), settleRef)
	elapsed := time.Since(start)

	require.Error(t, err)
	require.Contains(t, err.Error(), "still there")
	require.ErrorIs(t, err, errRemoveStillThere)
	require.GreaterOrEqual(t, elapsed, 300*time.Millisecond)
	require.Less(t, elapsed, 5*time.Second)
}

func TestRemoveSettle_NotFoundOnDeleteReturnsNil(t *testing.T) {
	setSettleVars(t, 5*time.Millisecond, 10*time.Second)
	d := &settleDaemon{
		deleteStatus: http.StatusNotFound,
		deleteBody:   `{"message":"No such container: ` + settleRef + `"}`,
		inspectGone:  0,
	}
	p := settleProvider(t, d)

	require.NoError(t, p.remove(context.Background(), settleRef))
	require.Equal(t, int64(0), d.inspects.Load(),
		"a 404 from delete is already gone, so no inspect is needed")
}

func TestRemoveSettle_ContextCancelledWhileWaitingReturnsQuickly(t *testing.T) {
	setSettleVars(t, 10*time.Millisecond, 10*time.Second)
	d := &settleDaemon{
		deleteStatus: http.StatusConflict,
		deleteBody:   inProgressBody,
		inspectGone:  -1,
	}
	p := settleProvider(t, d)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	start := time.Now()
	err := p.remove(ctx, settleRef)
	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, elapsed, 2*time.Second, "a cancelled context must end the wait at once")
}
