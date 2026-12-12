package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Supabase Storage, answered inside the sidecar.
//
// This is the one exception to the rule in emulate.go that Antifailure writes
// no emulators. The official image, supabase/storage-api, could not be wired
// as an emulator container. It needs a Postgres with a `postgres` role and the
// Supabase roles, which the docker provider's Postgres does not have. It needs
// a JWT secret shared with the application's keys, and the application presents
// production-signed keys that a container could not verify. And the emulator
// registry has no way to hand a container the environment's database address
// or a generated secret. So the storage surface is answered here, by a small
// in-memory store that needs none of that. The sentinel address
// "inproc:supabase-storage" in the sidecar's route table is never dialled.
//
// What it answers is the Storage API the supabase-js and supabase-py clients
// call. What it does NOT do is listed in the registration in pkg/emulator, and
// every route it has no answer for returns 501 rather than a plausible guess.
//
// Three deliberate simplifications, each because a stricter version would
// break the unmodified application for no gain inside an environment:
//
//   - Keys are not verified. The application may present production's key.
//     It is not stored, logged or sent anywhere: this route is answered in
//     process and the sentinel address is never dialled. Nothing refuses such
//     a key before this is reached, on purpose, because a key of this shape
//     is also the environment's own branch key and a refusal would break
//     every Supabase environment. What keeps production's key from a real
//     host is the egress policy: the host scope of a Supabase branch, or the
//     default block on every other Supabase route. The role claim of a JWT is read WITHOUT checking its signature, so
//     service_role may read a private bucket and any other caller reads only
//     public buckets. Supabase's current opaque keys are recognised by their
//     published prefix, because they carry no role to read: sb_secret_ is
//     service_role and sb_publishable_ is anon, and the key value is never
//     logged or stored.
//   - Uploads, moves and deletes are accepted from any caller, because row
//     level security policies are not emulated.
//   - Signed URL tokens are signed with a key generated when the sidecar
//     starts. They are valid only against this sidecar, which is the only
//     place that checks them.
//
// The core is http-free: Handle takes a parsed request and returns a response,
// so every route is unit-testable. serveSupabaseStorage at the bottom is the
// adapter that writes the response to the raw connection the way serveEmulated
// writes every other one.

const (
	supaBasePath = "/storage/v1"

	supaMaxObjectBytes   = 64 << 20  // 64 MiB per object, the largest one the emulator will hold.
	supaMaxTotalBytes    = 256 << 20 // 256 MiB across every object.
	supaMaxBuckets       = 1000
	supaMaxObjects       = 100000
	supaMaxPathBytes     = 1024
	supaMaxSignSeconds   = 365 * 24 * 60 * 60
	supaUploadTTL        = 2 * time.Hour
	supaMaxMimeTypes     = 100                            // maximum entries in a bucket's allowed_mime_types list.
	supaMaxMimeTypeBytes = 256                            // maximum bytes per allowed_mime_types entry.
	supaMaxJSONBodyBytes = 1 << 20                        // 1 MiB for non-upload JSON bodies.
	supaLargeBodyBytes   = supaMaxObjectBytes + (1 << 20) // ~65 MiB for object upload bodies.
)

// compactStrings returns a compact copy of the input slice. It returns nil
// for a nil input. Otherwise it allocates a new slice of the same length and
// clones each string so the result does not share backing arrays with the
// input.
func compactStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.Clone(s)
	}
	return out
}

// checkMimeTypes validates a bucket's allowed_mime_types list against the
// emulator's bounds. It is called before taking the store lock so a refused
// create or update leaves the bucket unchanged. An empty list and a missing
// field are accepted as they are today; a null value is handled by the caller
// and is not passed here.
func checkMimeTypes(list []string) *supaResponse {
	if len(list) > supaMaxMimeTypes {
		r := supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request",
			"allowed_mime_types holds more than 100 entries")
		return &r
	}
	for _, entry := range list {
		if len(entry) > supaMaxMimeTypeBytes {
			r := supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request",
				"an allowed_mime_types entry is longer than 256 bytes")
			return &r
		}
	}
	return nil
}

// supaBodyLimit returns the body size limit for a method and path. It mirrors
// the dispatch in route and routeObject exactly. A reserved first segment
// (list, move, copy, sign, upload, public, authenticated, info) takes its
// small route only when routeObject's own conditions hold for that method and
// segment count. Otherwise routeObject falls through to the direct object
// routes, where the first segment is a bucket name. So the large limit
// (supaLargeBodyBytes) applies to POST and PUT on /storage/v1/object/{bucket}/
// {path...}, including a bucket named like a reserved word, and to PUT on
// /storage/v1/object/upload/sign/{bucket}/{path...} (signedUpload). Everything
// else gets the small limit (supaMaxJSONBodyBytes).
//
// This function and routeObject must be changed together. If a route's
// conditions change there, change them here too.
func supaBodyLimit(method, path string) int64 {
	rest, ok := strings.CutPrefix(path, supaBasePath)
	if !ok || (rest != "" && rest[0] != '/') {
		return supaMaxJSONBodyBytes
	}
	segs := splitSegments(rest)
	if len(segs) < 2 || segs[0] != "object" {
		return supaMaxJSONBodyBytes
	}
	rel := segs[1:] // the slice routeObject receives

	switch rel[0] {
	case "list-v2":
		return supaMaxJSONBodyBytes
	case "list":
		if len(rel) == 2 && method == http.MethodPost {
			return supaMaxJSONBodyBytes
		}
	case "move", "copy":
		if len(rel) == 1 && method == http.MethodPost {
			return supaMaxJSONBodyBytes
		}
	case "sign":
		if len(rel) >= 2 && method == http.MethodPost {
			return supaMaxJSONBodyBytes
		}
		if len(rel) >= 3 && method == http.MethodGet {
			return supaMaxJSONBodyBytes
		}
	case "upload":
		if len(rel) >= 4 && rel[1] == "sign" {
			switch method {
			case http.MethodPut:
				return supaLargeBodyBytes
			case http.MethodPost:
				return supaMaxJSONBodyBytes
			}
		}
	case "public", "authenticated":
		if len(rel) >= 3 && (method == http.MethodGet || method == http.MethodHead) {
			return supaMaxJSONBodyBytes
		}
	case "info":
		if len(rel) >= 3 && method == http.MethodGet {
			return supaMaxJSONBodyBytes
		}
	}

	// Direct object routes: rel[0] is the bucket.
	if len(rel) == 1 {
		// A prefix delete carries a JSON body; otherwise it is a 404.
		return supaMaxJSONBodyBytes
	}
	if method == http.MethodPost || method == http.MethodPut {
		return supaLargeBodyBytes
	}
	return supaMaxJSONBodyBytes
}

// supaStorage is one emulated Storage service. Every field is guarded by mu
// except key, which is written once in newSupaStorage and only read after.
type supaStorage struct {
	mu         sync.Mutex
	buckets    map[string]*supaBucket
	objects    map[string]*supaObject // keyed "bucket/path"
	totalBytes int64
	key        []byte
	now        func() time.Time
}

type supaBucket struct {
	id               string
	public           bool
	fileSizeLimit    int64
	allowedMimeTypes []string
	createdAt        time.Time
	updatedAt        time.Time
}

type supaObject struct {
	id           string
	bucket       string
	path         string
	data         []byte
	contentType  string
	cacheControl string
	etag         string
	metadata     json.RawMessage
	overhead     int64
	createdAt    time.Time
	updatedAt    time.Time
}

// supaRequest is one storage call, already read off the wire.
type supaRequest struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte
}

// supaResponse is the answer to one storage call.
type supaResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

