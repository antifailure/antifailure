package env

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A run that is out of time still says what happened in it. One that was
// stopped, and a reading that failed for a reason of its own, are not repeated.
func TestEvidenceIsReadOnceMoreOnlyWhenTheRunsTimeWasUp(t *testing.T) {
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	stopped, stop := context.WithCancel(context.Background())
	stop()
	check := func(ctx context.Context, name string, want int, ok bool) {
		reads := 0
		got, err := evenLate(ctx, func(ctx context.Context) (string, error) {
			reads++
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			_, bounded := ctx.Deadline()
			require.True(t, bounded, "the second reading has a limit of its own")
			return "log", nil
		})
		require.Equal(t, want, reads, name)
		require.Equal(t, ok, err == nil, name)
		require.Equal(t, ok, got == "log", name)
	}
	check(expired, "out of time", 2, true)
	check(stopped, "stopped", 1, false)
	reads, broken := 0, errors.New("the log is gone")
	_, err := evenLate(context.Background(), func(context.Context) (string, error) { reads++; return "", broken })
	require.ErrorIs(t, err, broken)
	require.Equal(t, 1, reads)
}

// The network log and the captured mail are asked for although the run's time is up.
func TestTheNetworkLogIsReadAfterTheRunsTimeIsUp(t *testing.T) {
	var asked atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", "1.47")
		if strings.Contains(r.URL.Path, "/containers/") {
			asked.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer daemon.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(daemon.URL, "http://"))
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err := pullRequest(t).orchestrator().Decisions(ctx, -1)
	require.ErrorContains(t, err, "egress sidecar is absent")
	require.Positive(t, asked.Load())

	asked.Store(0)
	_, err = pullRequest(t).orchestrator().Messages(ctx, -1)
	require.NoError(t, err)
	require.Positive(t, asked.Load())

	o := pullRequest(t).orchestrator()
	asked.Store(0) // after New, which asks Docker for the name of the copy
	_, err = o.Messages(ctx, 200)
	require.ErrorIs(t, err, context.DeadlineExceeded, "a wait for a mail ends when its time is up")
	require.Zero(t, asked.Load())
}

// An inspection whose network log is missing says so in its report.
func TestAnInspectionSaysThatTheNetworkLogWasNotRead(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	require.True(t, inspected(t, pullRequest(t).orchestrator()).RefusedUnread)
}
