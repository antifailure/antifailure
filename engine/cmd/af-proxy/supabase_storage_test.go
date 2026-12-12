package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The Supabase Storage handler, driven the way supabase-js and supabase-py
// drive it. Each test names the call shape it reproduces. The core is tested
// through Handle, and the adapter and the sidecar route are tested through
// serveSupabaseStorage and serveInspected, so nothing here depends on a live
// Supabase or a network.

// sbStore returns a fresh store.
func sbStore(t *testing.T) *supaStorage {
	t.Helper()
	return newSupaStorage()
}

// sbCall sends one request at the storage prefix and returns the response.
func sbCall(s *supaStorage, method, path string, header http.Header, query url.Values, body []byte) supaResponse {
	if header == nil {
		header = http.Header{}
	}
	return s.Handle(supaRequest{
		Method: method,
		Path:   supaBasePath + path,
		Query:  query,
		Header: header,
		Body:   body,
	})
}

func sbJSONBody(t *testing.T, resp supaResponse, into any) {
	t.Helper()
	require.NoError(t, json.Unmarshal(resp.Body, into), "body was %q", resp.Body)
}

// sbError reads a Storage error and checks the envelope every client reads.
func sbError(t *testing.T, resp supaResponse, status int, message string) {
	t.Helper()
	require.Equal(t, status, resp.Status, "body was %s", resp.Body)
	var e struct {
		StatusCode string `json:"statusCode"`
		Message    string `json:"message"`
	}
	sbJSONBody(t, resp, &e)
	require.Equal(t, strconv.Itoa(status), e.StatusCode,
		"statusCode is a string in the Storage envelope")
	require.Equal(t, message, e.Message)
}

// sbMultipart builds the body a JS Blob (part named "") or a Python file
// (part named "file") sends.
func sbMultipart(t *testing.T, field string, data []byte, extra map[string]string) (http.Header, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile(field, "upload.bin")
	require.NoError(t, err)
	_, err = part.Write(data)
	require.NoError(t, err)
	for k, v := range extra {
		require.NoError(t, w.WriteField(k, v))
	}
	require.NoError(t, w.Close())
	h := http.Header{}
	h.Set("Content-Type", w.FormDataContentType())
	return h, buf.Bytes()
}

func sbMakeBucket(t *testing.T, s *supaStorage, id string, public bool) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"id": id, "name": id, "public": public})
	resp := sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
}

func sbPut(t *testing.T, s *supaStorage, bucket, path string, data []byte, contentType string) supaResponse {
	t.Helper()
	h := http.Header{}
	h.Set("Content-Type", contentType)
	return sbCall(s, http.MethodPost, "/object/"+bucket+"/"+path, h, nil, data)
}

// fakeJWT is a token shaped like a Supabase key: three parts, a payload with
// a role, and a signature this emulator never checks. Every value is fake.
func fakeJWT(role string) string {
	payload, _ := json.Marshal(map[string]string{"role": role, "iss": "fake-issuer"})
	return "eyJhbGciOiJIUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(payload) + ".FAKE-SIGNATURE-NOT-CHECKED"
}

// Buckets
func TestSupabaseStorage_BucketsAreCreatedListedFetchedUpdatedEmptiedAndDeleted(t *testing.T) {
	t.Parallel()
	s := sbStore(t)

	// storage-js createBucket: POST /bucket with id, name and public.
	body, _ := json.Marshal(map[string]any{"id": "avatars", "name": "avatars", "public": true,
		"file_size_limit": 5242880, "allowed_mime_types": []string{"image/*"}})
	resp := sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status)
	var created map[string]string
	sbJSONBody(t, resp, &created)
	require.Equal(t, map[string]string{"name": "avatars"}, created)

	// A second create of the same name is a Duplicate.
	sbError(t, sbCall(s, http.MethodPost, "/bucket", nil, nil, body), http.StatusConflict,
		"The resource already exists")

	// GET /bucket/{id} returns the bucket in the shape the SDK parses.
	resp = sbCall(s, http.MethodGet, "/bucket/avatars", nil, nil, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	var got struct {
		ID            string   `json:"id"`
		Name          string   `json:"name"`
		Public        bool     `json:"public"`
		Type          string   `json:"type"`
		FileSizeLimit *int64   `json:"file_size_limit"`
		CreatedAt     string   `json:"created_at"`
		Mimes         []string `json:"allowed_mime_types"`
	}
	sbJSONBody(t, resp, &got)
	require.Equal(t, "avatars", got.ID)
	require.True(t, got.Public)
	require.Equal(t, "STANDARD", got.Type)
	require.NotNil(t, got.FileSizeLimit)
	require.Equal(t, int64(5242880), *got.FileSizeLimit)
	require.Equal(t, []string{"image/*"}, got.Mimes)
	require.Contains(t, got.CreatedAt, "+00:00", "timestamps carry an explicit offset")

	// A missing bucket is the Supabase not-found, not a 500 or an empty 200.
	sbError(t, sbCall(s, http.MethodGet, "/bucket/nope", nil, nil, nil), http.StatusNotFound, "Bucket not found")

	// listBuckets returns an array, with search narrowing it.
	sbMakeBucket(t, s, "documents", true)
	resp = sbCall(s, http.MethodGet, "/bucket", nil, url.Values{"search": {"doc"}}, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	var list []map[string]any
	sbJSONBody(t, resp, &list)
	require.Len(t, list, 1)
	require.Equal(t, "documents", list[0]["name"])

	// PUT updates only the fields it sends.
	upd, _ := json.Marshal(map[string]any{"public": true})
	resp = sbCall(s, http.MethodPut, "/bucket/documents", nil, nil, upd)
	require.Equal(t, http.StatusOK, resp.Status)
	resp = sbCall(s, http.MethodGet, "/bucket/documents", nil, nil, nil)
	require.Contains(t, string(resp.Body), `"public":true`)

	// Delete is refused while the bucket holds an object, and allowed after
	// it is emptied.
	require.Equal(t, http.StatusOK, sbPut(t, s, "documents", "a.txt", []byte("x"), "text/plain").Status)
	sbError(t, sbCall(s, http.MethodDelete, "/bucket/documents", nil, nil, nil), http.StatusConflict,
		"The bucket you tried to delete is not empty")
	resp = sbCall(s, http.MethodPost, "/bucket/documents/empty", nil, nil, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	resp = sbCall(s, http.MethodDelete, "/bucket/documents", nil, nil, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	require.Contains(t, string(resp.Body), "Successfully deleted")
}

func TestSupabaseStorage_InvalidBucketNamesAreRefused(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	for _, name := range []string{"", "..", "has/slash", "has space", strings.Repeat("a", 101)} {
		body, _ := json.Marshal(map[string]string{"id": name, "name": name})
		resp := sbCall(s, http.MethodPost, "/bucket", nil, nil, body)
		require.Equal(t, http.StatusBadRequest, resp.Status, "bucket name %q must be refused", name)
	}
}

// Uploads
// supabase-js sends the file in a part named "", and the released supabase-py
// sends it in a part named "file". Both must store the same object.
func TestSupabaseStorage_MultipartUploadsAcceptTheBlobPartAndTheFilePart(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "docs", true)

	for _, field := range []string{"", "file"} {
		h, body := sbMultipart(t, field, []byte("hello from "+field), map[string]string{"cacheControl": "3600"})
		h.Set("x-upsert", "true")
		resp := sbCall(s, http.MethodPost, "/object/docs/part-"+field+".txt", h, nil, body)
		require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
		var up map[string]string
		sbJSONBody(t, resp, &up)
		require.Equal(t, "docs/part-"+field+".txt", up["Key"])
		require.NotEmpty(t, up["Id"])

		got := sbCall(s, http.MethodGet, "/object/docs/part-"+field+".txt", nil, nil, nil)
		require.Equal(t, "hello from "+field, string(got.Body))
	}
}

func TestSupabaseStorage_RawUploadKeepsItsContentTypeCacheControlAndMetadata(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "raw", true)

	meta := base64.StdEncoding.EncodeToString([]byte(`{"owner":"fake-user"}`))
	h := http.Header{}
	h.Set("Content-Type", "text/csv")
	h.Set("Cache-Control", "max-age=60")
	h.Set("x-metadata", meta)
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPost, "/object/raw/data.csv", h, nil, []byte("a,b\n1,2\n")).Status)

	resp := sbCall(s, http.MethodGet, "/object/info/raw/data.csv", nil, nil, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	var info map[string]any
	sbJSONBody(t, resp, &info)
	require.Equal(t, "text/csv", info["content_type"])
	require.Equal(t, "max-age=60", info["cache_control"])
	require.Equal(t, float64(8), info["size"])
	require.Equal(t, map[string]any{"owner": "fake-user"}, info["metadata"])
	require.Equal(t, "raw", info["bucket_id"])
}