// newSupaStorage returns an empty store. The store writes nothing to any log.
// The sidecar's decision record already carries the method, the path and the
// status of every call, JSON-encoded, so a call never writes a line of its
// own. A line of its own would carry the application's path into the stream
// the engine parses, where a newline in the path is a forged record.
func newSupaStorage() *supaStorage {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		// Without randomness no token can be signed safely, and the sidecar
		// must not start with a predictable signing key.
		panic("supabase storage: no randomness for the signing key: " + err.Error())
	}
	return &supaStorage{
		buckets: map[string]*supaBucket{},
		objects: map[string]*supaObject{},
		key:     key,
		now:     time.Now,
	}
}

var (
	supaOnce     sync.Once
	supaInstance *supaStorage
)

// sharedSupaStorage returns the one store this sidecar process answers from.
// A sidecar serves one environment, so one store per process is one per
// environment, and a second store would hold a different set of buckets than
// the one the application wrote to.
func sharedSupaStorage() *supaStorage {
	supaOnce.Do(func() { supaInstance = newSupaStorage() })
	return supaInstance
}

// Handle answers one call. It never panics on a malformed request: every
// decoding failure is a 400 in the Storage error shape.
func (s *supaStorage) Handle(req supaRequest) supaResponse {
	// Check body size before routing. This bounds callers that bypass the
	// adapter (tests, other callers) to the same limits serveSupabaseStorage
	// enforces.
	limit := supaBodyLimit(req.Method, req.Path)
	if int64(len(req.Body)) > limit {
		var msg string
		if limit == supaLargeBodyBytes {
			msg = "The object exceeded the maximum allowed size"
		} else {
			msg = "The request body exceeded the maximum allowed size"
		}
		return supaErr(http.StatusRequestEntityTooLarge, "EntityTooLarge", "EntityTooLarge", msg)
	}
	return s.route(req)
}

func (s *supaStorage) route(req supaRequest) supaResponse {
	rest, ok := strings.CutPrefix(req.Path, supaBasePath)
	if !ok || (rest != "" && rest[0] != '/') {
		return supaErr(http.StatusNotFound, "NotFound", "not_found", "Not found")
	}
	segs := splitSegments(rest)
	if len(segs) == 0 {
		return supaErr(http.StatusNotFound, "NotFound", "not_found", "Not found")
	}
	switch segs[0] {
	case "bucket":
		return s.routeBucket(req, segs[1:])
	case "object":
		return s.routeObject(req, segs[1:])
	case "upload":
		if len(segs) > 1 && segs[1] == "resumable" {
			return supaNotImplemented("Resumable (TUS) upload")
		}
	case "render":
		return supaNotImplemented("Image transformation")
	case "s3":
		return supaNotImplemented("The S3 protocol")
	case "vector", "vectors":
		return supaNotImplemented("Vector storage")
	case "iceberg":
		return supaNotImplemented("Iceberg tables")
	}
	return supaErr(http.StatusNotFound, "NotFound", "not_found", "Not found")
}

func (s *supaStorage) routeBucket(req supaRequest, segs []string) supaResponse {
	m := req.Method
	switch {
	case len(segs) == 0 && m == http.MethodPost:
		return s.createBucket(req.Body)
	case len(segs) == 0 && m == http.MethodGet:
		return s.listBuckets(req.Query)
	case len(segs) == 1 && m == http.MethodGet:
		return s.getBucket(segs[0])
	case len(segs) == 1 && m == http.MethodPut:
		return s.updateBucket(segs[0], req.Body)
	case len(segs) == 1 && m == http.MethodDelete:
		return s.deleteBucket(segs[0])
	case len(segs) == 2 && segs[1] == "empty" && m == http.MethodPost:
		return s.emptyBucket(segs[0])
	}
	return supaErr(http.StatusNotFound, "NotFound", "not_found", "Not found")
}

// routeObject and supaBodyLimit must be changed together: supaBodyLimit
// sizes each body by these same conditions.
func (s *supaStorage) routeObject(req supaRequest, segs []string) supaResponse {
	if len(segs) == 0 {
		return supaErr(http.StatusNotFound, "NotFound", "not_found", "Not found")
	}
	m := req.Method
	switch segs[0] {
	case "list-v2":
		return supaNotImplemented("Listing objects with list-v2")
	case "list":
		if len(segs) == 2 && m == http.MethodPost {
			return s.listObjects(req, segs[1])
		}
	case "move":
		if len(segs) == 1 && m == http.MethodPost {
			return s.moveOrCopy(req.Body, true)
		}
	case "copy":
		if len(segs) == 1 && m == http.MethodPost {
			return s.moveOrCopy(req.Body, false)
		}
	case "sign":
		switch {
		case len(segs) == 2 && m == http.MethodPost:
			return s.signMany(req, segs[1])
		case len(segs) >= 3 && m == http.MethodPost:
			return s.signOne(req, segs[1], join(segs[2:]))
		case len(segs) >= 3 && m == http.MethodGet:
			return s.signedDownload(req, segs[1], join(segs[2:]))
		}
	case "upload":
		if len(segs) >= 4 && segs[1] == "sign" {
			bucket, path := segs[2], join(segs[3:])
			switch m {
			case http.MethodPost:
				return s.createUploadURL(bucket, path)
			case http.MethodPut:
				return s.signedUpload(req, bucket, path)
			}
		}
	case "public", "authenticated":
		if len(segs) >= 3 && (m == http.MethodGet || m == http.MethodHead) {
			return s.download(req, segs[1], join(segs[2:]), segs[0])
		}
	case "info":
		if len(segs) >= 3 && m == http.MethodGet {
			if (segs[1] == "public" || segs[1] == "authenticated") && len(segs) >= 4 {
				return s.objectInfo(req, segs[2], join(segs[3:]), segs[1])
			}
			return s.objectInfo(req, segs[1], join(segs[2:]), "")
		}
	}

	// The direct object routes: /object/{bucket}/{path}.
	bucket := segs[0]
	if len(segs) == 1 {
		if m == http.MethodDelete {
			return s.deletePrefixes(bucket, req.Body)
		}
		return supaErr(http.StatusNotFound, "NotFound", "not_found", "Not found")
	}
	path := join(segs[1:])
	switch m {
	case http.MethodPost:
		return s.upload(req, bucket, path)
	case http.MethodPut:
		return s.overwrite(req, bucket, path)
	case http.MethodGet, http.MethodHead:
		return s.download(req, bucket, path, "")
	case http.MethodDelete:
		return s.deleteObject(bucket, path)
	}
	return supaErr(http.StatusNotFound, "NotFound", "not_found", "Not found")
}

// Buckets
type supaBucketJSON struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Owner            string   `json:"owner"`
	Public           bool     `json:"public"`
	Type             string   `json:"type"`
	FileSizeLimit    *int64   `json:"file_size_limit"`
	AllowedMimeTypes []string `json:"allowed_mime_types"`
	CreatedAt        string   `json:"created_at"`
	UpdatedAt        string   `json:"updated_at"`
}

func bucketJSON(b *supaBucket) supaBucketJSON {
	out := supaBucketJSON{
		ID:               b.id,
		Name:             b.id,
		Owner:            "",
		Public:           b.public,
		Type:             "STANDARD",
		AllowedMimeTypes: b.allowedMimeTypes,
		CreatedAt:        supaTime(b.createdAt),
		UpdatedAt:        supaTime(b.updatedAt),
	}
	if b.fileSizeLimit > 0 {
		limit := b.fileSizeLimit
		out.FileSizeLimit = &limit
	}
	return out
}

