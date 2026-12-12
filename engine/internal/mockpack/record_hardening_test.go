package mockpack

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// hardeningSecret is the sentinel the hardening tests plant. It is built from
// parts, so no literal here has the shape of a credential.
var hardeningSecret = fakeParts("SENTINEL", "-", "H1", "-", "ZQ7")

// hardeningScan runs ScanPack over one raw body. A valid JSON body is carried as
// a route body, as the pack carries JSON. Anything else is carried as route text.
func hardeningScan(raw string) []string {
	if json.Valid([]byte(raw)) {
		return ScanPack(Pack{Name: "hardening", Routes: []Route{{
			Path:    "/x",
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    json.RawMessage(raw),
		}}})
	}
	return ScanPack(Pack{Name: "hardening", Routes: []Route{{
		Path:    "/x",
		Headers: map[string]string{"Content-Type": "text/plain"},
		Text:    raw,
	}}})
}

func TestBracesAllPlaceholders(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"", "no braces", "{id}", "{id2}", "{id:cus_}", "{tok1}", "{num:18}",
		"{json:now}", "{json:name|1}", "{request.email}", "{items}",
		"Use {id} then {request.email}",
	} {
		require.True(t, bracesAllPlaceholders(s), "want true for %q", s)
	}
	for _, s := range []string{
		"{", `{"a":1`, "{password:x}", "{id:has space}", "{request.}",
		"{unknown}", "{id} and {",
	} {
		require.False(t, bracesAllPlaceholders(s), "want false for %q", s)
	}
}

func TestTagOpening(t *testing.T) {
	t.Parallel()
	// "<!--" is not a match: the pattern is a less-than sign, an optional slash,
	// question mark or bang, then a letter or underscore, and a comment opens
	// with two hyphens after the bang.
	for _, s := range []string{"<a", "</a", "<?xml", "<é", "<_x"} {
		require.True(t, tagOpening.MatchString(s), "want a tag opening in %q", s)
	}
	for _, s := range []string{"<3 you", "a < b", "<=", "<2", "<", "< a"} {
		require.False(t, tagOpening.MatchString(s), "want no tag opening in %q", s)
	}
}

func TestEmbeddedStart(t *testing.T) {
	t.Parallel()
	require.Equal(t, 5, embeddedStart(`note {"a":1}`))
	require.Equal(t, 6, embeddedStart("data: <user/>"))
	require.Equal(t, -1, embeddedStart("[note] see page 3"))
	require.Equal(t, -1, embeddedStart("<3 you"))
	require.Equal(t, -1, embeddedStart("plain text"))
}

func TestLenientPercent(t *testing.T) {
	t.Parallel()
	require.Equal(t, "a%20b", lenientPercent("a%20b"))
	require.Equal(t, "a%25zz", lenientPercent("a%zz"))
	require.Equal(t, "x%25", lenientPercent("x%"))
}

func TestHiddenByEncoding(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"password%3A%20x",
		"%7B%22password%22%3A%22x%22%7D",
		"password%253A%2520x",
		"password%3A%20x%",
		"password&#58; x",
		"password&colon; x",
		"&#112;assword: x",
		"pass\u200Bword: x",
		"pass\u2060word: x",
		"\uFEFFpassword: x",
		"\uFF50\uFF41\uFF53\uFF53\uFF57\uFF4F\uFF52\uFF44: x",
		"password%26%2358%3B x",
		"pass&#x200B;word: x",
	} {
		require.True(t, hiddenByEncoding(s), "want hidden in %q", s)
	}
	for _, s := range []string{
		"a%20b", "100%25 sure", "https://x.test/a%20b", "plain text",
		"fish &amp; chips", "\U0001F468\u200D\U0001F469\u200D\U0001F467",
		"\uFF28\uFF45\uFF4C\uFF4C\uFF4F", "I <3 you", "a < b &amp c",
	} {
		require.False(t, hiddenByEncoding(s), "want kept in %q", s)
	}
}

func TestFoldEncoding(t *testing.T) {
	t.Parallel()
	require.Equal(t, "password: x", foldEncoding("pass\u200Bword\u200D: x\uFEFF"))
	require.Equal(t, "Hello", foldEncoding("\uFF28\uFF45\uFF4C\uFF4C\uFF4F"))
	require.Equal(t, "a\xffb", foldEncoding("a\xffb"), "bytes that are not UTF-8 are kept")
	require.Equal(t, "\U0001F468\U0001F469", foldEncoding("\U0001F468\u200D\U0001F469"))
}