func TestSupabaseStorage_ADuplicateIsRefusedUnlessUpsertIsSet(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "dup", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "dup", "f.txt", []byte("one"), "text/plain").Status)

	sbError(t, sbPut(t, s, "dup", "f.txt", []byte("two"), "text/plain"), http.StatusConflict,
		"The resource already exists")

	h := http.Header{"Content-Type": {"text/plain"}, "X-Upsert": {"true"}}
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPost, "/object/dup/f.txt", h, nil, []byte("two")).Status)
	got := sbCall(s, http.MethodGet, "/object/dup/f.txt", nil, nil, nil)
	require.Equal(t, "two", string(got.Body))
}

// PUT overwrites, and it is the route that answers 404 for an object that is
// not there, which is what distinguishes it from the upsert POST.
func TestSupabaseStorage_PutOverwritesAnExistingObjectAndNeverCreatesOne(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "put", true)

	h := http.Header{"Content-Type": {"text/plain"}}
	sbError(t, sbCall(s, http.MethodPut, "/object/put/absent.txt", h, nil, []byte("x")),
		http.StatusNotFound, "Object not found")

	require.Equal(t, http.StatusOK, sbPut(t, s, "put", "f.txt", []byte("v1"), "text/plain").Status)
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPut, "/object/put/f.txt", h, nil, []byte("v2")).Status)
	require.Equal(t, "v2", string(sbCall(s, http.MethodGet, "/object/put/f.txt", nil, nil, nil).Body))
}

// Downloads and metadata
func TestSupabaseStorage_DownloadReturnsTheBytesWithTheirHeaders(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "dl", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "dl", "a/b.png", []byte("PNGDATA"), "image/png").Status)

	resp := sbCall(s, http.MethodGet, "/object/dl/a/b.png", nil, nil, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	require.Equal(t, "PNGDATA", string(resp.Body))
	require.Equal(t, "image/png", resp.Header.Get("Content-Type"))
	require.Equal(t, "7", resp.Header.Get("Content-Length"))
	require.NotEmpty(t, resp.Header.Get("ETag"))
	require.NotEmpty(t, resp.Header.Get("Last-Modified"))
	require.Equal(t, "max-age=3600", resp.Header.Get("Cache-Control"))
	require.Equal(t, "bytes", resp.Header.Get("Accept-Ranges"))
}

func TestSupabaseStorage_RangeReadsReturnPartialContentAndUnsatisfiableRangesAreRefused(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "rng", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "rng", "digits.txt", []byte("0123456789"), "text/plain").Status)

	get := func(rng string) supaResponse {
		h := http.Header{}
		h.Set("Range", rng)
		return sbCall(s, http.MethodGet, "/object/rng/digits.txt", h, nil, nil)
	}
	part := get("bytes=2-5")
	require.Equal(t, http.StatusPartialContent, part.Status)
	require.Equal(t, "2345", string(part.Body))
	require.Equal(t, "bytes 2-5/10", part.Header.Get("Content-Range"))

	tail := get("bytes=-3")
	require.Equal(t, "789", string(tail.Body))

	require.Equal(t, http.StatusRequestedRangeNotSatisfiable, get("bytes=50-60").Status)
}

func TestSupabaseStorage_HeadReturnsTheHeadersAndNoBody(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "head", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "head", "h.txt", []byte("12345"), "text/plain").Status)

	resp := sbCall(s, http.MethodHead, "/object/head/h.txt", nil, nil, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	require.Empty(t, resp.Body)
	require.Equal(t, "5", resp.Header.Get("Content-Length"))
	sbError(t, sbCall(s, http.MethodHead, "/object/head/none.txt", nil, nil, nil), http.StatusNotFound, "Object not found")
}

// Listing
func TestSupabaseStorage_ListReturnsFoldersAndFilesRelativeToThePrefix(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "lst", true)
	for _, p := range []string{"top.txt", "a/x.txt", "a/b/y.txt"} {
		require.Equal(t, http.StatusOK, sbPut(t, s, "lst", p, []byte("1"), "text/plain").Status)
	}

	list := func(prefix string, extra map[string]any) []map[string]any {
		t.Helper()
		body := map[string]any{"prefix": prefix, "limit": 100, "offset": 0}
		for k, v := range extra {
			body[k] = v
		}
		raw, _ := json.Marshal(body)
		resp := sbCall(s, http.MethodPost, "/object/list/lst", nil, nil, raw)
		require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
		var out []map[string]any
		sbJSONBody(t, resp, &out)
		return out
	}

	root := list("", nil)
	names := map[string]map[string]any{}
	for _, e := range root {
		names[e["name"].(string)] = e
	}
	require.Contains(t, names, "a")
	require.Contains(t, names, "top.txt")
	require.Nil(t, names["a"]["id"], "a folder has no id")
	require.Nil(t, names["a"]["metadata"], "a folder has no metadata")
	require.NotNil(t, names["top.txt"]["id"])
	require.NotNil(t, names["top.txt"]["metadata"])

	under := list("a/", nil)
	got := map[string]bool{}
	for _, e := range under {
		got[e["name"].(string)] = true
	}
	require.Equal(t, map[string]bool{"b": true, "x.txt": true}, got,
		"names under a prefix are relative to it, and folders are shown once")

	desc := list("", map[string]any{"sortBy": map[string]string{"column": "name", "order": "desc"}})
	require.Equal(t, "top.txt", desc[0]["name"])

	page := list("", map[string]any{"limit": 1, "offset": 1})
	require.Len(t, page, 1)
	require.Equal(t, "top.txt", page[0]["name"])

	searched := list("", map[string]any{"search": "TOP"})
	require.Len(t, searched, 1)
}

