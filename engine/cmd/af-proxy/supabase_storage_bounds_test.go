package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSupabaseStorage_MimeTypeBoundsAreEnforcedOnCreateAndUpdate tests that
// createBucket and updateBucket enforce the allowed_mime_types bounds.
func TestSupabaseStorage_MimeTypeBoundsAreEnforcedOnCreateAndUpdate(t *testing.T) {
	t.Parallel()
	s := sbStore(t)

	// 100 entries of 256 bytes each is accepted.
	maxEntry := strings.Repeat("a", 256)
	body, _ := json.Marshal(map[string]any{
		"id": "max-ok", "name": "max-ok", "public": true,
		"allowed_mime_types": makeList(100, maxEntry),
	})
	resp := sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
	var created map[string]string
	sbJSONBody(t, resp, &created)
	require.Equal(t, "max-ok", created["name"])

	// 101 entries is refused with 400.
	body, _ = json.Marshal(map[string]any{
		"id": "too-many", "name": "too-many", "public": true,
		"allowed_mime_types": makeList(101, "image/png"),
	})
	resp = sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
	sbError(t, resp, http.StatusBadRequest, "allowed_mime_types holds more than 100 entries")
	require.NotContains(t, string(resp.Body), "image/png", "error body must not echo the sent entries")
	// The bucket must not exist after a refused create.
	sbError(t, sbCall(s, http.MethodGet, "/bucket/too-many", nil, nil, nil), http.StatusNotFound, "Bucket not found")

	// One entry of 257 bytes is refused with 400.
	longEntry := strings.Repeat("b", 257)
	body, _ = json.Marshal(map[string]any{
		"id": "too-long", "name": "too-long", "public": true,
		"allowed_mime_types": []string{longEntry},
	})
	resp = sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
	sbError(t, resp, http.StatusBadRequest, "an allowed_mime_types entry is longer than 256 bytes")
	require.NotContains(t, string(resp.Body), longEntry, "error body must not echo the sent entry")
	sbError(t, sbCall(s, http.MethodGet, "/bucket/too-long", nil, nil, nil), http.StatusNotFound, "Bucket not found")

	// Empty list is accepted (no change from today).
	body, _ = json.Marshal(map[string]any{
		"id": "empty-list", "name": "empty-list", "public": true,
		"allowed_mime_types": []string{},
	})
	resp = sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)

	// Missing field is accepted (no change from today).
	body, _ = json.Marshal(map[string]any{"id": "no-mimes", "name": "no-mimes", "public": true})
	resp = sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)

	// updateBucket: same bounds; refused update leaves previous value unchanged.
	// First create a bucket with a valid list.
	body, _ = json.Marshal(map[string]any{
		"id": "update-test", "name": "update-test", "public": true,
		"allowed_mime_types": []string{"image/png", "image/jpeg"},
	})
	resp = sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)

	// Update with 101 entries is refused.
	body, _ = json.Marshal(map[string]any{"allowed_mime_types": makeList(101, "text/plain")})
	resp = sbCall(s, http.MethodPut, "/bucket/update-test", nil, nil, body)
	sbError(t, resp, http.StatusBadRequest, "allowed_mime_types holds more than 100 entries")
	// Read back: previous list is unchanged.
	resp = sbCall(s, http.MethodGet, "/bucket/update-test", nil, nil, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	var got struct {
		Mimes []string `json:"allowed_mime_types"`
	}
	sbJSONBody(t, resp, &got)
	require.Equal(t, []string{"image/png", "image/jpeg"}, got.Mimes)

	// Update with one 257-byte entry is refused.
	body, _ = json.Marshal(map[string]any{"allowed_mime_types": []string{longEntry}})
	resp = sbCall(s, http.MethodPut, "/bucket/update-test", nil, nil, body)
	sbError(t, resp, http.StatusBadRequest, "an allowed_mime_types entry is longer than 256 bytes")
	resp = sbCall(s, http.MethodGet, "/bucket/update-test", nil, nil, nil)
	sbJSONBody(t, resp, &got)
	require.Equal(t, []string{"image/png", "image/jpeg"}, got.Mimes)

	// Update with null clears the list.
	body, _ = json.Marshal(map[string]any{"allowed_mime_types": nil})
	resp = sbCall(s, http.MethodPut, "/bucket/update-test", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
	resp = sbCall(s, http.MethodGet, "/bucket/update-test", nil, nil, nil)
	sbJSONBody(t, resp, &got)
	require.Nil(t, got.Mimes, "null clears the list")

	// Update with a valid list replaces it.
	body, _ = json.Marshal(map[string]any{"allowed_mime_types": []string{"application/pdf"}})
	resp = sbCall(s, http.MethodPut, "/bucket/update-test", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
	resp = sbCall(s, http.MethodGet, "/bucket/update-test", nil, nil, nil)
	sbJSONBody(t, resp, &got)
	require.Equal(t, []string{"application/pdf"}, got.Mimes)

	// Other fields (public, file_size_limit) are also unchanged after a refused update.
	body, _ = json.Marshal(map[string]any{
		"id": "other-fields", "name": "other-fields", "public": false,
		"file_size_limit":    1000,
		"allowed_mime_types": []string{"image/png"},
	})
	resp = sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)

	body, _ = json.Marshal(map[string]any{
		"public":             true, // try to change public
		"allowed_mime_types": makeList(101, "x"),
	})
	resp = sbCall(s, http.MethodPut, "/bucket/other-fields", nil, nil, body)
	sbError(t, resp, http.StatusBadRequest, "allowed_mime_types holds more than 100 entries")
	resp = sbCall(s, http.MethodGet, "/bucket/other-fields", nil, nil, nil)
	var bucketInfo struct {
		Public        bool   `json:"public"`
		FileSizeLimit *int64 `json:"file_size_limit"`
	}
	sbJSONBody(t, resp, &bucketInfo)
	require.False(t, bucketInfo.Public, "public unchanged after refused update")
	require.NotNil(t, bucketInfo.FileSizeLimit)
	require.Equal(t, int64(1000), *bucketInfo.FileSizeLimit)
}

// makeList returns a slice of n copies of s.
func makeList(n int, s string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = s
	}
	return out
}

