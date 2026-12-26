// Package mockpack answers a third-party API offline.
//
// Mock is the mode for a provider with no usable sandbox, and for running with
// no network at all. The bar it has to clear is higher than it looks: an
// application talking to a mock that returns a plausible but wrong shape does
// not fail at the mock, it fails three steps later somewhere that looks like
// its own bug. So a pack answers with the provider's real shapes, and it keeps
// state, because a create followed by a read that returns nothing is not a
// mock of anything.
//
// The format is data, not code. A pack is JSON, so somebody can write one for
// a provider nobody here has heard of without compiling anything, and the
// built in packs are the same format rather than a privileged path.
//
// Everything here is the standard library, because it runs inside the sidecar,
// whose image is built with no module downloads.
package mockpack

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Pack is a set of routes for one provider.
type Pack struct {
	// Name identifies the pack in output and in the decision log.
	Name string `json:"name"`
	// Hosts are the hosts this pack answers for.
	Hosts []string `json:"hosts"`
	// Routes are matched most specific first.
	Routes []Route `json:"routes"`
	// Description is one sentence for af mock list.
	Description string `json:"description,omitempty"`
	// Sources are URLs and the date each shape was checked against, so the
	// provenance travels with the file. Ignored at runtime.
	Sources []string `json:"sources,omitempty"`
}

// Route is one request shape and the answer to it.
type Route struct {
	// Method is the HTTP method. Empty matches any.
	Method string `json:"method,omitempty"`
	// Path is the request path, where a segment of {name} matches one segment
	// and captures it, and a trailing ** matches the rest.
	Path string `json:"path"`
	// Aliases are extra paths that answer exactly like Path (same method,
	// conditions, body, headers, store/load). matchRoute tries Path then each
	// alias and keeps the best specificity; captures come from the path that
	// matched. Used so one route can serve both /v1/chat/completions and
	// Azure's /openai/deployments/{deployment}/chat/completions. Parse refuses
	// an empty alias.
	Aliases []string `json:"aliases,omitempty"`
	// Status is the HTTP status to return. Zero means 200.
	Status int `json:"status,omitempty"`
	// Body is the response, with {placeholders} filled from captures, from
	// the request body, and from the pack's state.
	Body json.RawMessage `json:"body,omitempty"`
	// Headers are added to the response.
	Headers map[string]string `json:"headers,omitempty"`
	// Store, when set, records the response under a collection so that a
	// later read can return it. This is what makes a pack stateful rather
	// than a list of canned answers.
	Store string `json:"store,omitempty"`
	// Load, when set, returns what was stored under a collection, by the id
	// captured from the path. A miss returns NotFound below.
	Load string `json:"load,omitempty"`
	// Merge, when set, applies Body over what is already stored under a
	// collection, by the id captured from the path, and stores the result. A
	// miss returns NotFound, the same as a Load.
	//
	// Store would answer the same request by REPLACING the stored object with
	// whatever the route's body happens to name, which is how cancelling a
	// subscription used to lose its customer, its period and its items: the
	// cancel route names five fields, so a read afterwards returned an object
	// with five fields. Every provider that has an update verb has this shape,
	// because an update names what changed and nothing else.
	Merge string `json:"merge,omitempty"`
	// NotFound is the response when a Load misses. It carries the provider's
	// own error shape, because an application handling a missing object
	// expects that shape and not a bare 404.
	NotFound json.RawMessage `json:"not_found,omitempty"`
	// List, when set, returns everything stored under a collection wrapped in
	// the provider's list shape.
	List string `json:"list,omitempty"`
	// When narrows a route to requests that carry the named values. A key is a
	// request body field as flatten names it ("stream", "response_format.type",
	// JSON booleans as "true" or "false"), "host" for the host the request came
	// in on (so a body field named host is never read for this key), "query.NAME"
	// for a URL query
	// parameter, "header.NAME" for a request header (case-insensitive, first
	// value), or "param.NAME" for a value the body or the query may carry, the
	// body field first. A value is "*" for present and non-empty, "prefix:X"
	// for a request value that starts with X, or anything else for an exact
	// match. Every condition must hold.
	//
	// Request headers are read for matching only. They are never stored,
	// echoed or logged.
	//
	// It exists for providers that answer one path differently by what was
	// asked: a chat endpoint that streams when stream is true and returns JSON
	// otherwise. Each condition raises the route's specificity, so a conditional
	// route beats the same route without the condition.
	When map[string]string `json:"when,omitempty"`
	// Text is the response, returned verbatim as the response bytes after the
	// placeholders are filled. It is for Server-Sent Events and other bodies
	// that are not one JSON value. {json:...} scalars are not processed here,
	// because nothing in a text body is meant to be a JSON value.
	Text string `json:"text,omitempty"`
	// BodyBase64 is the response as standard base64, decoded once at Parse and
	// returned as raw bytes with no substitution. It is for binary placeholders
	// such as audio, video and images, which no placeholder can be written into
	// without corrupting.
	BodyBase64 string `json:"body_base64,omitempty"`
	// Discard, when set, drains the rest of an upload and keeps none of it. The
	// request body is read for matching only up to its first megabyte, and the
	// remainder is counted and thrown away, so a multi-gigabyte upload is never
	// held in memory, written to the log, or hashed. The decision record says
	// how many bytes arrived and their media type, which is what an upload
	// needs to be auditable.
	//
	// A discarded upload cannot be remembered, so Discard cannot be combined
	// with a store, load, merge or list.
	Discard bool `json:"discard,omitempty"`
	// Literal answers with Body or Text exactly as written. No placeholder is
	// filled, no capture is substituted, no {json:...} scalar is rewritten and
	// the response headers are copied as they are. A recorded provider response
	// can contain brace text that is data, such as {id} in a message about a
	// template, and substitution would rewrite it on the way out.
	Literal bool `json:"literal,omitempty"`

	// binary is BodyBase64 decoded, set by Parse so that a bad pack is refused
	// once rather than failing on every request it answers.
	binary []byte
}

