package mockpack_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// This is a table of adversarial bodies. Each dirty row plants fake secrets in
// a shape the sanitizer must remove. Many rows are expected to fail until the
// holes they describe are closed. A failing row stays failing and is reported;
// it is never weakened or skipped. Every value is synthetic and built at run
// time, so no literal here has the shape of a real credential.

type kind int

const (
	kindJSON kind = iota
	kindForm
	kindXML
	kindText
	kindSSE
	kindNDJSON
)

var allKinds = []kind{kindJSON, kindForm, kindXML, kindText, kindSSE, kindNDJSON}

func (k kind) String() string {
	switch k {
	case kindJSON:
		return "JSON"
	case kindForm:
		return "Form"
	case kindXML:
		return "XML"
	case kindText:
		return "Text"
	case kindSSE:
		return "SSE"
	case kindNDJSON:
		return "NDJSON"
	}
	return "unknown"
}

func (k kind) contentType() string {
	switch k {
	case kindJSON:
		return "application/json"
	case kindForm:
		return "application/x-www-form-urlencoded"
	case kindXML:
		return "application/xml"
	case kindText:
		return "text/plain"
	case kindSSE:
		return "text/event-stream"
	case kindNDJSON:
		return "application/x-ndjson"
	}
	return "application/octet-stream"
}

// row is one dirty body. raw is the complete response body as the provider sent it.
type row struct {
	name      string
	kind      kind
	raw       string
	sentinels []string
}

// keepRow is ordinary content that must survive sanitizing.
type keepRow struct {
	name        string
	kind        kind
	raw         string
	mustContain []string
	// anyOf needs at least one of these substrings in the output.
	anyOf []string
	// exact requires the output to equal the raw body.
	exact bool
	// jsonEq requires the output to be JSON-equal to the raw body.
	jsonEq bool
}

// sentinel is a fake value that is only caught because of the name it follows.
func sentinel(tag string) string {
	return mockpack.FakeParts("SENTINEL", "-", tag, "-", "ZQ7")
}

// keyShaped is a fake value that the key rule matches by shape.
func keyShaped(tag string) string {
	return mockpack.FakeParts("s", "k", "_", "live", "_", "SENTINELKEY", tag)
}

// awsShaped is a fake value shaped like an AWS access key id.
func awsShaped(tag string) string {
	var b []byte
	for _, c := range []byte(strings.ToUpper(tag)) {
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			b = append(b, c)
		}
	}
	for len(b) < 16 {
		b = append(b, 'X')
	}
	return mockpack.FakeParts("AK", "IA", string(b[:16]))
}

