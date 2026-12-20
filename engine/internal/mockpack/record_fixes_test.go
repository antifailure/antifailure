package mockpack

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeParts joins fake secret parts at run time, so no literal in the source has
// the shape of a real provider key.
func fakeParts(parts ...string) string { return strings.Join(parts, "") }

// fakePathToken is a token-like value of letters and digits, 21 characters long.
func fakePathToken() string { return fakeParts("Qx7", "Lm2", "Pz9", "Rt4", "Vb8", "Nk3", "Wd5") }

func TestSegmentDelimitersHideACredential(t *testing.T) {
	t.Parallel()
	tok := fakePathToken()
	for _, seg := range []string{"ref:" + tok, "ref." + tok, "ref~" + tok, "ref@" + tok, "ref,x;" + tok} {
		out := SanitizeHostPath("api.example.test", "/files/"+seg)
		require.NotContains(t, out, tok, seg)
		require.Contains(t, out, "/files/{tok1}", seg)
	}
}

func TestPathLeakSeesADelimitedCredential(t *testing.T) {
	t.Parallel()
	tok := fakePathToken()
	pack := Pack{Routes: []Route{{Method: "GET", Path: "/files/ref:" + tok, Status: 200, Text: "ok", Literal: true}}}
	require.NotEmpty(t, ScanPack(pack))
	clean := Pack{Routes: []Route{{Method: "GET", Path: "/files/{tok1}", Status: 200, Text: "ok", Literal: true}}}
	require.Empty(t, ScanPack(clean))
}

func TestTelegramBotSegmentIsRemoved(t *testing.T) {
	t.Parallel()
	// The long token is caught by the token rule on its own. The short one is
	// only caught by the explicit Telegram rule.
	for _, bodyPart := range []string{fakeParts("AAHdqT", "w3", "fakeBodyTokenXYZ"), fakeParts("AAHdqT", "w3", "AbC9")} {
		path := "/bot" + "123456789" + ":" + bodyPart + "/getMe"
		out := SanitizeHostPath("api.telegram.example.test", path)
		require.NotContains(t, out, bodyPart)
		require.NotContains(t, out, "123456789")
		require.Equal(t, "/{tok1}/getMe", out)
		require.NotEmpty(t, ScanPack(Pack{Routes: []Route{{Method: "GET", Path: path, Status: 200, Text: "ok", Literal: true}}}))
	}
}

func TestSlackWebhookWithProxyPrefixIsRemoved(t *testing.T) {
	t.Parallel()
	tok := fakePathToken()
	// A short token: the token rules do not catch it, only the webhook shape does.
	short := fakeParts("Hk4m", "Zq9", "Tw")
	out := SanitizeHostPath("hooks.example.test", "/relay/services/T012ABC/B345DEF/"+short)
	require.NotContains(t, out, short)
	require.Equal(t, "/relay/services/T012ABC/B345DEF/{tok1}", out)
	require.NotContains(t, SanitizeHostPath("hooks.example.test", "/relay/services/T012ABC/B345DEF/"+tok), tok)
}

func TestXMLPersonalDataIsRedacted(t *testing.T) {
	t.Parallel()
	body := `<user><firstname>Ada</firstname><contact><email>ada.lovelace@example.org</email></contact></user>`
	out, rep := Sanitize("application/xml", []byte(body))
	require.NotNil(t, out)
	require.NotContains(t, string(out), "Ada")
	require.NotContains(t, string(out), "lovelace")
	require.Contains(t, string(out), "Test")
	require.Positive(t, rep.Personal)
}

func TestXMLPersonalAttributeIsRedacted(t *testing.T) {
	t.Parallel()
	out, _ := Sanitize("application/xml", []byte(`<person email="ada@example.org" role="x"/>`))
	require.NotNil(t, out)
	require.NotContains(t, string(out), "ada@example.org")
	require.Contains(t, string(out), `role="x"`)
}

func TestScanPackFlagsXMLPersonalValue(t *testing.T) {
	t.Parallel()
	pack := Pack{Routes: []Route{{
		Method: "GET", Path: "/v1/people", Status: 200, Literal: true,
		Text:    `<user><firstname>Ada</firstname></user>`,
		Headers: map[string]string{"Content-Type": "application/xml"},
	}}}
	require.Contains(t, ScanPack(pack), "/routes/0/text")
}

func TestScanPackFlagsPersonalJSONValue(t *testing.T) {
	t.Parallel()
	pack := Pack{Routes: []Route{{
		Method: "GET", Path: "/v1/people", Status: 200, Literal: true,
		Body: []byte(`{"profile":{"firstname":"Ada"}}`),
	}}}
	require.Contains(t, ScanPack(pack), "/routes/0/body/profile/firstname")
}

