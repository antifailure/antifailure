package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// syncBuffer is the decision log in these tests. The proxy writes it from the
// request's goroutine and the test reads it from its own, so it takes a lock.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

// newRecordingSidecar builds a proxy the way main does, with a decision log a
// test can read as raw lines. The raw lines are the point: the security test
// asserts on exactly what was written, not on a decoded view of it.
func newRecordingSidecar(t *testing.T, egress *schema.Egress) (*sidecar, *syncBuffer) {
	t.Helper()
	eng, err := policy.New(egress)
	require.NoError(t, err)
	out := &syncBuffer{}
	p := &proxy{
		engine: eng, envID: "record", out: json.NewEncoder(out),
		limits:       newLimiter(),
		credentials:  map[string]string{},
		destinations: newDestinations(eng.Rules(), "", eng.AllowsIPv6()),
		transport:    &http.Transport{MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Second},
		transportH2:  newForwardTransport(h2ALPN()),
		transportH2C: newForwardTransport(h2cPriorKnowledge()),
	}
	p.transport.DialContext = p.dialGuarded
	p.transportH2.DialContext = p.dialGuarded
	p.transportH2C.DialContext = p.dialGuarded
	t.Cleanup(func() {
		p.transport.CloseIdleConnections()
		p.transportH2.CloseIdleConnections()
		p.transportH2C.CloseIdleConnections()
	})
	return &sidecar{proxy: p}, out
}

// recordingLines returns the recording events in a decision log, decoded. A
// line that is not a recording is skipped, so the count is of recordings only.
func recordingLines(t *testing.T, raw []byte) []recording {
	t.Helper()
	var out []recording
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var ev recording
		require.NoError(t, json.Unmarshal(line, &ev))
		if ev.Event == "recording" {
			out = append(out, ev)
		}
	}
	return out
}

// fetch sends a request through the sidecar and returns the response with its
// body read and closed, so a test does not hold a connection it never ends.
func fetch(t *testing.T, s *sidecar, req *http.Request) (int, http.Header, string) {
	t.Helper()
	resp := through(t, s, req)
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, resp.Header, body(t, resp)
}

