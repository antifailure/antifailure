package fakes

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

func TestFakeDocker_Answer(t *testing.T) {
	// BehaviorAnswer: unmatched routes return 404 with Docker error shape.
	fd := NewFakeDocker(t, nil, BehaviorAnswer)

	cli, err := client.NewClientWithOpts(
		client.WithHost(fd.URL()),
		client.WithAPIVersion("1.47"),
	)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	// Any unmatched route should return a Docker error, not hang.
	_, err = cli.ContainerInspect(ctx, "nonexistent", client.ContainerInspectOptions{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "No such container")

	// Verify the request was recorded.
	reqs := fd.Requests()
	require.Len(t, reqs, 1)
	require.Equal(t, "GET /containers/nonexistent/json", reqs[0])
}

func TestFakeDocker_Hang(t *testing.T) {
	// BehaviorHang: unmatched routes block until context cancellation.
	fd := NewFakeDocker(t, nil, BehaviorHang)

	cli, err := client.NewClientWithOpts(
		client.WithHost(fd.URL()),
		client.WithAPIVersion("1.47"),
	)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err = cli.ContainerInspect(ctx, "nonexistent", client.ContainerInspectOptions{})
	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	// Should return within the context timeout, not hang forever.
	require.Less(t, elapsed, 2*time.Second)

	reqs := fd.Requests()
	require.Len(t, reqs, 1)
}

func TestFakeDocker_Drop(t *testing.T) {
	// BehaviorDrop: unmatched routes close the connection immediately.
	fd := NewFakeDocker(t, nil, BehaviorDrop)

	cli, err := client.NewClientWithOpts(
		client.WithHost(fd.URL()),
		client.WithAPIVersion("1.47"),
	)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	_, err = cli.ContainerInspect(ctx, "nonexistent", client.ContainerInspectOptions{})
	require.Error(t, err)
	// Should get a connection error quickly, not hang. EOF is also acceptable
	// as the hijacked connection is closed immediately.
	require.True(t, strings.Contains(err.Error(), "connection") || strings.Contains(err.Error(), "EOF"))

	reqs := fd.Requests()
	require.Len(t, reqs, 1)
}

func TestFakeDocker_CustomRoute(t *testing.T) {
	// Custom route overrides fallback.
	called := false
	fd := NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/test/json": func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.Header().Set("Content-Type", "application/json")
			// Use the same simple structure as the existing test in final_reporting_test.go
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":     "test",
				"State":  map[string]any{"Running": true},
				"Config": map[string]any{"Labels": map[string]string{"dev.antifailure.managed": "true"}},
			})
		},
	}, BehaviorHang) // fallback would hang, but our route matches

	cli, err := client.NewClientWithOpts(
		client.WithHost(fd.URL()),
		client.WithAPIVersion("1.47"),
	)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	insp, err := cli.ContainerInspect(ctx, "test", client.ContainerInspectOptions{})
	require.NoError(t, err)
	require.True(t, called)
	require.Equal(t, "test", insp.Container.ID)
}

func TestFakeDocker_PrefixRoute(t *testing.T) {
	// Prefix route (ending with *) matches multiple paths.
	fd := NewFakeDocker(t, map[string]http.HandlerFunc{
		"POST /build*": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"stream":"building..."}`))
		},
	}, BehaviorAnswer)

	cli, err := client.NewClientWithOpts(
		client.WithHost(fd.URL()),
		client.WithAPIVersion("1.47"),
	)
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	// This should match the prefix route.
	_, err = cli.ImageBuild(ctx, nil, client.ImageBuildOptions{})
	// ImageBuild may return an error because our response is minimal, but the
	// request should have been routed to our handler, not the fallback.
	_ = err

	reqs := fd.Requests()
	require.Len(t, reqs, 1)
	require.True(t, strings.HasPrefix(reqs[0], "POST /build"))
}
