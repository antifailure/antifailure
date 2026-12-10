package dockerutil

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

func TestRemoveContainer_AgainstADaemonThatNeverAnswersReturnsWithinTheInterruptWait(t *testing.T) {
	// Fake daemon that hangs on all requests.
	fd := fakes.NewFakeDocker(t, nil, fakes.BehaviorHang)

	cli, err := client.NewClientWithOpts(
		client.WithHost(fd.URL()),
		client.WithAPIVersion("1.47"),
	)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	// Parent context is already cancelled (simulating Control C).
	parent := context.Background()
	parent, cancel := context.WithCancel(parent)
	cancel()

	// RemoveContainer with CleanupContext should return within InterruptWait.
	start := time.Now()
	cleanupCtx, cancel := CleanupContext(parent)
	err = RemoveContainer(cleanupCtx, cli, "nonexistent")
	cancel()
	elapsed := time.Since(start)

	// Should return an error (context deadline exceeded or similar) within ~3 seconds.
	require.Error(t, err)
	require.Less(t, elapsed, 3*time.Second, "RemoveContainer must not hang on a dead daemon")
}

func TestAlive_ReportsADaemonThatDoesNotAnswer(t *testing.T) {
	// Fake daemon that hangs on ping.
	fd := fakes.NewFakeDocker(t, nil, fakes.BehaviorHang)

	cli, err := client.NewClientWithOpts(
		client.WithHost(fd.URL()),
		client.WithAPIVersion("1.47"),
	)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	// Use a generous parent context (30s) and a short bound (300ms).
	// Alive should return an error in under 2 seconds.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	start := time.Now()
	err = Alive(ctx, cli, 300*time.Millisecond)
	elapsed := time.Since(start)

	require.Error(t, err)
	require.Less(t, elapsed, 2*time.Second, "Alive must return error in under 2 seconds with 300ms bound")
}

func TestAlive_ReportsADaemonThatAnswers(t *testing.T) {
	// Fake daemon that answers ping with 200 OK.
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /_ping": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("OK"))
		},
	}, fakes.BehaviorAnswer)

	cli, err := client.NewClientWithOpts(
		client.WithHost(fd.URL()),
		client.WithAPIVersion("1.47"),
	)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	// Alive should return nil when the daemon answers.
	err = Alive(ctx, cli, 500*time.Millisecond)
	require.NoError(t, err)
}
