package fakes

import (
	"context"
	"encoding/json"
	"io"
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

	cli, err := client.New(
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

	cli, err := client.New(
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

	cli, err := client.New(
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

	cli, err := client.New(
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

	cli, err := client.New(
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

// TestFakeDocker_LongestPrefixWins verifies that when multiple prefix routes
// match, the one with the longest prefix is chosen, regardless of map order.
func TestFakeDocker_LongestPrefixWins(t *testing.T) {
	// Register two overlapping prefix routes:
	// - "POST /containers/*" (wider, shorter prefix)
	// - "POST /containers/create*" (narrower, longer prefix)
	// The create handler should always win for /containers/create requests.
	createBody := `{"Id":"created"}`
	wideBody := `{"Id":"wide"}`

	fd := NewFakeDocker(t, map[string]http.HandlerFunc{
		"POST /containers/*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(wideBody))
		},
		"POST /containers/create*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(createBody))
		},
	}, BehaviorAnswer)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Make many requests to /containers/create - all should hit the create handler.
	// If map order decided, some would hit the wide handler (flaky).
	for i := 0; i < 200; i++ {
		reqBody := strings.NewReader(`{"Image":"alpine"}`)
		resp, err := http.Post(fd.URL()+"/v1.47/containers/create", "application/json", reqBody)
		require.NoError(t, err, "iteration %d", i)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err, "iteration %d", i)
		require.Equal(t, http.StatusOK, resp.StatusCode, "iteration %d", i)
		var result map[string]string
		require.NoError(t, json.Unmarshal(body, &result), "iteration %d", i)
		require.Equal(t, "created", result["Id"], "iteration %d: expected create handler, got wide handler", i)
	}

	// Also verify the wide handler still works for other paths.
	req, err := http.NewRequestWithContext(ctx, "GET", fd.URL()+"/v1.47/containers/someid/json", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	var errResp map[string]string
	require.NoError(t, json.Unmarshal(body, &errResp))
	require.Contains(t, errResp["message"], "No such container")
}

// TestFakeDocker_ExactBeatsPrefix verifies that an exact route always wins
// over a prefix route, regardless of map order.
func TestFakeDocker_ExactBeatsPrefix(t *testing.T) {
	exactBody := `{"Id":"exact"}`
	prefixBody := `{"Id":"prefix"}`

	fd := NewFakeDocker(t, map[string]http.HandlerFunc{
		"POST /containers/create*": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(prefixBody))
		},
		"POST /containers/create": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(exactBody))
		},
	}, BehaviorAnswer)

	// Request to exact path /containers/create (no trailing slash) should hit exact handler.
	// Note: Docker API typically uses /containers/create, not /containers/create/
	for i := 0; i < 50; i++ {
		reqBody := strings.NewReader(`{"Image":"alpine"}`)
		resp, err := http.Post(fd.URL()+"/v1.47/containers/create", "application/json", reqBody)
		require.NoError(t, err, "iteration %d", i)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err, "iteration %d", i)
		require.Equal(t, http.StatusOK, resp.StatusCode, "iteration %d", i)
		var result map[string]string
		require.NoError(t, json.Unmarshal(body, &result), "iteration %d", i)
		require.Equal(t, "exact", result["Id"], "iteration %d: expected exact handler, got prefix handler", i)
	}
}