func (s *supaStorage) createBucket(body []byte) supaResponse {
	var in struct {
		ID               string   `json:"id"`
		Name             string   `json:"name"`
		Public           bool     `json:"public"`
		FileSizeLimit    int64    `json:"file_size_limit"`
		AllowedMimeTypes []string `json:"allowed_mime_types"`
	}
	if err := decodeJSON(body, &in); err != nil {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "Invalid JSON body")
	}
	if in.ID != "" && in.Name != "" && in.ID != in.Name {
		return supaErr(http.StatusBadRequest, "InvalidBucketName", "invalid_request", "Bucket id and name must match")
	}
	id := in.ID
	if id == "" {
		id = in.Name
	}
	if !validBucketID(id) {
		return supaErr(http.StatusBadRequest, "InvalidBucketName", "invalid_request", "Invalid bucket name")
	}
	if in.FileSizeLimit < 0 {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "file_size_limit cannot be negative")
	}
	if err := checkMimeTypes(in.AllowedMimeTypes); err != nil {
		return *err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.buckets[id]; exists {
		return supaErr(http.StatusConflict, "Duplicate", "Duplicate", "The resource already exists")
	}
	if len(s.buckets) >= supaMaxBuckets {
		return supaErr(http.StatusInsufficientStorage, "QuotaExceeded", "quota_exceeded", "Bucket limit reached")
	}
	now := s.now().UTC()
	s.buckets[id] = &supaBucket{
		id:               id,
		public:           in.Public,
		fileSizeLimit:    in.FileSizeLimit,
		allowedMimeTypes: compactStrings(in.AllowedMimeTypes),
		createdAt:        now,
		updatedAt:        now,
	}
	return supaJSON(http.StatusOK, map[string]string{"name": id})
}

func (s *supaStorage) listBuckets(q url.Values) supaResponse {
	limit, offset, err := pageParams(q.Get("limit"), q.Get("offset"), 100)
	if err != nil {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "limit and offset must be numbers")
	}
	column := q.Get("sortColumn")
	desc := strings.EqualFold(q.Get("sortOrder"), "desc")
	search := strings.ToLower(q.Get("search"))

	s.mu.Lock()
	defer s.mu.Unlock()
	var rows []*supaBucket
	for _, b := range s.buckets {
		if search != "" && !strings.Contains(strings.ToLower(b.id), search) {
			continue
		}
		rows = append(rows, b)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		var c int
		switch column {
		case "created_at":
			c = a.createdAt.Compare(b.createdAt)
		case "updated_at":
			c = a.updatedAt.Compare(b.updatedAt)
		default:
			c = strings.Compare(a.id, b.id)
		}
		if c == 0 {
			c = strings.Compare(a.id, b.id)
		}
		if desc {
			return c > 0
		}
		return c < 0
	})
	start, end := pageBounds(len(rows), offset, limit)
	out := make([]supaBucketJSON, 0, end-start)
	for _, b := range rows[start:end] {
		out = append(out, bucketJSON(b))
	}
	return supaJSON(http.StatusOK, out)
}

func (s *supaStorage) getBucket(id string) supaResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.buckets[id]
	if !ok {
		return supaErrBucketNotFound()
	}
	return supaJSON(http.StatusOK, bucketJSON(b))
}

func (s *supaStorage) updateBucket(id string, body []byte) supaResponse {
	// Read as a map so that an absent field keeps its value, which a struct
	// cannot tell apart from a zero the client meant.
	var raw map[string]json.RawMessage
	if err := decodeJSON(body, &raw); err != nil {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "Invalid JSON body")
	}
	var public *bool
	var limit *int64
	var mimes *[]string
	var clearLimit, clearMimes bool
	if v, ok := raw["public"]; ok {
		var p bool
		if err := json.Unmarshal(v, &p); err != nil {
			return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "public must be true or false")
		}
		public = &p
	}
	if v, ok := raw["file_size_limit"]; ok {
		if string(v) == "null" {
			clearLimit = true
		} else {
			var n int64
			if err := json.Unmarshal(v, &n); err != nil || n < 0 {
				return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "file_size_limit must be a positive number")
			}
			limit = &n
		}
	}
	if v, ok := raw["allowed_mime_types"]; ok {
		if string(v) == "null" {
			clearMimes = true
		} else {
			var list []string
			if err := json.Unmarshal(v, &list); err != nil {
				return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "allowed_mime_types must be a list")
			}
			mimes = &list
		}
	}
	if mimes != nil {
		if err := checkMimeTypes(*mimes); err != nil {
			return *err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.buckets[id]
	if !ok {
		return supaErrBucketNotFound()
	}
	if public != nil {
		b.public = *public
	}
	switch {
	case clearLimit:
		b.fileSizeLimit = 0
	case limit != nil:
		b.fileSizeLimit = *limit
	}
	switch {
	case clearMimes:
		b.allowedMimeTypes = nil
	case mimes != nil:
		b.allowedMimeTypes = *mimes
	}
	b.updatedAt = s.now().UTC()
	return supaJSON(http.StatusOK, map[string]string{"message": "Successfully updated"})
}

func (s *supaStorage) emptyBucket(id string) supaResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.buckets[id]; !ok {
		return supaErrBucketNotFound()
	}
	for key, obj := range s.objects {
		if obj.bucket == id {
			s.totalBytes -= obj.charged()
			delete(s.objects, key)
		}
	}
	return supaJSON(http.StatusOK, map[string]string{"message": "Successfully emptied"})
}

func (s *supaStorage) deleteBucket(id string) supaResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.buckets[id]; !ok {
		return supaErrBucketNotFound()
	}
	for _, obj := range s.objects {
		if obj.bucket == id {
			return supaErr(http.StatusConflict, "BucketNotEmpty", "Conflict", "The bucket you tried to delete is not empty")
		}
	}
	delete(s.buckets, id)
	return supaJSON(http.StatusOK, map[string]string{"message": "Successfully deleted"})
}

// Uploads
// supaUpload is one object's bytes and the metadata a client sent with them.
// metadata is the document exactly as the client sent it, validated and copied.
// overhead is the byte count of every string and document stored with the
// object: the content type, the cache control and the metadata. It is charged to the object
// and to the store's total, so a client cannot park unbounded bytes beside a
// small file.
type supaUpload struct {
	data         []byte
	contentType  string
	cacheControl string
	metadata     json.RawMessage
	overhead     int64
}

// Bounds on the non-file parts of a multipart upload. Each is read through a
// limit, so a part cannot grow past it, and a part over its bound is refused
// with a 413 in the Storage error shape.
const (
	supaMaxCacheControlBytes = 1 << 10  // 1 KiB
	supaMaxMetadataBytes     = 64 << 10 // 64 KiB
)

// supaMaxContentTypeBytes bounds a stored content type, from a part or a header.
const supaMaxContentTypeBytes = 1 << 10 // 1 KiB

// supaPartTooLarge names the multipart part that went over its bound.
type supaPartTooLarge struct {
	part  string
	limit int
}

func (e supaPartTooLarge) Error() string {
	return fmt.Sprintf("The %s part is over its %d byte limit", e.part, e.limit)
}

// uploadFailure is the response for an upload body that parseUpload refused.
func uploadFailure(err error) supaResponse {
	var tooLarge supaPartTooLarge
	if errors.As(err, &tooLarge) {
		return supaErr(http.StatusRequestEntityTooLarge, "EntityTooLarge", "EntityTooLarge", tooLarge.Error())
	}
	return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", err.Error())
}