// Match is a route that applies to a request.
type Match struct {
	Route    Route
	Captures map[string]string
	// Specificity ranks the match; higher wins. Literal segments beat
	// placeholders, so /v1/customers/deleted beats /v1/customers/{id} and a
	// pack author does not have to think about ordering.
	Specificity int
	// pathNames are every {name} the route's path and aliases capture. A name
	// the matched path did not capture is blanked rather than left as a brace,
	// so a placeholder an alias defines does not leak into a primary answer.
	pathNames map[string]bool
}

// Engine answers requests from a set of packs and remembers what was created.
type Engine struct {
	mu    sync.Mutex
	packs []Pack
	// store holds created objects, by collection then id.
	store map[string]map[string]json.RawMessage
	// order remembers insertion order, so a list is stable rather than
	// whatever a map iteration produced.
	order map[string][]string
	// counter makes generated identifiers unique within a run.
	counter int
}

// New returns an engine over the given packs.
func New(packs []Pack) *Engine {
	return &Engine{
		packs: packs,
		store: map[string]map[string]json.RawMessage{},
		order: map[string][]string{},
	}
}

// Parse reads one pack from JSON.
func Parse(body []byte) (Pack, error) {
	var p Pack
	if err := json.Unmarshal(body, &p); err != nil {
		return p, fmt.Errorf("mockpack: %w", err)
	}
	if p.Name == "" {
		return p, fmt.Errorf("mockpack: the pack has no name")
	}
	if len(p.Routes) == 0 {
		return p, fmt.Errorf("mockpack: %s declares no routes, so it would answer nothing", p.Name)
	}
	for i := range p.Routes {
		r := &p.Routes[i]
		if err := checkRoute(p.Name, i, r); err != nil {
			return p, err
		}
	}
	return p, nil
}

// checkRoute refuses a route the engine would answer wrongly rather than
// answer as written, and decodes its binary body.
func checkRoute(pack string, i int, r *Route) error {
	if r.Path == "" {
		return fmt.Errorf("mockpack: %s route %d has no path", pack, i)
	}
	where := fmt.Sprintf("mockpack: %s route %d (%s %s)", pack, i, r.Method, r.Path)

	// respond picks one of these by a switch, so a route naming two gets
	// whichever the switch reaches first and the author never learns that
	// the other was ignored.
	var named []string
	for _, kind := range []struct{ name, value string }{
		{"store", r.Store}, {"load", r.Load}, {"list", r.List}, {"merge", r.Merge},
	} {
		if kind.value != "" {
			named = append(named, kind.name)
		}
	}
	if len(named) > 1 {
		return fmt.Errorf("%s names %s, and one route does one of them",
			where, strings.Join(named, " and "))
	}
	if (r.Load != "" || r.Merge != "") && !strings.Contains(r.Path, "{id}") {
		return fmt.Errorf("%s reads a stored object but its path captures no {id}", where)
	}

	// A route's response is one kind of body. Naming two would leave the
	// engine to pick one, and the other would be silently ignored.
	var kinds []string
	if len(r.Body) > 0 {
		kinds = append(kinds, "body")
	}
	if r.Text != "" {
		kinds = append(kinds, "text")
	}
	if r.BodyBase64 != "" {
		kinds = append(kinds, "body_base64")
	}
	if len(kinds) > 1 {
		return fmt.Errorf("%s names %s, and a route answers with one body kind",
			where, strings.Join(kinds, " and "))
	}
	if isRaw(*r) && len(named) > 0 {
		rawKind := "text"
		if r.BodyBase64 != "" {
			rawKind = "body_base64"
		}
		return fmt.Errorf("%s answers with %s, which is not a JSON object, so it cannot also %s",
			where, rawKind, named[0])
	}
	// A literal route is answered as written, so anything that fills, stores
	// or decodes its body would be ignored or would change what the author
	// wrote. Refusing the combination says so at load rather than at request.
	if r.Literal {
		if len(named) > 0 {
			return fmt.Errorf("%s is literal, so it is answered as written, and it cannot also %s",
				where, named[0])
		}
		if r.BodyBase64 != "" {
			return fmt.Errorf("%s is literal and names body_base64, which is decoded rather than answered as written",
				where)
		}
		if r.Discard {
			return fmt.Errorf("%s is literal and discards its upload, and a literal answer is never remembered",
				where)
		}
		if len(r.Body) == 0 && r.Text == "" {
			return fmt.Errorf("%s is literal but has neither a body nor text, so there is nothing to answer as written",
				where)
		}
	}
	if r.BodyBase64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(r.BodyBase64)
		if err != nil {
			return fmt.Errorf("%s has a body_base64 that is not valid standard base64: %w", where, err)
		}
		r.binary = decoded
	}

	if r.Discard && len(named) > 0 {
		return fmt.Errorf("%s discards its upload and also names %s, and an upload is never remembered",
			where, named[0])
	}

	for key := range r.When {
		if key == "" {
			return fmt.Errorf("%s has an empty when key, so its condition would test nothing", where)
		}
		for _, kind := range []string{"query", "header", "param"} {
			if name, ok := strings.CutPrefix(key, kind+"."); ok && name == "" {
				return fmt.Errorf("%s has a when key naming no %s", where, kind)
			}
		}
	}

	for _, alias := range r.Aliases {
		if alias == "" {
			return fmt.Errorf("%s has an empty alias, which would match nothing", where)
		}
	}

	// Sorted so that a route with two bad headers reports the same one every
	// time.
	names := make([]string, 0, len(r.Headers))
	for name := range r.Headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		value := r.Headers[name]
		if !validHeaderName(name) {
			return fmt.Errorf("%s sets the header %q, which is not a valid header name", where, name)
		}
		for _, reserved := range reservedHeaders {
			if strings.EqualFold(name, reserved) {
				return fmt.Errorf("%s sets the header %s, which the engine writes itself and a pack may not change",
					where, reserved)
			}
		}
		if strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("%s sets the header %s to a value with a line break in it", where, name)
		}
	}
	return nil
}

