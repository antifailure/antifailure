package build

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

// TestBuild_ReturnsPromptlyWhenTheContextIsCancelledDuringTheStream tests that
// when Build is cancelled during the stream, it returns promptly even if the
// daemon holds the connection open without sending data.
//
// Without the fix, the build would hang because the HTTP stream is not closed
// and the context cancellation doesn't propagate to the underlying connection.
func TestBuild_ReturnsPromptlyWhenTheContextIsCancelledDuringTheStream(t *testing.T) {
	// Fake daemon: POST /build answers 200 and then writes nothing (hangs),
	// GET /images/.../json answers 404 (cache miss).
	fd := fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"POST /build*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			// Write nothing and hold the connection until context ends.
			<-r.Context().Done()
		},
		"GET /images/*/json": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "No such image"})
		},
	}, fakes.BehaviorHang)

	cli, err := client.NewClientWithOpts(
		client.WithHost(fd.URL()),
		client.WithAPIVersion("1.47"),
	)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	// Build a DockerBuilder with the fake client.
	// NewDockerBuilder uses dockerutil.Client() which reads DOCKER_HOST, so
	// it will use our fake daemon.
	b, err := NewDockerBuilder(DockerOptions{Clock: clock.New()})
	require.NoError(t, err)
	defer func() { _ = b.Close() }()

	// Create a minimal build context.
	c, err := NewContext(ContextOptions{Root: t.TempDir(), Service: "web"})
	require.NoError(t, err)

	req := Request{
		Service:    "web",
		Context:    c,
		EnvID:      "env-build-test",
		Dockerfile: "FROM alpine:3.20\nRUN echo hello\n",
	}

	// Cancel the context after 200ms.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	res, err := b.Build(ctx, req)
	elapsed := time.Since(start)

	// Should return an error within 2 seconds (not hang for 30+ seconds).
	require.Error(t, err)
	require.Less(t, elapsed, 2*time.Second, "Build must return promptly when cancelled during stream")
	// The error should be context.Canceled or context.DeadlineExceeded (or wrapped).
	require.True(t, errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded), "error should be context.Canceled or context.DeadlineExceeded: %v", err)
	_ = res
}

// TestAttemptBuildx_DoesNotWaitForAGrandchildThatHoldsThePipe tests that
// attemptBuildx returns promptly when the context is cancelled, even if a
// grandchild process holds the stdout/stderr pipes open.
//
// Without WaitDelay, cmd.Wait() waits for all pipe holders to close, which
// can be forever if a credential helper or buildx child holds them.
func TestAttemptBuildx_DoesNotWaitForAGrandchildThatHoldsThePipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses shell script, not portable to Windows")
	}

	// We need a fake daemon that answers GET /_ping and /info quickly because
	// wantsBuildKit pings the daemon. The attemptBuildx itself will call the
	// docker CLI script we provide, not the fake daemon directly for the build.
	// But buildxAvailable (called before attemptBuildx) will check the daemon.
	fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /_ping": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("OK"))
		},
		"GET /info": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"ID": "fake-daemon-id",
			})
		},
	}, fakes.BehaviorAnswer) // other paths answer with 404

	// Create a DockerBuilder with the fake daemon.
	b, err := NewDockerBuilder(DockerOptions{Clock: clock.New()})
	require.NoError(t, err)
	defer func() { _ = b.Close() }()

	// Write a shell script named docker in t.TempDir() that does:
	// `sleep 20 &` (inherits stdout and stderr) then `sleep 20`
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "docker")
	script := `#!/bin/sh
# Start a background sleep that inherits stdout/stderr
sleep 20 &
# Then sleep in foreground - this is the "grandchild" that holds the pipes
sleep 20
`
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o755))

	// Create a minimal build context.
	c, err := NewContext(ContextOptions{Root: t.TempDir(), Service: "web"})
	require.NoError(t, err)

	req := Request{
		Service:    "web",
		Context:    c,
		EnvID:      "env-buildx-test",
		Dockerfile: "FROM alpine:3.20\nRUN echo hello\n",
	}

	opts := client.ImageBuildOptions{
		Dockerfile: "Dockerfile",
		Labels:     map[string]string{},
	}

	// Call attemptBuildx with a context cancelled after 200ms.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	ref := ImageRef(req)
	start := time.Now()
	log, buildErr, err := b.attemptBuildx(ctx, scriptPath, req, opts, nil, ref)
	elapsed := time.Since(start)

	// Must return in under 3 seconds.
	require.Less(t, elapsed, 3*time.Second, "attemptBuildx must return promptly when context is cancelled")
	require.Error(t, err)
	// The error should be context.Canceled or context.DeadlineExceeded.
	require.True(t, errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded), "error should be context.Canceled or context.DeadlineExceeded: %v", err)
	_ = log
	_ = buildErr
}