func TestURLPathInBodyIsSanitized(t *testing.T) {
	t.Parallel()
	tok := fakePathToken()
	body := "see https://api.example.test/v1/charges/" + tok + "?x=1 now"
	out, _ := Sanitize("text/plain", []byte(body))
	require.NotContains(t, string(out), tok)
	require.Contains(t, string(out), "https://api.example.test/v1/charges/{tok1}")
}

func TestBase64URLValueIsRedacted(t *testing.T) {
	t.Parallel()
	value := "QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo_" + "0123456789-abc"
	out, rep := Sanitize("text/plain", []byte("blob="+value))
	require.NotContains(t, string(out), value)
	// The tail after the + and / alphabet's last character is removed too.
	require.NotContains(t, string(out), "0123456789-abc")
	require.NotContains(t, string(out), "_")
	require.Positive(t, rep.Patterns)
}

func TestWordsAndUUIDsAreNotRedactedAsValues(t *testing.T) {
	t.Parallel()
	text := "archive abcdefghijklmnopqrstuvwxyzabcdefghijklmn and id 550e8400-e29b-41d4-a716-446655440000 stay"
	out, _ := Sanitize("text/plain", []byte(text))
	require.Equal(t, text, string(out))
}

// TestKeyValueScanStaysLinearOnALongLine guards the name and value scan against
// the defect that once made Sanitize quadratic. A name's value runs to the end
// of its line, and the old scan read the rest of the line again for every name
// on it, so one 64 KiB line of ab= pairs took tens of seconds. The scan counts
// the bytes it reads, and the test checks that count rather than the time a run
// took, which a loaded machine stretches whatever the code does.
func TestKeyValueScanStaysLinearOnALongLine(t *testing.T) {
	t.Parallel()
	// A count tells linear from quadratic at any length past a few dozen bytes.
	// A short line keeps a quadratic scan quick to fail, where a long one would
	// leave the test running for minutes before it could say so.
	const size = 4 << 10
	cases := map[string]struct{ body, want string }{
		// Names that are not credentials. The scan looks for the next name inside
		// each value, which is where the old one read to the end of the line.
		"plain pairs": {strings.Repeat("ab=", size/3), strings.Repeat("ab=", size/3)},
		// Names that are credentials. The first value runs to the end of the
		// line, and the names inside it are skipped rather than read again.
		"secret names": {strings.Repeat("token=x ", size/8), "token=" + secretPlaceholder},
	}
	for name, c := range cases {
		_, read := credentialValues(c.body)
		// Every byte has to be read to find the separators, so a count below the
		// length means the scan has stopped counting what it reads.
		require.GreaterOrEqual(t, read, len(c.body), name)
		// A byte is read by the search for the next separator or the walk past
		// one, by the walk back from the next separator, by the search for the
		// first letter of a name and by the search for the end of its line: four
		// times at most. Reading every value to the end of the line, as the old
		// scan did, is about n*n/6 bytes for the plain pairs, 2.8e6 here.
		require.LessOrEqual(t, read, 4*len(c.body), name)
		// Twice the text is twice the work. A quadratic scan does four times.
		_, readTwice := credentialValues(c.body + c.body)
		require.Less(t, readTwice, 3*read, name)

		// Sanitize keeps the whole body and cleans it. No deadline is set, so the
		// result does not depend on how busy the machine is.
		out, _ := sanitizeWith(&sanitizer{}, "text/plain", []byte(c.body))
		require.True(t, string(out) == c.want, "%s: %d bytes came back, want %d", name, len(out), len(c.want))
	}
}

func TestSanitizeFailsClosedPastItsTimeLimit(t *testing.T) {
	old := sanitizeTimeout
	sanitizeTimeout = time.Nanosecond
	t.Cleanup(func() { sanitizeTimeout = old })
	out, _ := Sanitize("text/plain", []byte(strings.Repeat("a=", 128<<10)))
	require.Nil(t, out)
}

func TestHeaderNameThatLeaksIsFlagged(t *testing.T) {
	t.Parallel()
	name := "X-" + fakeParts("AK", "IA", "Z3Q7RM2VXB5HJ4KC")
	pack := Pack{Routes: []Route{{
		Method: "GET", Path: "/v1/things", Status: 200, Literal: true, Text: "ok",
		Headers: map[string]string{name: "text/plain"},
	}}}
	found := ScanPack(pack)
	require.Contains(t, found, "/routes/0/headers/<name 0>")
	for _, f := range found {
		require.NotContains(t, f, "Z3Q7RM2VXB5HJ4KC")
	}
}