func TestSupabaseStorage_InfoReturnsTheFieldsTheSDKsParse(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "inf", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "inf", "k.txt", []byte("abc"), "text/plain").Status)

	resp := sbCall(s, http.MethodGet, "/object/info/inf/k.txt", nil, nil, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	var info map[string]any
	sbJSONBody(t, resp, &info)
	for _, field := range []string{"id", "name", "version", "bucket_id", "size", "content_type",
		"cache_control", "etag", "metadata", "last_modified", "created_at", "is_delete_marker", "is_versioned"} {
		require.Contains(t, info, field)
	}
	require.Equal(t, "k.txt", info["name"])
}

// Signed URLs
// The signed download is the one the application hands a browser. The token
// alone opens it, with no key, and it opens only the path it was issued for.
func TestSupabaseStorage_SignedDownloadOpensWithItsTokenAndOnlyItsPath(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "sg", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "sg", "photos/cat.jpg", []byte("JPEG"), "image/jpeg").Status)

	body, _ := json.Marshal(map[string]any{"expiresIn": 60})
	resp := sbCall(s, http.MethodPost, "/object/sign/sg/photos/cat.jpg", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
	var signed map[string]string
	sbJSONBody(t, resp, &signed)
	require.True(t, strings.HasPrefix(signed["signedURL"], "/object/sign/sg/photos/cat.jpg?token="),
		"the value has no /storage/v1: the client prepends it, got %q", signed["signedURL"])

	u, err := url.Parse(signed["signedURL"])
	require.NoError(t, err)
	token := u.Query().Get("token")

	// No Authorization at all: the token is the credential.
	ok := sbCall(s, http.MethodGet, u.Path, nil, url.Values{"token": {token}}, nil)
	require.Equal(t, http.StatusOK, ok.Status)
	require.Equal(t, "JPEG", string(ok.Body))

	// download=name asks for an attachment with that filename.
	att := sbCall(s, http.MethodGet, u.Path, nil, url.Values{"token": {token}, "download": {"cat-copy.jpg"}}, nil)
	require.Equal(t, `attachment; filename="cat-copy.jpg"`, att.Header.Get("Content-Disposition"))

	// The same token on a different object is refused.
	require.Equal(t, http.StatusOK, sbPut(t, s, "sg", "photos/dog.jpg", []byte("DOG"), "image/jpeg").Status)
	sbError(t, sbCall(s, http.MethodGet, "/object/sign/sg/photos/dog.jpg", nil,
		url.Values{"token": {token}}, nil), http.StatusBadRequest, "Invalid signature")

	// No token at all is refused too: this route does not read unsigned.
	sbError(t, sbCall(s, http.MethodGet, u.Path, nil, nil, nil), http.StatusBadRequest, "Invalid signature")
}

// The expiry is tested at the date, with the clock moved past it. The check
// is made after the signature, so a token the sidecar did not sign is refused
// as a bad signature whatever its expiry says.
func TestSupabaseStorage_AnExpiredTokenIsRefused(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	issued := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return issued }
	sbMakeBucket(t, s, "exp", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "exp", "f.txt", []byte("x"), "text/plain").Status)

	body, _ := json.Marshal(map[string]any{"expiresIn": 60})
	var signed map[string]string
	sbJSONBody(t, sbCall(s, http.MethodPost, "/object/sign/exp/f.txt", nil, nil, body), &signed)
	token := mustQueryToken(t, signed["signedURL"])

	require.Equal(t, http.StatusOK, sbCall(s, http.MethodGet, "/object/sign/exp/f.txt", nil,
		url.Values{"token": {token}}, nil).Status, "the token opens before it expires")

	s.now = func() time.Time { return issued.Add(61 * time.Second) }
	sbError(t, sbCall(s, http.MethodGet, "/object/sign/exp/f.txt", nil, url.Values{"token": {token}}, nil),
		http.StatusBadRequest, "The provided token has expired.")
}

func TestSupabaseStorage_ATamperedTokenIsRefusedBeforeItsExpiryIsRead(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "tam", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "tam", "f.txt", []byte("x"), "text/plain").Status)
	token := s.signToken("tam/f.txt", "download", s.now().Add(time.Hour))

	// Replace the signature with another of the same length. The payload is
	// unchanged, so only the signature check stands between this and a read.
	parts := strings.Split(token, ".")
	parts[2] = strings.Repeat("A", len(parts[2]))
	sbError(t, sbCall(s, http.MethodGet, "/object/sign/tam/f.txt", nil,
		url.Values{"token": {strings.Join(parts, ".")}}, nil), http.StatusBadRequest, "Invalid signature")

	// A token issued for download does not open an upload, and the reverse.
	upload := s.signToken("tam/f.txt", "upload", s.now().Add(time.Hour))
	sbError(t, sbCall(s, http.MethodGet, "/object/sign/tam/f.txt", nil,
		url.Values{"token": {upload}}, nil), http.StatusBadRequest, "Invalid signature")
}

func TestSupabaseStorage_SignMultipleReportsAnErrorPerMissingObject(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "many", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "many", "here.txt", []byte("x"), "text/plain").Status)

	body, _ := json.Marshal(map[string]any{"expiresIn": 60, "paths": []string{"here.txt", "gone.txt"}})
	resp := sbCall(s, http.MethodPost, "/object/sign/many", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status)
	var items []struct {
		Error     *string `json:"error"`
		Path      string  `json:"path"`
		SignedURL *string `json:"signedURL"`
	}
	sbJSONBody(t, resp, &items)
	require.Len(t, items, 2)
	require.Nil(t, items[0].Error)
	require.NotNil(t, items[0].SignedURL)
	require.NotNil(t, items[1].Error)
	require.Equal(t, "Object not found", *items[1].Error)
	require.Nil(t, items[1].SignedURL)
}

// The upload flow of createSignedUploadUrl: a POST issues a token, and a PUT
// with that token stores the bytes without the application's key.
func TestSupabaseStorage_ASignedUploadStoresTheBytesWithItsToken(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "up", true)

	var issued struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	sbJSONBody(t, sbCall(s, http.MethodPost, "/object/upload/sign/up/new/file.txt", nil, nil, nil), &issued)
	require.NotEmpty(t, issued.Token)
	require.Equal(t, issued.Token, mustQueryToken(t, issued.URL))

	h := http.Header{"Content-Type": {"text/plain"}}
	resp := sbCall(s, http.MethodPut, "/object/upload/sign/up/new/file.txt", h,
		url.Values{"token": {issued.Token}}, []byte("signed bytes"))
	require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
	require.Contains(t, string(resp.Body), `"Key":"up/new/file.txt"`)
	require.Equal(t, "signed bytes", string(sbCall(s, http.MethodGet, "/object/up/new/file.txt", nil, nil, nil).Body))

	// A download token is not an upload token.
	download := s.signToken("up/new/file.txt", "download", s.now().Add(time.Hour))
	sbError(t, sbCall(s, http.MethodPut, "/object/upload/sign/up/new/file.txt", h,
		url.Values{"token": {download}}, []byte("x")), http.StatusBadRequest, "Invalid signature")
}