// Handles reports whether any pack answers for a host.
func (e *Engine) Handles(host string) bool {
	_, ok := e.PackFor(host)
	return ok
}

// PackFor returns the pack that answers for a host.
//
// The first that matches, which is the same one Answer would consult, so a
// report of which pack covers a host cannot disagree with which pack actually
// answers it.
func (e *Engine) PackFor(host string) (Pack, bool) {
	for _, p := range e.packs {
		for _, h := range p.Hosts {
			if hostMatches(host, h) {
				return p, true
			}
		}
	}
	return Pack{}, false
}

// Stateful reports whether a pack remembers what was created.
//
// The distinction is the one the package header is about: a pack that stores a
// created object and returns it on the next read is a mock of the provider,
// and a pack that does not is a list of canned answers. An inventory that
// called both "mocked" would be describing two different fidelities with one
// word.
func (p Pack) Stateful() bool {
	for _, r := range p.Routes {
		if r.Store != "" || r.Load != "" || r.List != "" {
			return true
		}
	}
	return false
}

func hostMatches(host, pattern string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	pattern = strings.ToLower(pattern)
	if pattern == "*" {
		return true
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:]
		return strings.HasSuffix(host, suffix) && len(host) > len(suffix)
	}
	return host == pattern
}

// Response is what a mock answered.
type Response struct {
	Status  int
	Headers map[string]string
	Body    []byte
	// Pack and Route name what answered, for the decision log. A mock that
	// cannot say which fixture produced a response is a mock nobody can
	// debug.
	Pack  string
	Route string
	// Discard is set when the route that answered drains its upload. The
	// caller, not the engine, does the draining, because only the caller holds
	// the connection.
	Discard bool
}

// Request is one request for the engine to answer.
type Request struct {
	Host, Method, Path string
	// Query is the parsed URL query, which a route's when conditions can read.
	Query url.Values
	// Header is the request header, which a when condition can read by name.
	// The engine never keeps it.
	Header http.Header
	// Body is the request body, or the part of it the caller read for
	// matching. The engine never keeps it.
	Body []byte
}

// requestValues is what one request offers to the when conditions and the
// placeholders of a route: its body fields as flatten names them, its query and
// its headers. It is built once per request, so every route reads the same
// values.
type requestValues struct {
	fields map[string]string
	query  url.Values
	header http.Header
	host   string
}

func newRequestValues(req Request) requestValues {
	return requestValues{
		fields: fieldsOf(req.Body), query: req.Query, header: req.Header,
		host: strings.ToLower(strings.TrimSuffix(req.Host, ".")),
	}
}

// Answer returns the response for a request with no query, and whether any
// route matched.
//
// A miss is reported rather than guessed at. Returning an empty 200 for an
// unmatched request is how an application carries on with nothing and fails
// somewhere unrelated, so the caller writes a refusal that names the request
// and offers a skeleton to fill in.
func (e *Engine) Answer(host, method, path string, body []byte) (Response, bool) {
	return e.AnswerRequest(Request{Host: host, Method: method, Path: path, Body: body})
}

// AnswerRequest is Answer for a request that carries a query string.
//
// Among the routes that match, the highest specificity wins. On a tie the
// route from the LATER pack wins, and within one pack the route declared first
// wins. Built in packs are loaded first and a manifest's packs after them, so
// a recorded or hand written pack for a host overrides the shipped one that
// would otherwise answer the same request. Without this a user could not
// correct a shipped route by writing the correct one: the shipped route would
// keep winning every tie, and the fix would appear to do nothing.
func (e *Engine) AnswerRequest(req Request) (Response, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	rv := newRequestValues(req)
	var best *Match
	var bestPack Pack
	for _, p := range e.packs {
		if !packHosts(p, req.Host) {
			continue
		}
		var bestHere *Match
		for _, r := range p.Routes {
			m, ok := matchRoute(r, req.Method, req.Path, rv)
			if !ok {
				continue
			}
			// Strictly greater within one pack, so the first declared of two
			// equal routes stays the winner.
			if bestHere == nil || m.Specificity > bestHere.Specificity {
				copyOf := m
				bestHere = &copyOf
			}
		}
		// At least equal across packs, so a later pack takes a tie.
		if bestHere != nil && (best == nil || bestHere.Specificity >= best.Specificity) {
			best, bestPack = bestHere, p
		}
	}
	if best == nil {
		return Response{}, false
	}
	return e.respond(bestPack, *best, rv), true
}

// packHosts reports whether a pack answers for a host.
func packHosts(p Pack, host string) bool {
	for _, h := range p.Hosts {
		if hostMatches(host, h) {
			return true
		}
	}
	return false
}

