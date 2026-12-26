package modelcall

import (
	"encoding/xml"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Answer is a made up response, ready for the application.
type Answer struct {
	Status int
	// Type is the media type of Body, which is JSON, or XML where the request was
	// one that is answered so. Both are empty for a status that has no body.
	Type string
	Body []byte
}

const (
	maxFilled  = 1 << 20
	maxList    = 100
	maxText    = 2000
	maxXML     = 64 << 10
	safeNumber = 1 << 53
	nowhere    = "https://example.test/"
	invented   = "example"
)

// ErrUnusable says that the model did not answer with a response.
var ErrUnusable = errors.New("the model did not return a usable response")

// Fill turns what a model wrote into a response.
//
// The order is what makes it hold. The answer is parsed. What the model made up
// is cleaned. Then the application's own values are put in the place of their
// marks, once, as values in the tree, so a value with quotes and braces in it is
// still one value and can add no field. Then it is written down.
//
// asked is the host that the application called, the only real one an address in
// the answer may lead to. An application follows an address it is given, often
// with its own token, and to a service inside no rule is asked at all.
func (m *Marks) Fill(raw, asked string) (Answer, error) {
	status, body, err := readAnswer(raw)
	if err != nil {
		return Answer{}, err
	}
	if (status < 200 || status > 299) && (status < 400 || status > 599) {
		return Answer{}, ErrUnusable
	}
	if status == http.StatusNoContent {
		return Answer{Status: status}, nil
	}
	a, err := m.answer(&filler{marks: m, asked: strings.ToLower(asked)}, status, body)
	if err != nil || !m.settled(a, asked) {
		return Answer{}, ErrUnusable
	}
	return a, nil
}

// settled judges a finished answer once more, exactly as it leaves. Cleaning it a
// second time must change nothing: whatever it would change came to be after it was
// judged. The application's own values are left alone.
func (m *Marks) settled(a Answer, asked string) bool {
	f := &filler{marks: m, asked: strings.ToLower(asked), mine: map[string]bool{}}
	for _, v := range m.values {
		if !v.secret {
			f.mine[asJSON(v.text)] = true
		}
	}
	body := &node{kind: '"', text: string(a.Body)}
	if a.Type == "application/json" {
		var err error
		if body, err = readJSON(string(a.Body)); err != nil {
			// The body can be one text or number, which is read as well.
			return false
		}
	}
	if a.Type == "application/json" && !f.clean(body, "") || a.Type != "application/json" && !f.cleanXML(string(a.Body)) {
		return false
	}
	again, err := m.answer(f, a.Status, body)
	return err == nil && string(again.Body) == string(a.Body)
}

// clean looks at each text of a finished answer and changes nothing. It shares no
// step with the cleaning, so a step that is missing there is not missing here.
func (f *filler) clean(n *node, field string) bool {
	if n.kind == '"' && !f.mine[asJSON(n.text)] && f.leadsAway(n.text, field) {
		return false
	}
	for i, k := range n.kids {
		name := field
		if n.kind == '{' {
			name = n.names[i]
		}
		if !f.clean(k, name) {
			return false
		}
	}
	return true
}

// cleanXML does the same for XML, with the text of each element as the application
// reads it.
func (f *filler) cleanXML(s string) bool {
	d := xml.NewDecoder(strings.NewReader(s))
	var names, texts []string
	for {
		t, err := d.RawToken()
		if err != nil {
			return errors.Is(err, io.EOF)
		}
		switch v := t.(type) {
		case xml.StartElement:
			if scripted[strings.ToLower(v.Name.Local)] {
				return false
			}
			for _, a := range v.Attr {
				name := strings.ToLower(a.Name.Local)
				namespace := a.Name.Space == "xmlns" || name == "xmlns"
				if strings.HasPrefix(name, "on") || pageNamespace.MatchString(a.Value) ||
					(!namespace && !f.mine[asJSON(a.Value)] && f.leadsAway(a.Value, name)) {
					return false
				}
			}
			names, texts = append(names, v.Name.Local), append(texts, "")
		case xml.CharData:
			if len(texts) > 0 {
				texts[len(texts)-1] += string(v)
			}
		case xml.EndElement:
			at := len(texts) - 1
			if at < 0 || (!f.mine[asJSON(texts[at])] && f.leadsAway(strings.TrimSpace(texts[at]), names[at])) {
				return false
			}
			names, texts = names[:at], texts[:at]
		}
	}
}

// leadsAway says that a text is, or holds, an address that is not allowed, or what a
// page would run.
func (f *filler) leadsAway(s, field string) bool {
	s = strings.TrimSpace(broken.Replace(s))
	if s == "" || wholeMark.MatchString(s) {
		return false
	}
	good := f.allowed(s)
	if leads(field) {
		return !good && !f.isPath(s) && !f.hostAllowed(s)
	}
	if strings.ContainsAny(s, "<>") || scriptScheme.MatchString(s) {
		return true
	}
	spaced := strings.Contains(s, " ")
	if !good && (opens.MatchString(s) || !spaced && (local.MatchString(s) ||
		absolute.MatchString(s) && !harmlessName.MatchString(s) || !strings.EqualFold(field, "version") && isIP(hostPart(s)))) {
		return true
	}
	for _, a := range embedded.FindAllString(s, -1) {
		if !f.allowed(strings.TrimRight(strings.TrimLeft(a, " \"'(=,"), ".,;:!?)]")) {
			return true
		}
	}
	return false
}

func asJSON(s string) string {
	var b strings.Builder
	quote(&b, s)
	return b.String()
}

func (m *Marks) answer(f *filler, status int, body *node) (Answer, error) {
	if m.xml != "" {
		if text, ok := f.madeUpXML(body); ok && f.err == nil {
			return Answer{Status: status, Type: m.xml, Body: []byte(text)}, nil
		}
	}
	out := f.node(body, "", 0)
	if f.err != nil {
		return Answer{}, f.err
	}
	var b strings.Builder
	out.write(&b)
	return Answer{Status: status, Type: "application/json", Body: []byte(b.String())}, nil
}

func readAnswer(raw string) (int, *node, error) {
	texts := []string{raw}
	if i, j := strings.Index(raw, "{"), strings.LastIndex(raw, "}"); i >= 0 && j > i {
		texts = []string{raw[i : j+1], raw}
	}
	for _, t := range texts {
		n, err := readJSON(quoteBareMarks(t))
		if err != nil || n.kind != '{' {
			continue
		}
		status, body := http.StatusOK, &node{kind: '{'}
		for i, name := range n.names {
			switch name {
			case "status":
				s, err := strconv.Atoi(n.kids[i].text)
				if err != nil {
					return 0, nil, ErrUnusable
				}
				if s != 0 {
					status = s
				}
			case "body":
				body = n.kids[i]
			}
		}
		return status, body, nil
	}
	return 0, nil, ErrUnusable
}

var (
	bareMark  = regexp.MustCompile(`^\[hidden-\d+\]`)
	wholeMark = regexp.MustCompile(`^"?\[hidden-(\d+)\]"?$`)
	anyMark   = regexp.MustCompile(`\[hidden-\d+\]`)
)

// quoteBareMarks puts quotes around a mark that stands where a value does. A
// model leaves them out where the value was a number. Inside a text nothing is
// touched.
func quoteBareMarks(s string) string {
	var b strings.Builder
	inside := false
	for i := 0; i < len(s); i++ {
		switch {
		case inside && s[i] == '\\' && i+1 < len(s):
			b.WriteByte(s[i])
			i++
		case s[i] == '"':
			inside = !inside
		case !inside && s[i] == '[':
			if m := bareMark.FindString(s[i:]); m != "" {
				b.WriteString(`"` + m + `"`)
				i += len(m) - 1
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

type filler struct {
	// mine are the application's own values while a finished answer is judged, and
	// nil while it is made.
	mine  map[string]bool
	marks *Marks
	asked string
	size  int
	err   error
}

// add counts what the answer will take, so that one long value that is repeated
// many times is stopped before it is built.
func (f *filler) add(n int) bool {
	if f.size += n + 4; f.size > maxFilled && f.err == nil {
		f.err = ErrUnusable
	}
	return f.err == nil
}

func (f *filler) node(n *node, field string, depth int) *node {
	if depth > maxDepth || (n.kind == '[' && len(n.kids) > maxList) {
		f.err = ErrUnusable
	}
	if !f.add(0) {
		return n
	}
	switch n.kind {
	case '{':
		out := &node{kind: '{'}
		seen := map[string]bool{}
		for i, k := range n.kids {
			name, ok := f.key(n.names[i])
			if !ok || seen[name] {
				continue
			}
			seen[name] = true
			kid := f.node(k, within(field, name), depth+1)
			if f.err != nil || !f.add(len(name)) {
				return n
			}
			out.names, out.kids = append(out.names, name), append(out.kids, kid)
		}
		return out
	case '[':
		out := &node{kind: '['}
		for _, k := range n.kids {
			kid := f.node(k, field, depth+1)
			if f.err != nil {
				return n
			}
			out.kids = append(out.kids, kid)
		}
		return out
	case '"':
		if v, ok := f.own(n.text); ok {
			f.add(len(v.text))
			return v
		}
		text := f.madeUp(n.text, field)
		if text != n.text && text == f.home() && isNext(field) {
			// Many applications follow next until it is empty.
			return &node{kind: 'n', text: "null"}
		}
		f.add(len(text))
		return &node{kind: '"', text: text}
	case '0':
		if f.mine[asJSON(n.text)] {
			return n
		}
		v, err := strconv.ParseFloat(n.text, 64)
		if err != nil || math.Abs(v) > safeNumber {
			f.err = ErrUnusable
		}
	}
	return n
}

// own is the value a whole text stands for, when it is a mark of this request.
// A secret stays a mark.
func (f *filler) own(text string) (*node, bool) {
	if f.mine != nil {
		return &node{kind: '"', text: text}, f.mine[asJSON(text)] || wholeMark.MatchString(text)
	}
	m := wholeMark.FindStringSubmatch(text)
	if m == nil {
		return nil, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 || n > len(f.marks.values) {
		return nil, false
	}
	v := f.marks.values[n-1]
	if v.secret {
		return &node{kind: '"', text: markText(n - 1)}, true
	}
	return &node{kind: v.kind, text: v.text}, true
}

// noKey are names that mean something to the language that reads the answer.
var noKey = map[string]bool{"__proto__": true, "constructor": true, "prototype": true}

func (f *filler) key(name string) (string, bool) {
	if v, ok := f.own(name); ok {
		name = v.text
	} else {
		name = bounded(harmless(anyMark.ReplaceAllString(name, invented)), 200)
	}
	return name, !noKey[name] && !strings.HasPrefix(name, "$")
}

func bounded(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most])
	}
	return s
}

// madeUp cleans a text the model wrote.
func (f *filler) madeUp(s, field string) string {
	if len(s) > maxText {
		f.err = ErrUnusable
		return ""
	}
	// Inside a longer text a value could become a part of an address.
	s = anyMark.ReplaceAllString(s, invented)
	s = tagless(s)
	if !isID(field) {
		return schemeless(f.addresses(s, field))
	}
	// Taken out before the address is judged, or h/ttps: becomes one afterwards.
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\?#%`, r) {
			return -1
		}
		return r
	}, s)
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", "")
	}
	if schemeless(f.addresses(s, field)) != s {
		return invented
	}
	return s
}

