package modelcall

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/url"
	"regexp"
	"strings"
)

// Request is what an application asked an outside service for.
type Request struct {
	Method string
	// Rule is the host as the manifest writes it, such as *.example.com. It is
	// empty when no rule names the host.
	Rule string
	// Host is the host that was asked. It does not leave where Rule is known.
	Host  string
	Path  string
	Query string

	ContentType     string
	ContentEncoding string
	Body            []byte
	// Cut says that the body was longer than what is here.
	Cut bool

	// onlyPath leaves out the rest, because it was too long.
	onlyPath bool
}

const (
	// maxShown bounds what is said of a request. It is cut between fields.
	maxShown = 4000
	// maxUnpacked bounds a compressed body, which can be small and unpack to
	// more than this machine holds.
	maxUnpacked = 1 << 20
	manyKeys    = 10
	manyValues  = 10
	manyObjects = 3
	// maxPieces is how many pieces of a path are shown, and maxPrompt about how
	// long the whole text may be.
	maxPieces = 50
	maxPrompt = 16 << 10
)

// Reduce says what a request looks like and leaves out what is in it: the names
// of its fields and the kinds of their values. Each value is a mark, and the
// marks come back beside the text for filling the answer.
//
// It writes down what it understood and copies nothing. A form it does not know is
// named by type and size.
func Reduce(r Request, words Words) (Safe, *Marks) {
	w := &reducer{words: words, marks: &Marks{}}
	line := w.method(r.Method) + " https://" + w.host(r) + w.path(r.Path)
	if r.Query != "" {
		line += "?" + w.form(r.Query)
	}
	body := w.body(r)
	if kinds := w.marks.describe(); kinds != "" {
		body += "\n\n" + kinds
	}
	if len(line)+len(body) > maxPrompt-2000 && !r.onlyPath {
		r.onlyPath, r.Query, r.Body = true, "", nil
		return Reduce(r, words)
	}
	text := strings.Join([]string{
		"An application in a test environment made this request to a third party API.",
		"That API is unreachable, so invent the response it would most likely have given.",
		"",
		line,
		"",
		"Request body:",
		body,
		"",
		"Answer with one JSON object and nothing else:",
		`{"status": <http status>, "body": <the response body as a JSON value>}`,
		"",
		"Use the shape this provider actually returns, including the fields its own",
		"client libraries parse. Use obviously fake values: example.test addresses,",
		"identifiers prefixed with the provider's own convention, and never anything",
		"that could be mistaken for real data.",
		"",
		"[hidden-1] and the like stand for values that were left out. Where the response would",
		"repeat one, write its mark as a whole JSON string and it is put back. Everywhere else",
		"invent a value of the type that is given.",
	}, "\n")
	return Safe{text: text}, w.marks
}

type reducer struct {
	words Words
	marks *Marks
	out   strings.Builder
}

var methods = map[string]bool{
	"GET": true, "HEAD": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true, "OPTIONS": true,
}

func (w *reducer) method(m string) string {
	if methods[m] {
		return m
	}
	return "another method"
}

// host is the rule's own text. With no rule each label has to be a known word,
// because an application calls its customers' hosts too. The last one never names
// anybody.
func (w *reducer) host(r Request) string {
	if r.Rule != "" {
		return r.Rule
	}
	labels := strings.Split(r.Host, ".")
	for i, l := range labels[:len(labels)-1] {
		if !w.words.name(l) {
			labels[i] = w.marks.mark(l, '"', "")
		}
	}
	return strings.Join(labels, ".")
}

var versionLike = regexp.MustCompile(`^v?\d(?:\.\d)?$`)

func (w *reducer) path(p string) string {
	if p == "" {
		return "/"
	}
	parts := strings.Split(p, "/")
	if len(parts) > maxPieces {
		parts = append(parts[:maxPieces:maxPieces], "")
	}
	for i, s := range parts {
		if s == "" || versionLike.MatchString(s) || w.words.name(s) {
			continue
		}
		if plain, err := url.PathUnescape(s); err == nil {
			s = plain
		}
		parts[i] = w.marks.mark(s, '"', "")
	}
	return strings.Join(parts, "/")
}