// parseUpload reads the three shapes an SDK sends. A multipart body carries
// the file in a part named "" (supabase-js, from a Blob) or "file" (the
// released supabase-py), and cacheControl and metadata as fields. Any other
// body is the object itself, with its own Content-Type, Cache-Control and an
// optional base64 x-metadata header. Every string and document kept with the
// object is bounded, and counted in its overhead.
func parseUpload(h http.Header, body []byte) (supaUpload, error) {
	up := supaUpload{
		contentType:  "application/octet-stream",
		cacheControl: "max-age=3600",
	}
	if cc := h.Get("Cache-Control"); cc != "" {
		if len(cc) > supaMaxCacheControlBytes {
			return up, supaPartTooLarge{part: "Cache-Control", limit: supaMaxCacheControlBytes}
		}
		up.cacheControl = cc
	}
	ct := h.Get("Content-Type")
	mediaType, params, err := mime.ParseMediaType(ct)
	if err == nil && strings.HasPrefix(mediaType, "multipart/") {
		return parseMultipartUpload(up, params["boundary"], body)
	}
	if ct != "" {
		if len(ct) > supaMaxContentTypeBytes {
			return up, supaPartTooLarge{part: "Content-Type", limit: supaMaxContentTypeBytes}
		}
		up.contentType = ct
	}
	up.data = body
	if meta := h.Get("x-metadata"); meta != "" {
		raw, err := base64.StdEncoding.DecodeString(meta)
		if err != nil {
			return up, errors.New("x-metadata is not base64")
		}
		if len(raw) > supaMaxMetadataBytes {
			return up, supaPartTooLarge{part: "x-metadata", limit: supaMaxMetadataBytes}
		}
		kept, err := checkMetadata(raw)
		if err != nil {
			return up, err
		}
		up.metadata = kept
	}
	up.overhead = up.storedBytes()
	return up, nil
}

// storedBytes is what the non-file strings and documents of an upload cost.
func (u supaUpload) storedBytes() int64 {
	return int64(len(u.contentType) + len(u.cacheControl) + len(u.metadata))
}

func parseMultipartUpload(up supaUpload, boundary string, body []byte) (supaUpload, error) {
	if boundary == "" {
		return up, errors.New("multipart body has no boundary")
	}
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	haveFile := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return up, errors.New("multipart body is malformed")
		}
		switch part.FormName() {
		case "", "file":
			if haveFile {
				continue
			}
			data, err := io.ReadAll(io.LimitReader(part, supaMaxObjectBytes+1))
			if err != nil {
				return up, errors.New("multipart body is malformed")
			}
			ctype := part.Header.Get("Content-Type")
			if ctype == "" {
				ctype = "application/octet-stream"
			}
			if len(ctype) > supaMaxContentTypeBytes {
				return up, supaPartTooLarge{part: "Content-Type", limit: supaMaxContentTypeBytes}
			}
			haveFile = true
			up.data = data
			up.contentType = ctype
		case "cacheControl":
			data, err := readBoundedPart(part, supaMaxCacheControlBytes, "cacheControl")
			if err != nil {
				return up, err
			}
			up.cacheControl = string(data)
		case "metadata":
			data, err := readBoundedPart(part, supaMaxMetadataBytes, "metadata")
			if err != nil {
				return up, err
			}
			kept, err := checkMetadata(data)
			if err != nil {
				return up, err
			}
			up.metadata = kept
		}
	}
	if !haveFile {
		return up, errors.New("multipart body has no file part")
	}
	up.overhead = up.storedBytes()
	return up, nil
}

// readBoundedPart reads one non-file part through a limit one byte past its
// bound. A part that reaches that byte is over the bound, and is refused
// without its remaining bytes being read into memory.
func readBoundedPart(part *multipart.Part, limit int, name string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
	if err != nil {
		return nil, errors.New("multipart body is malformed")
	}
	if len(data) > limit {
		return nil, supaPartTooLarge{part: name, limit: limit}
	}
	return data, nil
}

// Metadata documents
const (
	supaMaxMetadataDepth    = 16
	supaMaxMetadataKeyBytes = 256
)

var (
	errMetadataNotObject  = errors.New("metadata is not a JSON object")
	errMetadataTooDeep    = errors.New("metadata nests deeper than 16 levels")
	errMetadataKeyTooLong = errors.New("a metadata key is over 256 bytes")
)

// checkMetadata validates a metadata document and returns an exact copy of
// it. The document must be a JSON object, nest no deeper than
// supaMaxMetadataDepth, and have no key longer than supaMaxMetadataKeyBytes at
// any level. The check streams tokens and keeps no decoded value, so a
// document cannot cost more memory to hold than its length is charged.
func checkMetadata(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, errMetadataNotObject
	}
	type frame struct {
		object  bool // the container is an object
		keyNext bool // an object's next token is a key
	}
	var stack []frame
	valueDone := func() {
		if n := len(stack); n > 0 && stack[n-1].object {
			stack[n-1].keyNext = true
		}
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errMetadataNotObject
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				valueDone()
				stack = append(stack, frame{object: v == '{', keyNext: v == '{'})
				if len(stack) > supaMaxMetadataDepth {
					return nil, errMetadataTooDeep
				}
			default:
				stack = stack[:len(stack)-1]
				valueDone()
			}
		case string:
			if n := len(stack); n > 0 && stack[n-1].object && stack[n-1].keyNext {
				if len(v) > supaMaxMetadataKeyBytes {
					return nil, errMetadataKeyTooLong
				}
				stack[n-1].keyNext = false
			} else {
				valueDone()
			}
		default:
			valueDone()
		}
	}
	out := make([]byte, len(trimmed))
	copy(out, trimmed)
	return out, nil
}

// storedMetadata is the metadata document as the client sent it, or an empty
// object when it sent none. It is written as stored, never decoded and encoded
// again.
func storedMetadata(o *supaObject) json.RawMessage {
	if len(o.metadata) == 0 {
		return json.RawMessage("{}")
	}
	return o.metadata
}

// storeLocked writes one object. The caller holds s.mu.
//
// mustExist is the overwrite route: it answers 404 for an object that is not
// there. Otherwise an existing object is a 409 unless upsert is set, which is
// the default for every SDK.
func (s *supaStorage) storeLocked(
	bucket, path string, up supaUpload, upsert, mustExist bool,
) (*supaObject, *supaResponse) {
	b, ok := s.buckets[bucket]
	if !ok {
		r := supaErrBucketNotFound()
		return nil, &r
	}
	// The bucket's limit is on the file. The object's ceiling and the store's
	// total are on everything stored with it, the non-file parts included.
	size := int64(len(up.data))
	charged := size + up.overhead
	if charged > supaMaxObjectBytes || (b.fileSizeLimit > 0 && size > b.fileSizeLimit) {
		r := supaErr(http.StatusRequestEntityTooLarge, "EntityTooLarge", "EntityTooLarge",
			"The object exceeded the maximum allowed size")
		return nil, &r
	}
	if len(b.allowedMimeTypes) > 0 && !mimeAllowed(b.allowedMimeTypes, up.contentType) {
		// The application's own MIME type is not echoed back. The bucket and
		// the object name are the only application data an error repeats.
		r := supaErr(http.StatusUnsupportedMediaType, "InvalidMimeType", "invalid_mime_type",
			"The MIME type of this object is not allowed in this bucket")
		return nil, &r
	}

	key := bucket + "/" + path
	old, exists := s.objects[key]
	if mustExist && !exists {
		r := supaErrObjectNotFound()
		return nil, &r
	}
	if exists && !upsert && !mustExist {
		r := supaErr(http.StatusConflict, "Duplicate", "Duplicate", "The resource already exists")
		return nil, &r
	}
	if !exists && len(s.objects) >= supaMaxObjects {
		r := supaErr(http.StatusInsufficientStorage, "QuotaExceeded", "quota_exceeded", "Object limit reached")
		return nil, &r
	}
	var oldSize int64
	if exists {
		oldSize = old.charged()
	}
	if s.totalBytes-oldSize+charged > supaMaxTotalBytes {
		r := supaErr(http.StatusInsufficientStorage, "QuotaExceeded", "quota_exceeded", "Storage quota exceeded")
		return nil, &r
	}

	now := s.now().UTC()
	obj := &supaObject{
		id:           newUUID(),
		bucket:       bucket,
		path:         path,
		data:         up.data,
		contentType:  up.contentType,
		cacheControl: up.cacheControl,
		etag:         supaETag(up.data),
		metadata:     up.metadata,
		overhead:     up.overhead,
		createdAt:    now,
		updatedAt:    now,
	}
	if exists {
		obj.createdAt = old.createdAt
	}
	s.objects[key] = obj
	s.totalBytes += charged - oldSize
	return obj, nil
}