// Copy, move and delete
func TestSupabaseStorage_MoveAndCopyKeepOrAddTheSource(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "mv", true)
	sbMakeBucket(t, s, "mv2", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "mv", "src.txt", []byte("moved"), "text/plain").Status)

	copyBody, _ := json.Marshal(map[string]string{"bucketId": "mv", "sourceKey": "src.txt",
		"destinationKey": "copy.txt", "destinationBucket": "mv2"})
	resp := sbCall(s, http.MethodPost, "/object/copy", nil, nil, copyBody)
	require.Equal(t, http.StatusOK, resp.Status)
	require.Contains(t, string(resp.Body), `"Key":"mv2/copy.txt"`)
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodGet, "/object/mv/src.txt", nil, nil, nil).Status,
		"a copy leaves the source in place")

	moveBody, _ := json.Marshal(map[string]string{"bucketId": "mv", "sourceKey": "src.txt",
		"destinationKey": "moved.txt"})
	resp = sbCall(s, http.MethodPost, "/object/move", nil, nil, moveBody)
	require.Equal(t, http.StatusOK, resp.Status)
	require.Contains(t, string(resp.Body), "Successfully moved")
	sbError(t, sbCall(s, http.MethodGet, "/object/mv/src.txt", nil, nil, nil), http.StatusNotFound, "Object not found")
	require.Equal(t, "moved", string(sbCall(s, http.MethodGet, "/object/mv/moved.txt", nil, nil, nil).Body))

	// A copy onto an existing key is a Duplicate.
	dup, _ := json.Marshal(map[string]string{"bucketId": "mv", "sourceKey": "moved.txt",
		"destinationKey": "moved.txt", "destinationBucket": "mv2"})
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPost, "/object/copy", nil, nil, dup).Status)
	sbError(t, sbCall(s, http.MethodPost, "/object/copy", nil, nil, dup), http.StatusConflict,
		"The resource already exists")
}

func TestSupabaseStorage_RemoveTakesAListOfPrefixesAndReturnsWhatWentAway(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "rm", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "rm", "one.txt", []byte("1"), "text/plain").Status)
	require.Equal(t, http.StatusOK, sbPut(t, s, "rm", "two.txt", []byte("2"), "text/plain").Status)

	body, _ := json.Marshal(map[string]any{"prefixes": []string{"one.txt", "never.txt"}})
	resp := sbCall(s, http.MethodDelete, "/object/rm", nil, nil, body)
	require.Equal(t, http.StatusOK, resp.Status)
	var removed []struct {
		Name string `json:"name"`
	}
	sbJSONBody(t, resp, &removed)
	require.Len(t, removed, 1, "only the object that existed is reported removed")
	require.Equal(t, "one.txt", removed[0].Name)

	resp = sbCall(s, http.MethodDelete, "/object/rm/two.txt", nil, nil, nil)
	require.Contains(t, string(resp.Body), "Successfully deleted")
	sbError(t, sbCall(s, http.MethodGet, "/object/rm/two.txt", nil, nil, nil), http.StatusNotFound, "Object not found")
}

// Limits and MIME rules
func TestSupabaseStorage_TheBucketsSizeAndMimeRulesAreEnforced(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	body, _ := json.Marshal(map[string]any{"id": "small", "name": "small", "public": false,
		"file_size_limit": 4, "allowed_mime_types": []string{"image/*"}})
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPost, "/bucket", nil, nil, body).Status)

	sbError(t, sbPut(t, s, "small", "big.png", []byte("12345"), "image/png"),
		http.StatusRequestEntityTooLarge, "The object exceeded the maximum allowed size")
	sbError(t, sbPut(t, s, "small", "note.txt", []byte("1"), "text/plain"),
		http.StatusUnsupportedMediaType, "The MIME type of this object is not allowed in this bucket")
	require.Equal(t, http.StatusOK, sbPut(t, s, "small", "ok.png", []byte("1234"), "image/png").Status)
}

// The emulator's own ceiling: a body over 64 MiB is refused whatever the
// bucket says. The adapter enforces it before the handler sees the body.
func TestSupabaseStorage_AnObjectOverTheEmulatorsCeilingIsRefused(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "ceiling", true)
	big := make([]byte, supaMaxObjectBytes+1)
	sbError(t, sbPut(t, s, "ceiling", "huge.bin", big, "application/octet-stream"),
		http.StatusRequestEntityTooLarge, "The object exceeded the maximum allowed size")
}

// Authorization
// A private bucket is readable by service_role and by nobody else. The
// anonymous caller gets the same not-found a missing bucket gets, so a probe
// cannot tell a private bucket from an absent one.
func TestSupabaseStorage_AnAnonymousReadOfAPrivateBucketIsNotFound(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "private", false)
	require.Equal(t, http.StatusOK, sbPut(t, s, "private", "secret.txt", []byte("s"), "text/plain").Status)

	sbError(t, sbCall(s, http.MethodGet, "/object/private/secret.txt", nil, nil, nil),
		http.StatusNotFound, "Bucket not found")
	sbError(t, sbCall(s, http.MethodGet, "/object/authenticated/private/secret.txt", nil, nil, nil),
		http.StatusNotFound, "Bucket not found")

	// A JWT that says anon is anonymous too, and so is a role that is not
	// service_role.
	for _, role := range []string{"anon", "authenticated"} {
		h := http.Header{"Authorization": {"Bearer " + fakeJWT(role)}}
		sbError(t, sbCall(s, http.MethodGet, "/object/private/secret.txt", h, nil, nil),
			http.StatusNotFound, "Bucket not found")
	}

	// service_role reads it, through the bearer and through the apikey.
	bearer := http.Header{"Authorization": {"Bearer " + fakeJWT("service_role")}}
	require.Equal(t, "s", string(sbCall(s, http.MethodGet, "/object/private/secret.txt", bearer, nil, nil).Body))
	apikey := http.Header{"Apikey": {fakeJWT("service_role")}}
	require.Equal(t, "s", string(sbCall(s, http.MethodGet, "/object/private/secret.txt", apikey, nil, nil).Body))

	// An opaque key with no known prefix has no role, so it is anonymous.
	unknown := http.Header{"Apikey": {"FAKE_NOT_A_KNOWN_KEY"}}
	sbError(t, sbCall(s, http.MethodGet, "/object/private/secret.txt", unknown, nil, nil),
		http.StatusNotFound, "Bucket not found")
}

// Supabase's current keys are opaque. sb_secret_ is the service role and
// sb_publishable_ is anonymous, whichever header carries them.
func TestSupabaseStorage_OpaqueKeysDecideTheRoleByPrefix(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "opaque", false)
	require.Equal(t, http.StatusOK, sbPut(t, s, "opaque", "f.txt", []byte("private"), "text/plain").Status)

	secret := http.Header{"Apikey": {"sb_secret_FAKE0000"}}
	require.Equal(t, "private", string(sbCall(s, http.MethodGet, "/object/opaque/f.txt", secret, nil, nil).Body))

	bearer := http.Header{"Authorization": {"Bearer sb_secret_FAKE0000"}}
	require.Equal(t, "private", string(sbCall(s, http.MethodGet, "/object/opaque/f.txt", bearer, nil, nil).Body))

	publishable := http.Header{"Apikey": {"sb_publishable_FAKE0000"}}
	sbError(t, sbCall(s, http.MethodGet, "/object/opaque/f.txt", publishable, nil, nil),
		http.StatusNotFound, "Bucket not found")
}