// isNext says that a field is where an application goes on to the next page.
func isNext(field string) bool {
	for _, w := range strings.Split(Fold(field), "_") {
		if w == "next" || w == "prev" || w == "previous" {
			return true
		}
	}
	return false
}

// within names a field for what it stands in, so that href in next is a next one.
func within(outer, name string) string {
	if isNext(outer) && leads(name) {
		return "next_" + name
	}
	return name
}

func isID(field string) bool {
	return strings.EqualFold(field, "id") || strings.HasSuffix(strings.ToLower(field), "_id") || strings.HasSuffix(field, "Id")
}

var scriptScheme = regexp.MustCompile(`(?i)^(?:javascript|data|vbscript):`)

// exampleHost is a name that exists nowhere.
var exampleHost = regexp.MustCompile(`^(?:[a-z0-9-]+\.)*example\.test$`)

// harmless takes out what a page would run if the application does not escape
// it. We wrote the text, so it must not show up as the application's fault.
func harmless(s string) string { return schemeless(tagless(s)) }

func tagless(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '<' || r == '>' || (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s))
}

func schemeless(s string) string {
	for scriptScheme.MatchString(broken.Replace(s)) {
		s = strings.TrimSpace(scriptScheme.ReplaceAllString(broken.Replace(s), ""))
	}
	return s
}