// respond builds the answer for a route that matched.
//
// One identifier per prefix for the whole response, across the body and the
// headers, so a body that names {id:cs_} and a Location header that names it
// too agree. The body is filled before the headers, so identifiers are minted
// in the same order every run.
func (e *Engine) respond(p Pack, m Match, rv requestValues) Response {
	r := m.Route
	status := r.Status
	if status == 0 {
		status = 200
	}
	resp := Response{
		Status: status,
		Pack:   p.Name, Route: r.Method + " " + r.Path,
		Discard: r.Discard,
	}
	minted := map[string]string{}

	switch {
	case r.Literal:
		resp.Body = literalBody(r)

	case r.Load != "":
		id := m.Captures["id"]
		if stored, ok := e.store[r.Load][id]; ok {
			resp.Body = stored
		} else {
			e.missing(&resp, r)
		}

	case r.Merge != "":
		id := m.Captures["id"]
		stored, ok := e.store[r.Merge][id]
		if !ok {
			e.missing(&resp, r)
			break
		}
		merged := merge(stored, e.fillMinted(r.Body, m, rv, true, minted))
		e.remember(r.Merge, merged)
		resp.Body = merged

	case r.List != "":
		resp.Body = e.list(r.List, r.Body, m, minted)

	case r.BodyBase64 != "" || r.Text != "":
		resp.Body = e.raw(r, m, rv, minted)

	default:
		filled := e.fillMinted(r.Body, m, rv, false, minted)
		if r.Store != "" {
			e.remember(r.Store, filled)
		}
		resp.Body = filled
	}

	resp.Headers = e.headers(r, m, rv, minted)
	// A raw body has no JSON default to fall back on, so it names its own
	// type unless the route did. Without this a binary body went out as
	// application/json and a client decoded it as text.
	if isRaw(r) && !hasHeader(resp.Headers, "Content-Type") {
		if resp.Headers == nil {
			resp.Headers = map[string]string{}
		}
		resp.Headers["Content-Type"] = rawDefaultType(r)
	}
	return resp
}

// isRaw reports whether a route answers with a text or binary body rather than
// a JSON one. A route that stores, loads, merges or lists is always JSON, and
// Parse refuses the combination, so this checks the body kind alone.
func isRaw(r Route) bool {
	return r.Text != "" || r.BodyBase64 != ""
}

func rawDefaultType(r Route) string {
	if r.BodyBase64 != "" {
		return "application/octet-stream"
	}
	return "text/plain; charset=utf-8"
}

// literalBody returns a literal route's answer exactly as the pack wrote it.
func literalBody(r Route) []byte {
	if r.Text != "" {
		return []byte(r.Text)
	}
	return r.Body
}

// raw returns a text or binary body. Binary is never substituted, because a
// placeholder written into bytes that are not text would change them.
func (e *Engine) raw(r Route, m Match, rv requestValues, minted map[string]string) []byte {
	if r.BodyBase64 != "" {
		if r.binary != nil {
			return r.binary
		}
		// A route built in Go rather than parsed has not been decoded yet. The
		// error is ignored here because Parse is where a bad one is refused.
		decoded, _ := base64.StdEncoding.DecodeString(r.BodyBase64)
		return decoded
	}
	return []byte(e.fillText(r.Text, m, rv, minted))
}

// headers fills the route's response headers.
//
// Values are substituted like a text body, and the names are taken in sorted
// order so that the identifiers they mint are minted in the same order every
// run. A CR or LF that a substitution brings in is removed, because a value
// from the request body can contain a newline, and a header with one in it
// would let the request write headers of its own into the response.
func (e *Engine) headers(r Route, m Match, rv requestValues, minted map[string]string) map[string]string {
	if r.Literal {
		return maps.Clone(r.Headers)
	}
	if len(r.Headers) == 0 {
		return nil
	}
	names := make([]string, 0, len(r.Headers))
	for name := range r.Headers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make(map[string]string, len(r.Headers))
	for _, name := range names {
		value := e.fillText(r.Headers[name], m, rv, minted)
		out[name] = strings.NewReplacer("\r", "", "\n", "").Replace(value)
	}
	return out
}

// hasHeader reports whether a response header set names one, in any case.
func hasHeader(h map[string]string, name string) bool {
	for k := range h {
		if strings.EqualFold(k, name) {
			return true
		}
	}
	return false
}

// fillText substitutes captures, request values, identifiers and the fixed
// instant into a text value. Not the {json:...} scalars, which only mean
// anything inside a JSON body.
func (e *Engine) fillText(s string, m Match, rv requestValues, minted map[string]string) string {
	out := blankUncaptured(s, m)
	out = rv.substitute(out, m.Captures)
	out = blankUnfilled(out, "{request.")
	out = blankUnfilled(out, "{query.")
	return e.generateWith(out, minted)
}

