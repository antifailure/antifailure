package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// uploadMarker is written through every upload in these tests. If it turns up
// in the decision record, the response, or anything the engine kept, an upload
// was logged or stored, which the discard route exists to prevent.
const uploadMarker = "UNIQUE-UPLOAD-MARKER-7f3a9c"

// markerBody produces size bytes of the marker, cycling through it, without
// ever holding the whole upload in memory. A 20 MiB test would otherwise
// allocate what it is trying to prove is never held.
type markerBody struct {
	left int64
	pos  int64
}

func (m *markerBody) Read(b []byte) (int, error) {
	if m.left <= 0 {
		return 0, io.EOF
	}
	n := len(b)
	if int64(n) > m.left {
		n = int(m.left)
	}
	for i := 0; i < n; i++ {
		b[i] = uploadMarker[m.pos%int64(len(uploadMarker))]
		m.pos++
	}
	m.left -= int64(n)
	return n, nil
}

// uploadProxy is a proxy with one pack, which is all serveMock consults, and a
// decision log that captures what the proxy emits.
func uploadProxy(t *testing.T, pack string) (*proxy, *bytes.Buffer) {
	t.Helper()
	parsed, err := mockpack.Parse([]byte(pack))
	require.NoError(t, err)
	var emitted bytes.Buffer
	return &proxy{mocks: mockpack.New([]mockpack.Pack{parsed}), out: json.NewEncoder(&emitted)}, &emitted
}

const uploadPack = `{
  "name": "uploads", "hosts": ["upload.example.test"],
  "routes": [{
    "method": "POST", "path": "/v1/files", "discard": true, "status": 201,
    "body": {"id": "file_fixed", "ok": true},
    "headers": {"Content-Type": "application/json", "X-Upload-Ref": "{id:up_}"}
  }]
}`

func TestDiscard_AnUploadIsAnsweredAndKeptNowhere(t *testing.T) {
	t.Parallel()
	const size = 3 << 20
	p, emitted := uploadProxy(t, uploadPack)

	req := httptest.NewRequest(http.MethodPost, "https://upload.example.test/v1/files",
		&markerBody{left: size})
	req.Header.Set("Content-Type", "video/mp4")
	rec := &record{Event: "decision", Method: req.Method, Host: "upload.example.test", Path: "/v1/files"}

	var wire bytes.Buffer
	require.True(t, p.serveMock(&wire, req, "upload.example.test", rec))
	p.emit(*rec)

	// The response is the pack's answer, headers and all.
	resp, err := http.ReadResponse(bufio.NewReader(&wire), req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	require.Equal(t, "true", resp.Header.Get("X-Antifailure-Mock"))
	require.True(t, strings.HasPrefix(resp.Header.Get("X-Upload-Ref"), "up_"),
		"the route's own header is written, got %q", resp.Header.Get("X-Upload-Ref"))
	answer, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, int64(len(answer)), resp.ContentLength, "Content-Length is the body's length")
	require.JSONEq(t, `{"id":"file_fixed","ok":true}`, string(answer))

	// The record says how much arrived and what it was, and nothing more.
	require.Equal(t, int64(size), rec.RequestBytes, "every byte is counted, including the first megabyte")
	require.Equal(t, "video/mp4", rec.RequestType)

	var decoded record
	require.NoError(t, json.Unmarshal(emitted.Bytes(), &decoded))
	require.Equal(t, int64(size), decoded.RequestBytes)
	require.Equal(t, "video/mp4", decoded.RequestType)
	require.NotContains(t, emitted.String(), uploadMarker, "the upload's content never reaches the log")
	require.NotContains(t, wire.String(), uploadMarker, "the upload's content is not echoed back")
}

func TestDiscard_ATwentyMegabyteUploadDrainsAndIsCounted(t *testing.T) {
	t.Parallel()
	const size = 20 << 20
	p, emitted := uploadProxy(t, uploadPack)

	req := httptest.NewRequest(http.MethodPost, "https://upload.example.test/v1/files",
		&markerBody{left: size})
	req.Header.Set("Content-Type", "video/mp4")
	rec := &record{Event: "decision", Method: req.Method, Host: "upload.example.test", Path: "/v1/files"}

	var wire bytes.Buffer
	require.True(t, p.serveMock(&wire, req, "upload.example.test", rec))
	p.emit(*rec)

	require.Equal(t, int64(size), rec.RequestBytes, "the whole upload is drained and counted")
	require.Equal(t, "video/mp4", rec.RequestType)
	require.Contains(t, wire.String(), "HTTP/1.1 201 Created", "the route still answers after the drain")
	require.NotContains(t, emitted.String(), uploadMarker)
}

func TestDiscard_AnUploadWithNoBodyIsCountedAsNothing(t *testing.T) {
	t.Parallel()
	p, _ := uploadProxy(t, uploadPack)
	req := httptest.NewRequest(http.MethodPost, "https://upload.example.test/v1/files", http.NoBody)
	rec := &record{}
	var wire bytes.Buffer
	require.True(t, p.serveMock(&wire, req, "upload.example.test", rec))
	require.Zero(t, rec.RequestBytes)
	require.Empty(t, rec.RequestType)
}

func TestDiscard_OnlyTheMatchedRouteDrains(t *testing.T) {
	t.Parallel()
	// A plain route must not count or type a body it did not discard, or every
	// JSON post in the log would claim an upload.
	p, _ := uploadProxy(t, `{"name":"plain","hosts":["plain.example.test"],
	  "routes":[{"method":"POST","path":"/v1/things","body":{"ok":true}}]}`)
	req := httptest.NewRequest(http.MethodPost, "https://plain.example.test/v1/things",
		strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := &record{}
	var wire bytes.Buffer
	require.True(t, p.serveMock(&wire, req, "plain.example.test", rec))
	require.Zero(t, rec.RequestBytes)
	require.Empty(t, rec.RequestType)
}

func TestMediaTypeOf_KeepsTheTypeAndNothingAroundIt(t *testing.T) {
	t.Parallel()
	require.Equal(t, "video/mp4", mediaTypeOf("video/mp4; codecs=avc1"),
		"parameters carry a boundary or a charset the record does not need")
	require.Equal(t, "video/mp4", mediaTypeOf("video/mp4\x00\x07\r\n"),
		"control characters are removed rather than written into a log line")
	require.Len(t, mediaTypeOf(strings.Repeat("a", 300)), 100)
	require.Equal(t, "", mediaTypeOf(""))
}
