package supabase

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// backoffSleeps is the sequence of waits the poll loops take with the default
// one second interval: they start at 100ms and double, and stop at the interval.
var backoffSleeps = []time.Duration{
	100 * time.Millisecond,
	200 * time.Millisecond,
	400 * time.Millisecond,
	800 * time.Millisecond,
	time.Second,
	time.Second,
}

// recordingSleep returns a sleep that records each wait and returns at once.
func recordingSleep(mu *sync.Mutex, waits *[]time.Duration) func(context.Context, time.Duration) error {
	return func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		defer mu.Unlock()
		*waits = append(*waits, d)
		return ctx.Err()
	}
}

func TestPollBackoffStartsSmallDoublesAndStopsAtTheInterval(t *testing.T) {
	c := &Client{PollInterval: time.Second}
	var got []time.Duration
	for attempt := 0; attempt < 8; attempt++ {
		got = append(got, c.pollBackoff(attempt))
	}
	require.Equal(t, append(append([]time.Duration{}, backoffSleeps...),
		time.Second, time.Second), got)

	// A poll interval shorter than the first wait is never exceeded.
	short := &Client{PollInterval: 10 * time.Millisecond}
	for attempt := 0; attempt < 8; attempt++ {
		require.Equal(t, 10*time.Millisecond, short.pollBackoff(attempt))
	}
}

// TestWaitReadyPollsWithBackoff answers "provisioning" six times and then
// "healthy". The six waits between the polls must follow the backoff, not the
// flat poll interval, and the sixth must stop at the interval.
func TestWaitReadyPollsWithBackoff(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		status := "PROVISIONING"
		if n > len(backoffSleeps) {
			status = "ACTIVE_HEALTHY"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ref": "br", "status": status})
	}))
	defer srv.Close()

	var waits []time.Duration
	c := &Client{
		BaseURL:      srv.URL,
		Key:          secrets.New("sbp_test"),
		ProjectRef:   "proj",
		PollInterval: time.Second,
		Sleep:        recordingSleep(&mu, &waits),
	}
	detail, err := c.WaitReady(context.Background(), "br")
	require.NoError(t, err)
	require.Equal(t, "ACTIVE_HEALTHY", detail.Status)
	// Each non-ready answer is followed by one wait, so six waits precede the
	// healthy answer. The exact count is the thing that changed: the old loop
	// waited the full interval every time.
	require.Equal(t, backoffSleeps, waits)
}

// TestWaitNamedPollsWithBackoff lists the project's branches three times
// without the awaited one, then with it. Three waits, growing from 100ms.
func TestWaitNamedPollsWithBackoff(t *testing.T) {
	api := &migrationsAPI{replies: [][]Branch{
		{},
		{},
		{},
		{{ID: "gold", Name: PrefixGolden + "x", Persistent: true}},
	}}
	srv := api.serve()
	defer srv.Close()

	var (
		mu    sync.Mutex
		waits []time.Duration
	)
	c := &Client{
		BaseURL:      srv.URL,
		Key:          secrets.New("sbp_test"),
		ProjectRef:   "proj",
		PollInterval: time.Second,
		Sleep:        recordingSleep(&mu, &waits),
	}
	require.NoError(t, c.WaitNamed(context.Background(), PrefixGolden+"x"))
	require.Equal(t, backoffSleeps[:3], waits)
}
