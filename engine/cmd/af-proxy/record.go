package main

// Recording: a copy of what a real service answered, kept for af net record.
//
// WHY THE SIDECAR AND NOT THE ENGINE. The engine never sees a response. The
// sidecar is the one place that does, so the copy is taken where the bytes
// are, and it is sanitized here, before the line is written. A secret that
// reaches the container log has already left the environment through the log
// reader, which is why nothing downstream is trusted to remove it.
//
// WHAT IS KEPT, and why it is this much and no more. The method, the path with
// its query string dropped, the status, the media type and the body. The
// request is never read: its headers can carry a credential, its query string
// can carry one, and its body can hold database content the masking layer
// hid. A fixture needs none of it to answer the same request.

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// recordBodyLimit is the most of a response a recording keeps. A larger one is
// usually a file or a listing, and a cut document is not a fixture.
const recordBodyLimit = 256 << 10

// recordsPerHost bounds how many distinct responses one host can record in one
// sidecar run, so a rule that is recorded against a chatty service cannot fill
// the log.
const recordsPerHost = 200

// recordWaitingLimit bounds the memory of the copies that wait to be cleaned, for
// an application that gets many large answers at once.
const recordWaitingLimit = 32 << 20

// recording is the event line for one kept response. The keys are the contract
// the host side reads, and ParseRecordings in the runtime decodes them.
type recording struct {
	Event       string `json:"event"`
	At          string `json:"at"`
	Host        string `json:"host"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	Body        string `json:"body"`
	Truncated   bool   `json:"truncated"`
	BodyOmitted bool   `json:"body_omitted,omitempty"`
	// Number is the one its recordingStarted line carried.
	Number uint64 `json:"number"`
}

// recordingStarted is written before the application has the end of its answer,
// and the recording follows once the copy is cleaned. A reader that finds the
// first without the second knows that a recording is still on its way.
type recordingStarted struct {
	Event  string `json:"event"`
	Number uint64 `json:"number"`
}

// recordKey is what makes two responses the same recording. The query string
// is not part of it, because a fixture does not match on one.
type recordKey struct {
	host, method, path string
	status             int
}

// recordState remembers which responses this sidecar run has recorded. It is
// zero-valued and ready to use, so a proxy built without it, as the tests build
// some, records nothing wrong.
type recordState struct {
	mu      sync.Mutex
	seen    map[recordKey]bool
	perHost map[string]int
	// started counts the recordings, under the lock of the log. waiting holds the copies that are not
	// cleaned yet, in the order their answers ended. One worker takes them, so a
	// burst of answers cannot take the whole processor from the traffic.
	started uint64
	waiting []func()
	working bool
	// held is how many bytes of copies wait or are being cleaned.
	held int
}

// hold takes room for a copy of size bytes, or says that there is none.
func (s *recordState) hold(size int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held+size > recordWaitingLimit {
		return false
	}
	s.held += size
	return true
}

// release gives the room of a copy back.
func (s *recordState) release(size int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held -= size
}

// later runs work after everything that was handed over before it, and returns
// at once.
func (s *recordState) later(work func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting = append(s.waiting, work)
	if s.working {
		return
	}
	s.working = true
	go func() {
		for {
			s.mu.Lock()
			if len(s.waiting) == 0 {
				s.working = false
				s.mu.Unlock()
				return
			}
			next := s.waiting[0]
			s.waiting[0] = nil
			s.waiting = s.waiting[1:]
			s.mu.Unlock()
			next()
		}
	}()
}

// claim reports whether a response of this shape should be recorded, and
// records the claim, so two concurrent responses of one shape do not both do it.
func (s *recordState) claim(k recordKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[recordKey]bool{}
		s.perHost = map[string]int{}
	}
	if s.seen[k] || s.perHost[k.host] >= recordsPerHost {
		return false
	}
	s.seen[k] = true
	s.perHost[k.host]++
	return true
}

// recordResponse arranges for a copy of resp to be kept, when the decision asks
// for one. It replaces resp.Body with a reader that passes every byte through
// unchanged and keeps a bounded copy as it goes, so the application receives
// exactly what the origin sent, compressed or not.
//
// Recording is allowed only on allow and sandbox, the two modes that make a real
// call. The manifest refuses record on any other mode, and this check holds the
// same line for a decision that somehow carries it anyway.
func (p *proxy) recordResponse(d policy.Decision, host, method, path string, resp *http.Response) {
	// A pack is made of what the application asks, so what a page asks is left out.
	if p.parent != nil || !d.Record || (d.Mode != schema.ModeAllow && d.Mode != schema.ModeSandbox) {
		return
	}
	key := recordKey{host: strings.ToLower(host), method: method, path: path, status: resp.StatusCode}
	if !p.records.claim(key) {
		return
	}
	mediaType := strings.ToLower(mediaTypeOf(resp.Header.Get("Content-Type")))
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	gzipped := encoding == "gzip" || encoding == "x-gzip"
	keep := keptMediaType(mediaType) && (encoding == "" || encoding == "identity" || gzipped)

	resp.Body = &recordingBody{
		ReadCloser: resp.Body,
		p:          p,
		ev: recording{
			Event: "recording", Host: key.host, Method: method, Path: mockpack.SanitizeHostPath(key.host, path),
			Status: resp.StatusCode, ContentType: mediaType,
		},
		keep:    keep,
		gzipped: gzipped,
	}
}

// recordingBody is the response body, with a copy kept alongside it. It emits
// the event once, when the body ends, when it is closed early, or when the copy
// reaches its limit.
type recordingBody struct {
	io.ReadCloser
	p       *proxy
	ev      recording
	keep    bool
	gzipped bool
	raw     bytes.Buffer
	// count is how many bytes the body held, kept or not. It is what separates
	// an empty body from one that was left out.
	count int64
	done  bool
}

func (b *recordingBody) Read(buf []byte) (int, error) {
	n, err := b.ReadCloser.Read(buf)
	b.observe(buf[:n])
	switch {
	case err == io.EOF:
		b.finish(false)
	case err != nil:
		b.finish(true)
	}
	return n, err
}

func (b *recordingBody) Close() error {
	b.finish(true)
	return b.ReadCloser.Close()
}

// observe copies a chunk into the kept buffer, up to one byte past the limit,
// which is how a body that is exactly at the limit is told apart from a longer
// one. Reaching that byte ends the recording as truncated.
func (b *recordingBody) observe(chunk []byte) {
	if b.done || len(chunk) == 0 {
		return
	}
	b.count += int64(len(chunk))
	if !b.keep {
		return
	}
	if room := recordBodyLimit + 1 - b.raw.Len(); len(chunk) > room {
		b.raw.Write(chunk[:room])
		b.finish(true)
		return
	}
	b.raw.Write(chunk)
	if b.raw.Len() > recordBodyLimit {
		b.finish(true)
	}
}

// finish says that a recording has started and leaves the rest to the worker. It
// runs once. The application is reading this body, and cleaning a large copy can
// take seconds, so none of that happens here.
func (b *recordingBody) finish(truncated bool) {
	if b.done {
		return
	}
	b.done = true
	ev := b.ev
	ev.At = time.Now().UTC().Format(time.RFC3339Nano)
	ev.Truncated = truncated
	ev.BodyOmitted = !b.keep && b.count > 0

	// Nothing writes to the copy once done is set, so the worker has it alone.
	raw, keep, gzipped, some := b.raw.Bytes(), b.keep, b.gzipped, b.count > 0
	size := len(raw)
	if keep && !b.p.records.hold(size) {
		// Left out, and the recording says so.
		raw, keep, ev.BodyOmitted = nil, false, true
	}
	// The buffer goes with the work, not with a body the application may keep open.
	b.raw = bytes.Buffer{}
	ev.Number = b.p.startRecording()
	b.p.records.later(func() {
		if keep {
			defer b.p.records.release(size)
			body, ok, cut := decodedCopy(raw, gzipped)
			ev.Truncated = ev.Truncated || cut
			if !ok {
				ev.BodyOmitted = some
			} else {
				clean, _ := mockpack.Sanitize(ev.ContentType, body)
				ev.Body = string(clean)
				// A copy that could not be cleaned is dropped whole. Said here, or it
				// would read as a service that answered with nothing.
				ev.BodyOmitted = len(clean) == 0 && len(body) > 0 && !ev.Truncated
			}
		}
		b.p.emitRecording(ev)
	})
}

// decodedCopy returns the body a recording keeps. A gzip body is decoded, and the
// decoded copy is capped as the plain one is. ok is false when a gzip body is
// not gzip at all, in which case nothing is kept. cut is set when the decoded
// copy was longer than the limit or the compressed copy ended early.
func decodedCopy(raw []byte, gzipped bool) (body []byte, ok, cut bool) {
	if !gzipped {
		if len(raw) > recordBodyLimit {
			return raw[:recordBodyLimit], true, true
		}
		return raw, true, false
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, false, false
	}
	// A compressed copy that ends early is the normal result of a body cut at
	// the limit, and a corrupt one is kept as far as it decodes, both marked
	// truncated rather than dropped.
	data, err := io.ReadAll(io.LimitReader(zr, recordBodyLimit+1))
	if len(data) > recordBodyLimit {
		return data[:recordBodyLimit], true, true
	}
	return data, true, err != nil
}

// keptMediaType reports whether a response of this media type is kept. These are
// the types the sanitizer can read structurally: plain text, JSON, XML, form
// encoding, server-sent events and newline-delimited JSON. Anything else, HTML
// included, is left out, so a fixture never answers with a body it could not
// check.
func keptMediaType(mediaType string) bool {
	switch {
	case mediaType == "text/plain", mediaType == "text/xml", mediaType == "text/event-stream",
		mediaType == "application/json",
		strings.HasSuffix(mediaType, "+json"),
		mediaType == "application/xml",
		strings.HasSuffix(mediaType, "+xml"),
		mediaType == "application/x-www-form-urlencoded",
		mediaType == "application/x-ndjson", mediaType == "application/ndjson",
		mediaType == "application/jsonl", mediaType == "application/x-jsonlines":
		return true
	}
	return false
}

// startRecording writes the line that announces a recording and returns its number.
func (p *proxy) startRecording() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.records.started++
	if err := p.out.Encode(recordingStarted{Event: "recording_started", Number: p.records.started}); err != nil {
		p.logFailed = true
	}
	return p.records.started
}

// emitRecording writes a recording line to the decision log's stream, under the
// same lock as the decisions, so the lines never interleave by byte.
func (p *proxy) emitRecording(ev recording) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.out.Encode(ev); err != nil {
		p.logFailed = true
	}
}