var (
	mail = regexp.MustCompile(`([A-Za-z0-9._%+-]+)@[A-Za-z0-9.-]+`)
	// absolute is a text that a parser reads as an address of its own: a scheme and
	// anything after it, or two slashes of either kind.
	absolute = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:\S|^[/\\]{2}`)
	// harmlessName is a name that looks like a scheme and leads nowhere. With a
	// slash after the colon it is an address like any other, and opens has it first.
	harmlessName = regexp.MustCompile(`(?i)^(?:arn|urn|sha256):`)
	// opens is an address that also holds a space, where "see:this one" is none.
	opens = regexp.MustCompile(`(?i)^(?:https?|ftp|file|javascript|vbscript|data|gopher|wss?|blob):\S|^[a-z][a-z0-9+.-]*:[/\\]|^[/\\]{2}`)
	// embedded is the same inside a longer text, where "see:this" is no address.
	embedded = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*:[/\\]+[^\s"'<>` + "`" + `]*|\b(?:https?|ftp|file|javascript|vbscript|data|gopher|wss?|blob):[^\s"'<>` + "`" + `]+|(?:^|[\s"'(=,])[/\\]{2}[^\s"'<>` + "`" + `]+`)
	// local is this machine, or a number that is one, as a whole text.
	local  = regexp.MustCompile(`(?i)^localhost(?:$|[:/?#.])`)
	broken = strings.NewReplacer("\t", "", "\n", "", "\r", "")
)