func (s *supaStorage) upload(req supaRequest, bucket, path string) supaResponse {
	if !validPath(path) {
		return supaErrInvalidPath()
	}
	up, err := parseUpload(req.Header, req.Body)
	if err != nil {
		return uploadFailure(err)
	}
	upsert := strings.EqualFold(req.Header.Get("x-upsert"), "true")
	s.mu.Lock()
	defer s.mu.Unlock()
	obj, failed := s.storeLocked(bucket, path, up, upsert, false)
	if failed != nil {
		return *failed
	}
	return supaJSON(http.StatusOK, map[string]string{"Id": obj.id, "Key": obj.bucket + "/" + obj.path})
}

func (s *supaStorage) overwrite(req supaRequest, bucket, path string) supaResponse {
	if !validPath(path) {
		return supaErrInvalidPath()
	}
	up, err := parseUpload(req.Header, req.Body)
	if err != nil {
		return uploadFailure(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	obj, failed := s.storeLocked(bucket, path, up, true, true)
	if failed != nil {
		return *failed
	}
	return supaJSON(http.StatusOK, map[string]string{"Id": obj.id, "Key": obj.bucket + "/" + obj.path})
}

// createUploadURL is POST /object/upload/sign/{bucket}/{path}. It issues a
// token a client can PUT the bytes with, without holding the application's
// key. It checks that the bucket exists, and not the object, which a signed
// upload is allowed to create.
func (s *supaStorage) createUploadURL(bucket, path string) supaResponse {
	if !validPath(path) {
		return supaErrInvalidPath()
	}
	s.mu.Lock()
	_, ok := s.buckets[bucket]
	s.mu.Unlock()
	if !ok {
		return supaErrBucketNotFound()
	}
	token := s.signToken(bucket+"/"+path, "upload", s.now().Add(supaUploadTTL))
	return supaJSON(http.StatusOK, map[string]string{
		"url":   "/object/upload/sign/" + escapeKey(bucket+"/"+path) + "?token=" + token,
		"token": token,
	})
}

func (s *supaStorage) signedUpload(req supaRequest, bucket, path string) supaResponse {
	if err := s.verifyToken(req.Query.Get("token"), bucket+"/"+path, "upload"); err != nil {
		return tokenError(err)
	}
	if !validPath(path) {
		return supaErrInvalidPath()
	}
	up, err := parseUpload(req.Header, req.Body)
	if err != nil {
		return uploadFailure(err)
	}
	upsert := strings.EqualFold(req.Header.Get("x-upsert"), "true")
	s.mu.Lock()
	defer s.mu.Unlock()
	obj, failed := s.storeLocked(bucket, path, up, upsert, false)
	if failed != nil {
		return *failed
	}
	return supaJSON(http.StatusOK, map[string]string{"Key": obj.bucket + "/" + obj.path})
}

// charged is the number of bytes an object takes from the store's budget: its
// data and the non-file parts that were stored with it.
func (o *supaObject) charged() int64 {
	return int64(len(o.data)) + o.overhead
}

// Listing and metadata
type supaEntry struct {
	Name           string         `json:"name"`
	ID             *string        `json:"id"`
	UpdatedAt      *string        `json:"updated_at"`
	CreatedAt      *string        `json:"created_at"`
	LastAccessedAt *string        `json:"last_accessed_at"`
	Metadata       *supaEntryMeta `json:"metadata"`
}

type supaEntryMeta struct {
	ETag           string `json:"eTag"`
	Size           int64  `json:"size"`
	Mimetype       string `json:"mimetype"`
	CacheControl   string `json:"cacheControl"`
	LastModified   string `json:"lastModified"`
	ContentLength  int64  `json:"contentLength"`
	HTTPStatusCode int    `json:"httpStatusCode"`
}

// listRow is one line of a listing before it is paged: a file, or a folder
// synthesised from the slashes in the names below the prefix.
type listRow struct {
	name   string
	folder bool
	obj    *supaObject
}

func (r listRow) updated() time.Time {
	if r.obj == nil {
		return time.Time{}
	}
	return r.obj.updatedAt
}

func (r listRow) created() time.Time {
	if r.obj == nil {
		return time.Time{}
	}
	return r.obj.createdAt
}

func (s *supaStorage) listObjects(req supaRequest, bucket string) supaResponse {
	var in struct {
		Prefix string `json:"prefix"`
		Limit  int    `json:"limit"`
		Offset int    `json:"offset"`
		SortBy struct {
			Column string `json:"column"`
			Order  string `json:"order"`
		} `json:"sortBy"`
		Search string `json:"search"`
	}
	if err := decodeJSON(req.Body, &in); err != nil {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "Invalid JSON body")
	}
	if in.Limit < 0 || in.Offset < 0 {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "limit and offset cannot be negative")
	}
	prefix := strings.TrimPrefix(in.Prefix, "/")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if prefix != "" && !validPath(strings.TrimSuffix(prefix, "/")) {
		return supaErrInvalidPath()
	}
	limit := in.Limit
	if limit == 0 {
		limit = 100
	}
	column := in.SortBy.Column
	desc := strings.EqualFold(in.SortBy.Order, "desc")
	search := strings.ToLower(in.Search)
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.buckets[bucket]
	if !ok {
		return supaErrBucketNotFound()
	}
	if !canRead(b, callerRole(req.Header)) {
		return supaErrBucketNotFound()
	}
	var rows []listRow
	folders := map[string]bool{}
	for _, obj := range s.objects {
		if obj.bucket != bucket || !strings.HasPrefix(obj.path, prefix) {
			continue
		}
		rest := obj.path[len(prefix):]
		if rest == "" {
			continue
		}
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			folder := rest[:i]
			if folders[folder] {
				continue
			}
			folders[folder] = true
			if search == "" || strings.Contains(strings.ToLower(folder), search) {
				rows = append(rows, listRow{name: folder, folder: true})
			}
			continue
		}
		if search == "" || strings.Contains(strings.ToLower(rest), search) {
			rows = append(rows, listRow{name: rest, obj: obj})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if desc {
			a, b = b, a
		}
		var c int
		switch column {
		case "updated_at":
			c = a.updated().Compare(b.updated())
		case "created_at":
			c = a.created().Compare(b.created())
		default:
			c = strings.Compare(a.name, b.name)
		}
		if c == 0 {
			c = strings.Compare(a.name, b.name)
		}
		return c < 0
	})

	start, end := pageBounds(len(rows), in.Offset, limit)
	out := make([]supaEntry, 0, end-start)
	for _, r := range rows[start:end] {
		if r.folder {
			out = append(out, supaEntry{Name: r.name})
			continue
		}
		id := r.obj.id
		updated := supaTime(r.obj.updatedAt)
		created := supaTime(r.obj.createdAt)
		out = append(out, supaEntry{
			Name:           r.name,
			ID:             &id,
			UpdatedAt:      &updated,
			CreatedAt:      &created,
			LastAccessedAt: &updated,
			Metadata: &supaEntryMeta{
				ETag:           r.obj.etag,
				Size:           int64(len(r.obj.data)),
				Mimetype:       r.obj.contentType,
				CacheControl:   r.obj.cacheControl,
				LastModified:   supaTime(r.obj.updatedAt),
				ContentLength:  int64(len(r.obj.data)),
				HTTPStatusCode: http.StatusOK,
			},
		})
	}
	return supaJSON(http.StatusOK, out)
}