// TestSupabaseStorage_CreateBucketCompactMimeTypes tests that createBucket
// stores a compact copy of allowed_mime_types so duplicate JSON keys cannot
// leave oversized backing arrays.
func TestSupabaseStorage_CreateBucketCompactMimeTypes(t *testing.T) {
	t.Parallel()
	s := sbStore(t)

	// Duplicate key: first 100 entries, then one entry "image/png".
	// Build body as a raw string so the duplicate key survives JSON marshaling.
	body := `{"id":"dup-mimes","name":"dup-mimes","public":true,"allowed_mime_types":[` + strings.Repeat(`"x",`, 100) + `"image/png"],"allowed_mime_types":["image/png"]}`
	resp := sbCall(s, http.MethodPost, "/bucket", nil, nil, []byte(body))
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)

	// Inspect the stored bucket directly.
	s.mu.Lock()
	b := s.buckets["dup-mimes"]
	mimes := b.allowedMimeTypes
	s.mu.Unlock()

	require.Len(t, mimes, 1)
	require.Equal(t, "image/png", mimes[0])
	require.LessOrEqual(t, cap(mimes), 1, "cap must be bounded to len (cap=%d)", cap(mimes))

	// Second subtest: bucket without allowed_mime_types keeps a nil slice.
	body2 := `{"id":"no-mimes","name":"no-mimes","public":true}`
	resp = sbCall(s, http.MethodPost, "/bucket", nil, nil, []byte(body2))
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)

	s.mu.Lock()
	b2 := s.buckets["no-mimes"]
	mimes2 := b2.allowedMimeTypes
	s.mu.Unlock()

	require.Nil(t, mimes2, "nil input must stay nil")
}