// substitute fills the placeholders that name a capture, a query parameter or a
// body field. Every value is written in escaped form, so a value that carries a
// quote, a backslash or a line break stays inside the JSON string it is written
// into, and cannot close the string early and add a field of its own.
//
// It is one pass over the text, so a value that happens to contain another
// placeholder is not filled a second time.
func (rv requestValues) substitute(s string, captures map[string]string) string {
	var pairs []string
	for name, value := range captures {
		pairs = append(pairs, "{"+name+"}", jsonEscape(value))
	}
	for name, values := range rv.query {
		if len(values) > 0 {
			pairs = append(pairs, "{query."+name+"}", jsonEscape(values[0]))
		}
	}
	for name, value := range rv.fields {
		pairs = append(pairs, "{request."+name+"}", jsonEscape(value))
	}
	if len(pairs) == 0 {
		return s
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// jsonEscape returns a value as it reads inside a JSON string, without the
// surrounding quotes. HTML characters are left as they are, so an ordinary value
// reaches the response byte for byte as it always did.
func jsonEscape(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	// Encoding a string cannot fail, and the encoder appends a newline that is
	// trimmed with the quotes.
	_ = enc.Encode(s)
	out := strings.TrimSuffix(b.String(), "\n")
	return out[1 : len(out)-1]
}

// missing answers a Load or a Merge that named an object nobody created.
//
// The provider's own error shape, because an application handling a missing
// object expects that shape and not a bare 404.
func (e *Engine) missing(resp *Response, r Route) {
	resp.Status = 404
	resp.Body = r.NotFound
	if resp.Body == nil {
		resp.Body = []byte(`{"error":{"type":"invalid_request_error","message":"No such object"}}`)
	}
}

// merge applies an update over a stored object, one level deep.
//
// One level rather than recursive, because a provider's update replaces a
// nested object wholesale: sending items on a subscription update replaces the
// items, it does not merge into item zero. Recursing would produce an object
// no provider would ever return.
func merge(stored, update json.RawMessage) json.RawMessage {
	var into, from map[string]json.RawMessage
	if err := json.Unmarshal(stored, &into); err != nil {
		return update
	}
	if err := json.Unmarshal(update, &from); err != nil {
		return stored
	}
	for k, v := range from {
		into[k] = v
	}
	// Marshalling a map sorts the keys, so two runs of one flow produce the
	// same bytes even though the field order stops matching the pack's.
	out, err := json.Marshal(into)
	if err != nil {
		return stored
	}
	return out
}

// remember stores an object under its own id, so a later read finds it.
func (e *Engine) remember(collection string, body json.RawMessage) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return
	}
	var id string
	if raw, ok := obj["id"]; ok {
		_ = json.Unmarshal(raw, &id)
	}
	if id == "" {
		return
	}
	if e.store[collection] == nil {
		e.store[collection] = map[string]json.RawMessage{}
	}
	if _, exists := e.store[collection][id]; !exists {
		e.order[collection] = append(e.order[collection], id)
	}
	e.store[collection][id] = body
}

// list wraps what was stored in the pack's own list shape.
func (e *Engine) list(collection string, shape json.RawMessage, m Match, minted map[string]string) json.RawMessage {
	items := make([]json.RawMessage, 0, len(e.order[collection]))
	for _, id := range e.order[collection] {
		items = append(items, e.store[collection][id])
	}
	data, err := json.Marshal(items)
	if err != nil {
		data = []byte("[]")
	}
	if len(shape) == 0 {
		return data
	}
	filled := e.fillMinted(shape, m, requestValues{}, false, minted)
	// The shape names where the items go with a placeholder, which is
	// replaced with the array rather than with a string.
	return json.RawMessage(strings.ReplaceAll(string(filled), `"{items}"`, string(data)))
}

// fill substitutes placeholders in a body.
//
// Three sources, in order: what the path captured, what the request body
// carried, and generated values. The order matters because a pack that names
// {id} in both a path and a body means the path's.
// unfilledMark stands in for a field the request said nothing about, between
// substitution and the pass that removes it. A string rather than a sentinel
// value so that the body is still JSON while it is in there.
const unfilledMark = `"__af_unfilled__"`

// fillMinted fills a JSON body, with a choice about a field the request did
// not supply, and with the response's identifiers in minted.
//
// Everywhere but a merge, an unsupplied field becomes empty or null: a create
// answers with the object it created, and a field the caller omitted is a field
// the provider has no value for.
//
// A merge is the opposite. An update names what CHANGED, so a route listing
// email and name has to leave email exactly as it was when the caller sent only
// a name. Blanking it would make every update a partial wipe, and renaming a
// customer would clear its address.
func (e *Engine) fillMinted(
	body json.RawMessage, m Match, rv requestValues, dropUnsupplied bool, minted map[string]string,
) json.RawMessage {
	if len(body) == 0 {
		return body
	}
	out := blankUncaptured(string(body), m)
	out = rv.substitute(out, m.Captures)
	blank := ""
	if dropUnsupplied {
		// Only where the placeholder is the WHOLE value. A placeholder inside a
		// longer string has no field to remove, so it blanks as it always did.
		out = markWholeUnfilled(out)
		blank = unfilledMark
	}
	// Anything still unfilled from the request becomes empty rather than
	// staying as a brace, because a literal {request.email} in a response is
	// the placeholder leakage that proves nobody looked at the output.
	out = blankUnfilled(out, "{request.")
	out = blankUnfilled(out, "{query.")
	out = scalars(out, m.Captures, rv.fields, blank)
	out = e.generateWith(out, minted)
	if dropUnsupplied {
		out = removeUnfilled(out)
	}
	return json.RawMessage(out)
}

// markWholeUnfilled replaces `"{request.x}"`, the whole string literal, with the
// mark that removeUnfilled deletes the field for.
func markWholeUnfilled(s string) string {
	// A brace before the closing one means the placeholder ends earlier and the
	// literal carries more text, which is not a field to remove.
	return fillEach(s, `"{request.`, `}"`, `}`, func(string) string { return unfilledMark })
}

// removeUnfilled deletes every field the request said nothing about.
//
// A field whose value is the mark goes, and so does the whole branch
// CONTAINING one. That second rule is what makes an update of a nested
// structure behave: Stripe changes a plan with items[0][price], so the pack's
// update route names the whole items list, and an update that says only
// cancel_at_period_end would otherwise replace the subscription's items with an
// item whose price has no id. A partially supplied nested structure is not
// something a provider would ever apply, so it is not applied here either.
func removeUnfilled(s string) string {
	if !strings.Contains(s, unfilledMark) {
		return s
	}
	var parsed any
	if err := json.Unmarshal([]byte(s), &parsed); err != nil {
		return s
	}
	pruned, _ := prune(parsed)
	out, err := json.Marshal(pruned)
	if err != nil {
		return s
	}
	return string(out)
}

