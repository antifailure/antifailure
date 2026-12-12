package mockpack_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// textRoutePack builds a pack with one route whose response is held as text, so
// ScanPack reads its Text under the given content type.
func textRoutePack(t *testing.T, contentType, text string) mockpack.Pack {
	t.Helper()
	return buildPackFromRoute(t, mockpack.Route{
		Method:  "GET",
		Path:    "/v1/x",
		Status:  200,
		Headers: map[string]string{"Content-Type": contentType},
		Text:    text,
		Literal: true,
	})
}

// requireRawFlagged checks that a raw response is flagged by ScanPack, and that
// no finding carries the sentinel, since ScanPack reports positions only.
func requireRawFlagged(t *testing.T, contentType, raw string, sentinels ...string) {
	t.Helper()
	found := mockpack.ScanPack(textRoutePack(t, contentType, raw))
	require.NotEmpty(t, found, "ScanPack did not flag the raw shape")
	for _, f := range found {
		for _, s := range sentinels {
			require.NotContains(t, f, s, "a finding carried a value")
		}
	}
}

// requireSanitizedClean checks that the sanitized output has no sentinel, and
// that it scans clean as a route's text.
func requireSanitizedClean(t *testing.T, contentType string, body string, sentinels ...string) {
	t.Helper()
	clean, _ := mockpack.Sanitize(contentType, []byte(body))
	for _, s := range sentinels {
		require.NotContains(t, string(clean), s, "Sanitize kept a planted value")
	}
	if clean == nil {
		return
	}
	require.Empty(t, mockpack.ScanPack(textRoutePack(t, contentType, string(clean))),
		"the sanitized output does not scan clean")
}

// splitPassword is a secret split over elements. Each element's text is harmless
// on its own, and the whole reads password: SENTINEL-PW-SPLIT.
const splitPassword = "<p>password: <b>SENTINEL-PW-SPLIT</b></p>"

func TestFix1_SplitSecretInJSONStringIsRemoved(t *testing.T) {
	t.Parallel()
	body := `{"payload":"` + splitPassword + `"}`
	checkBody(t, "application/json", body, "SENTINEL-PW-SPLIT")
	// The mirror flags the raw value where it sits in a JSON body.
	pack := buildPackFromRoute(t, mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: []byte(body),
	})
	require.NotEmpty(t, mockpack.ScanPack(pack))
}

func TestFix1_SplitSecretInTextPlainBodyIsRemoved(t *testing.T) {
	t.Parallel()
	checkBody(t, "text/plain", splitPassword, "SENTINEL-PW-SPLIT")
	requireRawFlagged(t, "text/plain", splitPassword, "SENTINEL-PW-SPLIT")
}

func TestFix1_SplitSecretInXMLBodyDropsTheBody(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/xml", splitPassword, "SENTINEL-PW-SPLIT")
	// The sanitizer drops the body whole, so nothing is left to read.
	clean, _ := mockpack.Sanitize("application/xml", []byte(splitPassword))
	require.Nil(t, clean)
	requireRawFlagged(t, "application/xml", splitPassword, "SENTINEL-PW-SPLIT")
}

// Fix 2c: a leaking element or attribute name is replaced, and the result is
// well formed and clean.
func TestFix2_LeakingElementNameIsReplaced(t *testing.T) {
	t.Parallel()
	name := stripeLivePrefix + "SENTINELNAMEEL1"
	body := `<root><` + name + `>ok</` + name + `></root>`
	checkBody(t, "application/xml", body, "SENTINELNAMEEL1")
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.Equal(t, `<root><REDACTED_KEY_1>ok</REDACTED_KEY_1></root>`, string(clean))
	requireRawFlagged(t, "application/xml", body, "SENTINELNAMEEL1")
}

func TestFix2_LeakingAttributeNameIsReplaced(t *testing.T) {
	t.Parallel()
	name := stripeLivePrefix + "SENTINELATTR1"
	body := `<root ` + name + `="ok"></root>`
	checkBody(t, "application/xml", body, "SENTINELATTR1")
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.Equal(t, `<root REDACTED_KEY_1="ok"></root>`, string(clean))
	requireRawFlagged(t, "application/xml", body, "SENTINELATTR1")
}

func TestFix2_RenamedAttributesKeepDistinctNames(t *testing.T) {
	t.Parallel()
	// Once the prefixes are dropped, a:id and b:id share one name, so the second
	// gets a numeric suffix and the document stays well formed.
	body := `<r xmlns:a="urn:a" xmlns:b="urn:b" a:id="1" b:id="2"></r>`
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.Equal(t, `<r id="1" id_2="2"></r>`, string(clean))
}

func TestFix2_CommentIsDroppedAndFlaggedRaw(t *testing.T) {
	t.Parallel()
	body := `<r>ok<!-- SENTINEL-CM --></r>`
	checkBody(t, "application/xml", body, "SENTINEL-CM")
	requireRawFlagged(t, "application/xml", body, "SENTINEL-CM")
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.Equal(t, `<r>ok</r>`, string(clean))
}

func TestFix2_DirectiveIsDroppedAndFlaggedRaw(t *testing.T) {
	t.Parallel()
	body := `<!DOCTYPE r SYSTEM "SENTINEL-DT"><r>ok</r>`
	checkBody(t, "application/xml", body, "SENTINEL-DT")
	requireRawFlagged(t, "application/xml", body, "SENTINEL-DT")
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.Equal(t, `<r>ok</r>`, string(clean))
}