// TestSupabaseStorage_supaBodyLimitTable tests supaBodyLimit against every
// route class to ensure it matches routeObject's dispatch.
func TestSupabaseStorage_supaBodyLimitTable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		method    string
		path      string
		wantLarge bool // true = supaLargeBodyBytes, false = supaMaxJSONBodyBytes
	}{
		// Large limit: direct object upload (POST)
		{"direct upload POST", http.MethodPost, "/storage/v1/object/photos/avatar.png", true},
		// Large limit: direct object overwrite (PUT)
		{"direct overwrite PUT", http.MethodPut, "/storage/v1/object/photos/avatar.png", true},
		// Large limit: signed upload (PUT)
		{"signed upload PUT", http.MethodPut, "/storage/v1/object/upload/sign/photos/avatar.png", true},

		// Small limit: list objects (POST)
		{"list objects POST", http.MethodPost, "/storage/v1/object/list/photos", false},
		// Small limit: list-v2 (POST) - not implemented but routed
		{"list-v2 POST", http.MethodPost, "/storage/v1/object/list-v2/photos", false},
		// Small limit: move (POST)
		{"move POST", http.MethodPost, "/storage/v1/object/move", false},
		// Small limit: copy (POST)
		{"copy POST", http.MethodPost, "/storage/v1/object/copy", false},
		// Small limit: sign many (POST)
		{"sign many POST", http.MethodPost, "/storage/v1/object/sign/photos", false},
		// Small limit: sign one (POST)
		{"sign one POST", http.MethodPost, "/storage/v1/object/sign/photos/cat.jpg", false},
		// Small limit: signed download (GET)
		{"signed download GET", http.MethodGet, "/storage/v1/object/sign/photos/cat.jpg", false},
		// Small limit: create upload URL (POST) - no body
		{"create upload URL POST", http.MethodPost, "/storage/v1/object/upload/sign/photos/new.txt", false},
		// Small limit: delete prefix (DELETE) - has JSON body
		{"delete prefix DELETE", http.MethodDelete, "/storage/v1/object/photos", false},
		// Small limit: bucket create (POST)
		{"bucket create POST", http.MethodPost, "/storage/v1/bucket", false},
		// Small limit: bucket list (GET)
		{"bucket list GET", http.MethodGet, "/storage/v1/bucket", false},
		// Small limit: bucket get (GET)
		{"bucket get GET", http.MethodGet, "/storage/v1/bucket/photos", false},
		// Small limit: bucket update (PUT)
		{"bucket update PUT", http.MethodPut, "/storage/v1/bucket/photos", false},
		// Small limit: bucket delete (DELETE)
		{"bucket delete DELETE", http.MethodDelete, "/storage/v1/bucket/photos", false},
		// Small limit: bucket empty (POST)
		{"bucket empty POST", http.MethodPost, "/storage/v1/bucket/photos/empty", false},
		// Small limit: public download (GET)
		{"public download GET", http.MethodGet, "/storage/v1/object/public/photos/x.png", false},
		// Small limit: authenticated download (GET)
		{"authenticated download GET", http.MethodGet, "/storage/v1/object/authenticated/photos/x.png", false},
		// Small limit: object info (GET)
		{"object info GET", http.MethodGet, "/storage/v1/object/info/photos/x.png", false},
		// Small limit: object delete (DELETE) - no body
		{"object delete DELETE", http.MethodDelete, "/storage/v1/object/photos/x.png", false},
		// Large limit: unknown first segment is a bucket name, POST is direct upload
		{"unknown bucket direct upload POST", http.MethodPost, "/storage/v1/object/unknown/thing", true},
		// Reserved first segment that is really a bucket name: routeObject falls through to the direct route.
		{"bucket named public POST is upload", http.MethodPost, "/storage/v1/object/public/file.bin", true},
		{"bucket named public POST nested is upload", http.MethodPost, "/storage/v1/object/public/photos/x.png", true},
		{"bucket named authenticated PUT is overwrite", http.MethodPut, "/storage/v1/object/authenticated/file.bin", true},
		{"bucket named info POST is upload", http.MethodPost, "/storage/v1/object/info/file.bin", true},
		{"bucket named upload POST is upload", http.MethodPost, "/storage/v1/object/upload/file.bin", true},
		{"bucket named upload POST sign without path is upload", http.MethodPost, "/storage/v1/object/upload/sign/photos", true},
		{"bucket named sign PUT is overwrite", http.MethodPut, "/storage/v1/object/sign/file.bin", true},
		{"bucket named list POST with extra segment is upload", http.MethodPost, "/storage/v1/object/list/photos/extra", true},
		{"bucket named move POST with path is upload", http.MethodPost, "/storage/v1/object/move/file.bin", true},
		{"bucket named copy POST with path is upload", http.MethodPost, "/storage/v1/object/copy/file.bin", true},
		{"list POST with two segments stays small", http.MethodPost, "/storage/v1/object/list/photos", false},
		{"public GET with path stays small", http.MethodGet, "/storage/v1/object/public/photos/a.png", false},
		{"PUT on bare bucket is a 404 and stays small", http.MethodPut, "/storage/v1/object/public", false},
		{"no slash after base path stays small", http.MethodPost, "/storage/v1object/x", false},
		{"no slash after base path with bucket-shaped path POST stays small", http.MethodPost, "/storage/v1object/photos/big.bin", false},
		{"no slash after base path with bucket-shaped path PUT stays small", http.MethodPut, "/storage/v1object/photos/big.bin", false},
		{"evil prefix after base path stays small", http.MethodPost, "/storage/v1evil/object/photos/big.bin", false},
		{"other prefix stays small", http.MethodPost, "/other/object/x", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			limit := supaBodyLimit(tc.method, tc.path)
			if tc.wantLarge {
				require.Equal(t, int64(supaLargeBodyBytes), limit, "method=%s path=%s", tc.method, tc.path)
			} else {
				require.Equal(t, int64(supaMaxJSONBodyBytes), limit, "method=%s path=%s", tc.method, tc.path)
			}
		})
	}
}