func (s *supaStorage) download(req supaRequest, bucket, path, mode string) supaResponse {
	if !validPath(path) {
		return supaErrInvalidPath()
	}
	role := callerRole(req.Header)
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.buckets[bucket]
	if !ok {
		return supaErrBucketNotFound()
	}
	// The public route answers only from a public bucket for anyone. The
	// others answer from a private bucket only for service_role, which is
	// how the application's own server reads what its users uploaded.
	if mode == "public" {
		if !b.public {
			return supaErrBucketNotFound()
		}
	} else if !canRead(b, role) {
		return supaErrBucketNotFound()
	}
	obj, ok := s.objects[bucket+"/"+path]
	if !ok {
		return supaErrObjectNotFound()
	}
	return objectResponse(req, obj, "")
}

func (s *supaStorage) signedDownload(req supaRequest, bucket, path string) supaResponse {
	if err := s.verifyToken(req.Query.Get("token"), bucket+"/"+path, "download"); err != nil {
		return tokenError(err)
	}
	if !validPath(path) {
		return supaErrInvalidPath()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.buckets[bucket]; !ok {
		return supaErrBucketNotFound()
	}
	obj, ok := s.objects[bucket+"/"+path]
	if !ok {
		return supaErrObjectNotFound()
	}
	disposition := ""
	if values, ok := req.Query["download"]; ok {
		name := ""
		if len(values) > 0 {
			name = values[0]
		}
		if name == "" || name == "true" {
			name = path[strings.LastIndexByte(path, '/')+1:]
		}
		disposition = `attachment; filename="` + headerSafe(strings.ReplaceAll(name, `"`, "")) + `"`
	}
	return objectResponse(req, obj, disposition)
}

func objectResponse(req supaRequest, obj *supaObject, disposition string) supaResponse {
	size := int64(len(obj.data))
	h := http.Header{}
	h.Set("Content-Type", obj.contentType)
	h.Set("Cache-Control", obj.cacheControl)
	h.Set("ETag", obj.etag)
	h.Set("Last-Modified", obj.updatedAt.UTC().Format(http.TimeFormat))
	h.Set("Accept-Ranges", "bytes")
	if disposition != "" {
		h.Set("Content-Disposition", disposition)
	}
	start, end, partial, ok := parseByteRange(req.Header.Get("Range"), size)
	if !ok {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		h.Set("Content-Length", "0")
		return supaResponse{Status: http.StatusRequestedRangeNotSatisfiable, Header: h}
	}
	status := http.StatusOK
	body := obj.data
	if partial {
		status = http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		body = obj.data[start : end+1]
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	if req.Method == http.MethodHead {
		return supaResponse{Status: status, Header: h}
	}
	return supaResponse{Status: status, Header: h, Body: body}
}

// parseByteRange reads one "bytes=" range against a body of size bytes. ok is
// false only for a range that cannot be satisfied, which is the one case that
// is an error. A range the emulator does not implement, several ranges or a
// malformed one, is ignored and the whole object is sent, which RFC 9110
// allows.
func parseByteRange(header string, size int64) (start, end int64, partial, ok bool) {
	full := func() (int64, int64, bool, bool) { return 0, size - 1, false, true }
	if header == "" {
		return full()
	}
	spec, found := strings.CutPrefix(header, "bytes=")
	if !found || strings.Contains(spec, ",") {
		return full()
	}
	first, last, _ := strings.Cut(spec, "-")
	if first == "" {
		n, err := strconv.ParseInt(last, 10, 64)
		if err != nil || n <= 0 {
			return full()
		}
		if size == 0 {
			return 0, 0, false, false
		}
		if n > size {
			n = size
		}
		return size - n, size - 1, true, true
	}
	from, err := strconv.ParseInt(first, 10, 64)
	if err != nil || from < 0 {
		return full()
	}
	to := size - 1
	if last != "" {
		to, err = strconv.ParseInt(last, 10, 64)
		if err != nil || to < from {
			return full()
		}
		if to >= size {
			to = size - 1
		}
	}
	if from >= size || size == 0 {
		return 0, 0, false, false
	}
	return from, to, true, true
}

func (s *supaStorage) objectInfo(req supaRequest, bucket, path, mode string) supaResponse {
	if !validPath(path) {
		return supaErrInvalidPath()
	}
	role := callerRole(req.Header)
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.buckets[bucket]
	if !ok {
		return supaErrBucketNotFound()
	}
	if mode == "public" {
		if !b.public {
			return supaErrBucketNotFound()
		}
	} else if !canRead(b, role) {
		return supaErrBucketNotFound()
	}
	obj, ok := s.objects[bucket+"/"+path]
	if !ok {
		return supaErrObjectNotFound()
	}
	return supaJSON(http.StatusOK, map[string]any{
		"id":               obj.id,
		"name":             obj.path,
		"version":          obj.id,
		"bucket_id":        obj.bucket,
		"size":             len(obj.data),
		"content_type":     obj.contentType,
		"cache_control":    obj.cacheControl,
		"content_encoding": nil,
		"etag":             obj.etag,
		"metadata":         storedMetadata(obj),
		"last_modified":    supaTime(obj.updatedAt),
		"created_at":       supaTime(obj.createdAt),
		"archived_at":      nil,
		"is_delete_marker": false,
		"is_versioned":     false,
	})
}

// Deleting, moving and copying
func (s *supaStorage) deleteObject(bucket, path string) supaResponse {
	if !validPath(path) {
		return supaErrInvalidPath()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.buckets[bucket]; !ok {
		return supaErrBucketNotFound()
	}
	// Deleting an object that is already gone succeeds. That is what the
	// SDKs expect from a delete, and it makes a retried call safe.
	if obj, ok := s.objects[bucket+"/"+path]; ok {
		s.totalBytes -= obj.charged()
		delete(s.objects, bucket+"/"+path)
	}
	return supaJSON(http.StatusOK, map[string]string{"message": "Successfully deleted"})
}

type supaDeleted struct {
	Name     string `json:"name"`
	BucketID string `json:"bucket_id"`
	ID       string `json:"id"`
}

func (s *supaStorage) deletePrefixes(bucket string, body []byte) supaResponse {
	var in struct {
		Prefixes []string `json:"prefixes"`
	}
	if err := decodeJSON(body, &in); err != nil {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "Invalid JSON body")
	}
	for _, p := range in.Prefixes {
		if !validPath(p) {
			return supaErrInvalidPath()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.buckets[bucket]; !ok {
		return supaErrBucketNotFound()
	}
	out := make([]supaDeleted, 0, len(in.Prefixes))
	for _, p := range in.Prefixes {
		key := bucket + "/" + p
		obj, ok := s.objects[key]
		if !ok {
			continue
		}
		s.totalBytes -= obj.charged()
		delete(s.objects, key)
		out = append(out, supaDeleted{Name: p, BucketID: bucket, ID: obj.id})
	}
	return supaJSON(http.StatusOK, out)
}

func (s *supaStorage) moveOrCopy(body []byte, move bool) supaResponse {
	var in struct {
		BucketID          string `json:"bucketId"`
		SourceKey         string `json:"sourceKey"`
		DestinationKey    string `json:"destinationKey"`
		DestinationBucket string `json:"destinationBucket"`
	}
	if err := decodeJSON(body, &in); err != nil {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "Invalid JSON body")
	}
	dstBucket := in.DestinationBucket
	if dstBucket == "" {
		dstBucket = in.BucketID
	}
	if !validBucketID(in.BucketID) || !validBucketID(dstBucket) {
		return supaErr(http.StatusBadRequest, "InvalidBucketName", "invalid_request", "Invalid bucket name")
	}
	if !validPath(in.SourceKey) || !validPath(in.DestinationKey) {
		return supaErrInvalidPath()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.buckets[in.BucketID]; !ok {
		return supaErrBucketNotFound()
	}
	if _, ok := s.buckets[dstBucket]; !ok {
		return supaErrBucketNotFound()
	}
	src, ok := s.objects[in.BucketID+"/"+in.SourceKey]
	if !ok {
		return supaErrObjectNotFound()
	}
	dstKey := dstBucket + "/" + in.DestinationKey
	srcKey := in.BucketID + "/" + in.SourceKey
	if move && srcKey == dstKey {
		return supaJSON(http.StatusOK, map[string]string{"message": "Successfully moved"})
	}
	if _, exists := s.objects[dstKey]; exists {
		return supaErr(http.StatusConflict, "Duplicate", "Duplicate", "The resource already exists")
	}
	size := src.charged()
	if !move {
		if len(s.objects) >= supaMaxObjects {
			return supaErr(http.StatusInsufficientStorage, "QuotaExceeded", "quota_exceeded", "Object limit reached")
		}
		if s.totalBytes+size > supaMaxTotalBytes {
			return supaErr(http.StatusInsufficientStorage, "QuotaExceeded", "quota_exceeded", "Storage quota exceeded")
		}
	}
	now := s.now().UTC()
	dst := &supaObject{
		id:           newUUID(),
		bucket:       dstBucket,
		path:         in.DestinationKey,
		data:         src.data,
		contentType:  src.contentType,
		cacheControl: src.cacheControl,
		etag:         src.etag,
		metadata:     src.metadata,
		overhead:     src.overhead,
		createdAt:    now,
		updatedAt:    now,
	}
	s.objects[dstKey] = dst
	if move {
		delete(s.objects, srcKey)
		return supaJSON(http.StatusOK, map[string]string{"message": "Successfully moved"})
	}
	s.totalBytes += size
	return supaJSON(http.StatusOK, map[string]string{"Key": dstKey})
}

// Signed URLs
// signToken issues an HS256 JWT in the shape Supabase uses: the url claim names
// the bucket and the path, and scope says which route it opens. The signing
// key never leaves the process.
func (s *supaStorage) signToken(target, scope string, exp time.Time) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{
		"url":   target,
		"iat":   s.now().Unix(),
		"exp":   exp.Unix(),
		"scope": scope,
	})
	body := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(header + "." + body))
	return header + "." + body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

var (
	errSupaSignature = errors.New("invalid signature")
	errSupaExpired   = errors.New("token expired")
)

// verifyToken checks the signature first, then the expiry, then that the token
// was issued for this path and this route. The order matters: an expiry read
// from a token that was never signed proves nothing.
func (s *supaStorage) verifyToken(token, target, scope string) error {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errSupaSignature
	}
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(got, mac.Sum(nil)) {
		return errSupaSignature
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return errSupaSignature
	}
	var claims struct {
		URL   string `json:"url"`
		Scope string `json:"scope"`
		Exp   int64  `json:"exp"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return errSupaSignature
	}
	if s.now().Unix() >= claims.Exp {
		return errSupaExpired
	}
	if claims.URL != target || claims.Scope != scope {
		return errSupaSignature
	}
	return nil
}

func tokenError(err error) supaResponse {
	if errors.Is(err, errSupaExpired) {
		return supaErr(http.StatusBadRequest, "InvalidSignature", "InvalidSignature", "The provided token has expired.")
	}
	return supaErr(http.StatusBadRequest, "InvalidSignature", "InvalidSignature", "Invalid signature")
}

type supaSignRequest struct {
	ExpiresIn int64    `json:"expiresIn"`
	Paths     []string `json:"paths"`
}

func (s *supaStorage) signOne(req supaRequest, bucket, path string) supaResponse {
	var in supaSignRequest
	if err := decodeJSON(req.Body, &in); err != nil {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "Invalid JSON body")
	}
	if in.ExpiresIn <= 0 || in.ExpiresIn > supaMaxSignSeconds {
		return supaErr(http.StatusBadRequest, "InvalidExpiry", "invalid_request", "expiresIn is out of range")
	}
	if !validPath(path) {
		return supaErrInvalidPath()
	}
	role := callerRole(req.Header)
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.buckets[bucket]
	if !ok {
		return supaErrBucketNotFound()
	}
	if !canRead(b, role) {
		return supaErrBucketNotFound()
	}
	if _, ok := s.objects[bucket+"/"+path]; !ok {
		return supaErrObjectNotFound()
	}
	token := s.signToken(bucket+"/"+path, "download", s.now().Add(time.Duration(in.ExpiresIn)*time.Second))
	return supaJSON(http.StatusOK, map[string]string{
		"signedURL": "/object/sign/" + escapeKey(bucket+"/"+path) + "?token=" + token,
	})
}

type supaSignedItem struct {
	Error     *string `json:"error"`
	Path      string  `json:"path"`
	SignedURL *string `json:"signedURL"`
}

func (s *supaStorage) signMany(req supaRequest, bucket string) supaResponse {
	var in supaSignRequest
	if err := decodeJSON(req.Body, &in); err != nil {
		return supaErr(http.StatusBadRequest, "InvalidRequest", "invalid_request", "Invalid JSON body")
	}
	if in.ExpiresIn <= 0 || in.ExpiresIn > supaMaxSignSeconds {
		return supaErr(http.StatusBadRequest, "InvalidExpiry", "invalid_request", "expiresIn is out of range")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.buckets[bucket]
	if !ok {
		return supaErrBucketNotFound()
	}
	role := callerRole(req.Header)
	if !canRead(b, role) {
		return supaErrBucketNotFound()
	}
	exp := s.now().Add(time.Duration(in.ExpiresIn) * time.Second)
	out := make([]supaSignedItem, 0, len(in.Paths))
	for _, p := range in.Paths {
		item := supaSignedItem{Path: p}
		switch {
		case !validPath(p):
			msg := "Invalid path"
			item.Error = &msg
		case s.objects[bucket+"/"+p] == nil:
			msg := "Object not found"
			item.Error = &msg
		default:
			token := s.signToken(bucket+"/"+p, "download", exp)
			signed := "/object/sign/" + escapeKey(bucket+"/"+p) + "?token=" + token
			item.SignedURL = &signed
		}
		out = append(out, item)
	}
	return supaJSON(http.StatusOK, out)
}

// Routes that are not emulated
func supaNotImplemented(what string) supaResponse {
	return supaErr(http.StatusNotImplemented, "NotImplemented", "not_implemented",
		what+" is not emulated")
}

// Helpers
// callerRole is the role the request presents. A JWT's role claim is read
// WITHOUT checking its signature, which is the design: see the header comment.
// The opaque sb_secret_ and sb_publishable_ keys carry no claim, so their
// prefix decides the role. Anything else is anonymous.
func callerRole(h http.Header) string {
	token := ""
	if auth := h.Get("Authorization"); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		token = strings.TrimSpace(auth[7:])
	}
	if token == "" {
		token = strings.TrimSpace(h.Get("apikey"))
	}
	switch {
	case strings.HasPrefix(token, "sb_secret_"):
		return "service_role"
	case strings.HasPrefix(token, "sb_publishable_"):
		return "anon"
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return ""
	}
	return claims.Role
}

// canRead is the rule the sidecar applies to a read, and the only place it is
// written. A public bucket is readable by anyone. A private one is readable by
// service_role alone.
func canRead(b *supaBucket, role string) bool {
	return b.public || role == "service_role"
}

func splitSegments(p string) []string {
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func join(segs []string) string { return strings.Join(segs, "/") }

// escapeKey escapes each segment of a bucket and path for a URL. The slashes
// between segments are kept, because they are the route.
func escapeKey(key string) string {
	segs := strings.Split(key, "/")
	for i := range segs {
		segs[i] = url.PathEscape(segs[i])
	}
	return strings.Join(segs, "/")
}

func validBucketID(id string) bool {
	if id == "" || len(id) > 100 || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// validPath refuses an empty segment and a dot or dot dot segment. The first
// keeps two spellings of one object from being two objects, and the second
// keeps a name from climbing out of its bucket in any store that treats the
// key as a file name.
func validPath(p string) bool {
	if p == "" || len(p) > supaMaxPathBytes || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// mimeAllowed matches a MIME type against a bucket's list, where a list entry
// may be "*", "*/*" or a type with a wildcard subtype such as "image/*".
func mimeAllowed(allowed []string, contentType string) bool {
	base, _, _ := strings.Cut(contentType, ";")
	base = strings.ToLower(strings.TrimSpace(base))
	for _, a := range allowed {
		a = strings.ToLower(strings.TrimSpace(a))
		switch {
		case a == "*" || a == "*/*" || a == base:
			return true
		case strings.HasSuffix(a, "/*") && strings.HasPrefix(base, strings.TrimSuffix(a, "*")):
			return true
		}
	}
	return false
}

// headerSafe strips what could end a header value early, and the quote that
// delimits a filename. The name comes from a query string, so it is the
// application's data and it must not carry a header of its own.
func headerSafe(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

func supaETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func newUUID() string {
	var b [16]byte
	// crypto/rand.Read does not return an error on any platform this runs on.
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// supaTime is the timestamp shape Supabase returns, with microseconds and an
// explicit offset, which is what the clients parse.
func supaTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000-07:00")
}

func pageParams(limit, offset string, defaultLimit int) (int, int, error) {
	l, o := defaultLimit, 0
	if limit != "" {
		n, err := strconv.Atoi(limit)
		if err != nil || n < 0 {
			return 0, 0, errors.New("bad limit")
		}
		l = n
	}
	if offset != "" {
		n, err := strconv.Atoi(offset)
		if err != nil || n < 0 {
			return 0, 0, errors.New("bad offset")
		}
		o = n
	}
	return l, o, nil
}

// supaMaxPageLimit caps one page of a listing, whatever the client asks for.
const supaMaxPageLimit = 1000

// pageBounds clamps an offset and a limit to a list of n items. An offset
// past the end is an empty page, never a panic. A limit of zero, or one above
// supaMaxPageLimit, is the cap. The comparison is written as limit < n-start,
// because start+limit overflows for a limit near math.MaxInt.
func pageBounds(n, offset, limit int) (int, int) {
	start := min(max(offset, 0), n)
	if limit <= 0 || limit > supaMaxPageLimit {
		limit = supaMaxPageLimit
	}
	end := n
	if limit < n-start {
		end = start + limit
	}
	return start, end
}

// decodeJSON reads a body that may be empty. An empty body is an empty
// object, which the callers then reject for the fields they need.
func decodeJSON(body []byte, v any) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	return json.Unmarshal(body, v)
}

func supaJSON(status int, v any) supaResponse {
	body, err := json.Marshal(v)
	if err != nil {
		return supaErr(http.StatusInternalServerError, "InternalError", "internal", "The response could not be written")
	}
	return supaResponse{Status: status, Header: supaJSONHeader(), Body: body}
}

func supaJSONHeader() http.Header {
	return http.Header{"Content-Type": {"application/json"}}
}

type supaErrorBody struct {
	StatusCode string `json:"statusCode"`
	Code       string `json:"code"`
	Error      string `json:"error"`
	Message    string `json:"message"`
}

// supaErr renders an error in the shape the Storage clients read. The status
// code is a string in the body, because that is what Supabase sends and what
// supabase-js reads.
func supaErr(status int, code, kind, message string) supaResponse {
	body, _ := json.Marshal(supaErrorBody{
		StatusCode: strconv.Itoa(status),
		Code:       code,
		Error:      kind,
		Message:    message,
	})
	return supaResponse{Status: status, Header: supaJSONHeader(), Body: body}
}

func supaErrBucketNotFound() supaResponse {
	return supaErr(http.StatusNotFound, "NoSuchBucket", "not_found", "Bucket not found")
}

func supaErrObjectNotFound() supaResponse {
	return supaErr(http.StatusNotFound, "NoSuchKey", "not_found", "Object not found")
}

func supaErrInvalidPath() supaResponse {
	return supaErr(http.StatusBadRequest, "InvalidKey", "invalid_request", "Invalid object path")
}

// The adapter
// serveSupabaseStorage answers one request for the in-process route. It is
// the counterpart of the proxy's forwarding path, and it writes the response
// the way that path writes one: as raw HTTP/1.1 to the connection.
//
// A panic anywhere in answering the request is recovered here and answered as
// a Supabase-shaped 500. The panic value is not written anywhere: it can carry
// the application's data, and the client gets a fixed message. The sidecar
// keeps serving.
func serveSupabaseStorage(w io.Writer, req *http.Request, rec *record) {
	defer func() {
		if recover() == nil {
			return
		}
		rec.Status = http.StatusInternalServerError
		rec.Error = "supabase storage: request answered with an internal error"
		resp := supaErr(http.StatusInternalServerError, "InternalError", "internal",
			"The storage request could not be answered")
		_ = writeRawResponse(w, resp.Status, resp.Header, resp.Body)
	}()
	limit := supaBodyLimit(req.Method, req.URL.Path)
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(io.LimitReader(req.Body, limit+1))
		_ = req.Body.Close()
		if err != nil {
			rec.Error = err.Error()
			writeRawStatus(w, http.StatusBadRequest, "text/plain; charset=utf-8", "Failed to read request body")
			return
		}
	}
	var resp supaResponse
	if int64(len(body)) > limit {
		var msg string
		if limit == supaLargeBodyBytes {
			msg = "The object exceeded the maximum allowed size"
		} else {
			msg = "The request body exceeded the maximum allowed size"
		}
		resp = supaErr(http.StatusRequestEntityTooLarge, "EntityTooLarge", "EntityTooLarge", msg)
	} else {
		resp = sharedSupaStorage().Handle(supaRequest{
			Method: req.Method,
			Path:   req.URL.Path,
			Query:  req.URL.Query(),
			Header: req.Header.Clone(),
			Body:   body,
		})
	}
	rec.Status = resp.Status
	out := resp.Body
	if req.Method == http.MethodHead {
		out = nil
	}
	rec.Bytes = int64(len(out))
	if err := writeRawResponse(w, resp.Status, resp.Header, out); err != nil {
		rec.Error = err.Error()
	}
}

// writeRawResponse writes an HTTP/1.1 response. A header value is stripped of
// line breaks first, because a value built from the application's data must
// never end one header and start another. Content-Length is the body's unless
// the handler set it, which a HEAD does.
func writeRawResponse(w io.Writer, status int, header http.Header, body []byte) error {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP/1.1 %d %s\r\n", status, http.StatusText(status))
	keys := make([]string, 0, len(header))
	for k := range header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range header[k] {
			fmt.Fprintf(&b, "%s: %s\r\n", k, headerSafe(v))
		}
	}
	if header.Get("Content-Length") == "" {
		fmt.Fprintf(&b, "Content-Length: %d\r\n", len(body))
	}
	b.WriteString("Connection: close\r\n\r\n")
	if _, err := io.WriteString(w, b.String()); err != nil {
		return err
	}
	if len(body) > 0 {
		_, err := w.Write(body)
		return err
	}
	return nil
}