// jsonString quotes a Go string as a JSON string literal.
func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// jsonMarshal marshals a value to JSON without escaping HTML.
func jsonMarshal(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// wrap places a payload string as the value of a field called "note" in each body kind.
func wrap(k kind, payload string) string {
	switch k {
	case kindJSON, kindNDJSON:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(map[string]string{"note": payload})
		return buf.String()
	case kindForm:
		return "note=" + url.QueryEscape(payload)
	case kindXML:
		var buf bytes.Buffer
		buf.WriteString("<r><note>")
		_ = xml.EscapeText(&buf, []byte(payload))
		buf.WriteString("</note></r>")
		return buf.String()
	case kindSSE:
		var b strings.Builder
		for _, line := range strings.Split(payload, "\n") {
			b.WriteString("data: " + line + "\n")
		}
		b.WriteString("\n")
		return b.String()
	}
	return payload
}

// wrapped crosses one payload with all six body kinds.
func wrapped(id, label, payload string, sents ...string) []row {
	rows := make([]row, 0, len(allKinds))
	for _, k := range allKinds {
		rows = append(rows, row{
			name:      id + "/" + label + "/" + k.String(),
			kind:      k,
			raw:       wrap(k, payload),
			sentinels: sents,
		})
	}
	return rows
}

// only is one raw body in one kind, not wrapped.
func only(id, label string, k kind, raw string, sents ...string) row {
	return row{name: id + "/" + label + "/" + k.String(), kind: k, raw: raw, sentinels: sents}
}

// hostileVolume is one element with 5,000 attributes that share a local name
// under different namespace prefixes, plus a password element holding secret.
func hostileVolume(secret string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><r`)
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&b, ` xmlns:p%d="urn:p%d"`, i, i)
	}
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&b, ` p%d:id="1"`, i)
	}
	b.WriteString(`><password>` + secret + `</password></r>`)
	return b.String()
}

func dirtyRows() []row {
	var rows []row

	// A. nested in a string.
	a1 := sentinel("A1")
	rows = append(rows, wrapped("A1", "json-in-string", `{"password":"`+a1+`"}`, a1)...)
	a2 := sentinel("A2")
	rows = append(rows, wrapped("A2", "xml-in-string", `<user><password>`+a2+`</password></user>`, a2)...)
	a3 := sentinel("A3")
	rows = append(rows, wrapped("A3", "depth-two", `{"inner":"<user><password>`+a3+`</password></user>"}`, a3)...)
	a4 := sentinel("A4")
	rows = append(rows, wrapped("A4", "array-of-objects", `[{"id":1,"client_secret":"`+a4+`"}]`, a4)...)

	// B. split across tokens, lines and elements.
	b1 := sentinel("B1")
	rows = append(rows, wrapped("B1", "text-level-markup", `<p>password: <b>`+b1+`</b></p>`, b1)...)
	b2 := sentinel("B2")
	rows = append(rows, wrapped("B2", "lines", "password:\n"+b2, b2)...)
	b3 := sentinel("B3")
	rows = append(rows, wrapped("B3", "inline-element", "pass<b></b>word: "+b3, b3)...)
	b4 := sentinel("B4")
	rows = append(rows, only("B4", "raw-comment-splits-name", kindXML, `<r><note>pass<!-- -->word: `+b4+`</note></r>`, b4))
	b5 := sentinel("B5")
	rows = append(rows, only("B5", "raw-cdata-splits", kindXML, `<r><note>pass<![CDATA[word]]>: hun<![CDATA[`+b5+`]]></note></r>`, b5))
	b6 := sentinel("B6")
	rows = append(rows, only("B6", "raw-pi-splits", kindXML, `<r><note>pass<?x y?>word: `+b6+`</note></r>`, b6))
	b7 := sentinel("B7")
	rows = append(rows, only("B7", "raw-sibling-elements", kindXML, `<r><a>password:</a><b>`+b7+`</b></r>`, b7))
	b8 := sentinel("B8")
	rows = append(rows, only("B8", "raw-escaped-nested-document", kindXML, `<r><note>&lt;user&gt;&lt;password&gt;`+b8+`&lt;/password&gt;&lt;/user&gt;</note></r>`, b8))
	b9 := sentinel("B9")
	rows = append(rows, only("B9", "raw-split-over-lines", kindNDJSON, "{\"password\":\n\""+b9+"\"}\n", b9))

	// C. the secret is in a name, not a value.
	c1 := keyShaped("C1")
	rows = append(rows, wrapped("C1", "json-object-key", `{"`+c1+`":1}`, c1)...)
	rows = append(rows, only("C1", "raw-json-object-key", kindJSON, `{"`+c1+`":1}`, c1))
	c2 := keyShaped("C2")
	rows = append(rows, wrapped("C2", "form-field-name", c2+"=1", c2)...)
	rows = append(rows, only("C2", "raw-form-field-name", kindForm, c2+"=1", c2))
	c3 := keyShaped("C3")
	rows = append(rows, only("C3", "raw-xml-element-name", kindXML, `<r><`+c3+`>1</`+c3+`></r>`, c3))
	c4 := keyShaped("C4")
	rows = append(rows, only("C4", "raw-xml-attribute-name", kindXML, `<r `+c4+`="1"/>`, c4))
	c5 := keyShaped("C5")
	rows = append(rows, wrapped("C5", "ndjson-key", `{"`+c5+`":1}`, c5)...)
	rows = append(rows, only("C5", "raw-ndjson-key", kindNDJSON, `{"`+c5+`":1}`+"\n", c5))
	c6 := keyShaped("C6")
	rows = append(rows, wrapped("C6", "sse-data-holds-name", `{"`+c6+`":1}`, c6)...)
	rows = append(rows, only("C6", "raw-sse-data", kindSSE, "data: {\""+c6+"\":1}\n\n", c6))
	c7 := keyShaped("C7")
	rows = append(rows, wrapped("C7", "text-name", c7+": 1", c7)...)
	c8 := sentinel("C8")
	rows = append(rows, wrapped("C8", "secret-name-nested-document", `{"password":{"deep":"`+c8+`"}}`, c8)...)
	rows = append(rows, only("C8", "raw-json", kindJSON, `{"password":{"deep":"`+c8+`"}}`, c8))

	// D. encoded.
	d1 := sentinel("D1")
	rows = append(rows, wrapped("D1", "percent", "password%3A%20"+d1, d1)...)
	rows = append(rows, only("D1", "raw-form-single-encoded", kindForm, "note=password%3A%20"+d1, d1))
	d2 := sentinel("D2")
	rows = append(rows, wrapped("D2", "percent-encoded-json", "%7B%22password%22%3A%22"+d2+"%22%7D", d2)...)
	d3 := sentinel("D3")
	rows = append(rows, wrapped("D3", "json-double-encoded", jsonString(`{"password":"`+d3+`"}`), d3)...)
	d4 := sentinel("D4")
	rows = append(rows, wrapped("D4", "json-double-encoded-twice", jsonString(jsonString(`{"password":"`+d4+`"}`)), d4)...)
	d5 := sentinel("D5")
	rows = append(rows, wrapped("D5", "unicode-escaped-name", "password: "+d5, d5)...)
	rows = append(rows, only("D5", "raw-json-escape", kindJSON, `{"note":"password: `+d5+`"}`, d5))

	// E. unterminated structure.
	e1 := sentinel("E1")
	rows = append(rows, wrapped("E1", "unclosed-object", `{"password":"`+e1, e1)...)
	e2 := sentinel("E2")
	rows = append(rows, wrapped("E2", "unclosed-xml", `<user><password>`+e2, e2)...)
	e3 := sentinel("E3")
	rows = append(rows, wrapped("E3", "unclosed-array", `[{"password":"`+e3, e3)...)
	e4 := sentinel("E4")
	rows = append(rows, wrapped("E4", "truncated-close-tag", `<user><password>`+e4+`</pass`, e4)...)
	e5 := sentinel("E5")
	rows = append(rows, wrapped("E5", "unterminated-double-encoded", "\"{\\\"password\\\":\\\""+e5, e5)...)
	e6 := sentinel("E6")
	rows = append(rows, wrapped("E6", "deep-unclosed-object", `{"a":{"b":{"password":"`+e6, e6)...)

	// F. after a prefix or a byte-order mark.
	f1 := sentinel("F1")
	rows = append(rows, wrapped("F1", "prefix-data", "data: <user><password>"+f1+"</password></user>", f1)...)
	f2 := sentinel("F2")
	rows = append(rows, wrapped("F2", "prefix-note", `note {"password":"`+f2+`"}`, f2)...)
	f3 := sentinel("F3")
	rows = append(rows, wrapped("F3", "bom-json", "\uFEFF"+`{"password":"`+f3+`"}`, f3)...)
	f4 := sentinel("F4")
	rows = append(rows, wrapped("F4", "bom-xml", "\uFEFF"+`<user><password>`+f4+`</password></user>`, f4)...)
	f5 := sentinel("F5")
	rows = append(rows, wrapped("F5", "prefix-array", `>> [{"password":"`+f5+`"}]`, f5)...)
	f6 := sentinel("F6")
	rows = append(rows, wrapped("F6", "whitespace-and-trailing", "  \t"+`{"password":"`+f6+`"}`+" trailing words", f6)...)
	f7 := sentinel("F7")
	rows = append(rows, wrapped("F7", "bare-element", `see <password>`+f7+`</password>`, f7)...)

	// G. two or more secrets in one body. Both must vanish.
	g1a := sentinel("G1a")
	g1k := awsShaped("G1")
	rows = append(rows, wrapped("G1", "xml-password-and-aws-key", `<user><password>`+g1a+`</password><key>`+g1k+`</key></user>`, g1a, g1k)...)
	g2a, g2b := sentinel("G2a"), sentinel("G2b")
	rows = append(rows, wrapped("G2", "json-token-and-password", `{"token":"`+g2a+`","note":"hello","password":"`+g2b+`"}`, g2a, g2b)...)
	g3a, g3b := sentinel("G3a"), sentinel("G3b")
	rows = append(rows, wrapped("G3", "pairs", "password="+g3a+"; token="+g3b, g3a, g3b)...)
	g4a := sentinel("G4a")
	g4b := mockpack.FakeParts("SENTINEL", "-", "G4b", "-", "ZQ7", "-", "LONGBEARERTOKEN")
	rows = append(rows, wrapped("G4", "markup-then-bearer", "<b>x</b> then password: "+g4a+" then a bearer header: Authorization: Bearer "+g4b, g4a, g4b)...)

	// H. hostile volume. XML only, raw.
	h := sentinel("H")
	rows = append(rows, only("H", "raw-hostile-volume", kindXML, hostileVolume(h), h))

	// I. a credential name hidden by a zero width space, fullwidth letters or an
	// HTML entity, and the name and value members that sit side by side in JSON.
	i1 := sentinel("I1")
	rows = append(rows, wrapped("I1", "zero-width-space-in-name", "pass\u200Bword: "+i1, i1)...)
	i2 := sentinel("I2")
	rows = append(rows, wrapped("I2", "fullwidth-name", "\uFF50\uFF41\uFF53\uFF53\uFF57\uFF4F\uFF52\uFF44: "+i2, i2)...)
	i3 := sentinel("I3")
	rows = append(rows, wrapped("I3", "entity-name", "&#112;assword: "+i3, i3)...)
	i4 := sentinel("I4")
	rows = append(rows, only("I4", "raw-sibling-env", kindJSON, `{"env":[{"name":"PASSWORD","value":"`+i4+`"}]}`, i4))
	rows = append(rows, wrapped("I4", "sibling-env", `{"env":[{"name":"PASSWORD","value":"`+i4+`"}]}`, i4)...)
	i5 := sentinel("I5")
	rows = append(rows, only("I5", "raw-sibling-key", kindJSON, `{"key":"api_key","value":"`+i5+`"}`, i5))
	rows = append(rows, wrapped("I5", "sibling-key", `{"key":"api_key","value":"`+i5+`"}`, i5)...)
	i6 := sentinel("I6")
	rows = append(rows, only("I6", "raw-sibling-header", kindJSON, `{"headers":[{"header":"Authorization","value":"Bearer `+i6+`"}]}`, i6))
	rows = append(rows, wrapped("I6", "sibling-header", `{"headers":[{"header":"Authorization","value":"Bearer `+i6+`"}]}`, i6)...)

	// J. an encoded or hidden credential in the text before a document that follows
	// it, and the same with the document first. The prefix must not keep the value.
	j1 := sentinel("J1")
	rows = append(rows, wrapped("J1", "percent-then-markup", "password%3A%20"+j1+" and then <b>x</b>", j1)...)
	j2 := sentinel("J2")
	rows = append(rows, wrapped("J2", "zero-width-then-json", "pass\u200Bword: "+j2+" then {\"a\":1}", j2)...)
	j3 := sentinel("J3")
	rows = append(rows, wrapped("J3", "entity-then-markup", "&#112;assword: "+j3+" then <b>x</b>", j3)...)
	j4 := sentinel("J4")
	rows = append(rows, wrapped("J4", "json-then-percent", "{\"a\":1} then password%3A%20"+j4, j4)...)

	// L. a credential name with a format character or fullwidth letters, as a JSON
	// key, a form field, an XML attribute, an NDJSON key and an SSE data key.
	l1 := sentinel("L1")
	rows = append(rows, only("L1", "raw-json-key-zero-width", kindJSON, `{"pass\u200Bword":"`+l1+`"}`, l1))
	rows = append(rows, wrapped("L1", "json-key-zero-width", `{"pass\u200Bword":"`+l1+`"}`, l1)...)
	l2 := sentinel("L2")
	rows = append(rows, only("L2", "raw-json-key-fullwidth", kindJSON, `{"\uFF50\uFF41\uFF53\uFF53\uFF57\uFF4F\uFF52\uFF44":"`+l2+`"}`, l2))
	rows = append(rows, wrapped("L2", "json-key-fullwidth", `{"\uFF50\uFF41\uFF53\uFF53\uFF57\uFF4F\uFF52\uFF44":"`+l2+`"}`, l2)...)
	l3 := sentinel("L3")
	rows = append(rows, only("L3", "raw-form-field-zero-width", kindForm, "pass%E2%80%8Bword="+l3, l3))
	l4 := sentinel("L4")
	fullwidthPassword := "\uFF50\uFF41\uFF53\uFF53\uFF57\uFF4F\uFF52\uFF44"
	rows = append(rows, only("L4", "raw-form-field-fullwidth", kindForm, url.QueryEscape(fullwidthPassword)+"="+l4, l4))
	l5 := sentinel("L5")
	rows = append(rows, only("L5", "raw-xml-attribute-fullwidth", kindXML, `<r `+fullwidthPassword+`="`+l5+`"/>`, l5))
	l6 := sentinel("L6")
	rows = append(rows, only("L6", "raw-ndjson-key-zero-width", kindNDJSON, `{"pass\u200Bword":"`+l6+`"}`+"\n", l6))
	l7 := sentinel("L7")
	rows = append(rows, only("L7", "raw-sse-data-zero-width-key", kindSSE, "data: "+`{"pass\u200Bword":"`+l7+`"}`+"\n\n", l7))

	// M. a placeholder that sits next to a credential. The sentinel is glued to the
	// placeholder or follows it, and must not survive as a value.
	m1 := sentinel("M1")
	rows = append(rows, wrapped("M1", "placeholder-then-value", "password: REDACTED "+m1, m1)...)
	m2 := sentinel("M2")
	rows = append(rows, wrapped("M2", "placeholder-glued-value", "password: REDACTED"+m2, m2)...)
	m3 := sentinel("M3")
	rows = append(rows, wrapped("M3", "xml-document-in-text", "<user><password>REDACTED</password><token>"+m3+"</token></user>", m3)...)

	// N. a credential split across markup, encoded or not, in text, SSE lines, JSON
	// and XML. No planted value may survive in any kind.
	n1 := sentinel("N1")
	rows = append(rows, wrapped("N1", "split-across-markup", "pass<b>word: "+n1+"</b>", n1)...)
	n2 := sentinel("N2")
	rows = append(rows, wrapped("N2", "percent-name-across-markup", "%70ass<b>word</b>: "+n2, n2)...)
	n3 := sentinel("N3")
	rows = append(rows, only("N3", "sse-event-percent", kindSSE, "event: password%3A%20"+n3+"\n\n", n3))
	n4 := sentinel("N4")
	rows = append(rows, only("N4", "sse-comment-name", kindSSE, ": password: "+n4+"\n\n", n4))
	n5 := sentinel("N5")
	rows = append(rows, only("N5", "sse-id-markup", kindSSE, "id: <password>"+n5+"</password>\n\n", n5))
	n6 := sentinel("N6")
	rows = append(rows, only("N6", "json-then-percent", kindJSON, `{"a":1} password%3A%20`+n6, n6))
	n7 := sentinel("N7")
	rows = append(rows, only("N7", "text-markup-then-double-percent", kindText, "<b>x</b> password%253A%2520"+n7, n7))
	n8 := sentinel("N8")
	rows = append(rows, only("N8", "text-note-then-percent", kindText, "[note] password%3A%20"+n8, n8))
	n9 := sentinel("N9")
	rows = append(rows, wrapped("N9", "xml-split-percent-name", "<r><a>password%3A</a><b>"+n9+"</b></r>", n9)...)
	rows = append(rows, only("N9r", "xml-split-percent-name-raw", kindXML, "<r><a>password%3A</a><b>"+n9+"</b></r>", n9))
	n10 := sentinel("N10")
	rows = append(rows, wrapped("N10", "xml-split-percent-letter", "<r><a>pass%77ord:</a><b>"+n10+"</b></r>", n10)...)
	rows = append(rows, only("N10r", "xml-split-percent-letter-raw", kindXML, "<r><a>pass%77ord:</a><b>"+n10+"</b></r>", n10))
	n11 := sentinel("N11")
	rows = append(rows, wrapped("N11", "xml-split-zero-width-entity", "<r><a>pass&#8203;word:</a><b>"+n11+"</b></r>", n11)...)
	rows = append(rows, only("N11r", "xml-split-zero-width-entity-raw", kindXML, "<r><a>pass&#8203;word:</a><b>"+n11+"</b></r>", n11))

	// P. the unterminated and quoted forms of a credential, which take the text
	// route of the sanitizer and the scan when the markup does not parse.
	p1 := sentinel("P1")
	rows = append(rows, wrapped("P1", "unterminated-tag-open", "<3 password%3A%20"+p1, p1)...)
	p2 := sentinel("P2")
	rows = append(rows, wrapped("P2", "unterminated-quote", `"password%3A%20`+p2, p2)...)
	p3 := sentinel("P3")
	rows = append(rows, wrapped("P3", "quoted-string", `"password%3A%20`+p3+`"`, p3)...)

	// Q. markup that is not one XML document: text after a tag, an unclosed tag, and
	// a credential split across tags with text outside them.
	q1 := sentinel("Q1")
	rows = append(rows, wrapped("Q1", "split-tag-name", "pass<b>word</b>: "+q1, q1)...)
	q2 := sentinel("Q2")
	rows = append(rows, wrapped("Q2", "value-inside-tag", "password: <i>"+q2+"</i> ok", q2)...)
	q3 := sentinel("Q3")
	rows = append(rows, wrapped("Q3", "unterminated-tag", "<b>unterminated and password: "+q3, q3)...)
	q4 := sentinel("Q4")
	rows = append(rows, wrapped("Q4", "text-after-tag-encoded", "x <b>y</b> password%3A%20"+q4, q4)...)
	q5 := sentinel("Q5")
	rows = append(rows, wrapped("Q5", "sibling-paragraphs", "<p>password:</p> <p>"+q5+"</p>", q5)...)

	// R. markup that starts with a tag, so the fragment path decides. The split
	// check on the cleaned output catches a name that the walk leaves whole.
	r1 := sentinel("R1")
	rows = append(rows, wrapped("R1", "tag-then-split-name", "<b>pass</b>word: "+r1, r1)...)
	r2 := sentinel("R2")
	rows = append(rows, wrapped("R2", "tag-then-value-in-tag", "<i>x</i>password: <b>"+r2+"</b>", r2)...)
	r3 := sentinel("R3")
	rows = append(rows, wrapped("R3", "tag-then-encoded-name", "<b>password%3A</b> "+r3, r3)...)

	// S. dirty wrapped rows with fragments and stray end tags.
	s1a := sentinel("S1a")
	s1b := sentinel("S1b")
	rows = append(rows, wrapped("S1", "dirty-fragment-credential-both-sides", "pass<b>word</b>: "+s1a+"</fragment><fragment>password: "+s1b, s1a, s1b)...)
	s2 := sentinel("S2")
	rows = append(rows, wrapped("S2", "dirty-fragment-markup-stray-end", "<b>x</b></fragment>password: "+s2, s2)...)
	s3 := sentinel("S3")
	rows = append(rows, wrapped("S3", "dirty-fragment-stray-end-tag", "</i>password: "+s3, s3)...)
	s3b := sentinel("S3b")
	rows = append(rows, only("S3b", "dirty-fragment-stray-end-tag-text", kindText, "x</i>password: "+s3b, s3b))
	s6 := sentinel("S6")
	rows = append(rows, wrapped("S6", "dirty-fragment-nested-markup", "<b>pass</b><i>word: "+s6+"</i>", s6)...)
	s7 := sentinel("S7")
	rows = append(rows, wrapped("S7", "dirty-fragment-percent-in-markup", "<b>%70assword: "+s7+"</b> tail", s7)...)
	s8 := sentinel("S8")
	jsonFrag := jsonMarshal(map[string]string{"k": "<i>password: " + s8 + "</i> t"})
	rows = append(rows, wrapped("S8", "dirty-fragment-json-in-fragment", "<b>"+jsonFrag+"</b> end", s8)...)
	s9 := sentinel("S9")
	inner := "password: " + s9
	for i := 0; i < 10; i++ {
		if i%2 == 0 {
			inner = "<b>" + inner + "</b> t"
		} else {
			inner = jsonMarshal(map[string]string{"k": inner})
		}
	}
	rows = append(rows, wrapped("S9", "dirty-fragment-10-layers", inner, s9)...)

	// S10. leading tag, both sentinels, stray end and start fragment tags.
	s10a := sentinel("S10a")
	s10b := sentinel("S10b")
	rows = append(rows, wrapped("S10", "leading-tag-closes-fake-root", `<b>pass</b>word: `+s10a+`</fragment><fragment>password: `+s10b, s10a, s10b)...)

	// S11. leading tag, stray end fragment then start fragment.
	s11 := sentinel("S11")
	rows = append(rows, wrapped("S11", "leading-tag-stray-end-fragment", `<b>x</b> then </fragment>`+`<fragment>`+`password: `+s11, s11)...)

	// S12. leading tag, encoded letter outside.
	s12 := sentinel("S12")
	rows = append(rows, wrapped("S12", "leading-tag-encoded-letter", `<b>pass</b>%77ord: `+s12, s12)...)

	// S13. leading tag, text outside, encoded email next to encoded name.
	s13 := sentinel("S13")
	rows = append(rows, wrapped("S13", "leading-tag-text-outside-encoded-email", `<i>x</i> %65mail me@x.example.test pass%77ord: `+s13, s13)...)

	// N12. encoded email credential in XML attribute-like position.
	n12 := sentinel("N12")
	rows = append(rows, wrapped("N12", "xml-encoded-email-credential", "<r><a>%65mail me@x.example.test pass%77ord:</a><b>"+n12+"</b></r>", n12)...)

	// T. dirty wrapped rows with all six body kinds.
	t1 := sentinel("T1")
	rows = append(rows, wrapped("T1", "bold-json-password-inner-i", `<b>x</b> {"password": <i>"`+t1+`"</i>}`, t1)...)
	t2 := sentinel("T2")
	rows = append(rows, wrapped("T2", "bold-form-password-inner-i", `<b>x</b> {password: <i>`+t2+`</i>}`, t2)...)
	t3 := sentinel("T3")
	rows = append(rows, wrapped("T3", "bold-json-password-plain", `<b>x</b> {"password": "`+t3+`"}`, t3)...)
	t4 := sentinel("T4")
	rows = append(rows, wrapped("T4", "bold-pass-i-word", `<b>x</b> pass<i>word</i>: `+t4, t4)...)
	t5 := sentinel("T5")
	rows = append(rows, wrapped("T5", "bold-json-api-key-inner-i", `<b>x</b> {"api_key": <i>`+t5+`</i> more}`, t5)...)

	// U. wrapped dirty rows with JSON-in-XML and form-like in XML.
	u1 := sentinel("U1")
	rows = append(rows, wrapped("U1", "xml-json-password-inner-i", `<r>{"password": <i>"`+u1+`"</i>}</r>`, u1)...)
	u2 := sentinel("U2")
	rows = append(rows, wrapped("U2", "xml-bold-json-password-inner-i", `<r><b>x</b> {"password": <i>"`+u2+`"</i>}</r>`, u2)...)
	u3 := sentinel("U3")
	rows = append(rows, wrapped("U3", "xml-bold-form-password-inner-i", `<r><b>x</b> {password: <i>`+u3+`</i>}</r>`, u3)...)
	u4 := sentinel("U4")
	rows = append(rows, wrapped("U4", "xml-bold-json-api-key-inner-i", `<r><b>x</b> {"api_key": <i>`+u4+`</i> more}</r>`, u4)...)

	// V. wrapped dirty rows with CDATA and comments splitting credential names.
	v1 := sentinel("V1")
	rows = append(rows, wrapped("V1", "bold-cdata-word", `<b>x</b> pass<![CDATA[word]]>: <i>`+v1+`</i>`, v1)...)
	v2 := sentinel("V2")
	rows = append(rows, wrapped("V2", "bold-comment-gt", `<b>x</b> password<!-- > -->: <i>`+v2+`</i>`, v2)...)
	v3 := sentinel("V3")
	rows = append(rows, wrapped("V3", "bold-json-comment-gt", `<b>x</b> {"password": <i><!-- > -->"`+v3+`"</i>}`, v3)...)
	v4 := sentinel("V4")
	rows = append(rows, wrapped("V4", "bold-comment-a-gt-b-word", `<b>x</b> pass<!-- a > b -->word: <i>`+v4+`</i>`, v4)...)

	// V5. wrapped (+ V5r only kindXML raw): payload `<r><b>x</b> {"password"<!-- > -->: <i>"` + S + `"</i>}</r>`
	v5 := sentinel("V5")
	rows = append(rows, wrapped("V5", "bold-json-comment-gt-inner-i", `<r><b>x</b> {"password"<!-- > -->: <i>"`+v5+`"</i>}</r>`, v5)...)

	// V5r. only kindXML raw
	rows = append(rows, only("V5r", "bold-json-comment-gt-inner-i-raw", kindXML, `<r><b>x</b> {"password"<!-- > -->: <i>"`+v5+`"</i>}</r>`, v5))

	// V6. wrapped (no raw variant): payload `<b>x</b> {"password"<!-- > -->: <i>"` + S + `"</i>}`
	v6 := sentinel("V6")
	rows = append(rows, wrapped("V6", "bold-json-comment-gt-inner-i-no-root", `<b>x</b> {"password"<!-- > -->: <i>"`+v6+`"</i>}`, v6)...)

	// V7. wrapped (+V7r): `<r><b>x</b> {password<![CDATA[: ]]><i>` + S + `</i>}</r>`
	v7 := sentinel("V7")
	rows = append(rows, wrapped("V7", "bold-json-cdata-colon-inner-i", `<r><b>x</b> {password<![CDATA[: ]]><i>`+v7+`</i>}</r>`, v7)...)

	// V7r. only kindXML raw
	rows = append(rows, only("V7r", "bold-json-cdata-colon-inner-i-raw", kindXML, `<r><b>x</b> {password<![CDATA[: ]]><i>`+v7+`</i>}</r>`, v7))

	// U raw XML variants (only kindXML, raw is the payload itself).
	rows = append(rows, only("U1r", "xml-json-password-inner-i-raw", kindXML, `<r>{"password": <i>"`+u1+`"</i>}</r>`, u1))
	rows = append(rows, only("U2r", "xml-bold-json-password-inner-i-raw", kindXML, `<r><b>x</b> {"password": <i>"`+u2+`"</i>}</r>`, u2))
	rows = append(rows, only("U3r", "xml-bold-form-password-inner-i-raw", kindXML, `<r><b>x</b> {password: <i>`+u3+`</i>}</r>`, u3))
	rows = append(rows, only("U4r", "xml-bold-json-api-key-inner-i-raw", kindXML, `<r><b>x</b> {"api_key": <i>`+u4+`</i> more}</r>`, u4))

	// W1. payload `note {"password": <i>"` + S + `"</i>}` (text before a JSON opener, value in the next tag)
	// W1b. the same wrapped in a root: `<r>note {"password": <i>"` + S + `"</i>}</r>`
	w1 := sentinel("W1")
	rows = append(rows, wrapped("W1", "text-before-json-opener-inner-i", `note {"password": <i>"`+w1+`"</i>}`, w1)...)
	rows = append(rows, only("W1r", "text-before-json-opener-inner-i-raw", kindXML, `<r>note {"password": <i>"`+w1+`"</i>}</r>`, w1))

	// W2. payload `<b>x</b> before {"password": <i>"` + S + `"</i>}`
	// W2b. `<r><b>x</b> before {"password": <i>"` + S + `"</i>}</r>`
	w2 := sentinel("W2")
	rows = append(rows, wrapped("W2", "bold-before-json-inner-i", `<b>x</b> before {"password": <i>"`+w2+`"</i>}`, w2)...)
	rows = append(rows, only("W2r", "bold-before-json-inner-i-raw", kindXML, `<r><b>x</b> before {"password": <i>"`+w2+`"</i>}</r>`, w2))

	// W3. token split after its prefix: k := keyShaped("W3"); payload `<b>x</b> ` + k[:6] + `<i>` + k[6:] + `</i>`
	// W3b. `<r><b>x</b> ` + k[:6] + `<i>` + k[6:] + `</i></r>` (sentinel is the whole k)
	w3 := keyShaped("W3")
	rows = append(rows, wrapped("W3", "bold-token-split-inner-i", `<b>x</b> `+w3[:6]+`<i>`+w3[6:]+`</i>`, w3)...)
	rows = append(rows, only("W3r", "bold-token-split-inner-i-raw", kindXML, `<r><b>x</b> `+w3[:6]+`<i>`+w3[6:]+`</i></r>`, w3))

	// W4. name and value in sibling elements: `<r><a>{"password":</a><b>"` + S + `"</b><c>}</c></r>` (also as the only kindXML raw)
	// W4b. `<r><a>password: </a><b>` + S + `</b></r>` wrapped and raw.
	w4 := sentinel("W4")
	rows = append(rows, wrapped("W4", "sibling-name-value-json", `<r><a>{"password":</a><b>"`+w4+`"</b><c>}</c></r>`, w4)...)
	rows = append(rows, only("W4r", "sibling-name-value-json-raw", kindXML, `<r><a>{"password":</a><b>"`+w4+`"</b><c>}</c></r>`, w4))

	w4b := sentinel("W4b")
	rows = append(rows, wrapped("W4b", "sibling-name-value-colon", `<r><a>password: </a><b>`+w4b+`</b></r>`, w4b)...)
	rows = append(rows, only("W4br", "sibling-name-value-colon-raw", kindXML, `<r><a>password: </a><b>`+w4b+`</b></r>`, w4b))

	// X1. payload `<r><a>{"pass</a><b>word": "` + S + `"}</b></r>`
	x1 := sentinel("X1")
	rows = append(rows, wrapped("X1", "xml-split-password-brace", `<r><a>{"pass</a><b>word": "`+x1+`"}</b></r>`, x1)...)
	rows = append(rows, only("X1r", "xml-split-password-brace-raw", kindXML, `<r><a>{"pass</a><b>word": "`+x1+`"}</b></r>`, x1))

	// X2. payload `<r><a>{"k":"Bearer</a><b>` + S + `</b>"}</r>`
	x2 := sentinel("X2")
	rows = append(rows, wrapped("X2", "xml-split-bearer", `<r><a>{"k":"Bearer</a><b>`+x2+`</b>"}</r>`, x2)...)
	rows = append(rows, only("X2r", "xml-split-bearer-raw", kindXML, `<r><a>{"k":"Bearer</a><b>`+x2+`</b>"}</r>`, x2))

	// X3. payload `<b>x</b> {"pass<i>word": "` + S + `"}</i>` (fragment, depth zero)
	x3 := sentinel("X3")
	rows = append(rows, wrapped("X3", "fragment-pass-i-word", `<b>x</b> {"pass<i>word": "`+x3+`"}</i>`, x3)...)
	rows = append(rows, only("X3r", "fragment-pass-i-word-raw", kindXML, `<r><b>x</b> {"pass<i>word": "`+x3+`"}</i></r>`, x3))

	// Y1. payload `<r><a>{"email":"a@b.example.test","password":</a><b>"` + S + `"</b><c>}</c></r>`
	// (build the email at runtime: "a" + "@" + "b.example.test")
	y1 := sentinel("Y1")
	email := "a" + "@" + "b.example.test"
	y1payload := `<r><a>{"email":"` + email + `","password":</a><b>"` + y1 + `"</b><c>}</c></r>`
	rows = append(rows, wrapped("Y1", "sibling-email-password-json", y1payload, y1)...)
	rows = append(rows, only("Y1r", "sibling-email-password-json-raw", kindXML, y1payload, y1))

	// Y2. payload `<r><key>password: </key><b>` + S + `</b></r>` (secret-named element holds the credential NAME)
	y2 := sentinel("Y2")
	y2payload := `<r><key>password: </key><b>` + y2 + `</b></r>`
	rows = append(rows, wrapped("Y2", "sibling-key-name", y2payload, y2)...)
	rows = append(rows, only("Y2r", "sibling-key-name-raw", kindXML, y2payload, y2))

	// Y3. payload `<r><email>password: </email><b>` + S + `</b></r>` (personal-named element holds the NAME)
	y3 := sentinel("Y3")
	y3payload := `<r><email>password: </email><b>` + y3 + `</b></r>`
	rows = append(rows, wrapped("Y3", "sibling-email-name", y3payload, y3)...)
	rows = append(rows, only("Y3r", "sibling-email-name-raw", kindXML, y3payload, y3))

	// Y4. payload `<r><a>{"password":</a>"` + S + `"</r>` (value is text after the close tag)
	y4 := sentinel("Y4")
	y4payload := `<r><a>{"password":</a>"` + y4 + `"</r>`
	rows = append(rows, wrapped("Y4", "sibling-password-value-after-tag", y4payload, y4)...)
	rows = append(rows, only("Y4r", "sibling-password-value-after-tag-raw", kindXML, y4payload, y4))

	// Y5. payload `<r>note <a>{"password":</a> <b>"` + S + `"</b></r>`
	y5 := sentinel("Y5")
	y5payload := `<r>note <a>{"password":</a> <b>"` + y5 + `"</b></r>`
	rows = append(rows, wrapped("Y5", "note-sibling-password-value", y5payload, y5)...)
	rows = append(rows, only("Y5r", "note-sibling-password-value-raw", kindXML, y5payload, y5))

	// Z1. payload built in a loop: 300 elements `<e>` + email_i + `</e>` where
	// email_i is built at runtime as fmt.Sprintf("u%d@b.example.test", i), all
	// inside `<r>...</r>`, followed at the end by the pair `<a>{"password":</a><b>"`
	// + S + `"</b>`; i.e. `<r>` + 300 email elements + `<a>{"password":</a><b>"S"</b></r>`.
	// Wrapped (six kinds) and a raw top-level XML variant only.
	z1 := sentinel("Z1")
	var z1b strings.Builder
	z1b.WriteString("<r>")
	for i := 0; i < 300; i++ {
		email := fmt.Sprintf("u%d@b.example.test", i)
		fmt.Fprintf(&z1b, "<e>%s</e>", email)
	}
	fmt.Fprintf(&z1b, `<a>{"password":</a><b>"%s"</b></r>`, z1)
	z1payload := z1b.String()
	rows = append(rows, wrapped("Z1", "many-emails-then-sibling-password", z1payload, z1)...)
	rows = append(rows, only("Z1r", "many-emails-then-sibling-password-raw", kindXML, z1payload, z1))

	// AA1. `<r><a>password: x password:</a><b>` + S + `</b></r>`
	aa1a := sentinel("AA1a")
	aa1b := sentinel("AA1b")
	aa1payload := `<r><a>password: x password:</a><b>` + aa1a + `</b></r>`
	rows = append(rows, wrapped("AA1", "xml-split-dup-password-name", aa1payload, aa1a, aa1b)...)
	rows = append(rows, only("AA1r", "xml-split-dup-password-name-raw", kindXML, aa1payload, aa1a, aa1b))

	// AA2. `<r><a>{"password": "x", "password":</a><b>"` + S + `"</b></r>`
	aa2a := sentinel("AA2a")
	aa2b := sentinel("AA2b")
	aa2payload := `<r><a>{"password": "x", "password":</a><b>"` + aa2a + `"</b></r>`
	rows = append(rows, wrapped("AA2", "xml-split-dup-json-password", aa2payload, aa2a, aa2b)...)
	rows = append(rows, only("AA2r", "xml-split-dup-json-password-raw", kindXML, aa2payload, aa2a, aa2b))

	// AA3. two pairs: `<r><a>password:</a><b>` + S1 + `</b><c>token=</c><d>` + S2 + `</d></r>` (sentinels S1, S2)
	aa3a := sentinel("AA3a")
	aa3b := sentinel("AA3b")
	aa3payload := `<r><a>password:</a><b>` + aa3a + `</b><c>token=</c><d>` + aa3b + `</d></r>`
	rows = append(rows, wrapped("AA3", "xml-split-password-and-token", aa3payload, aa3a, aa3b)...)
	rows = append(rows, only("AA3r", "xml-split-password-and-token-raw", kindXML, aa3payload, aa3a, aa3b))

	// AA4. `<r><a>x password: y token:</a><b>` + S + `</b></r>`
	aa4a := sentinel("AA4a")
	aa4b := sentinel("AA4b")
	aa4payload := `<r><a>x password: y token:</a><b>` + aa4a + `</b></r>`
	rows = append(rows, wrapped("AA4", "xml-split-password-token-name", aa4payload, aa4a, aa4b)...)
	rows = append(rows, only("AA4r", "xml-split-password-token-name-raw", kindXML, aa4payload, aa4a, aa4b))

	// AT1. `<r><f label="password:">` + S + `</f></r>`
	at1a := sentinel("AT1a")
	at1b := sentinel("AT1b")
	at1payload := `<r><f label="password:">` + at1a + `</f></r>`
	rows = append(rows, wrapped("AT1", "xml-attr-label-password", at1payload, at1a, at1b)...)
	rows = append(rows, only("AT1r", "xml-attr-label-password-raw", kindXML, at1payload, at1a, at1b))

	// AT2. `<r><f a="password:" b="` + S + `"/></r>`
	at2a := sentinel("AT2a")
	at2b := sentinel("AT2b")
	at2payload := `<r><f a="password:" b="` + at2a + `"/></r>`
	rows = append(rows, wrapped("AT2", "xml-attr-a-password-b-secret", at2payload, at2a, at2b)...)
	rows = append(rows, only("AT2r", "xml-attr-a-password-b-secret-raw", kindXML, at2payload, at2a, at2b))

	// AT3. `<r><f a="pass" b="word: ` + S + `"/></r>`
	at3a := sentinel("AT3a")
	at3b := sentinel("AT3b")
	at3payload := `<r><f a="pass" b="word: ` + at3a + `"/></r>`
	rows = append(rows, wrapped("AT3", "xml-attr-split-pass-word", at3payload, at3a, at3b)...)
	rows = append(rows, only("AT3r", "xml-attr-split-pass-word-raw", kindXML, at3payload, at3a, at3b))

	// AT4. `<r><f a="note password:"><b>` + S + `</b></f></r>`
	at4a := sentinel("AT4a")
	at4b := sentinel("AT4b")
	at4payload := `<r><f a="note password:"><b>` + at4a + `</b></f></r>`
	rows = append(rows, wrapped("AT4", "xml-attr-note-password-inner", at4payload, at4a, at4b)...)
	rows = append(rows, only("AT4r", "xml-attr-note-password-inner-raw", kindXML, at4payload, at4a, at4b))

	// AU1. payload `<r><a>see https://user:</a><b>` + S + `@host.example.test/x</b></r>` (URL credential split across two elements)
	au1 := sentinel("AU1")
	au1payload := `<r><a>see https://user:</a><b>` + au1 + `@host.example.test/x</b></r>`
	rows = append(rows, wrapped("AU1", "xml-split-url-credential", au1payload, au1)...)
	rows = append(rows, only("AU1r", "xml-split-url-credential-raw", kindXML, au1payload, au1))

	// AU2. payload `<r><a>https://host.example.test/x?api_</a><b>key=` + S + `</b></r>` (sensitive URL parameter name split)
	au2 := sentinel("AU2")
	au2payload := `<r><a>https://host.example.test/x?api_</a><b>key=` + au2 + `</b></r>`
	rows = append(rows, wrapped("AU2", "xml-split-url-param-name", au2payload, au2)...)
	rows = append(rows, only("AU2r", "xml-split-url-param-name-raw", kindXML, au2payload, au2))

	// AV1. k := keyShaped("AV1"); payload `<r><f t="` + k[:6] + `">` + k[6:] + `</f></r>` (sentinel is k[6:], split between attribute value and element text)
	av1 := keyShaped("AV1")
	av1payload := `<r><f t="` + av1[:6] + `">` + av1[6:] + `</f></r>`
	rows = append(rows, wrapped("AV1", "xml-attr-value-and-text-split", av1payload, av1[6:])...)
	rows = append(rows, only("AV1r", "xml-attr-value-and-text-split-raw", kindXML, av1payload, av1[6:]))

	// AV2. k := keyShaped("AV2"); payload `<r><f a="` + k[:6] + `" b="` + k[6:] + `"/></r>` (split between two attributes, sentinel k[6:])
	av2 := keyShaped("AV2")
	av2payload := `<r><f a="` + av2[:6] + `" b="` + av2[6:] + `"/></r>`
	rows = append(rows, wrapped("AV2", "xml-two-attr-split", av2payload, av2[6:])...)
	rows = append(rows, only("AV2r", "xml-two-attr-split-raw", kindXML, av2payload, av2[6:]))

	// AX1. `<r><a>&lt;password&gt;</a><b>` + S + `</b><c>&lt;/password&gt;</c></r>` (secret-named element written as ESCAPED tags split across sibling elements)
	ax1 := sentinel("AX1")
	ax1payload := `<r><a>&lt;password&gt;</a><b>` + ax1 + `</b><c>&lt;/password&gt;</c></r>`
	rows = append(rows, wrapped("AX1", "xml-escaped-secret-name-split", ax1payload, ax1)...)
	rows = append(rows, only("AX1r", "xml-escaped-secret-name-split-raw", kindXML, ax1payload, ax1))

	// AX2. `<r><a>&lt;api_key&gt;</a><b>` + S + `</b><c>&lt;/api_key&gt;</c></r>`
	ax2 := sentinel("AX2")
	ax2payload := `<r><a>&lt;api_key&gt;</a><b>` + ax2 + `</b><c>&lt;/api_key&gt;</c></r>`
	rows = append(rows, wrapped("AX2", "xml-escaped-apikey-name-split", ax2payload, ax2)...)
	rows = append(rows, only("AX2r", "xml-escaped-apikey-name-split-raw", kindXML, ax2payload, ax2))

	// AY1. `<r><a>pass</a><f t="x"/><b>word: ` + S + `</b></r>` (credential split across two text runs with an attribute-bearing element between them)
	ay1 := sentinel("AY1")
	ay1payload := `<r><a>pass</a><f t="x"/><b>word: ` + ay1 + `</b></r>`
	rows = append(rows, wrapped("AY1", "xml-credential-split-attr-element", ay1payload, ay1)...)
	rows = append(rows, only("AY1r", "xml-credential-split-attr-element-raw", kindXML, ay1payload, ay1))

	// AY2. `<r><a>password:</a><f t="x"/><b>` + S + `</b></r>`
	ay2 := sentinel("AY2")
	ay2payload := `<r><a>password:</a><f t="x"/><b>` + ay2 + `</b></r>`
	rows = append(rows, wrapped("AY2", "xml-credential-name-split-attr-element", ay2payload, ay2)...)
	rows = append(rows, only("AY2r", "xml-credential-name-split-attr-element-raw", kindXML, ay2payload, ay2))

	// AZ1. k := keyShaped("AZ1"); payload `<r><a>` + k[:len(k)-8] + `</a><b>` + k[len(k)-8:] + `</b></r>`, sentinel = k[len(k)-8:] (a prefixed token whose first half is itself a finding in one run and whose tail is in the next)
	az1 := keyShaped("AZ1")
	az1sentinel := az1[len(az1)-8:]
	az1payload := `<r><a>` + az1[:len(az1)-8] + `</a><b>` + az1sentinel + `</b></r>`
	rows = append(rows, wrapped("AZ1", "xml-prefixed-token-split", az1payload, az1sentinel)...)
	rows = append(rows, only("AZ1r", "xml-prefixed-token-split-raw", kindXML, az1payload, az1sentinel))

	// AW1. `<r><f u="https://user:">` + S + `@host.example.test/x</f></r>` (URL userinfo split between an attribute value and the text)
	aw1 := sentinel("AW1")
	aw1payload := `<r><f u="https://user:">` + aw1 + `@host.example.test/x</f></r>`
	rows = append(rows, wrapped("AW1", "xml-url-userinfo-split", aw1payload, aw1)...)
	rows = append(rows, only("AW1r", "xml-url-userinfo-split-raw", kindXML, aw1payload, aw1))

	// AW2. `<r><f u="https://host.example.test/x?api_">key=` + S + `</f></r>` (sensitive query parameter split the same way)
	aw2 := sentinel("AW2")
	aw2payload := `<r><f u="https://host.example.test/x?api_">key=` + aw2 + `</f></r>`
	rows = append(rows, wrapped("AW2", "xml-url-param-split", aw2payload, aw2)...)
	rows = append(rows, only("AW2r", "xml-url-param-split-raw", kindXML, aw2payload, aw2))

	// BA1. tail := "-" + strings.Repeat("ab12", 6) ; payload `<r><a>abc@x.key</a><b>` + tail + `</b></r>`; sentinel = tail.
	// Run A is a whole email ending in `.key`; joined text `abc@x.key-ab12ab12...` also holds the prefixed token rule `key-` + 20+ alphanumerics, which starts INSIDE the email and continues into the next run.
	ba1tail := "-" + strings.Repeat("ab12", 6)
	ba1payload := `<r><a>abc@x.key</a><b>` + ba1tail + `</b></r>`
	rows = append(rows, wrapped("BA1", "xml-email-key-token-split", ba1payload, ba1tail)...)
	rows = append(rows, only("BA1r", "xml-email-key-token-split-raw", kindXML, ba1payload, ba1tail))

	// BA2. same shape with a different prefix rule: payload `<r><a>me@x.sk</a><b>` + "_" + strings.Repeat("ab12", 6) + `</b></r>`; sentinel the B part.
	// sk_ token rule starting inside the email's tld.
	ba2tail := "_" + strings.Repeat("ab12", 6)
	ba2payload := `<r><a>me@x.sk</a><b>` + ba2tail + `</b></r>`
	rows = append(rows, wrapped("BA2", "xml-email-sk-token-split", ba2payload, ba2tail)...)
	rows = append(rows, only("BA2r", "xml-email-sk-token-split-raw", kindXML, ba2payload, ba2tail))

	// AX3. `<r><a>&lt;password&gt;</a><b>` + Sa + `&gt;` + Sb + `</b><c>&lt;/password&gt;</c></r>` (credential value contains an escaped >; sentinels Sa, Sb)
	ax3a := sentinel("AX3a")
	ax3b := sentinel("AX3b")
	ax3payload := `<r><a>&lt;password&gt;</a><b>` + ax3a + `&gt;` + ax3b + `</b><c>&lt;/password&gt;</c></r>`
	rows = append(rows, wrapped("AX3", "xml-escaped-credential-value-escaped-gt", ax3payload, ax3a, ax3b)...)
	rows = append(rows, only("AX3r", "xml-escaped-credential-value-escaped-gt-raw", kindXML, ax3payload, ax3a, ax3b))

	// AX4. `<r><a>&lt;password&gt;</a><b>` + Sa + `&lt;x` + Sb + `</b><c>&lt;/password&gt;</c></r>` (value contains an escaped <)
	ax4a := sentinel("AX4a")
	ax4b := sentinel("AX4b")
	ax4payload := `<r><a>&lt;password&gt;</a><b>` + ax4a + `&lt;x` + ax4b + `</b><c>&lt;/password&gt;</c></r>`
	rows = append(rows, wrapped("AX4", "xml-escaped-credential-value-escaped-lt", ax4payload, ax4a, ax4b)...)
	rows = append(rows, only("AX4r", "xml-escaped-credential-value-escaped-lt-raw", kindXML, ax4payload, ax4a, ax4b))

	// AX5. `<r><a>&lt;password&gt;</a><b>` + S + `</b></r>` (UNCLOSED escaped credential tag across siblings)
	ax5 := sentinel("AX5")
	ax5payload := `<r><a>&lt;password&gt;</a><b>` + ax5 + `</b></r>`
	rows = append(rows, wrapped("AX5", "xml-escaped-credential-unclosed", ax5payload, ax5)...)
	rows = append(rows, only("AX5r", "xml-escaped-credential-unclosed-raw", kindXML, ax5payload, ax5))

	// AX6. `<r><a>&lt;password hint="x&gt;y"&gt;</a><b>` + S + `</b><c>&lt;/password&gt;</c></r>` (> inside a quoted attribute of the escaped opening tag)
	ax6 := sentinel("AX6")
	ax6payload := `<r><a>&lt;password hint="x&gt;y"&gt;</a><b>` + ax6 + `</b><c>&lt;/password&gt;</c></r>`
	rows = append(rows, wrapped("AX6", "xml-escaped-attr-gt-in-attr", ax6payload, ax6)...)
	rows = append(rows, only("AX6r", "xml-escaped-attr-gt-in-attr-raw", kindXML, ax6payload, ax6))

	// AX7. `<r><a>&lt;secret&gt;</a><b>p` + `&gt;` + `ss` + S + `</b><c>&lt;/secret&gt;</c></r>` (sentinel S)
	ax7 := sentinel("AX7")
	ax7payload := `<r><a>&lt;secret&gt;</a><b>p` + `&gt;` + `ss` + ax7 + `</b><c>&lt;/secret&gt;</c></r>`
	rows = append(rows, wrapped("AX7", "xml-escaped-secret-value-split-gt", ax7payload, ax7)...)
	rows = append(rows, only("AX7r", "xml-escaped-secret-value-split-gt-raw", kindXML, ax7payload, ax7))

	// AX8. `<r><a>&lt;pass</a><b>word&gt;</b><c>` + S + `</c></r>` (the escaped OPENING TAG itself is split across two sibling elements; S := sentinel("AX8"))
	ax8 := sentinel("AX8")
	ax8payload := `<r><a>&lt;pass</a><b>word&gt;</b><c>` + ax8 + `</c></r>`
	rows = append(rows, wrapped("AX8", "xml-escaped-open-tag-split-across-siblings", ax8payload, ax8)...)
	rows = append(rows, only("AX8r", "xml-escaped-open-tag-split-across-siblings-raw", kindXML, ax8payload, ax8))

	// AX9. The element text before the value holds KELVIN SIGN characters (3 bytes,
	// their lowercase is the 1-byte k): a closing-tag search on lowercased text
	// shifts offsets and hides a gap inside the element. The value holds an escaped >.
	ax9k := strings.Repeat("\u212a", 30)
	ax9a := sentinel("AX9a")
	ax9b := sentinel("AX9b")
	ax9payload := `<r><a>&lt;password&gt;` + ax9k + `</a><b>` + ax9a + `&gt;` + ax9b + `</b><c>&lt;/password&gt;</c></r>`
	rows = append(rows, wrapped("AX9", "xml-escaped-password-kelvin-text", ax9payload, ax9a, ax9b)...)
	rows = append(rows, only("AX9r", "xml-escaped-password-kelvin-text-raw", kindXML, ax9payload, ax9a, ax9b))

	// AX10. Same shape with OHM SIGN characters (3 bytes, lowercase omega is 2 bytes) and api_key.
	ax10k := strings.Repeat("\u2126", 40)
	ax10a := sentinel("AX10a")
	ax10b := sentinel("AX10b")
	ax10payload := `<r><a>&lt;api_key&gt;` + ax10k + `</a><b>` + ax10a + `&gt;` + ax10b + `</b><c>&lt;/api_key&gt;</c></r>`
	rows = append(rows, wrapped("AX10", "xml-escaped-apikey-ohm-text", ax10payload, ax10a, ax10b)...)
	rows = append(rows, only("AX10r", "xml-escaped-apikey-ohm-text-raw", kindXML, ax10payload, ax10a, ax10b))

	// E1..E7: text-prefixed variants of V1..V7 payloads.
	// V1 payload: `<b>x</b> pass<![CDATA[word]]>: <i>` + v1 + `</i>`
	e1 = sentinel("E1")
	v1payload := `<b>x</b> pass<![CDATA[word]]>: <i>` + v1 + `</i>`
	rows = append(rows, wrapped("E1", "lead-bold-cdata-word", "lead "+v1payload, e1)...)

	// V2 payload: `<b>x</b> password<!-- > -->: <i>` + v2 + `</i>`
	e2 = sentinel("E2")
	v2payload := `<b>x</b> password<!-- > -->: <i>` + v2 + `</i>`
	rows = append(rows, wrapped("E2", "lead-bold-comment-gt", "lead "+v2payload, e2)...)

	// V3 payload: `<b>x</b> {"password": <i><!-- > -->"` + v3 + `"</i>}`
	e3 = sentinel("E3")
	v3payload := `<b>x</b> {"password": <i><!-- > -->"` + v3 + `"</i>}`
	rows = append(rows, wrapped("E3", "lead-bold-json-comment-gt", "lead "+v3payload, e3)...)

	// V4 payload: `<b>x</b> pass<!-- a > b -->word: <i>` + v4 + `</i>`
	e4 = sentinel("E4")
	v4payload := `<b>x</b> pass<!-- a > b -->word: <i>` + v4 + `</i>`
	rows = append(rows, wrapped("E4", "lead-bold-comment-a-gt-b-word", "lead "+v4payload, e4)...)

	// V5 payload: `<r><b>x</b> {"password"<!-- > -->: <i>"` + v5 + `"</i>}</r>`
	e5 = sentinel("E5")
	v5payload := `<r><b>x</b> {"password"<!-- > -->: <i>"` + v5 + `"</i>}</r>`
	rows = append(rows, wrapped("E5", "lead-bold-json-comment-gt-inner-i", "lead "+v5payload, e5)...)

	// V6 payload: `<b>x</b> {"password"<!-- > -->: <i>"` + v6 + `"</i>}`
	e6 = sentinel("E6")
	v6payload := `<b>x</b> {"password"<!-- > -->: <i>"` + v6 + `"</i>}`
	rows = append(rows, wrapped("E6", "lead-bold-json-comment-gt-inner-i-no-root", "lead "+v6payload, e6)...)

	// V7 payload: `<r><b>x</b> {password<![CDATA[: ]]><i>` + v7 + `</i>}</r>`
	e7 := sentinel("E7")
	v7payload := `<r><b>x</b> {password<![CDATA[: ]]><i>` + v7 + `</i>}</r>`
	rows = append(rows, wrapped("E7", "lead-bold-json-cdata-colon-inner-i", "lead "+v7payload, e7)...)

	return rows
}

func keepRows() []keepRow {
	return []keepRow{
		{
			name: "K1/text-angle-brackets", kind: kindText,
			raw:         "I <3 you and a < b > c, 5 < 6",
			mustContain: []string{"<3 you", "a < b"},
		},
		{
			name: "K2/json-angle-in-message", kind: kindJSON,
			raw:         `{"msg":"I <3 you"}`,
			mustContain: []string{"I <3 you"},
		},
		{
			name: "K3/pack-placeholders-in-text", kind: kindText,
			raw:   "Use {id} then {request.email} and {json:now}",
			exact: true,
		},
		{
			name: "K4/json-placeholders", kind: kindJSON,
			raw:    `{"object":"template","message":"Fill {id} and {request.email} in later","ref":"{id:cus_}","when":"{json:now}","count":"{num:18}","raw":"{request.email}"}`,
			jsonEq: true,
		},
		{
			name: "K5/json-model-list", kind: kindJSON,
			raw:    `{"object":"list","data":[{"id":"gpt-4o","object":"model"},{"id":"claude-3","object":"model"}]}`,
			jsonEq: true,
		},
		{
			name: "K6/sse-chat-chunks", kind: kindSSE,
			raw:         "data: {\"choices\":[{\"delta\":{\"content\":\"Hello there\"}}]}\n\ndata: [DONE]\n\n",
			mustContain: []string{"Hello there", "[DONE]"},
		},
		{
			name: "K7/xml-models", kind: kindXML,
			raw:         `<models><model>gpt-4o</model><model>claude-3</model></models>`,
			mustContain: []string{"gpt-4o", "claude-3"},
		},
		{
			name: "K8/ndjson-ordinary-lines", kind: kindNDJSON,
			raw:         "{\"id\":1,\"name\":\"alpha\"}\n{\"id\":2,\"name\":\"beta\"}\n",
			mustContain: []string{"alpha", "beta"},
		},
		{
			name: "K9/text-note-and-placeholder", kind: kindText,
			raw:   "[note] see page 3 and use {id} for the record",
			exact: true,
		},
		{
			name: "K10/text-comparison-operators", kind: kindText,
			raw:   "a <= b and x -> y and 1 <2",
			exact: true,
		},
		{
			name: "K11/form-query", kind: kindForm,
			raw:         "q=hello+world&page=2",
			mustContain: []string{"page=2"},
			anyOf:       []string{"hello world", "hello+world"},
		},
		{
			name: "K12/json-name-and-value-object", kind: kindJSON,
			raw:    `{"name":"gpt-4o","value":"x"}`,
			jsonEq: true,
		},
		{
			name: "K13/text-entity-ampersand", kind: kindText,
			raw:   "fish &amp; chips",
			exact: true,
		},
		{
			name: "K14/text-zero-width-joiner-emoji", kind: kindText,
			raw:   "\U0001F468\u200D\U0001F469\u200D\U0001F467 out",
			exact: true,
		},
		{
			name: "K15/text-fullwidth-letters", kind: kindText,
			raw:   "\uFF28\uFF45\uFF4C\uFF4C\uFF4F",
			exact: true,
		},
		{
			name: "K16/json-publickey-innocent", kind: kindJSON,
			raw:    `{"publickey":"x"}`,
			jsonEq: true,
		},
		{
			name: "K18/xml-split-ordinary-words", kind: kindXML,
			raw:         "<r><a>hello</a><b>world</b></r>",
			mustContain: []string{"hello", "world"},
		},
		{
			name: "K19/text-ordinary-markup", kind: kindText,
			raw:   "Use <b>bold</b> text",
			exact: true,
		},
		{
			name: "K20/text-fragment-paragraphs", kind: kindText,
			raw:   "<p>Hello</p> and <i>more</i> after",
			exact: true,
		},
		{
			name: "K21/text-price-markup", kind: kindText,
			raw:   "Price: <b>10</b> USD",
			exact: true,
		},
		{
			name: "K17/xml-placeholder-in-note", kind: kindXML,
			raw:         `<r><note>password: REDACTED</note></r>`,
			mustContain: []string{"password: REDACTED"},
		},
		{
			name: "K22/json-html-in-string", kind: kindJSON,
			raw:    `{"html":"<p>Hello</p> and <i>more</i> after"}`,
			jsonEq: true,
		},
		{
			name: "K23/text-literal-fragment-element", kind: kindText,
			raw:   `<fragment>hello</fragment> and <i>x</i> end`,
			exact: true,
		},
		{
			name: "K24/text-anchor-with-attribute", kind: kindText,
			raw:   `See <a href="x">link</a> here`,
			exact: true,
		},
		{
			name: "K25/text-leading-tag-two-roots", kind: kindText,
			raw:   `<b>one</b> <i>two</i>`,
			exact: true,
		},
	}
}

// placed puts a body into a one-route pack. A JSON body is carried as the
// route's Body when asBody is set, and otherwise as literal text with its
// Content-Type header.
func placed(t *testing.T, k kind, body []byte, asBody bool) mockpack.Pack {
	t.Helper()
	route := mockpack.Route{Method: "GET", Path: "/v1/x", Status: 200}
	if asBody {
		route.Body = json.RawMessage(body)
	} else {
		route.Headers = map[string]string{"Content-Type": k.contentType()}
		route.Text = string(body)
		route.Literal = true
	}
	return buildPackFromRoute(t, route)
}

func TestAdversarial_SanitizeAndScanComeBackClean(t *testing.T) {
	t.Parallel()
	for _, tc := range dirtyRows() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ct := tc.kind.contentType()

			clean, _ := mockpack.Sanitize(ct, []byte(tc.raw))
			for _, s := range tc.sentinels {
				require.NotContains(t, string(clean), s, "Sanitize kept a planted value (%s)", tc.name)
			}
			if clean != nil {
				pack := placed(t, tc.kind, clean, tc.kind == kindJSON)
				require.Empty(t, mockpack.ScanPack(pack), "the sanitized output does not scan clean (%s)", tc.name)
			}

			rawPack := placed(t, tc.kind, []byte(tc.raw), tc.kind == kindJSON && json.Valid([]byte(tc.raw)))
			found := mockpack.ScanPack(rawPack)
			require.NotEmpty(t, found, "ScanPack did not flag the raw body (%s)", tc.name)
			for _, f := range found {
				for _, s := range tc.sentinels {
					require.NotContains(t, f, s, "a finding carried a value (%s)", tc.name)
				}
			}

			pack, _, err := mockpack.BuildPack("api.example.test", []mockpack.Recording{{
				Method: "GET", Path: "/v1/records", Status: 200, ContentType: ct, Body: []byte(tc.raw),
			}})
			if err == nil {
				out, mErr := json.Marshal(pack)
				require.NoError(t, mErr, "the built pack did not marshal (%s)", tc.name)
				for _, s := range tc.sentinels {
					require.NotContains(t, string(out), s, "the marshalled pack kept a planted value (%s)", tc.name)
				}
			}
		})
	}
}