func TestFix2_ProcessingInstructionIsDroppedAndFlaggedRaw(t *testing.T) {
	t.Parallel()
	body := `<?xml-stylesheet href="SENTINEL-PI"?><r>ok</r>`
	checkBody(t, "application/xml", body, "SENTINEL-PI")
	requireRawFlagged(t, "application/xml", body, "SENTINEL-PI")
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.Equal(t, `<r>ok</r>`, string(clean))
}

func TestFix2_TextAfterTheRootIsDroppedAndFlaggedRaw(t *testing.T) {
	t.Parallel()
	body := `<r>ok</r>SENTINEL-TT`
	checkBody(t, "application/xml", body, "SENTINEL-TT")
	requireRawFlagged(t, "application/xml", body, "SENTINEL-TT")
	// The body has elements, so the text cannot be kept in place and the body is
	// dropped whole.
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.Nil(t, clean)
}

// Fix 3: server-sent events and newline-delimited JSON.
func TestFix3_SSEJSONPayloadWithEmailAndSecretFieldIsSanitized(t *testing.T) {
	t.Parallel()
	body := "event: message\ndata: {\"email\":\"sse.sentinel@example.test\",\"api_key\":\"SENTINEL-SSE-KEY\",\"ok\":true}\n\n"
	sentinels := []string{"sse.sentinel@example.test", "SENTINEL-SSE-KEY"}
	checkBody(t, "text/event-stream", body, sentinels...)
	requireRawFlagged(t, "text/event-stream", body, sentinels...)
	requireSanitizedClean(t, "text/event-stream", body, sentinels...)
}

func TestFix3_SSEXMLPayloadWithSecretElementIsSanitized(t *testing.T) {
	t.Parallel()
	body := "data: <a><token>SENTINEL-TK-S</token></a>\n\n"
	checkBody(t, "text/event-stream", body, "SENTINEL-TK-S")
	requireRawFlagged(t, "text/event-stream", body, "SENTINEL-TK-S")
	requireSanitizedClean(t, "text/event-stream", body, "SENTINEL-TK-S")
}

func TestFix3_SSESplitSecretInDataLineIsSanitized(t *testing.T) {
	t.Parallel()
	body := "data: " + splitPassword + "\n\n"
	checkBody(t, "text/event-stream", body, "SENTINEL-PW-SPLIT")
	requireRawFlagged(t, "text/event-stream", body, "SENTINEL-PW-SPLIT")
	requireSanitizedClean(t, "text/event-stream", body, "SENTINEL-PW-SPLIT")
}

func TestFix3_SSEDONEMarkerComesThroughUnchanged(t *testing.T) {
	t.Parallel()
	body := "data: [DONE]\n\n"
	clean, _ := mockpack.Sanitize("text/event-stream", []byte(body))
	require.Equal(t, body, string(clean))
	require.Empty(t, mockpack.ScanPack(textRoutePack(t, "text/event-stream", body)))
}

func TestFix3_NDJSONLinesAreSanitized(t *testing.T) {
	t.Parallel()
	body := "{\"email\":\"ndjson.sentinel@example.test\"}\npassword: SENTINEL-PW-N\n"
	sentinels := []string{"ndjson.sentinel@example.test", "SENTINEL-PW-N"}
	checkBody(t, "application/x-ndjson", body, sentinels...)
	requireRawFlagged(t, "application/x-ndjson", body, sentinels...)
	requireSanitizedClean(t, "application/x-ndjson", body, sentinels...)
}

// Fix 4a: a JSON string that starts like a placeholder but carries a member is
// replaced whole, and placeholder text with no member comes back verbatim.
func TestFix4_UnterminatedMemberTextIsReplacedWhole(t *testing.T) {
	t.Parallel()
	body := `{"field":"{\"email\":\"a@b.co\""}`
	clean, _ := mockpack.Sanitize("application/json", []byte(body))
	require.JSONEq(t, `{"field":"REDACTED"}`, string(clean))
	require.NotContains(t, string(clean), "a@b.co")

	verbatim := `{"a":"{request.email}","b":"{num:18}"}`
	kept, _ := mockpack.Sanitize("application/json", []byte(verbatim))
	require.Equal(t, verbatim, string(kept))
}

// Fix 4b: a phone-shaped path segment is captured by a placeholder, so the same
// route answers any number in that position, as {id} does for record ids.
func TestFix4_PhoneShapedCaptureMatchesAnotherNumberOnTheSameRoute(t *testing.T) {
	t.Parallel()
	const host = "api.example.test"
	const recorded = `{"ok":true}`
	pack, warnings, err := mockpack.BuildPack(host, []mockpack.Recording{
		{Method: "GET", Path: "/v1/orders/1234567890", Status: 200, ContentType: "application/json", Body: []byte(recorded)},
		{Method: "GET", Path: "/v1/lookup/+14155550123", Status: 200, ContentType: "application/json", Body: []byte(recorded)},
	})
	require.NoError(t, err)
	require.Empty(t, warnings)

	engine := mockpack.New([]mockpack.Pack{pack})

	resp, ok := engine.Answer(host, "GET", "/v1/orders/9876543210", nil)
	require.True(t, ok, "the order route did not match a different number")
	require.Equal(t, 200, resp.Status)
	require.JSONEq(t, recorded, string(resp.Body))

	resp, ok = engine.Answer(host, "GET", "/v1/lookup/+14155550199", nil)
	require.True(t, ok, "the lookup route did not match a different number")
	require.Equal(t, 200, resp.Status)
	require.JSONEq(t, recorded, string(resp.Body))

	_, ok = engine.Answer(host, "GET", "/v1/shipments/9876543210", nil)
	require.False(t, ok, "a different route matched")
}