func TestSupabaseStorage_APublicBucketReadsWithoutAnyKey(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "open", true)
	require.Equal(t, http.StatusOK, sbPut(t, s, "open", "logo.png", []byte("PNG"), "image/png").Status)

	require.Equal(t, "PNG", string(sbCall(s, http.MethodGet, "/object/open/logo.png", nil, nil, nil).Body))
	require.Equal(t, "PNG", string(sbCall(s, http.MethodGet, "/object/public/open/logo.png", nil, nil, nil).Body))

	// The public route is answered only for a public bucket.
	sbMakeBucket(t, s, "shut", false)
	require.Equal(t, http.StatusOK, sbPut(t, s, "shut", "x.txt", []byte("x"), "text/plain").Status)
	sbError(t, sbCall(s, http.MethodGet, "/object/public/shut/x.txt", nil, nil, nil),
		http.StatusNotFound, "Bucket not found")
}

// Path hygiene and routes that are not emulated
func TestSupabaseStorage_PathsWithDotDotOrEmptySegmentsAreRefused(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "paths", true)
	for _, p := range []string{"a/../b", "a//b", "../x", "./x", "a/./b", "a/"} {
		resp := sbPut(t, s, "paths", p, []byte("x"), "text/plain")
		require.Equal(t, http.StatusBadRequest, resp.Status, "path %q must be refused", p)
	}
	require.Empty(t, s.objects, "a refused path stores nothing")
}

func TestSupabaseStorage_RoutesOutsideTheSurfaceAnswerNotImplemented(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	cases := map[string]struct {
		method, path, message string
	}{
		"resumable":  {http.MethodPost, "/upload/resumable", "Resumable (TUS) upload is not emulated"},
		"transforms": {http.MethodGet, "/render/image/public/b/x.png", "Image transformation is not emulated"},
		"s3":         {http.MethodGet, "/s3", "The S3 protocol is not emulated"},
		"list-v2":    {http.MethodPost, "/object/list-v2/b", "Listing objects with list-v2 is not emulated"},
		"vectors":    {http.MethodPost, "/vectors/index", "Vector storage is not emulated"},
		"iceberg":    {http.MethodGet, "/iceberg/tables", "Iceberg tables is not emulated"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp := sbCall(s, c.method, c.path, nil, nil, nil)
			var e struct {
				StatusCode string `json:"statusCode"`
				Code       string `json:"code"`
				Error      string `json:"error"`
				Message    string `json:"message"`
			}
			sbJSONBody(t, resp, &e)
			require.Equal(t, http.StatusNotImplemented, resp.Status)
			require.Equal(t, "501", e.StatusCode)
			require.Equal(t, "NotImplemented", e.Code)
			require.Equal(t, "not_implemented", e.Error)
			require.Equal(t, c.message, e.Message)
		})
	}
}

// Secrets never leave the process
// The application's keys and tokens are planted with values a search can find.
// No response body, no response header and no decision record
// may carry them, because a log is a file and a header is somebody's trace.
func TestSupabaseStorage_NoKeyOrTokenValueAppearsInAnyResponseOrLog(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	const bearerSecret = "Bearer-SENTINEL-DO-NOT-LOG-jwt-body.FAKE-SIG-BEARER"
	const apikeySecret = "SENTINEL-DO-NOT-LOG-apikey.FAKE-SIG-APIKEY"
	// An opaque secret key is planted too. Its prefix decides the role, and
	// the value after the prefix must still stay out of every response and log.
	const opaqueSecret = "sb_secret_SENTINEL-DO-NOT-LOG-opaque"
	auth := http.Header{"Authorization": {bearerSecret}, "Apikey": {apikeySecret}}
	sentinels := []string{"SENTINEL-DO-NOT-LOG", "FAKE-SIG-BEARER", "FAKE-SIG-APIKEY"}

	sbMakeBucket(t, s, "sec", true)
	var seen strings.Builder
	collect := func(resp supaResponse) {
		seen.Write(resp.Body)
		for k, vs := range resp.Header {
			seen.WriteString(k + ": " + strings.Join(vs, ",") + "\n")
		}
	}
	h := http.Header{"Content-Type": {"text/plain"}, "Authorization": {bearerSecret}, "Apikey": {apikeySecret}}
	collect(sbCall(s, http.MethodPost, "/object/sec/a.txt", h, nil, []byte("x")))
	collect(sbCall(s, http.MethodGet, "/object/sec/a.txt", auth, nil, nil))
	collect(sbCall(s, http.MethodGet, "/object/sec/missing.txt", auth, nil, nil))
	collect(sbCall(s, http.MethodGet, "/bucket/nope", auth, nil, nil))
	collect(sbCall(s, http.MethodPost, "/object/sign/sec/a.txt", auth,
		nil, []byte(`{"expiresIn":60}`)))
	collect(sbCall(s, http.MethodPost, "/object/upload/sign/sec/b.txt", auth, nil, nil))
	collect(sbCall(s, http.MethodGet, "/render/image/x", auth, nil, nil))
	opaque := http.Header{"Apikey": {opaqueSecret}}
	collect(sbCall(s, http.MethodGet, "/object/sec/a.txt", opaque, nil, nil))
	collect(sbCall(s, http.MethodGet, "/bucket/nope", opaque, nil, nil))

	for _, sentinel := range sentinels {
		require.NotContains(t, seen.String(), sentinel, "a response carried a key or token value")
	}

	// The same calls through the adapter, which is what the sidecar runs.
	var out bytes.Buffer
	rec := &record{}
	req := httptest.NewRequest(http.MethodGet, "https://sec.supabase.co/storage/v1/object/sec/a.txt", nil)
	req.Header.Set("Authorization", bearerSecret)
	req.Header.Set("Apikey", apikeySecret)
	serveSupabaseStorage(&out, req, rec)
	encoded, err := json.Marshal(rec)
	require.NoError(t, err)
	for _, sentinel := range sentinels {
		require.NotContains(t, out.String(), sentinel)
		require.NotContains(t, string(encoded), sentinel, "the decision record carried a key or token value")
	}
}

// The adapter and the sidecar route
// serveSupabaseStorage writes the response as raw HTTP the way serveEmulated
// writes every answer, so a client that parses it sees a normal response.
func TestSupabaseStorage_TheAdapterWritesAParseableHTTPResponse(t *testing.T) {
	t.Parallel()
	shared := sharedSupaStorage()
	sbMakeBucket(t, shared, "adapter", true)
	put := httptest.NewRequest(http.MethodPost, "https://adapter.supabase.co/storage/v1/object/adapter/hi.txt",
		strings.NewReader("hello"))
	put.Header.Set("Content-Type", "text/plain")
	var wire bytes.Buffer
	rec := &record{}
	serveSupabaseStorage(&wire, put, rec)
	require.Equal(t, http.StatusOK, rec.Status)

	get := httptest.NewRequest(http.MethodGet, "https://adapter.supabase.co/storage/v1/object/public/adapter/hi.txt", nil)
	var out bytes.Buffer
	getRec := &record{}
	serveSupabaseStorage(&out, get, getRec)
	parsed, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(out.Bytes())), get)
	require.NoError(t, err)
	defer func() { _ = parsed.Body.Close() }()
	body, err := io.ReadAll(parsed.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, parsed.StatusCode)
	require.Equal(t, "hello", string(body))
	require.Equal(t, "text/plain", parsed.Header.Get("Content-Type"))
	require.Equal(t, int64(5), getRec.Bytes)
}