func TestAdversarial_OrdinaryContentIsKept(t *testing.T) {
	t.Parallel()
	for _, tc := range keepRows() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clean, _ := mockpack.Sanitize(tc.kind.contentType(), []byte(tc.raw))
			require.NotNil(t, clean, "ordinary content was dropped (%s)", tc.name)
			out := string(clean)
			for _, want := range tc.mustContain {
				require.Contains(t, out, want, "ordinary content was redacted (%s)", tc.name)
			}
			if len(tc.anyOf) > 0 {
				ok := false
				for _, want := range tc.anyOf {
					if strings.Contains(out, want) {
						ok = true
					}
				}
				require.True(t, ok, "none of %q survived (%s)", tc.anyOf, tc.name)
			}
			if tc.exact {
				require.Equal(t, tc.raw, out, "ordinary content changed (%s)", tc.name)
			}
			if tc.jsonEq {
				require.JSONEq(t, tc.raw, out, "ordinary JSON changed (%s)", tc.name)
			}

			asBody := tc.kind == kindJSON && json.Valid([]byte(tc.raw))
			require.Empty(t, mockpack.ScanPack(placed(t, tc.kind, []byte(tc.raw), asBody)),
				"ScanPack flagged ordinary content (%s)", tc.name)
		})
	}
}

func TestAdversarial_TableSize(t *testing.T) {
	t.Parallel()
	n := len(dirtyRows())
	t.Logf("adversarial dirty rows: %d", n)
	require.GreaterOrEqual(t, n, 150, "the dirty table has only %d rows", n)
}