// waitForRecordings polls the log until it holds want recordings, because the
// event is written when the body ends and the test must not race it.
func waitForRecordings(t *testing.T, out *syncBuffer, want int) []recording {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := recordingLines(t, out.Bytes())
		if len(got) >= want || time.Now().After(deadline) {
			require.Len(t, got, want, "the recordings the test waited for never arrived")
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// recordingOrigin answers every request with the given body and headers.
func recordingOrigin(t *testing.T, contentType string, body []byte, extra map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", contentType)
		for k, v := range extra {
			w.Header().Set(k, v)
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func allowRecording(host string, record bool) *schema.Egress {
	return &schema.Egress{
		Default: schema.ModeBlock,
		Rules: []schema.EgressRule{{
			Host: host, Mode: schema.ModeAllow, Record: record,
		}},
	}
}

const recordedJSON = `{"id":"rec_1","items":[{"name":"first"}],"note":"plain text"}`

func TestRecord_KeepsTheResponseTheApplicationReceivedUnchanged(t *testing.T) {
	t.Parallel()
	srv := recordingOrigin(t, "application/json", []byte(recordedJSON), nil)
	s, out := newRecordingSidecar(t, allowRecording(hostOf(t, srv.URL), true))

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/v1/records/1", nil)
	require.NoError(t, err)
	status, _, payload := fetch(t, s, req)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, recordedJSON, payload, "the application must receive the origin's bytes exactly")

	got := waitForRecordings(t, out, 1)
	require.Equal(t, "GET", got[0].Method)
	require.Equal(t, "/v1/records/1", got[0].Path)
	require.Equal(t, http.StatusOK, got[0].Status)
	require.Equal(t, "application/json", got[0].ContentType)
	require.False(t, got[0].Truncated)
	require.JSONEq(t, recordedJSON, got[0].Body, "the kept body is the response, sanitized")
}

func TestRecord_AGzipResponseStaysCompressedForTheApplicationAndIsDecodedForTheCopy(t *testing.T) {
	t.Parallel()
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	_, err := zw.Write([]byte(recordedJSON))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	srv := recordingOrigin(t, "application/json", zipped.Bytes(),
		map[string]string{"Content-Encoding": "gzip"})
	s, out := newRecordingSidecar(t, allowRecording(hostOf(t, srv.URL), true))

	// The application asked for gzip itself, so the transport leaves the body
	// compressed, and the proxy must not decode it for the application.
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/v1/records/2", nil)
	require.NoError(t, err)
	req.Header.Set("Accept-Encoding", "gzip")
	_, header, payload := fetch(t, s, req)
	require.Equal(t, "gzip", header.Get("Content-Encoding"))
	require.Equal(t, zipped.String(), payload, "the application must receive the compressed bytes unchanged")

	got := waitForRecordings(t, out, 1)
	require.JSONEq(t, recordedJSON, got[0].Body, "the copy is the decoded body")
}

func TestRecord_NothingIsRecordedWithoutTheRuleAskingForIt(t *testing.T) {
	t.Parallel()
	srv := recordingOrigin(t, "application/json", []byte(recordedJSON), nil)
	s, out := newRecordingSidecar(t, allowRecording(hostOf(t, srv.URL), false))

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/v1/records/3", nil)
	require.NoError(t, err)
	status, _, _ := fetch(t, s, req)
	require.Equal(t, http.StatusOK, status)

	require.Empty(t, recordingLines(t, out.Bytes()),
		"a rule that does not ask for recording must leave no copy in the log")
}

func TestRecord_OneRecordingPerMethodPathAndStatusIgnoresTheQuery(t *testing.T) {
	t.Parallel()
	srv := recordingOrigin(t, "application/json", []byte(recordedJSON), nil)
	s, out := newRecordingSidecar(t, allowRecording(hostOf(t, srv.URL), true))

	for _, path := range []string{"/v1/records?page=1", "/v1/records?page=2", "/v1/records/9?x=1"} {
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		require.NoError(t, err)
		fetch(t, s, req)
	}

	got := waitForRecordings(t, out, 2)
	require.Equal(t, "/v1/records", got[0].Path, "the query string is never part of the path")
	require.Equal(t, "/v1/records/9", got[1].Path)
}

func TestRecord_ABodyTypeAFixtureCannotHoldIsLeftOutAndSaysSo(t *testing.T) {
	t.Parallel()
	srv := recordingOrigin(t, "image/png", []byte("\x89PNG\r\n"), nil)
	s, out := newRecordingSidecar(t, allowRecording(hostOf(t, srv.URL), true))

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/v1/files/logo", nil)
	require.NoError(t, err)
	fetch(t, s, req)

	got := waitForRecordings(t, out, 1)
	require.Empty(t, got[0].Body)
	require.True(t, got[0].BodyOmitted, "an omitted body is said to be omitted, not left looking empty")
	require.Equal(t, "image/png", got[0].ContentType)
}

func TestRecord_ABodyOverTheLimitIsCutAndMarkedTruncated(t *testing.T) {
	t.Parallel()
	// The filler is not hex: a long hex run is a secret shape now, and the body
	// under test is about size, not content.
	big := strings.Repeat("x", recordBodyLimit+1000)
	srv := recordingOrigin(t, "text/plain", []byte(big), nil)
	s, out := newRecordingSidecar(t, allowRecording(hostOf(t, srv.URL), true))

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/v1/export", nil)
	require.NoError(t, err)
	_, _, payload := fetch(t, s, req)
	require.Equal(t, big, payload, "the application still receives the whole body")

	got := waitForRecordings(t, out, 1)
	require.True(t, got[0].Truncated)
	require.Len(t, got[0].Body, recordBodyLimit)
}

func TestRecord_ABodyExactlyAtTheLimitIsNotMarkedTruncated(t *testing.T) {
	t.Parallel()
	exact := strings.Repeat("y", recordBodyLimit)
	srv := recordingOrigin(t, "text/plain", []byte(exact), nil)
	s, out := newRecordingSidecar(t, allowRecording(hostOf(t, srv.URL), true))

	req, err := http.NewRequest(http.MethodGet, srv.URL+"/v1/export", nil)
	require.NoError(t, err)
	fetch(t, s, req)

	got := waitForRecordings(t, out, 1)
	require.False(t, got[0].Truncated, "a body that fits is not a truncated one")
	require.Len(t, got[0].Body, recordBodyLimit)
}

func TestRecord_TheSidecarKeepsOnePerShapeAndAtMostTwoHundredPerHost(t *testing.T) {
	t.Parallel()
	var rs recordState
	k := recordKey{host: "api.example.test", method: "GET", path: "/v1/x", status: 200}
	require.True(t, rs.claim(k))
	require.False(t, rs.claim(k), "the same shape is recorded once")

	for i := 0; i < recordsPerHost-1; i++ {
		other := recordKey{host: "api.example.test", method: "GET", path: "/v1/p" + strings.Repeat("x", i+1), status: 200}
		require.True(t, rs.claim(other))
	}
	require.False(t, rs.claim(recordKey{host: "api.example.test", method: "GET", path: "/v1/over", status: 200}),
		"the host is at its limit")
	require.True(t, rs.claim(recordKey{host: "other.example.test", method: "GET", path: "/v1/x", status: 200}),
		"the limit is per host")
}