func TestSupabaseStorage_AHeadResponseCarriesItsLengthAndNoBody(t *testing.T) {
	t.Parallel()
	shared := sharedSupaStorage()
	sbMakeBucket(t, shared, "adapterhead", true)
	require.Equal(t, http.StatusOK, sbPut(t, shared, "adapterhead", "x.txt", []byte("12345"), "text/plain").Status)

	req := httptest.NewRequest(http.MethodHead, "https://adapterhead.supabase.co/storage/v1/object/adapterhead/x.txt", nil)
	var out bytes.Buffer
	serveSupabaseStorage(&out, req, &record{})
	parsed, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(out.Bytes())), req)
	require.NoError(t, err)
	defer func() { _ = parsed.Body.Close() }()
	require.Equal(t, "5", parsed.Header.Get("Content-Length"))
	body, err := io.ReadAll(parsed.Body)
	require.NoError(t, err)
	require.Empty(t, body, "a HEAD answer has headers and no body")
}

// A header value built from the application's data may not end the header
// and start another one.
func TestSupabaseStorage_AHeaderValueCannotInjectALine(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	err := writeRawResponse(&out, http.StatusOK, http.Header{
		"X-Evil": {"safe\r\nInjected: yes"},
	}, []byte("ok"))
	require.NoError(t, err)
	head := strings.SplitN(out.String(), "\r\n\r\n", 2)[0]
	require.NotContains(t, head, "\nInjected: yes\r\n")
	require.Contains(t, head, "X-Evil: safeInjected: yes")
}

// The sidecar route end to end: a request for the Storage host reaches the
// in-process store through serveInspected, and a route the rule does not name
// is refused by the sidecar before anything answers it.
func TestSupabaseStorage_TheSidecarRouteAnswersStorageAndRefusesTheRest(t *testing.T) {
	t.Parallel()
	s := supabaseSidecar(t, map[string]emulatorRoute{
		"supabase-storage": {Address: inprocSupabaseStorage},
	})

	shared := sharedSupaStorage()
	sbMakeBucket(t, shared, "e2e", true)
	require.Equal(t, http.StatusOK, sbPut(t, shared, "e2e", "page.txt", []byte("routed"), "text/plain").Status)

	req, err := http.NewRequest(http.MethodGet, "https://e2e.supabase.co/storage/v1/object/public/e2e/page.txt", nil)
	require.NoError(t, err)
	got := sendEmulated(t, s, req)
	require.Equal(t, http.StatusOK, got.status)
	require.Equal(t, "routed", got.body)

	// /rest/v1 on the same host is not in the rule's paths, so the sidecar
	// refuses it rather than answering it from the store.
	rest, err := http.NewRequest(http.MethodGet, "https://e2e.supabase.co/rest/v1/things", nil)
	require.NoError(t, err)
	refused := sendEmulated(t, s, rest)
	require.NotEqual(t, http.StatusOK, refused.status)
	require.NotContains(t, refused.body, "Bucket not found")
}

// A sentinel name that this build did not compile in is refused rather than
// dialled, so a route written by mistake cannot send traffic anywhere.
func TestSupabaseStorage_AnUnknownInProcessNameIsRefusedNotDialled(t *testing.T) {
	t.Parallel()
	s := supabaseSidecar(t, map[string]emulatorRoute{
		"supabase-storage": {Address: "inproc:not-compiled-in"},
	})
	req, err := http.NewRequest(http.MethodGet, "https://e2e.supabase.co/storage/v1/bucket", nil)
	require.NoError(t, err)
	got := sendEmulated(t, s, req)
	require.Equal(t, http.StatusBadGateway, got.status)
	require.Contains(t, got.body, "no in-process emulator")
}

// supabaseSidecar is a sidecar with one emulate rule for the Supabase host,
// limited to the Storage path, as the detection draft writes it.
func supabaseSidecar(t *testing.T, emulators map[string]emulatorRoute) *sidecar {
	t.Helper()
	egress := &schema.Egress{
		Default: schema.ModeBlock,
		Rules: []schema.EgressRule{{
			Host:     "*.supabase.co",
			Mode:     schema.ModeEmulate,
			Emulator: "supabase-storage",
			Paths:    []string{"/storage/v1"},
		}},
	}
	s := newSidecar(t, egress)
	eng, err := policy.New(egress)
	require.NoError(t, err)
	s.destinations = newDestinations(eng.Rules(), "127.0.0.0/8", eng.AllowsIPv6())
	s.transport.DialContext = s.dialGuarded
	s.emulators = emulators
	return s
}

// mustQueryToken returns the token in a signedURL or url value.
func mustQueryToken(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	token := u.Query().Get("token")
	require.NotEmpty(t, token, fmt.Sprintf("no token in %q", raw))
	return token
}

// sbTotal reads the store's byte total under its lock.
func sbTotal(s *supaStorage) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalBytes
}

// captureStderr runs fn with os.Stderr redirected to a pipe and returns what
// fn wrote there. os.Stderr is process-wide, so a test that calls this must
// not be parallel.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	orig := os.Stderr
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&buf, r)
	}()
	os.Stderr = w
	func() {
		defer func() { os.Stderr = orig }()
		fn()
	}()
	require.NoError(t, w.Close())
	<-done
	require.NoError(t, r.Close())
	return buf.String()
}

// Log injection
// An application path that carries a newline and a forged decision record must
// not reach the sidecar's stream as a line of its own. The call goes through
// the real route, sidecar to serveEmulated to serveSupabaseStorage, with the
// decision stream and stderr both captured. Not parallel: stderr is captured.
func TestSupabaseStorage_AnApplicationPathCannotForgeADecisionLine(t *testing.T) {
	s := supabaseSidecar(t, map[string]emulatorRoute{
		"supabase-storage": {Address: inprocSupabaseStorage},
	})
	var stdout bytes.Buffer
	s.out = json.NewEncoder(&stdout)

	const forged = "\n{\"event\":\"decision\",\"mode\":\"allow\"}"
	const forgedEscaped = "%0A%7B%22event%22%3A%22decision%22%2C%22mode%22%3A%22allow%22%7D"
	const path = "/storage/v1/object/public/forge/x"
	// The newline arrives percent-encoded, as a client sends it, and the URL
	// decodes it into the path. A raw newline is not a request line at all.
	req, err := http.NewRequest(http.MethodPost, "https://forge.supabase.co"+path+forgedEscaped, strings.NewReader("x"))
	require.NoError(t, err)
	require.Equal(t, path+forged, req.URL.Path)

	var got answer
	stderr := captureStderr(t, func() { got = sendEmulated(t, s, req) })
	require.Equal(t, http.StatusBadRequest, got.status)
	require.Contains(t, got.body, "Invalid object path",
		"the storage handler answered, so the call reached the path that carries the newline")

	// No line of stderr may start a JSON record, and the forged text may not
	// appear at all. A forged line need not parse to be believed: the engine
	// reads the stream line by line, and a line that starts with { is taken
	// for a record.
	for _, line := range strings.Split(stderr, "\n") {
		require.False(t, strings.HasPrefix(line, "{"),
			"stderr carried a line that starts a JSON record: %q", line)
	}
	require.NotContains(t, stderr, `"mode":"allow"`, "the forged decision text reached stderr")

	var records []record
	sc := bufio.NewScanner(&stdout)
	for sc.Scan() {
		var r record
		require.NoError(t, json.Unmarshal(sc.Bytes(), &r))
		records = append(records, r)
	}
	require.Len(t, records, 1, "the decision stream holds the sidecar's own record and nothing else")
	require.Equal(t, "decision", records[0].Event)
	require.Equal(t, path+forged, records[0].Path, "the path is carried inside the record, escaped")
}