func (w *reducer) name(n string) string {
	if w.words.name(n) {
		return n
	}
	return w.marks.mark(n, '"', "")
}

var brackets = regexp.MustCompile(`[\[\]]+`)

// formName reduces metadata[order_id] piece by piece.
func (w *reducer) formName(n string) string {
	var b strings.Builder
	at := 0
	for _, br := range append(brackets.FindAllStringIndex(n, -1), []int{len(n), len(n)}) {
		if p := n[at:br[0]]; p != "" {
			b.WriteString(w.name(p))
		}
		b.WriteString(n[br[0]:br[1]])
		at = br[1]
	}
	return b.String()
}

func (w *reducer) form(raw string) string {
	var out []string
	for i, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		if i >= maxNames || len(strings.Join(out, "&")) > maxShown {
			out = append(out, "<more was not read>")
			break
		}
		k, v, has := strings.Cut(pair, "=")
		k, v = unescape(k), unescape(v)
		if has && k == "Action" {
			// The old form in which cloud services are asked. They answer in XML.
			w.marks.xml = "text/xml"
		}
		if !has {
			// ?sam@x.test has no name, so what stands there is the value.
			out = append(out, w.marks.mark(k, '"', ""))
			continue
		}
		out = append(out, w.formName(k)+"="+w.formValue(k, v))
	}
	return strings.Join(out, "&")
}

func unescape(s string) string {
	if plain, err := url.QueryUnescape(s); err == nil {
		return plain
	}
	return s
}

func (w *reducer) formValue(field, v string) string {
	if w.words.value(field, v) {
		return v
	}
	if inner := jsonInside(v); inner != nil {
		return w.rendered(&node{kind: '{', names: []string{field}, kids: []*node{inner}}, true)
	}
	return w.marks.mark(v, '"', field)
}

// jsonInside reads a text that is itself JSON, as some services want in a form.
func jsonInside(v string) *node {
	if len(v) < 2 || (v[0] != '{' && v[0] != '[') {
		return nil
	}
	n, err := readJSON(v)
	if err != nil {
		return nil
	}
	return n
}

// rendered is a tree in text. asText says that it stood inside a string.
func (w *reducer) rendered(n *node, asText bool) string {
	saved := w.out
	w.out = strings.Builder{}
	if asText {
		w.out.WriteString(`{"<JSON as text>": `)
		w.json(n.kids[0], inside(n.names[0], ""), false, 1)
		w.out.WriteByte('}')
	} else {
		w.json(n, "", true, 0)
	}
	text := w.out.String()
	w.out = saved
	return text
}

const (
	notShown = `"<more was not shown>"`
	moreSame = `"<more of the same form>"`
)

// inside names a field for what stands in it. Under a field that is named like a
// secret everything is one: "credentials": {"value": "..."}.
func inside(outer, name string) string {
	if secretish.MatchString(outer) {
		return "secret " + name
	}
	return name
}