// TestSupabaseStorage_HandleBodyLimitEnforced tests that Handle enforces the
// body limit for callers that bypass the adapter.
func TestSupabaseStorage_HandleBodyLimitEnforced(t *testing.T) {
	t.Parallel()
	s := sbStore(t)

	// 2 MiB JSON body on POST /bucket -> 413, nothing created.
	bigJSON := strings.Repeat("x", 2<<20)
	body := []byte(`{"id":"big","name":"big","public":true,"data":"` + bigJSON + `"}`)
	resp := s.Handle(supaRequest{
		Method: http.MethodPost,
		Path:   "/storage/v1/bucket",
		Body:   body,
	})
	require.Equal(t, http.StatusRequestEntityTooLarge, resp.Status, "%s", resp.Body)
	require.Contains(t, string(resp.Body), "The request body exceeded the maximum allowed size")
	// Bucket must not exist.
	resp = s.Handle(supaRequest{Method: http.MethodGet, Path: "/storage/v1/bucket/big"})
	require.Equal(t, http.StatusNotFound, resp.Status)

	// Same size body on direct object upload to existing bucket -> accepted (uses large limit).
	sbMakeBucket(t, s, "direct", true)
	bigData := bytes.Repeat([]byte{0}, 2<<20) // 2 MiB of zeros, under 65 MiB large limit
	resp = s.Handle(supaRequest{
		Method: http.MethodPost,
		Path:   "/storage/v1/object/direct/big.bin",
		Header: http.Header{"Content-Type": {"application/octet-stream"}},
		Body:   bigData,
	})
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
	var up map[string]string
	sbJSONBody(t, resp, &up)
	require.Equal(t, "direct/big.bin", up["Key"])
}

// countingReader wraps an io.Reader and fails the test if more than limit
// bytes are read. It is used to prove the adapter does not read through the
// large limit on a small-limit route.
type countingReader struct {
	r     io.Reader
	n     int64
	limit int64
	t     *testing.T
}

func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.n += int64(n)
	if cr.n > cr.limit {
		cr.t.Fatalf("read %d bytes, limit was %d", cr.n, cr.limit)
	}
	return n, err
}

// TestSupabaseStorage_AdapterBodyLimitEnforced tests that serveSupabaseStorage
// enforces the small limit on non-upload routes and does not read through the
// large limit.
func TestSupabaseStorage_AdapterBodyLimitEnforced(t *testing.T) {
	t.Parallel()
	shared := sharedSupaStorage()
	sbMakeBucket(t, shared, "photos", true)

	// 2 MiB body on POST /object/list/photos (small limit 1 MiB) -> 413.
	bigBody := bytes.Repeat([]byte{0}, 2<<20)
	// The counting reader allows at most the small limit plus one byte. If the
	// adapter read this body through the large limit, the 2 MiB body would be
	// read in full and the test would fail.
	smallCR := &countingReader{r: bytes.NewReader(bigBody), limit: supaMaxJSONBodyBytes + 1, t: t}
	req := httptest.NewRequest(http.MethodPost, "https://photos.supabase.co/storage/v1/object/list/photos", smallCR)
	req.Header.Set("Content-Type", "application/json")
	var wire bytes.Buffer
	rec := &record{}
	serveSupabaseStorage(&wire, req, rec)

	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Status, "wire: %s", wire.String())
	require.Contains(t, wire.String(), "The request body exceeded the maximum allowed size")

	// Now prove a 2 MiB object upload (large limit) is not refused for size.
	// Use a counting reader to ensure we don't read more than limit+1.
	uploadBody := bytes.Repeat([]byte{0}, 2<<20)
	cr := &countingReader{r: bytes.NewReader(uploadBody), limit: supaLargeBodyBytes + 1, t: t}
	req = httptest.NewRequest(http.MethodPost, "https://photos.supabase.co/storage/v1/object/photos/big.bin", cr)
	req.Header.Set("Content-Type", "application/octet-stream")
	wire.Reset()
	rec = &record{}
	serveSupabaseStorage(&wire, req, rec)

	require.Equal(t, http.StatusOK, rec.Status, "wire: %s", wire.String())
	require.Contains(t, wire.String(), `"Key":"photos/big.bin"`)
}

// TestSupabaseStorage_PublicBucketUploadAcceptsLargeBody proves end to end
// through Handle that an upload into a bucket named "public" takes the large
// limit, so a 2 MiB object is stored rather than refused as a JSON body.
func TestSupabaseStorage_PublicBucketUploadAcceptsLargeBody(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "public", true)

	data := bytes.Repeat([]byte{0}, 2<<20)
	resp := s.Handle(supaRequest{
		Method: http.MethodPost,
		Path:   "/storage/v1/object/public/big.bin",
		Header: http.Header{"Content-Type": {"application/octet-stream"}},
		Body:   data,
	})
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
	var up map[string]string
	sbJSONBody(t, resp, &up)
	require.Equal(t, "public/big.bin", up["Key"])

	// Read the object back through the direct object route for bucket "public".
	got := s.Handle(supaRequest{Method: http.MethodGet, Path: "/storage/v1/object/public/big.bin"})
	require.Equal(t, http.StatusOK, got.Status, "%s", got.Body)
	require.Equal(t, len(data), len(got.Body))
}