// prune returns the value with unsupplied fields removed, and whether it
// contained one at any depth. The root is never dropped however marked it is;
// a response with nothing in it is still a response.
func prune(v any) (any, bool) {
	switch value := v.(type) {
	case map[string]any:
		marked := false
		for k, inner := range value {
			if str, isString := inner.(string); isString && `"`+str+`"` == unfilledMark {
				delete(value, k)
				marked = true
				continue
			}
			cleaned, innerMarked := prune(inner)
			if innerMarked {
				delete(value, k)
				marked = true
				continue
			}
			value[k] = cleaned
		}
		return value, marked
	case []any:
		marked := false
		for i, inner := range value {
			cleaned, innerMarked := prune(inner)
			if innerMarked {
				marked = true
			}
			value[i] = cleaned
		}
		return value, marked
	default:
		return v, false
	}
}

// scalars replaces "{json:name}", the whole JSON string literal including its
// quotes, with a bare number or boolean.
//
// A pack cannot write an unquoted placeholder: a pack file has to be valid
// JSON before anything substitutes into it, and the decoder will not scan past
// `"created": {now}`. So a non-string field is written as a string and this is
// what takes the quotes off, the same way a list route already replaces
// `"{items}"` with an array rather than with a string.
//
// It earns its place. Without it every numeric field in the Stripe pack came
// back as "1767225600", sitting next to a current_period_end that was a real
// number in the same object, and an application with a typed client rejects
// that response while a curl and a grep call it fine. That is precisely the
// plausible but wrong shape this package exists to avoid, and it fails three
// steps later in something that looks like the application's own bug.
//
// A name nothing supplied, or a value that is neither a JSON number nor a
// boolean, becomes null, which is what a provider returns for a field it has no
// value for. `{json:name|1}` says the provider defaults it instead, which is the
// honest answer for a field like a subscription item's quantity: Stripe fills in
// one when a caller omits it and never returns null there, so null would be a
// new wrong shape rather than a missing value.
func scalars(s string, captures, fields map[string]string, unsupplied string) string {
	if unsupplied == "" {
		unsupplied = "null"
	}
	return fillEach(s, `"{json:`, `}"`, "", func(name string) string {
		return scalarFor(name, captures, fields, unsupplied)
	})
}

func scalarFor(name string, captures, fields map[string]string, unsupplied string) string {
	name, fallback, hasFallback := strings.Cut(name, "|")
	var raw string
	switch {
	case name == "now":
		raw = fixedNow
	case strings.HasPrefix(name, "request."):
		raw = fields[strings.TrimPrefix(name, "request.")]
	default:
		raw = captures[name]
	}
	if raw == "" && hasFallback {
		raw = fallback
	}
	if raw == "true" || raw == "false" {
		return raw
	}
	// Checked against the JSON number grammar rather than parsed loosely.
	// ParseFloat accepts Inf and NaN, and either of them written into a
	// response produces a body that is not JSON at all, which is a worse
	// failure than the wrong number.
	if raw == "" || (raw[0] != '-' && (raw[0] < '0' || raw[0] > '9')) || !json.Valid([]byte(raw)) {
		return unsupplied
	}
	return raw
}

// fieldsOf flattens a request body one level, and also reads form encoding
// and multipart/form-data, because providers like OpenAI use multipart for
// audio uploads.
//
// The multipart parser reads the first 1 MiB of the body (what the engine
// provides for matching). If the body starts with "--" and its first line is
// a boundary, the parts are parsed and every NON-FILE part (a part whose
// Content-Disposition has no filename) is exposed as fields[name] = value
// (trailing CRLF trimmed). File parts are never exposed. A field that comes
// after a large file part is not seen because only the first 1 MiB is read;
// this is accepted.
func fieldsOf(body []byte) map[string]string {
	out := map[string]string{}
	if len(body) == 0 {
		return out
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err == nil {
		flatten("", obj, out)
		return out
	}
	bodyStr := string(body)
	if strings.HasPrefix(bodyStr, "--") {
		if fields, ok := parseMultipartFields(bodyStr); ok {
			for k, v := range fields {
				out[k] = v
			}
			return out
		}
	}
	for _, pair := range strings.Split(bodyStr, "&") {
		k, v, found := strings.Cut(pair, "=")
		if !found {
			continue
		}
		out[unescapeForm(k)] = unescapeForm(v)
	}
	return out
}

// parseMultipartFields parses a multipart/form-data body and returns non-file
// fields. It returns (fields, true) if the body appears to be multipart and
// parsing succeeded; otherwise (nil, false).
func parseMultipartFields(body string) (map[string]string, bool) {
	lines := strings.SplitN(body, "\n", 2)
	if len(lines) < 2 {
		return nil, false
	}
	boundary := strings.TrimSpace(lines[0])
	if boundary == "" || !strings.HasPrefix(boundary, "--") {
		return nil, false
	}
	// The boundary in the body includes the leading --; the delimiter between
	// parts is \r\n--boundary\r\n or \n--boundary\n. We'll use the standard
	// library's multipart reader which handles this correctly.
	reader := multipart.NewReader(strings.NewReader(body), boundary[2:])
	fields := map[string]string{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// Stop at first parse error, keep what was read.
			break
		}
		disposition := part.Header.Get("Content-Disposition")
		_, params, err := mime.ParseMediaType(disposition)
		if err != nil {
			continue
		}
		name := params["name"]
		if name == "" {
			continue
		}
		// Skip file parts (those with a filename parameter).
		if _, hasFilename := params["filename"]; hasFilename {
			continue
		}
		data, err := io.ReadAll(part)
		if err != nil {
			continue
		}
		// Trim trailing CRLF that may be present in the part body.
		fields[name] = strings.TrimSuffix(string(data), "\r\n")
	}
	return fields, true
}