// leads says that an application follows what stands in a field. It goes by the
// words of the name, so that security, which has uri in it, is none.
func leads(field string) bool {
	for _, w := range strings.Split(Fold(field), "_") {
		switch strings.TrimSuffix(w, "s") {
		case "link", "href", "domain", "redirect", "callback", "location", "server", "webhook", "origin", "proxy",
			"next", "prev", "previou", "ip", "addr", "website", "hostname", "src":
			return true
		}
		for _, end := range []string{"url", "uri", "host", "endpoint", "urls", "uris", "hosts", "endpoints"} {
			if strings.HasSuffix(w, end) {
				return true
			}
		}
	}
	return false
}

// addresses keeps an address only when it is one of a few forms, and does not try to
// know the others: 127.1, 0x7f.0.0.1 and a name with a dot at its end are all
// this machine to some client, and there is always one more.
//
// In a field that an application follows, that holds for every text. In any other
// it holds for whatever a parser reads as an address of its own.
func (f *filler) addresses(s, field string) string {
	if s == "" {
		return s
	}
	// A parser takes tabs and line breaks out before it reads.
	whole := broken.Replace(s)
	switch {
	case leads(field):
		if f.allowed(whole) || f.isPath(whole) || f.hostAllowed(whole) {
			return whole
		}
		return f.home()
	case opens.MatchString(whole), !strings.Contains(whole, " ") && ((absolute.MatchString(whole) && !harmlessName.MatchString(whole)) || local.MatchString(whole) ||
		(!strings.EqualFold(field, "version") && isIP(hostPart(whole)))):
		if f.allowed(whole) {
			return whole
		}
		return f.home()
	}
	if len(embedded.FindAllString(whole, -1)) != len(embedded.FindAllString(s, -1)) {
		s = whole
	}
	s = embedded.ReplaceAllStringFunc(s, func(a string) string {
		lead := ""
		if strings.ContainsRune(" \t\n\"'(=,", rune(a[0])) {
			lead, a = a[:1], a[1:]
		}
		end := strings.TrimRight(a, ".,;:!?)]")
		if f.allowed(end) {
			return lead + a
		}
		return lead + f.home() + a[len(end):]
	})
	return mail.ReplaceAllString(s, "${1}@example.test")
}

// home is where everything leads that is not allowed: back to the host that was
// asked, which this environment answers for.
func (f *filler) home() string {
	if f.asked == "" {
		return nowhere
	}
	return "https://" + f.asked + "/"
}

// isIP is an address by number, with a port or without.
func isIP(s string) bool {
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	return net.ParseIP(strings.Trim(s, "[]")) != nil
}

// hostPart is what stands before a path.
func hostPart(s string) string {
	if i := strings.IndexAny(s, `/\?#`); i >= 0 {
		return s[:i]
	}
	return s
}

// isPath is a path on the host that was asked: one slash, not two.
func (f *filler) isPath(a string) bool {
	return a[0] == '/' && !strings.HasPrefix(a, "//") && !strings.ContainsAny(a, "\\ ")
}