func (w *reducer) json(n *node, field string, top bool, depth int) {
	b := &w.out
	switch n.kind {
	case '{':
		if one := w.mapOf(n); one >= 0 {
			fmt.Fprintf(b, `{"<more than %d entries, each named by %s>": `, manyKeys, looks(held{text: n.names[one], kind: '"'}))
			w.json(n.kids[one], inside(field, ""), false, depth+1)
			b.WriteByte('}')
			return
		}
		b.WriteByte('{')
		for i, k := range n.kids {
			if i > 0 {
				b.WriteString(", ")
			}
			if b.Len() > maxShown || depth > maxDepth {
				b.WriteString(notShown + `: null`)
				break
			}
			b.WriteString(`"` + w.name(n.names[i]) + `": `)
			w.json(k, inside(field, n.names[i]), top && depth == 0, depth+1)
		}
		b.WriteByte('}')
	case '[':
		most := manyValues
		for _, k := range n.kids {
			if k.kind == '{' || k.kind == '[' {
				most = manyObjects
				break
			}
		}
		b.WriteByte('[')
		for i, k := range n.kids {
			if i > 0 {
				b.WriteString(", ")
			}
			if i == most {
				b.WriteString(moreSame)
				break
			}
			if b.Len() > maxShown || depth > maxDepth {
				b.WriteString(notShown)
				break
			}
			w.json(k, field, top, depth+1)
		}
		b.WriteByte(']')
	case 'n':
		b.WriteString("null")
	case '"':
		if top && w.words.value(field, n.text) {
			b.WriteString(`"` + n.text + `"`)
			return
		}
		if top && field == "query" {
			if text, ok := w.graphql(n.text); ok {
				b.WriteString(`"` + text + `"`)
				return
			}
		}
		if inner := jsonInside(n.text); inner != nil && depth < maxDepth {
			b.WriteString(`{"<JSON as text>": `)
			w.json(inner, inside(field, ""), false, depth+1)
			b.WriteByte('}')
			return
		}
		b.WriteString(`"` + w.marks.mark(n.text, '"', field) + `"`)
	default:
		b.WriteString(`"` + w.marks.mark(n.text, n.kind, field) + `"`)
	}
}

// mapOf finds an object that is a table: many entries, most of them named by a
// value. It answers the entry to show, or less than zero.
func (w *reducer) mapOf(n *node) int {
	if len(n.names) <= manyKeys {
		return -1
	}
	odd, first := 0, -1
	for i, k := range n.names {
		if !w.words.name(k) {
			if odd++; first < 0 {
				first = i
			}
		}
	}
	if odd*2 <= len(n.names) {
		return -1
	}
	return first
}

// types are the media types that may be named. A sender can write anything there.
var types = map[string]bool{
	"application/json": true, "application/xml": true, "text/xml": true, "text/plain": true, "text/csv": true,
	"text/html": true, "application/x-www-form-urlencoded": true, "multipart/form-data": true,
	"application/octet-stream": true, "application/pdf": true, "application/zip": true, "application/x-protobuf": true,
	"application/grpc": true, "image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"image/svg+xml": true, "audio/mpeg": true, "audio/wav": true, "video/mp4": true,
}

func typeName(raw string) string {
	t, _, _ := strings.Cut(raw, ";")
	if t = strings.ToLower(strings.TrimSpace(t)); types[t] {
		return t
	}
	return "another type"
}

func unread(r Request) string {
	return fmt.Sprintf("(a body of %s, about %d KB, not shown)", typeName(r.ContentType), (len(r.Body)+1023)/1024)
}

func (w *reducer) body(r Request) string {
	if r.onlyPath {
		return "(a query and a body, too long to show)"
	}
	if len(r.Body) == 0 {
		return "(empty)"
	}
	body, cut, err := unpack(r)
	if err != nil {
		return unread(r)
	}
	media, params, _ := mime.ParseMediaType(r.ContentType)
	var said string
	var ok bool
	switch {
	case media == "application/x-www-form-urlencoded":
		said, ok = w.form(strings.TrimSpace(string(body))), true
	case media == "multipart/form-data":
		said, ok = w.multipart(body, params["boundary"], cut)
	case media == "application/graphql":
		said, ok = w.graphql(string(body))
	case strings.HasSuffix(media, "/xml") || strings.HasSuffix(media, "+xml"):
		w.marks.xml = typeName(media)
		if w.marks.xml == "another type" {
			w.marks.xml = "application/xml"
		}
		said, ok = w.xml(body, cut)
	case strings.Contains(media, "json") || media == "" || media == "text/plain":
		said, ok = w.jsonBody(string(body), cut)
	}
	if !ok {
		return unread(r)
	}
	if len(said) > 2*maxShown {
		// A form's names are not counted while it is read.
		return unread(r)
	}
	if cut {
		said += "\n(more was not read)"
	}
	return said
}