func TestSkipValueLead(t *testing.T) {
	t.Parallel()
	secret := hardeningSecret
	cases := [][2]string{
		{"data: REDACTED", "REDACTED"},
		{"\\nREDACTED", "REDACTED"},
		{"\\n\\tdata: " + secret, secret},
		{"  \t" + secret, secret},
		{"event:id: " + secret, "id: " + secret},
		{"retry: " + secret, secret},
		{"Data: " + secret, "Data: " + secret},
		{"data:data: " + secret, "data: " + secret},
		{"REDACTED", "REDACTED"},
	}
	for _, c := range cases {
		require.Equal(t, c[1], skipValueLead(c[0]), "skipValueLead(%q)", c[0])
	}
	require.Empty(t, firstToken(skipValueLead("\\n")), "a bare escape has no value")
	require.Equal(t, secret, firstToken(skipValueLead("data: "+secret)), "a raw secret stays a value")
}

func TestNDJSONSplitIsReadAsOneDocument(t *testing.T) {
	t.Parallel()
	secret := hardeningSecret
	body := []byte("{\"password\":\n\"" + secret + "\"}\n")
	require.True(t, ndjsonSplit(body))
	clean, ok := (&sanitizer{}).ndjsonBody(body)
	require.True(t, ok)
	require.NotContains(t, string(clean), secret)
	require.Equal(t, `{"password":"REDACTED"}`, string(clean))

	dropped, ok := (&sanitizer{}).ndjsonBody([]byte("{\"a\":\n{\"b\":1}\n"))
	require.False(t, ok, "a split body that is not one document is dropped")
	require.Nil(t, dropped)

	require.False(t, ndjsonSplit([]byte("{\"a\":1}\n[1,2]\n")))
}

func TestSiblingRuleReadsNameMembers(t *testing.T) {
	t.Parallel()
	secret := hardeningSecret
	repl, isSecret, ok := siblingRule(map[string]any{"name": "PASSWORD", "value": secret})
	require.True(t, ok)
	require.True(t, isSecret)
	require.Equal(t, secretPlaceholder, repl)

	repl, isSecret, ok = siblingRule(map[string]any{"name": "email", "value": "a@b.co"})
	require.True(t, ok)
	require.False(t, isSecret)
	require.Equal(t, placeholderEmail, repl)

	_, _, ok = siblingRule(map[string]any{"name": "gpt-4o", "value": "x"})
	require.False(t, ok, "a model name is not a credential")
	_, _, ok = siblingRule(map[string]any{"key": "sortkey", "value": "1"})
	require.False(t, ok, "an innocent key name is not a credential")
}

func TestSiblingValueIsReplacedInJSON(t *testing.T) {
	t.Parallel()
	secret := hardeningSecret
	in := `{"env":[{"name":"PASSWORD","value":"` + secret + `"}],"n":{"key":"api_key","value":12}}`
	clean, _ := Sanitize("application/json", []byte(in))
	require.NotContains(t, string(clean), secret)
	// The member named key is a credential name in its own right, so its value is
	// removed by the name rule as well as by the sibling rule.
	require.JSONEq(t, `{"env":[{"name":"PASSWORD","value":"REDACTED"}],"n":{"key":"REDACTED","value":"REDACTED"}}`, string(clean))
	require.Empty(t, ScanPack(Pack{Name: "sib", Routes: []Route{{
		Path:    "/x",
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    json.RawMessage(clean),
	}}}))
	require.NotEmpty(t, hardeningScan(in), "the raw sibling value is a finding")

	kept := `{"name":"gpt-4o","value":"x"}`
	clean, _ = Sanitize("application/json", []byte(kept))
	require.JSONEq(t, kept, string(clean))
}

func TestFormFieldNameFindingCarriesNoName(t *testing.T) {
	t.Parallel()
	name := fakeParts("s", "k", "_", "live", "_", "SENTINELFIELD", "H2")
	found := ScanPack(Pack{Name: "form", Routes: []Route{{
		Path:    "/x",
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
		Text:    "ok=1&" + name + "=1",
	}}})
	// The whole text is also flagged, as it always was. The field itself is named
	// by its position only, so the name never appears in a finding.
	require.Contains(t, found, "/routes/0/text/<field 1>")
	for _, f := range found {
		require.NotContains(t, f, "sk_live", "a finding carried the field name")
	}
}

func TestTextPlainJSONPayloadIsScanned(t *testing.T) {
	t.Parallel()
	secret := hardeningSecret
	found := ScanPack(Pack{Name: "json", Routes: []Route{{
		Path:    "/x",
		Headers: map[string]string{"Content-Type": "text/plain"},
		Text:    `{"password":"` + secret + `"}`,
	}}})
	require.NotEmpty(t, found)
	require.NotContains(t, found[0], secret)
	require.Empty(t, ScanPack(Pack{Name: "json", Routes: []Route{{
		Path:    "/x",
		Headers: map[string]string{"Content-Type": "application/json"},
		Text:    `{"note":"fine"}`,
	}}}))
}