// allowed is http or https, to the host that was asked or to example.test, on the
// usual port and as nobody.
func (f *filler) allowed(a string) bool {
	if strings.ContainsAny(a, "\\ ") {
		return false
	}
	u, err := url.Parse(a)
	if err != nil || u.User != nil || !strings.HasPrefix(strings.ToLower(a), u.Scheme+"://") {
		return false
	}
	switch u.Scheme + u.Port() {
	case "http", "https", "http80", "https443":
		return f.hostAllowed(u.Hostname())
	}
	return false
}

func (f *filler) hostAllowed(host string) bool {
	host = strings.ToLower(host)
	return host != "" && (host == f.asked || exampleHost.MatchString(host))
}

// madeUpXML cleans an answer that is XML as a whole, which some services speak.
// Each text between two tags is a value of its own. Only the body itself may be
// XML: a text inside an answer is shown by pages, and there tags are taken out.
func (f *filler) madeUpXML(body *node) (string, bool) {
	s := strings.TrimSpace(body.text)
	if body.kind != '"' {
		return "", false
	}
	if !strings.HasPrefix(s, "<") || !strings.Contains(s, "</") || (len(s) > maxXML && f.mine == nil) {
		return "", false
	}
	d := xml.NewDecoder(strings.NewReader(s))
	var b strings.Builder
	var open []string
	value := func(text, field string) string {
		if v, ok := f.own(strings.TrimSpace(text)); ok {
			f.add(len(v.text))
			return v.text
		}
		f.add(len(text))
		if len(text) > maxText {
			f.err = ErrUnusable
			return ""
		}
		clean := schemeless(f.addresses(tagless(anyMark.ReplaceAllString(text, invented)), field))
		if clean != text && clean == f.home() && isNext(field) {
			return ""
		}
		return clean
	}
	// The text of an element is joined before it is judged, because a comment, an
	// instruction or CDATA can stand in the middle of an address. Text beside other
	// elements could be joined by the application, so an answer with that is refused.
	var texts []string
	var kids []bool
	flush := func() bool {
		at := len(open) - 1
		if at < 0 {
			return true
		}
		text := texts[at]
		texts[at] = ""
		if strings.TrimSpace(text) == "" {
			b.WriteString(text)
			return true
		}
		if kids[at] {
			return false
		}
		kids[at] = true
		b.WriteString(escapeXML(value(text, open[at])))
		return true
	}
	for {
		t, err := d.RawToken()
		if err != nil {
			break
		}
		switch v := t.(type) {
		case xml.StartElement:
			if len(open) >= maxDepth {
				f.err = ErrUnusable
				return "", true
			}
			if scripted[strings.ToLower(v.Name.Local)] || !flush() {
				return "", false
			}
			if len(kids) > 0 {
				kids[len(kids)-1] = true
			}
			name := tag(v.Name)
			open, texts, kids = append(open, name), append(texts, ""), append(kids, false)
			b.WriteString("<" + name)
			for _, a := range v.Attr {
				if strings.HasPrefix(strings.ToLower(a.Name.Local), "on") {
					continue
				}
				text := a.Value
				// The name of a namespace looks like an address and is never opened.
				if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
					if text = harmless(text); pageNamespace.MatchString(text) {
						return "", false
					}
				} else {
					text = value(text, a.Name.Local)
				}
				b.WriteString(" " + tag(a.Name) + `="` + escapeXML(text) + `"`)
			}
			b.WriteByte('>')
		case xml.EndElement:
			if len(open) == 0 || open[len(open)-1] != tag(v.Name) || !flush() {
				return "", false
			}
			open, texts, kids = open[:len(open)-1], texts[:len(texts)-1], kids[:len(kids)-1]
			b.WriteString("</" + tag(v.Name) + ">")
		case xml.CharData:
			if len(open) > 0 {
				texts[len(open)-1] += string(v)
			} else if strings.TrimSpace(string(v)) != "" {
				return "", false
			}
		}
	}
	if d.InputOffset() < int64(len(s)) || len(open) > 0 {
		return "", false
	}
	return b.String(), true
}

// scripted are elements that make a page do something. No service's XML has them.
var scripted = map[string]bool{
	"html": true, "script": true, "img": true, "svg": true, "iframe": true, "embed": true, "style": true, "base": true, "math": true,
}

// pageNamespace is one whose elements a browser runs, under any prefix.
var pageNamespace = regexp.MustCompile(`(?i)1999/xhtml|2000/svg|1998/math`)

func tag(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

func escapeXML(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
