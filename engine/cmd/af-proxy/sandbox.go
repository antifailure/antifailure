package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/internal/policy"
	"github.com/antifailure/antifailure/engine/pkg/livekey"
)

// Sandbox mode swaps the credential and lets the request through to the
// provider's own sandbox.
//
// It is the mode that runs a billing flow end to end. Stripe's sandbox charges
// nothing and behaves like Stripe, which is worth more than any mock, so where
// a provider offers one it is used.
//
// The swap happens here rather than in the application's configuration for a
// reason worth stating: an application configured with a sandbox key is an
// application somebody can misconfigure. An environment that replaces the
// credential on the way out is one where the mistake cannot be made, because
// whatever the application sends is discarded before it leaves.

// tripwire refuses a request carrying a credential that works against
// production.
//
// This runs on every allowed request, in every mode, and it is a refusal
// rather than a redaction. Redaction protects the logs. This protects the
// customer whose card would have been charged.
func (p *proxy) tripwire(req *http.Request, host string) ([]livekey.Finding, error) {
	found := livekey.ScanHeaders(req.Header)
	if len(found) > 0 {
		return found, nil
	}
	// The query string carries them more often than it should, and a key in a
	// URL is a key in every access log between here and the origin.
	if q := req.URL.RawQuery; q != "" {
		if f := livekey.Scan(q, "the query string"); len(f) > 0 {
			return f, nil
		}
		decoded, err := url.QueryUnescape(q)
		if err != nil {
			return nil, fmt.Errorf("invalid query encoding: %w", err)
		}
		if f := livekey.Scan(decoded, "the decoded query string"); len(f) > 0 {
			return f, nil
		}
	}
	_ = host
	if req.Body == nil {
		return nil, nil
	}
	// gRPC bodies are bidirectional streams. Reading to EOF here waits for a
	// response the upstream cannot send until forwarding begins. Metadata is
	// still covered by the header and query checks above.
	if strings.HasPrefix(strings.ToLower(req.Header.Get("Content-Type")), "application/grpc") {
		return nil, nil
	}
	const maxBody = 8 << 20
	data, err := io.ReadAll(io.LimitReader(req.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("reading request body: %w", err)
	}
	if len(data) > maxBody {
		return nil, fmt.Errorf("request body exceeds credential inspection limit")
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	if f := livekey.Scan(string(data), "the request body"); len(f) > 0 {
		return f, nil
	}
	mediaType, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil && req.Header.Get("Content-Type") != "" {
		return nil, fmt.Errorf("invalid content type: %w", err)
	}
	switch mediaType {
	case "application/x-www-form-urlencoded":
		decoded, err := url.QueryUnescape(string(data))
		if err != nil {
			return nil, fmt.Errorf("invalid form encoding: %w", err)
		}
		return livekey.Scan(decoded, "the decoded form body"), nil
	case "application/json":
		var value any
		if err := json.Unmarshal(data, &value); err != nil {
			return nil, fmt.Errorf("invalid JSON body: %w", err)
		}
		encoded, _ := json.Marshal(value)
		return livekey.Scan(string(encoded), "the decoded JSON body"), nil
	case "multipart/form-data":
		reader := multipart.NewReader(bytes.NewReader(data), params["boundary"])
		for {
			part, err := reader.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("invalid multipart body: %w", err)
			}
			contents, err := io.ReadAll(part)
			if err != nil {
				return nil, fmt.Errorf("reading multipart part: %w", err)
			}
			if f := livekey.Scan(string(contents), "multipart field "+part.FormName()); len(f) > 0 {
				return f, nil
			}
		}
	}
	return nil, nil
}

// refuseLiveCredential writes the refusal for a tripped wire.
//
// It says what kind of credential it was and where it was, and never what it
// was. A message that echoed the key back would put it in the logs of the
// thing refusing it.
func refusalForLiveCredential(req policy.Request, found []livekey.Finding) string {
	var b strings.Builder
	b.WriteString("Antifailure refused this request because it carries a live credential.\n\n")
	b.WriteString("  " + req.String() + "\n\n")
	b.WriteString("  Found: " + livekey.Describe(found) + "\n\n")
	b.WriteString("An environment holds a copy of production data and runs unreviewed code, so a\n")
	b.WriteString("credential that can act on production must never reach it. Point this service at\n")
	b.WriteString("a test credential; if the host has a sandbox, set the rule to sandbox mode and\n")
	b.WriteString("the environment will substitute one for you.\n")
	return b.String()
}

// applySandbox replaces the credential on an outbound request.
//
// Which header to replace is decided per provider rather than generically,
// because the providers disagree: Stripe reads a bearer token, SendGrid reads
// one too, Twilio uses basic auth, and several read a header of their own
// invention. Replacing the wrong one leaves the original in place and forwards
// a request that still carries whatever the application sent.
func applySandbox(req *http.Request, host, credential string) {
	if credential == "" {
		return
	}
	switch {
	case strings.Contains(host, "stripe.com"),
		strings.Contains(host, "sendgrid.com"),
		strings.Contains(host, "resend.com"),
		strings.Contains(host, "openai.com"),
		strings.Contains(host, "anthropic.com"):
		req.Header.Set("Authorization", "Bearer "+credential)
	case strings.Contains(host, "postmarkapp.com"):
		req.Header.Set("X-Postmark-Server-Token", credential)
	case strings.Contains(host, "twilio.com"):
		// Basic auth, where the account identifier is the username. The
		// application's own username is kept, because the sandbox account is
		// still that account.
		if user, _, ok := req.BasicAuth(); ok {
			req.SetBasicAuth(user, credential)
		}
	default:
		// The common case for everything else. Both are set because a
		// provider that reads one usually ignores the other, and setting the
		// wrong one alone leaves the application's credential in place.
		req.Header.Set("Authorization", "Bearer "+credential)
		if req.Header.Get("X-Api-Key") != "" {
			req.Header.Set("X-Api-Key", credential)
		}
	}
}

// serveMock answers a request from a fixture pack, and reports whether it did.
//
// A miss is a refusal that names the request and hands back a route to paste
// in, rather than an empty 200. An application that receives nothing usually
// carries on and fails somewhere unrelated, which is the failure this mode
// exists to avoid rather than cause.
//
// The body is read for matching only up to its first megabyte. A route that
// discards its upload drains the rest and keeps none of it: the bytes are
// counted and thrown away, bounded at maxDiscardBytes so that a runaway upload
// still ends, and recorded as a count and a media type and nothing else.
//
// The TLS and transparent paths hand this the whole request and it drains
// fully. The cleartext explicit path (serveInsideTheEnvironment) truncates the
// body before it gets here, so an upload on that path counts only what it kept.
func (p *proxy) serveMock(w io.Writer, req *http.Request, host string, rec *record) bool {
	body, _ := io.ReadAll(io.LimitReader(req.Body, 1<<20))

	resp, ok := p.mocks.AnswerRequest(mockpack.Request{
		Host: host, Method: req.Method, Path: req.URL.Path,
		Query: req.URL.Query(), Header: req.Header, Body: body,
	})
	if !ok {
		_ = req.Body.Close()
		rec.Status = http.StatusNotFound
		rec.Allowed = false
		rec.Reason = "No fixture matched this request, and mock mode answers only from fixtures."
		writeRawStatus(w, http.StatusNotFound, "text/plain; charset=utf-8",
			mockMissBody(host, req))
		return true
	}

	// Drained before the connection is closed, because a closed request body
	// cannot be read again. The count includes the megabyte already read.
	if resp.Discard {
		drained, _ := io.Copy(io.Discard, io.LimitReader(req.Body, maxDiscardBytes))
		rec.RequestBytes = int64(len(body)) + drained
		rec.RequestType = mediaTypeOf(req.Header.Get("Content-Type"))
	}
	_ = req.Body.Close()

	rec.Status = resp.Status
	rec.Pack = resp.Pack
	rec.Fixture = resp.Route
	rec.Bytes = int64(len(resp.Body))

	contentType := "application/json"
	if resp.Headers["Content-Type"] != "" {
		contentType = resp.Headers["Content-Type"]
	}
	// Every other header of the route follows, Content-Type having been sent
	// as its own line above. The extras are a copy without it, so it is not
	// written twice.
	extra := make(map[string]string, len(resp.Headers))
	for name, value := range resp.Headers {
		if !strings.EqualFold(name, "Content-Type") {
			extra[name] = value
		}
	}
	writeResponseBytes(w, resp.Status, contentType, extra, resp.Body)
	return true
}

// maxDiscardBytes bounds how much of one upload is drained. Sixteen gigabytes
// is far beyond any upload a sandbox test makes, and it is a bound rather than
// no bound so that a client that never stops sending ends here.
const maxDiscardBytes = 16 << 30

// mediaTypeOf reduces a Content-Type header to what the decision record keeps
// of it: the media type with its parameters dropped, no control characters, and
// at most one hundred characters. The parameters can carry a boundary or a
// charset, and the record is not the place for either.
func mediaTypeOf(raw string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	if i := strings.IndexByte(clean, ';'); i >= 0 {
		clean = clean[:i]
	}
	clean = strings.TrimSpace(clean)
	if runes := []rune(clean); len(runes) > 100 {
		clean = string(runes[:100])
	}
	return clean
}

func mockMissBody(host string, req *http.Request) string {
	var b strings.Builder
	b.WriteString("Antifailure has no fixture for this request.\n\n")
	b.WriteString("  " + req.Method + " https://" + host + req.URL.Path + "\n\n")
	b.WriteString("This host is set to mock, which answers only from fixtures, so nothing was\n")
	b.WriteString("sent and nothing was invented. Add a route like this one to a pack and point\n")
	b.WriteString("the rule's fixtures field at it:\n\n")
	b.WriteString(mockpack.Skeleton(host, req.Method, req.URL.Path))
	b.WriteString("\n")
	return b.String()
}

func writeRawStatus(w io.Writer, status int, contentType, body string) {
	writeResponseBytes(w, status, contentType, nil, []byte(body))
}

// writeResponseBytes writes a response whose body may be binary and whose
// headers may be the route's own.
//
// Content-Length is the length of the bytes, not of a string, which is what a
// binary body needs. The extra headers go after the fixed ones in sorted order,
// so the same route always writes the same bytes. The caller keeps Content-Type
// out of extra, because it has its own line.
func writeResponseBytes(w io.Writer, status int, contentType string, extra map[string]string, body []byte) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "HTTP/1.1 %d %s\r\nContent-Type: %s\r\nX-Antifailure-Mock: true\r\n",
		status, http.StatusText(status), contentType)
	names := make([]string, 0, len(extra))
	for name := range extra {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(&b, "%s: %s\r\n", name, extra[name])
	}
	fmt.Fprintf(&b, "Content-Length: %d\r\nConnection: close\r\n\r\n", len(body))
	b.Write(body)
	// Not checked. The only reason this fails is that the client went away,
	// and there is no second place to tell it so.
	_, _ = w.Write(b.Bytes())
}