func TestSecretElementSpans(t *testing.T) {
	t.Parallel()
	found := map[string]int{
		"<password>x</password>":           1,
		"<user><token>x</token></user>":    1,
		"<Email>a@b.co</Email>":            1,
		"<password>x</PASSWORD>":           1,
		"<note>x</note>":                   0,
		"<password></password>":            0,
		"<password>REDACTED</password>":    0,
		"<Email>user@example.test</Email>": 0,
		"<password>x</token>":              0,
	}
	for in, want := range found {
		require.Len(t, secretElementSpans(in), want, "spans in %q", in)
	}
}

func TestSecretElementSpansCoverTheInnerText(t *testing.T) {
	t.Parallel()
	in := "<user><token>abc</token></user>"
	spans := secretElementSpans(in)
	require.Len(t, spans, 1)
	require.Equal(t, "abc", in[spans[0].start:spans[0].end])
	require.Equal(t, secretPlaceholder, spans[0].replacement)
}

func TestHardeningSanitizeRemovesWhatTheScanFlags(t *testing.T) {
	t.Parallel()
	dirty := []struct{ name, raw string }{
		{"xml element after prose", "data: <user><password>" + hardeningSecret + "</password></user>"},
		{"json object after prose", `note {"password":"` + hardeningSecret + `"}`},
		{"byte order mark before json", "\ufeff" + `{"password":"` + hardeningSecret + `"}`},
		{"json string holding json", fmt.Sprintf(`"{\"password\":\"%s\"}"`, hardeningSecret)},
		{"unterminated json string", fmt.Sprintf(`"{\"password\":\"%s`, hardeningSecret)},
		{"unterminated json object", fmt.Sprintf(`{"password":"%s"`, hardeningSecret)},
		{"unterminated json array", fmt.Sprintf(`[{"password":"%s"`, hardeningSecret)},
		{"unterminated xml", fmt.Sprintf(`<user><password>%s`, hardeningSecret)},
		{"percent encoded credential", fmt.Sprintf(`password%%3A%%20%s`, hardeningSecret)},
		{"double percent encoded credential", fmt.Sprintf(`password%%253A%%2520%s`, hardeningSecret)},
		{"percent encoded json", fmt.Sprintf(`%%7B%%22password%%22%%3A%%22%s%%22%%7D`, hardeningSecret)},
	}
	for _, tc := range dirty {
		t.Run(tc.name, func(t *testing.T) {
			out, _ := Sanitize("text/plain", []byte(tc.raw))
			require.NotContains(t, string(out), hardeningSecret, "sanitized output keeps the secret")
			require.NotEmpty(t, hardeningScan(tc.raw), "ScanPack must flag the raw body")
			require.Empty(t, hardeningScan(string(out)), "ScanPack must not flag the sanitized body")
		})
	}
}

func TestHardeningKeepsOrdinaryText(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"<3 you", "{id} {request.email}", "[note] see page 3"} {
		t.Run(raw, func(t *testing.T) {
			out, _ := Sanitize("text/plain", []byte(raw))
			require.Equal(t, raw, string(out))
			require.Empty(t, hardeningScan(raw))
		})
	}
}

func TestNormalizeNameFoldsFormatAndFullwidth(t *testing.T) {
	t.Parallel()
	cases := [][2]string{
		{"pass\u200Bword", "password"},
		{"\uFF50\uFF41\uFF53\uFF53\uFF57\uFF4F\uFF52\uFF44", "password"},
		{"Pass_Word", "password"},
		{"api_key", "apikey"},
		{"access-token", "accesstoken"},
		{"publickey", "publickey"},
	}
	for _, c := range cases {
		require.Equal(t, c[1], normalizeName(c[0]), "normalizeName(%q)", c[0])
	}
	require.True(t, isSecretName(normalizeName("pass\u200Bword")))
	require.False(t, isSecretName(normalizeName("publickey")))
}

// textOnlyScan runs ScanPack over one text route with the given content type.
func textOnlyScan(contentType, text string) []string {
	return ScanPack(Pack{Name: "text", Routes: []Route{{
		Path:    "/x",
		Headers: map[string]string{"Content-Type": contentType},
		Text:    text,
	}}})
}

func TestUnterminatedStructuresInPlainText(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"{notes: unterminated", "[<user>x</user>", "<user"} {
		out, _ := Sanitize("text/plain", []byte(in))
		require.Equal(t, secretPlaceholder, string(out), "unterminated %q", in)
		require.NotEmpty(t, textOnlyScan("text/plain", in), "raw %q", in)
		require.Empty(t, textOnlyScan("text/plain", string(out)), "cleaned %q", in)
	}
	for _, in := range []string{"{id} and {request.email}", "<3 you", "a < b"} {
		out, _ := Sanitize("text/plain", []byte(in))
		require.Equal(t, in, string(out), "ordinary %q", in)
		require.Empty(t, textOnlyScan("text/plain", in), "ordinary %q", in)
	}
}

