package fakes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
)

// DockerBehavior controls how unmatched requests are handled.
type DockerBehavior int

const (
	// BehaviorAnswer responds with a 404 in Docker error shape.
	BehaviorAnswer DockerBehavior = iota
	// BehaviorHang blocks until the request context ends or the test cleanup.
	BehaviorHang
	// BehaviorDrop hijacks the connection and closes it immediately.
	BehaviorDrop
)

// FakeDocker is a test double for the Docker daemon.
//
// Route matching is deterministic:
//  1. Exact match (no trailing *) wins.
//  2. Among prefix routes (patterns ending with *), the LONGEST prefix wins.
//  3. Ties are broken by comparing the full pattern string (lexicographically).
//
// This avoids depending on map iteration order.
type FakeDocker struct {
	server         *httptest.Server
	mu             sync.Mutex
	requests       []string
	fallback       DockerBehavior
	routes         map[string]http.HandlerFunc
	prefixPatterns []string // sorted: longest prefix first, then pattern string
	hungHandlers   map[*http.Request]context.CancelFunc
}

// NewFakeDocker creates a fake Docker daemon.
//
// routes maps "METHOD /path-suffix-or-glob" to handlers. The path is matched
// after stripping a leading /v1.47. A trailing * on the pattern matches any
// suffix. A request matching no route uses the fallback behavior.
//
// Prefix routes are sorted by descending prefix length, then by pattern string,
// so matching is deterministic regardless of map iteration order.
func NewFakeDocker(t testing.TB, routes map[string]http.HandlerFunc, fallback DockerBehavior) *FakeDocker {
	t.Helper()

	mux := http.NewServeMux()

	// Extract and sort prefix patterns: longest prefix first, then pattern string.
	var prefixPatterns []string
	for pattern := range routes {
		if strings.HasSuffix(pattern, "*") {
			prefixPatterns = append(prefixPatterns, pattern)
		}
	}
	sort.Slice(prefixPatterns, func(i, j int) bool {
		pi := strings.TrimSuffix(prefixPatterns[i], "*")
		pj := strings.TrimSuffix(prefixPatterns[j], "*")
		if len(pi) != len(pj) {
			return len(pi) > len(pj) // longer prefix first
		}
		return prefixPatterns[i] < prefixPatterns[j] // tie-break by pattern
	})

	fd := &FakeDocker{
		server:         httptest.NewServer(mux),
		fallback:       fallback,
		routes:         routes,
		prefixPatterns: prefixPatterns,
		hungHandlers:   make(map[*http.Request]context.CancelFunc),
	}

	// Install a catch-all handler that applies routing rules.
	mux.HandleFunc("/", fd.handleRequest)

	// Point the Docker client at this fake daemon.
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(fd.server.URL, "http://"))
	t.Setenv("DOCKER_API_VERSION", "1.47")
	t.Setenv("DOCKER_TLS_VERIFY", "")

	t.Cleanup(func() {
		fd.closeHungHandlers()
		fd.server.Close()
	})

	return fd
}

// Requests returns all requests received, in order, as "METHOD path".
func (fd *FakeDocker) Requests() []string {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	out := make([]string, len(fd.requests))
	copy(out, fd.requests)
	return out
}

// handleRequest routes the request to a registered handler or the fallback.
func (fd *FakeDocker) handleRequest(w http.ResponseWriter, r *http.Request) {
	// Strip the API version prefix if present.
	path := strings.TrimPrefix(r.URL.Path, "/v1.47")
	key := r.Method + " " + path

	// Record the request (without the version prefix).
	fd.mu.Lock()
	fd.requests = append(fd.requests, key)
	fd.mu.Unlock()

	// Try exact match first.
	if handler, ok := fd.routes[key]; ok {
		handler(w, r)
		return
	}

	// Try prefix matches in deterministic order: longest prefix first.
	for _, pattern := range fd.prefixPatterns {
		prefix := strings.TrimSuffix(pattern, "*")
		if strings.HasPrefix(key, prefix) {
			fd.routes[pattern](w, r)
			return
		}
	}

	// No route matched: use fallback.
	switch fd.fallback {
	case BehaviorAnswer:
		fd.writeDockerError(w, http.StatusNotFound, "No such container")
	case BehaviorHang:
		fd.hangHandler(w, r)
	case BehaviorDrop:
		fd.dropConnection(w, r)
	}
}

// hangHandler blocks until the request context is done.
func (fd *FakeDocker) hangHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Register this handler so cleanup can unblock it.
	done := make(chan struct{})
	fd.mu.Lock()
	fd.hungHandlers[r] = func() { close(done) }
	fd.mu.Unlock()

	select {
	case <-ctx.Done():
	case <-done:
	}
}

// closeHungHandlers unblocks all hanging handlers.
func (fd *FakeDocker) closeHungHandlers() {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	for _, cancel := range fd.hungHandlers {
		cancel()
	}
	fd.hungHandlers = make(map[*http.Request]context.CancelFunc)
}

// dropConnection hijacks and closes the connection immediately.
func (fd *FakeDocker) dropConnection(w http.ResponseWriter, r *http.Request) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "cannot hijack", http.StatusInternalServerError)
		return
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		return
	}
	_ = conn.Close()
}

// writeDockerError writes an error in the Docker API error shape.
func (fd *FakeDocker) writeDockerError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
}

// URL returns the fake daemon's URL.
func (fd *FakeDocker) URL() string {
	return fd.server.URL
}