func flatten(prefix string, obj map[string]any, out map[string]string) {
	for k, v := range obj {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch value := v.(type) {
		case string:
			out[key] = value
		case float64:
			out[key] = strconv.FormatFloat(value, 'f', -1, 64)
		case bool:
			out[key] = strconv.FormatBool(value)
		case map[string]any:
			flatten(key, value, out)
		}
	}
}

func unescapeForm(s string) string {
	s = strings.ReplaceAll(s, "+", " ")
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// blankUnfilled empties placeholders nothing supplied a value for.
func blankUnfilled(s, prefix string) string {
	return fillEach(s, prefix, "}", "", func(string) string { return "" })
}

// fillEach gives every name between open and end to fill, and writes what it returns
// in place of the three. A name that has never in it is no placeholder, and what stands
// there is left as it is.
//
// It goes through the text once and writes it once. Putting the text together again
// for each placeholder copied all of it each time, and part of the text is what the
// request sent: a megabyte of "{query.}" was copied a hundred and thirty thousand
// times over. Reading is held to the same. A request can write a hundred thousand
// openings before one end, so where the next end and the next never are is remembered,
// and neither is looked for again before it has been passed.
func fillEach(s, open, end, never string, fill func(name string) string) string {
	first := find(s, 0, open)
	if first == len(s) {
		return s
	}
	var b strings.Builder
	from, nextEnd, nextNever := 0, -1, -1
	for at := first; at < len(s); at = find(s, from, open) {
		name := at + len(open)
		if nextEnd < name {
			nextEnd = find(s, name, end)
		}
		if nextEnd == len(s) {
			break
		}
		if never != "" && nextNever < name {
			nextNever = find(s, name, never)
		}
		if never != "" && nextNever < nextEnd {
			b.WriteString(s[from:name])
			from = name
			continue
		}
		b.WriteString(s[from:at])
		b.WriteString(fill(s[name:nextEnd]))
		from = nextEnd + len(end)
	}
	b.WriteString(s[from:])
	return b.String()
}

// find is where a text next has another one in it, or the end of the text.
func find(s string, from int, what string) int {
	i := strings.Index(s[from:], what)
	if i < 0 {
		i = len(s) - from
	}
	if testHookRead != nil {
		testHookRead(i)
	}
	return from + i
}

// testHookRead is told how many bytes each search went through. A test counts them,
// because reading the same text again leaves no trace in the memory that is used.
var testHookRead func(bytes int)

// A fixed instant rather than the real one. A pack that returned the current
// time would produce a different response on every run, and two runs of one
// workflow could not be compared.
const fixedNow = "1767225600"

// generateWith fills the placeholders a pack uses for identifiers and
// timestamps, minting identifiers into the given map.
//
// The map is the response's, not the body's, so that a prefix used in the body
// and again in a header of the same response is one identifier.
func (e *Engine) generateWith(s string, minted map[string]string) string {
	// One identifier per prefix per response: a body that names {id:cs_} twice
	// means one checkout session, not two.
	//
	// It used to mean two, and that was the sharpest defect in the Stripe pack.
	// The session's url carried a DIFFERENT identifier from the session's own
	// id, so an application that redirected a browser to the url and later read
	// the session back by the identifier in it was told no such session exists.
	// The payment intent had the same shape: its client_secret named an intent
	// that had never been created. Neither could be seen from the pack file,
	// and the pack's own test asserted only that the url contained
	// checkout.stripe.com.
	s = fillEach(s, "{id:", "}", "", func(prefix string) string {
		id, already := minted[prefix]
		if !already {
			e.counter++
			id = prefix + "mock" + pad(e.counter)
			minted[prefix] = id
		}
		return id
	})
	s = e.mintNumbers(s, minted)
	if strings.Contains(s, "{now}") {
		s = strings.ReplaceAll(s, "{now}", fixedNow)
	}
	return s
}

// mintNumbers fills each {num:PREFIX} whose PREFIX is digits with a number of
// nineteen digits: the prefix, zeros, and the engine's counter at the end.
//
// Some providers name an object by a long integer rather than a string, and an
// application that reads it into a 64 bit field rejects a short one. A prefix
// that is not digits is left as written, because a number cannot start with a
// letter and a brace that looks like a placeholder but is not one is better left
// visible than guessed at.
func (e *Engine) mintNumbers(s string, minted map[string]string) string {
	var b strings.Builder
	for {
		start := strings.Index(s, "{num:")
		if start < 0 {
			break
		}
		end := strings.Index(s[start:], "}")
		if end < 0 {
			break
		}
		prefix := s[start+5 : start+end]
		b.WriteString(s[:start])
		if !isDigits(prefix) {
			b.WriteString(s[start : start+end+1])
			s = s[start+end+1:]
			continue
		}
		key := "num:" + prefix
		value, already := minted[key]
		if !already {
			e.counter++
			value = numberWith(prefix, strconv.Itoa(e.counter))
			minted[key] = value
		}
		b.WriteString(value)
		s = s[start+end+1:]
	}
	b.WriteString(s)
	return b.String()
}

// numberWith builds a nineteen digit number from a digit prefix and a counter.
// A prefix and counter too long for nineteen digits are written whole rather than
// truncated, so a long counter is never silently wrong.
func numberWith(prefix, counter string) string {
	zeros := 19 - len(prefix) - len(counter)
	if zeros < 0 {
		zeros = 0
	}
	return prefix + strings.Repeat("0", zeros) + counter
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func pad(n int) string {
	s := strconv.Itoa(n)
	for len(s) < 14 {
		s = "0" + s
	}
	return s
}

// matchRoute reports whether a route applies, and what its path captured.
//
// A route's when conditions are checked after its path, and each one that
// holds adds four to the specificity, so a conditional route beats the same
// route without the condition.
//
// Aliases are tried after the primary Path; the match with the highest
// specificity wins, and its captures are used.
func matchRoute(r Route, method, path string, rv requestValues) (Match, bool) {
	if r.Method != "" && !strings.EqualFold(r.Method, method) {
		return Match{}, false
	}

	paths := append([]string{r.Path}, r.Aliases...)
	pathNames := map[string]bool{}
	for _, p := range paths {
		for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
			if len(seg) > 2 && strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
				pathNames[seg[1:len(seg)-1]] = true
			}
		}
	}
	var bestCaptures map[string]string
	bestScore := -1

	for _, p := range paths {
		captures := map[string]string{}
		score := 0
		if r.Method != "" {
			score += 1
		}

		want := strings.Split(strings.Trim(p, "/"), "/")
		have := strings.Split(strings.Trim(path, "/"), "/")

		rest := false
		ok := true
		for i, seg := range want {
			if seg == "**" {
				rest = true
				break
			}
			if i >= len(have) {
				ok = false
				break
			}
			switch {
			case strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}"):
				captures[seg[1:len(seg)-1]] = have[i]
				score += 2
			case seg == have[i]:
				score += 10
			default:
				ok = false
			}
			if !ok {
				break
			}
		}
		if !ok {
			continue
		}
		if !rest && len(have) != len(want) {
			continue
		}
		whenOK := true
		for key, value := range r.When {
			if !conditionHolds(key, value, rv) {
				whenOK = false
				break
			}
			score += 4
		}
		if !whenOK {
			continue
		}
		if score > bestScore {
			bestScore = score
			bestCaptures = captures
		}
	}

	if bestScore < 0 {
		return Match{}, false
	}
	return Match{Route: r, Captures: bestCaptures, Specificity: bestScore, pathNames: pathNames}, true
}