func TestByteOrderMarkBeforeJSONIsDropped(t *testing.T) {
	t.Parallel()
	out, _ := Sanitize("text/plain", []byte("\uFEFF{\"a\": 1}"))
	require.Equal(t, `{"a":1}`, string(out))
	require.NotContains(t, string(out), "\uFEFF")
}

func TestNamedElementInEventLineIsRedacted(t *testing.T) {
	t.Parallel()
	secret := hardeningSecret
	raw := "event: <password>" + secret + "</password>\ndata: x\n\n"
	out, _ := Sanitize("text/event-stream", []byte(raw))
	require.NotNil(t, out)
	require.NotContains(t, string(out), secret)
	require.NotEmpty(t, textOnlyScan("text/event-stream", raw), "raw event line")
	require.Empty(t, textOnlyScan("text/event-stream", string(out)), "cleaned event line")

	require.True(t, leaks("see <password>"+secret+"</password>"))
	require.False(t, leaks("<password>REDACTED</password>"))
	require.False(t, leaks("<note>x</note>"))
}

func TestPlaceholderBeforeClosingMarkupIsNotALeak(t *testing.T) {
	t.Parallel()
	require.False(t, leaks("<r><note>password: REDACTED</note></r>"))
	require.False(t, leaks("<note>password: REDACTED</note>\n<b>x</b>"))
	require.False(t, leaks("<a><password>REDACTED</password></a>"))
	require.True(t, leaks("password: REDACTED<hunter2"))
	require.True(t, leaks("password: <b>S</b>"))
}

// percentLayers encodes s with query escaping n times.
func percentLayers(s string, n int) string {
	for i := 0; i < n; i++ {
		s = url.QueryEscape(s)
	}
	return s
}

func TestEncodingProbesAreBounded(t *testing.T) {
	t.Parallel()
	hidden, probes := HiddenByEncodingForTest(percentLayers("password: "+hardeningSecret, 12))
	require.True(t, hidden, "twelve percent layers")
	require.LessOrEqual(t, probes, maxEncodingProbes)
	t.Logf("12 percent layers: hidden=%v probes=%d", hidden, probes)

	// Entities and percent escapes taken in turn, with a credential at the core.
	mixed := "password: " + hardeningSecret
	for i := 0; i < 10; i++ {
		if i%2 == 0 {
			mixed = url.QueryEscape(mixed)
		} else {
			mixed = html.EscapeString(mixed)
		}
	}
	hidden, probes = HiddenByEncodingForTest(mixed)
	require.True(t, hidden, "entity and percent mix")
	require.LessOrEqual(t, probes, maxEncodingProbes)
	t.Logf("entity and percent mix: hidden=%v probes=%d", hidden, probes)

	// A spent tick is held as hidden, with no probe made.
	hidden, probes = hiddenByEncodingCount("password%3A%20x", func() bool { return false })
	require.True(t, hidden)
	require.Equal(t, 0, probes)
}

func TestPlainTextIsNotProbed(t *testing.T) {
	t.Parallel()
	plain := strings.Repeat("plain text with words and numbers 12345. ", 26000)
	require.GreaterOrEqual(t, len(plain), 1<<20)
	hidden, probes := HiddenByEncodingForTest(plain)
	require.False(t, hidden)
	require.Equal(t, 0, probes, "a megabyte of plain text needs no probe")
}

func TestOrdinaryPercentAndURLsAreKept(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"a%20b", "100%25 sure", "https://x.test/a%20b", "https://x.test/a%2Fb%3Fc%3D1",
	} {
		hidden, _ := HiddenByEncodingForTest(s)
		require.False(t, hidden, "want kept in %q", s)
	}
}

// percentEncodeAll escapes every byte of s as %XX, n times over.
func percentEncodeAll(s string, n int) string {
	for i := 0; i < n; i++ {
		var b strings.Builder
		for j := 0; j < len(s); j++ {
			fmt.Fprintf(&b, "%%%02X", s[j])
		}
		s = b.String()
	}
	return s
}

func TestEncodingDepthRule(t *testing.T) {
	t.Parallel()
	hidden, probes := HiddenByEncodingForTest(percentEncodeAll("a b", 4))
	require.True(t, hidden, "a benign value four layers deep is held as hidden")
	require.LessOrEqual(t, probes, maxEncodingProbes)
	hidden, _ = HiddenByEncodingForTest(percentEncodeAll("a b", 3))
	require.False(t, hidden, "a benign value three layers deep is kept")
}