// Pagination
// A limit or an offset of math.MaxInt64 is a request for a page. Before the
// fix, start+limit overflowed for any offset above zero, the slice bound went
// negative and the handler panicked.
func TestSupabaseStorage_ListingsAnswerAHugeLimitOrOffset(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	for _, name := range []string{"pg-a", "pg-b", "pg-c"} {
		sbMakeBucket(t, s, name, true)
	}
	const huge = "9223372036854775807"
	bucketCount := func(q url.Values) int {
		t.Helper()
		resp := sbCall(s, http.MethodGet, "/bucket", nil, q, nil)
		require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
		var list []map[string]any
		sbJSONBody(t, resp, &list)
		return len(list)
	}
	require.Equal(t, 3, bucketCount(url.Values{"limit": {huge}}))
	require.Equal(t, 0, bucketCount(url.Values{"offset": {huge}}))
	require.Equal(t, 2, bucketCount(url.Values{"offset": {"1"}, "limit": {huge}}))
	require.Equal(t, 0, bucketCount(url.Values{"offset": {huge}, "limit": {huge}}))
	require.Equal(t, 3, bucketCount(url.Values{"limit": {"1000000"}}), "a limit over the cap is clamped, not refused")

	sbMakeBucket(t, s, "pg-obj", true)
	for _, p := range []string{"1.txt", "2.txt", "3.txt"} {
		require.Equal(t, http.StatusOK, sbPut(t, s, "pg-obj", p, []byte("x"), "text/plain").Status)
	}
	objectCount := func(offset, limit int64) int {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"prefix": "", "offset": offset, "limit": limit})
		resp := sbCall(s, http.MethodPost, "/object/list/pg-obj", nil, nil, body)
		require.Equal(t, http.StatusOK, resp.Status, "%s", resp.Body)
		var out []map[string]any
		sbJSONBody(t, resp, &out)
		return len(out)
	}
	require.Equal(t, 2, objectCount(1, math.MaxInt64))
	require.Equal(t, 3, objectCount(0, math.MaxInt64))
	require.Equal(t, 0, objectCount(math.MaxInt64, 10))
	require.Equal(t, 0, objectCount(math.MaxInt64, math.MaxInt64))
}

func TestSupabaseStorage_PageBoundsAndParamsStaySane(t *testing.T) {
	t.Parallel()
	cases := []struct{ n, offset, limit, start, end int }{
		{3, 1, math.MaxInt, 1, 3},
		{3, math.MaxInt, math.MaxInt, 3, 3},
		{3, -5, 2, 0, 2},
		{3, 0, 0, 0, 3},
		{3, 1, 1, 1, 2},
		{1500, 0, 5000, 0, 1000},
	}
	for _, c := range cases {
		start, end := pageBounds(c.n, c.offset, c.limit)
		require.Equal(t, [2]int{c.start, c.end}, [2]int{start, end}, "pageBounds%+v", c)
	}
	limit, offset, err := pageParams("9223372036854775807", "9223372036854775807", 100)
	require.NoError(t, err)
	require.Equal(t, math.MaxInt64, limit)
	require.Equal(t, math.MaxInt64, offset)
	_, _, err = pageParams("9223372036854775808", "", 100)
	require.Error(t, err, "a number past int64 is refused, not wrapped")
}

// A panic while answering
// panicBody panics when the adapter reads the request body. It is the injected
// fault: a request that takes the handler down, as a bug in it would.
type panicBody struct{}

func (panicBody) Read([]byte) (int, error) { panic("SENTINEL-PANIC-VALUE") }

func TestSupabaseStorage_APanicIsAnInternalErrorAndTheSidecarLives(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest(http.MethodPost, "https://panic.supabase.co/storage/v1/object/p/x", nil)
	req.Body = io.NopCloser(panicBody{})
	var wire bytes.Buffer
	rec := &record{}
	serveSupabaseStorage(&wire, req, rec)

	require.Equal(t, http.StatusInternalServerError, rec.Status)
	parsed, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(wire.Bytes())), req)
	require.NoError(t, err)
	defer func() { _ = parsed.Body.Close() }()
	require.Equal(t, http.StatusInternalServerError, parsed.StatusCode)
	body, err := io.ReadAll(parsed.Body)
	require.NoError(t, err)
	var e struct {
		StatusCode string `json:"statusCode"`
		Message    string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(body, &e), "the 500 is a Storage error body")
	require.Equal(t, "500", e.StatusCode)
	require.NotContains(t, string(body), "SENTINEL-PANIC-VALUE", "the panic value is not written to the client")
	require.NotContains(t, rec.Error, "SENTINEL-PANIC-VALUE", "the panic value is not written to the record")

	// The process keeps serving: the shared store still answers.
	require.Equal(t, http.StatusOK, sharedSupaStorage().Handle(supaRequest{
		Method: http.MethodGet, Path: supaBasePath + "/bucket",
	}).Status)
}

// Multipart non-file parts
func TestSupabaseStorage_MultipartNonFilePartsAreBoundedAndRefusedWith413(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "mpb", true)
	post := func(name string, extra map[string]string) supaResponse {
		h, body := sbMultipart(t, "file", []byte("x"), extra)
		return sbCall(s, http.MethodPost, "/object/mpb/"+name, h, nil, body)
	}

	// cacheControl: 1 KiB is accepted, one byte more is a 413.
	require.Equal(t, http.StatusOK, post("cc-ok", map[string]string{"cacheControl": strings.Repeat("c", 1024)}).Status)
	sbError(t, post("cc-big", map[string]string{"cacheControl": strings.Repeat("c", 1025)}),
		http.StatusRequestEntityTooLarge, "The cacheControl part is over its 1024 byte limit")

	// metadata: 64 KiB of JSON is accepted, one byte more is a 413.
	meta := func(n int) string { return `{"k":"` + strings.Repeat("a", n-8) + `"}` }
	require.Equal(t, http.StatusOK, post("md-ok", map[string]string{"metadata": meta(64 << 10)}).Status)
	sbError(t, post("md-big", map[string]string{"metadata": meta(64<<10 + 1)}),
		http.StatusRequestEntityTooLarge, "The metadata part is over its 65536 byte limit")
	require.Equal(t, http.StatusNotFound, sbCall(s, http.MethodGet, "/object/mpb/md-big", nil, nil, nil).Status,
		"a refused upload stores nothing")
}