// blankUncaptured empties the {name} placeholders that belong to this route's
// path or an alias but that the matched path did not capture. Only the route's
// own capture names are touched, so a literal brace sequence elsewhere in the
// answer stays as the pack wrote it.
func blankUncaptured(s string, m Match) string {
	for name := range m.pathNames {
		if _, captured := m.Captures[name]; !captured {
			s = strings.ReplaceAll(s, "{"+name+"}", "")
		}
	}
	return s
}

// conditionHolds reports whether one when condition is met by a request.
//
// A body field is looked up as flatten names it. A query parameter is any of
// its values, so a repeated parameter matches when one of them does. A header
// is read by its first value, because a header is one value in practice and a
// condition on a repeated one would be guessing which it meant. A param is the
// body field when the body carries one, and the query parameter otherwise, which
// is where an API that takes the same argument in either place puts it.
func conditionHolds(key, want string, rv requestValues) bool {
	var have []string
	switch {
	case key == "host":
		// One pack can serve a path on two of its hosts with different
		// answers, as fal does for a synchronous run and a queued submit.
		// Without this a route could not say which host it answers.
		have = []string{rv.host}
	case strings.HasPrefix(key, "query."):
		have = rv.query[strings.TrimPrefix(key, "query.")]
	case strings.HasPrefix(key, "header."):
		if values := rv.header.Values(strings.TrimPrefix(key, "header.")); len(values) > 0 {
			have = values[:1]
		}
	case strings.HasPrefix(key, "param."):
		name := strings.TrimPrefix(key, "param.")
		if v, ok := rv.fields[name]; ok {
			have = []string{v}
		} else {
			have = rv.query[name]
		}
	default:
		if v, ok := rv.fields[key]; ok {
			have = []string{v}
		}
	}
	for _, v := range have {
		if valueMatches(want, v) {
			return true
		}
	}
	return false
}

// valueMatches is the comparison a when condition makes. "*" is present and
// non-empty, "prefix:X" is a value that starts with X, and anything else is an
// exact match.
func valueMatches(want, have string) bool {
	switch {
	case want == "*":
		return have != ""
	case strings.HasPrefix(want, "prefix:"):
		return strings.HasPrefix(have, strings.TrimPrefix(want, "prefix:"))
	default:
		return have == want
	}
}

// reservedHeaders are the names a pack may not set. The first three are the
// framing of the response, and a pack that wrote its own would corrupt the
// body the client reads. Host is refused because a response does not carry
// one. X-Antifailure-Mock is the marker that says the answer came from a pack,
// and a pack that could remove it would make a mock look like a real answer.
var reservedHeaders = []string{
	"Content-Length", "Connection", "Transfer-Encoding", "Host", "X-Antifailure-Mock",
}

// validHeaderName reports whether a name is an RFC 7230 token, which is the
// only thing a header name may be. Anything else is a name that could carry a
// separator or a line break.
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// Names returns the loaded pack names, sorted.
func (e *Engine) Names() []string {
	out := make([]string, 0, len(e.packs))
	for _, p := range e.packs {
		out = append(out, p.Name)
	}
	sort.Strings(out)
	return out
}

// Skeleton returns a route somebody can paste into a pack for a request that
// matched nothing.
//
// Handing back the shape to fill in is the difference between a dead end and
// a two minute fix.
func Skeleton(host, method, path string) string {
	// Written by the encoder, because the names come from a request and one of them
	// can hold a quote.
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	_ = e.Encode(Pack{ // Strings and a fixed body always encode.
		Name: strings.ReplaceAll(host, ".", "-"), Hosts: []string{host},
		Routes: []Route{{Method: strings.ToUpper(method), Path: path, Status: http.StatusOK, Body: json.RawMessage(`{}`)}},
	})
	return strings.TrimSpace(b.String())
}