func unpack(r Request) (body []byte, cut bool, err error) {
	var from io.Reader
	switch strings.ToLower(strings.TrimSpace(r.ContentEncoding)) {
	case "", "identity":
		return r.Body, r.Cut, nil
	case "gzip", "x-gzip":
		from, err = gzip.NewReader(bytes.NewReader(r.Body))
	case "deflate":
		if from, err = zlib.NewReader(bytes.NewReader(r.Body)); err != nil {
			from, err = flate.NewReader(bytes.NewReader(r.Body)), nil
		}
	default:
		return nil, false, errors.New("a compression that is not read here")
	}
	if err != nil {
		return nil, false, err
	}
	body, err = io.ReadAll(io.LimitReader(from, maxUnpacked+1))
	if len(body) > maxUnpacked {
		return body[:maxUnpacked], true, nil
	}
	if err != nil && r.Cut && len(body) > 0 {
		return body, true, nil
	}
	return body, false, err
}

func (w *reducer) jsonBody(text string, cut bool) (string, bool) {
	n, err := readJSON(text)
	limit := errors.Is(err, errMany) || errors.Is(err, errDeep)
	if n == nil || (err != nil && !cut && !limit) || (n.kind != '{' && n.kind != '[') {
		return "", false
	}
	said := w.rendered(n, false)
	if limit {
		said += "\n(more was not read)"
	}
	return said, true
}

func (w *reducer) multipart(body []byte, boundary string, cut bool) (string, bool) {
	if boundary == "" {
		return "", false
	}
	var out []string
	parts := multipart.NewReader(bytes.NewReader(body), boundary)
	for i := 0; ; i++ {
		p, err := parts.NextRawPart()
		if errors.Is(err, io.EOF) || (err != nil && cut && len(out) > 0) || i > maxNames {
			break
		}
		if err != nil {
			return "", false
		}
		field := p.FormName()
		if p.FileName() != "" {
			out = append(out, w.formName(field)+"=<a file, "+typeName(p.Header.Get("Content-Type"))+">")
			continue
		}
		v, err := io.ReadAll(p)
		if err != nil && !cut {
			return "", false
		}
		out = append(out, w.formName(field)+"="+w.formValue(field, string(v)))
	}
	return strings.Join(out, "&"), len(out) > 0
}

func last(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[len(s)-1]
}

// xml writes the elements down again, with their local names and no namespace.
// Comments, instructions and a DOCTYPE are read over.
func (w *reducer) xml(body []byte, cut bool) (string, bool) {
	d := xml.NewDecoder(bytes.NewReader(body))
	var b strings.Builder
	var open, fields []string
	names := 0
	for {
		t, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if cut && names > 0 {
				break
			}
			return "", false
		}
		switch v := t.(type) {
		case xml.StartElement:
			if names++; names > maxNames || len(open) >= maxDepth || b.Len() > maxShown {
				return b.String() + "\n(more was not read)", true
			}
			n := w.name(v.Name.Local)
			open, fields = append(open, n), append(fields, inside(last(fields), v.Name.Local))
			b.WriteString("<" + n)
			for _, a := range v.Attr {
				if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
					continue
				}
				fmt.Fprintf(&b, ` %s="%s"`, w.name(a.Name.Local), w.marks.mark(a.Value, '"', inside(fields[len(fields)-1], a.Name.Local)))
			}
			b.WriteByte('>')
		case xml.EndElement:
			if len(open) == 0 {
				return "", false
			}
			b.WriteString("</" + open[len(open)-1] + ">")
			open, fields = open[:len(open)-1], fields[:len(fields)-1]
		case xml.CharData:
			if text := strings.TrimSpace(string(v)); text != "" {
				if len(fields) == 0 {
					return "", false
				}
				b.WriteString(w.marks.mark(text, '"', fields[len(fields)-1]))
			}
		}
	}
	return b.String(), names > 0 && (len(open) == 0 || cut)
}