func TestSupabaseStorage_MultipartNonFilePartsAreChargedToTheStoreAndTheObject(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "acct", true)

	// The file is 3 bytes. Its part content type is application/octet-stream
	// (24), cacheControl is 4 and metadata 7: the store holds 38.
	h, body := sbMultipart(t, "file", []byte("abc"), map[string]string{"cacheControl": "3600", "metadata": `{"a":1}`})
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPost, "/object/acct/f.txt", h, nil, body).Status)
	require.Equal(t, int64(3+24+4+7), sbTotal(s))

	// An upsert with a plain body replaces the object, and its charge with it:
	// 2 bytes of data, text/plain (10) and the default cache control (12).
	up := http.Header{"Content-Type": {"text/plain"}, "X-Upsert": {"true"}}
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPost, "/object/acct/f.txt", up, nil, []byte("zz")).Status)
	require.Equal(t, int64(2+10+12), sbTotal(s))

	require.Equal(t, http.StatusOK, sbCall(s, http.MethodDelete, "/object/acct/f.txt", nil, nil, nil).Status)
	require.Equal(t, int64(0), sbTotal(s))

	// The object ceiling counts the charged size, so a file just under the
	// ceiling with 1 KiB of cacheControl is over it.
	big := make([]byte, supaMaxObjectBytes-100)
	h2, body2 := sbMultipart(t, "file", big, map[string]string{"cacheControl": strings.Repeat("c", 1024)})
	sbError(t, sbCall(s, http.MethodPost, "/object/acct/big.bin", h2, nil, body2),
		http.StatusRequestEntityTooLarge, "The object exceeded the maximum allowed size")
	require.Equal(t, int64(0), sbTotal(s))
}

// sbMultipartWithType builds a multipart body whose file part carries the
// given content type.
func sbMultipartWithType(t *testing.T, contentType string, data []byte) (http.Header, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	hdr := textproto.MIMEHeader{}
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="upload.bin"`)
	hdr.Set("Content-Type", contentType)
	part, err := w.CreatePart(hdr)
	require.NoError(t, err)
	_, err = part.Write(data)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	h := http.Header{}
	h.Set("Content-Type", w.FormDataContentType())
	return h, buf.Bytes()
}

// nestedMetadata returns a JSON object nested depth levels deep, padded with
// a string so that its length is exactly n bytes.
func nestedMetadata(depth, n int) string {
	wrap := depth - 1
	prefix := strings.Repeat(`{"a":`, wrap)
	suffix := strings.Repeat("}", wrap)
	inner := `{"v":"`
	fixed := len(prefix) + len(inner) + len(`"}`) + len(suffix)
	return prefix + inner + strings.Repeat("p", n-fixed) + `"}` + suffix
}

// The part content type, the raw Content-Type and Cache-Control headers are
// stored strings, so each is bounded at 1 KiB and counted in the charge.
func TestSupabaseStorage_StoredStringsAreBoundedAndCharged(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "strs", true)

	long := strings.Repeat("t", 1025)
	h, body := sbMultipartWithType(t, long, []byte("x"))
	sbError(t, sbCall(s, http.MethodPost, "/object/strs/ct-big", h, nil, body),
		http.StatusRequestEntityTooLarge, "The Content-Type part is over its 1024 byte limit")
	raw := http.Header{"Content-Type": {long}}
	sbError(t, sbCall(s, http.MethodPost, "/object/strs/raw-ct-big", raw, nil, []byte("x")),
		http.StatusRequestEntityTooLarge, "The Content-Type part is over its 1024 byte limit")
	cc := http.Header{"Content-Type": {"text/plain"}, "Cache-Control": {strings.Repeat("c", 1025)}}
	sbError(t, sbCall(s, http.MethodPost, "/object/strs/cc-big", cc, nil, []byte("x")),
		http.StatusRequestEntityTooLarge, "The Cache-Control part is over its 1024 byte limit")
	require.Equal(t, int64(0), sbTotal(s), "refused uploads store nothing")

	h, body = sbMultipartWithType(t, strings.Repeat("t", 1024), []byte("x"))
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPost, "/object/strs/ct-ok", h, nil, body).Status)
	require.Equal(t, int64(1+1024+12), sbTotal(s), "data, content type and the default cache control")
}

// Metadata is stored as the client sent it, and its length is the charge.
func TestSupabaseStorage_NestedMetadataNearTheBoundIsStoredAndCharged(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "nest", true)

	doc := nestedMetadata(16, 64<<10)
	require.Len(t, doc, 64<<10)
	h, body := sbMultipart(t, "file", []byte("x"), map[string]string{"metadata": doc})
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPost, "/object/nest/deep.json", h, nil, body).Status)

	s.mu.Lock()
	stored := s.objects["nest/deep.json"]
	s.mu.Unlock()
	require.Equal(t, doc, string(stored.metadata), "the document is kept exactly as sent")
	require.Equal(t, int64(len(doc)), stored.overhead-(12+24), "the charge names the stored length")
	require.Equal(t, int64(1)+stored.overhead, sbTotal(s))

	resp := sbCall(s, http.MethodGet, "/object/info/nest/deep.json", nil, nil, nil)
	require.Equal(t, http.StatusOK, resp.Status)
	require.Contains(t, string(resp.Body), `"metadata":`+doc, "objectInfo writes the document as stored")

	// Seventeen levels is refused as a bad request, whatever its length.
	h, body = sbMultipart(t, "file", []byte("x"), map[string]string{"metadata": nestedMetadata(17, 200)})
	sbError(t, sbCall(s, http.MethodPost, "/object/nest/too-deep.json", h, nil, body),
		http.StatusBadRequest, "metadata nests deeper than 16 levels")
}

func TestSupabaseStorage_MetadataKeysAndShapeAreChecked(t *testing.T) {
	t.Parallel()
	s := sbStore(t)
	sbMakeBucket(t, s, "keys", true)
	key := func(n int) string { return `{"` + strings.Repeat("k", n) + `":1}` }

	h, body := sbMultipart(t, "file", []byte("x"), map[string]string{"metadata": key(256)})
	require.Equal(t, http.StatusOK, sbCall(s, http.MethodPost, "/object/keys/ok", h, nil, body).Status)

	h, body = sbMultipart(t, "file", []byte("x"), map[string]string{"metadata": key(257)})
	sbError(t, sbCall(s, http.MethodPost, "/object/keys/long", h, nil, body),
		http.StatusBadRequest, "a metadata key is over 256 bytes")

	nested := `{"ok":{"` + strings.Repeat("k", 257) + `":1}}`
	h, body = sbMultipart(t, "file", []byte("x"), map[string]string{"metadata": nested})
	sbError(t, sbCall(s, http.MethodPost, "/object/keys/nested", h, nil, body),
		http.StatusBadRequest, "a metadata key is over 256 bytes")

	h, body = sbMultipart(t, "file", []byte("x"), map[string]string{"metadata": `[1,2]`})
	sbError(t, sbCall(s, http.MethodPost, "/object/keys/array", h, nil, body),
		http.StatusBadRequest, "metadata is not a JSON object")

	raw := http.Header{"X-Metadata": {base64.StdEncoding.EncodeToString([]byte(nestedMetadata(17, 200)))}}
	sbError(t, sbCall(s, http.MethodPost, "/object/keys/raw-deep", raw, nil, []byte("x")),
		http.StatusBadRequest, "metadata nests deeper than 16 levels")
	big := http.Header{"X-Metadata": {base64.StdEncoding.EncodeToString([]byte(nestedMetadata(16, 64<<10+1)))}}
	sbError(t, sbCall(s, http.MethodPost, "/object/keys/raw-big", big, nil, []byte("x")),
		http.StatusRequestEntityTooLarge, "The x-metadata part is over its 65536 byte limit")
}
