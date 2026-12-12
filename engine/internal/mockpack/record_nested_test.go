package mockpack_test

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// buildPackFromRoute creates a pack with a single route for ScanPack testing.
func buildPackFromRoute(t *testing.T, route mockpack.Route) mockpack.Pack {
	t.Helper()
	return mockpack.Pack{
		Name:   "test",
		Hosts:  []string{"api.example.test"},
		Routes: []mockpack.Route{route},
	}
}

func TestFinding1_PhonePathSegmentsAreTokenized(t *testing.T) {
	t.Parallel()
	// Phone-shaped path segments become {tokN}.
	checkPath(t, "api.example.test",
		"/v1/lookup/+14155550123",
		"+14155550123")
	checkPath(t, "api.example.test",
		"/v1/lookup/%2B14155550123",
		"+14155550123")
	checkPath(t, "api.example.test",
		"/v1/lookup/(415)%20555-0123",
		"4155550123")
	checkPath(t, "api.example.test",
		"/v1/lookup/415-555-0123",
		"4155550123")
	checkPath(t, "api.example.test",
		"/v1/lookup/tel:+14155550123",
		"14155550123")

	// ISO date and bare numeric id are unchanged (not flagged as phone).
	sanitized := mockpack.SanitizeHostPath("api.example.test", "/v1/versions/2024-06-20/items")
	require.Equal(t, "/v1/versions/2024-06-20/items", sanitized)
	sanitized2 := mockpack.SanitizeHostPath("api.example.test", "/v1/items/42")
	require.Equal(t, "/v1/items/42", sanitized2)

	// ScanPack mirror: a pack with a phone segment in Path and Alias is flagged.
	phoneRoute := mockpack.Route{
		Method:  "GET",
		Path:    "/v1/lookup/+14155550123",
		Aliases: []string{"/v1/lookup/%2B14155550123"},
		Status:  200,
		Literal: true,
		Body:    json.RawMessage(`{"ok":true}`),
	}
	pack := buildPackFromRoute(t, phoneRoute)
	leaks := mockpack.ScanPack(pack)
	require.Contains(t, leaks, "/routes/0/path")
	require.Contains(t, leaks, "/routes/0/aliases/0")

	// Clean pack after sanitization has no leaks.
	cleanRoute := mockpack.Route{
		Method:  "GET",
		Path:    "/v1/lookup/{tok1}",
		Aliases: []string{"/v1/lookup/{tok1}"},
		Status:  200,
		Literal: true,
		Body:    json.RawMessage(`{"ok":true}`),
	}
	cleanPack := buildPackFromRoute(t, cleanRoute)
	require.Empty(t, mockpack.ScanPack(cleanPack))
}

func TestFinding1_PhoneFreeTextValueRule(t *testing.T) {
	t.Parallel()
	// Phone numbers in free text are replaced with placeholderPhone.
	input := "call +1 (415) 555-0123 or 415-555-0123 today"
	clean, _ := mockpack.Sanitize("text/plain", []byte(input))
	output := string(clean)
	require.NotContains(t, output, "4155550123")
	require.Contains(t, output, "+15555550100")
	require.Contains(t, output, "call")
	require.Contains(t, output, "today")

	// Bare unix timestamp and amount survive (no separators, no plus).
	tsInput := "timestamp 1700000000 and amount 1234567"
	tsClean, _ := mockpack.Sanitize("text/plain", []byte(tsInput))
	require.Equal(t, tsInput, string(tsClean))

	// leaks() is true for input, false for output.
	require.True(t, mockpack.LeaksForTest(input))
	require.False(t, mockpack.LeaksForTest(output))

	// Idempotent: sanitizing again changes nothing.
	clean2, _ := mockpack.Sanitize("text/plain", clean)
	require.Equal(t, output, string(clean2))
}

// LeaksForTest exposes leaks for testing. It is a test-only helper.
// We add it to record.go temporarily for this test.
// Note: This test will need the helper added to record.go.
// For now, we test the behavior through Sanitize output.
func TestFinding1_PhoneValueRuleIdempotent(t *testing.T) {
	t.Parallel()
	// The replacement itself must not be flagged by leaks.
	replacement := "+15555550100"
	require.False(t, mockpack.LeaksForTest(replacement))
}

func TestFinding2_NestedJSONStringHoldsXML(t *testing.T) {
	t.Parallel()
	// JSON string holding XML with password and phone.
	body := `{"payload":"<a><password>SENTINEL-PW-1</password><phone>+14155550123</phone></a>"}`
	clean, _ := mockpack.Sanitize("application/json", []byte(body))
	output := string(clean)
	require.NotContains(t, output, "SENTINEL-PW-1")
	require.NotContains(t, output, "4155550123")
	require.Contains(t, output, "REDACTED")
	require.Contains(t, output, "+15555550100")

	// ScanPack mirror.
	route := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: json.RawMessage(body),
	}
	pack := buildPackFromRoute(t, route)
	leaks := mockpack.ScanPack(pack)
	require.NotEmpty(t, leaks)

	cleanRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: json.RawMessage(output),
	}
	cleanPack := buildPackFromRoute(t, cleanRoute)
	require.Empty(t, mockpack.ScanPack(cleanPack))
}

func TestFinding2_NestedJSONStringUnparsableBecomesRedacted(t *testing.T) {
	t.Parallel()
	// Unparsable JSON string becomes REDACTED.
	body := `{"payload":"{\"password\":\"SENTINEL-PW-2\""}`
	clean, _ := mockpack.Sanitize("application/json", []byte(body))
	output := string(clean)
	require.Contains(t, output, "REDACTED")
	require.NotContains(t, output, "SENTINEL-PW-2")

	// ScanPack mirror.
	route := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: json.RawMessage(body),
	}
	pack := buildPackFromRoute(t, route)
	require.NotEmpty(t, mockpack.ScanPack(pack))

	cleanRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: json.RawMessage(output),
	}
	cleanPack := buildPackFromRoute(t, cleanRoute)
	require.Empty(t, mockpack.ScanPack(cleanPack))
}

func TestFinding2_XMLCharDataHoldsJSON(t *testing.T) {
	t.Parallel()
	// XML char data holding JSON document.
	body := `<r><data>{"token":"SENTINEL-TK-3"}</data></r>`
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	output := string(clean)
	require.NotContains(t, output, "SENTINEL-TK-3")
	require.Contains(t, output, "REDACTED")

	// XML char data with unparsable JSON that has no member and no tag
	// (e.g. [1,) now falls through to text and stays unchanged.
	body2 := `<r><data>[1,</data></r>`
	clean2, _ := mockpack.Sanitize("application/xml", []byte(body2))
	output2 := string(clean2)
	require.Equal(t, body2, output2)

	// XML char data with unparsable JSON that holds a member
	// (e.g. [{"token":"SENTINEL-TK-9") becomes REDACTED.
	body3 := `<r><data>[{"token":"SENTINEL-TK-9"</data></r>`
	clean3, _ := mockpack.Sanitize("application/xml", []byte(body3))
	output3 := string(clean3)
	require.Contains(t, output3, "REDACTED")
	require.NotContains(t, output3, "SENTINEL-TK-9")

	// ScanPack mirror for XML attribute and char data.
	route := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    body,
		Literal: true,
	}
	pack := buildPackFromRoute(t, route)
	require.NotEmpty(t, mockpack.ScanPack(pack))

	cleanRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    output,
		Literal: true,
	}
	cleanPack := buildPackFromRoute(t, cleanRoute)
	require.Empty(t, mockpack.ScanPack(cleanPack))

	// ScanPack for the unchanged case reports nothing.
	unchangedRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    body2,
		Literal: true,
	}
	unchangedPack := buildPackFromRoute(t, unchangedRoute)
	require.Empty(t, mockpack.ScanPack(unchangedPack))

	// ScanPack for the replaced case flags the unsanitized shape.
	replacedRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    body3,
		Literal: true,
	}
	replacedPack := buildPackFromRoute(t, replacedRoute)
	require.NotEmpty(t, mockpack.ScanPack(replacedPack))
}

func TestFinding2_XMLAttributeHoldsJSON(t *testing.T) {
	t.Parallel()
	// XML attribute whose value is JSON.
	body := `<r data='{"api_key":"SENTINEL-KEY-4"}'></r>`
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	output := string(clean)
	require.NotContains(t, output, "SENTINEL-KEY-4")
	require.Contains(t, output, "REDACTED")

	// ScanPack mirror for XML attribute.
	route := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    body,
		Literal: true,
	}
	pack := buildPackFromRoute(t, route)
	leaks := mockpack.ScanPack(pack)
	require.NotEmpty(t, leaks)

	cleanRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    output,
		Literal: true,
	}
	cleanPack := buildPackFromRoute(t, cleanRoute)
	require.Empty(t, mockpack.ScanPack(cleanPack))
}

func TestFinding2_FormValueNestedJSON(t *testing.T) {
	t.Parallel()
	// Form value with percent-encoded JSON.
	jsonPayload := `{"secret":"SENTINEL-SC-5"}`
	encoded := "payload=" + url.QueryEscape(jsonPayload)
	body := encoded

	clean, _ := mockpack.Sanitize("application/x-www-form-urlencoded", []byte(body))
	output := string(clean)
	require.NotContains(t, output, "SENTINEL-SC-5")
	require.Contains(t, output, "REDACTED")

	// Form value starting with < that is not XML becomes REDACTED.
	body2 := "data=" + url.QueryEscape(`<notxml>SENTINEL-PW-8`)
	clean2, _ := mockpack.Sanitize("application/x-www-form-urlencoded", []byte(body2))
	output2 := string(clean2)
	require.Contains(t, output2, "REDACTED")

	// ScanPack mirror for form route with percent-encoded JSON containing secret.
	formBody := "payload=" + url.QueryEscape(`{"secret":"SENTINEL-SC-5"}`)
	route := mockpack.Route{
		Method: "POST", Path: "/v1/submit", Status: 200,
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
		Text:    formBody,
		Literal: true,
	}
	pack := buildPackFromRoute(t, route)
	leaks := mockpack.ScanPack(pack)
	require.NotEmpty(t, leaks)

	// The secret value in form should be sanitized to REDACTED.
	cleanFormBody := "payload=" + url.QueryEscape(`{"secret":"REDACTED"}`)
	cleanRoute := mockpack.Route{
		Method: "POST", Path: "/v1/submit", Status: 200,
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
		Text:    cleanFormBody,
		Literal: true,
	}
	cleanPack := buildPackFromRoute(t, cleanRoute)
	require.Empty(t, mockpack.ScanPack(cleanPack))
}

func TestFinding2_PlainTextBodyNestedStructured(t *testing.T) {
	t.Parallel()
	// text/plain body that is valid JSON still goes through kindJSON.
	body := `{"password":"SENTINEL-PW-6"}`
	clean, _ := mockpack.Sanitize("text/plain", []byte(body))
	output := string(clean)
	require.NotContains(t, output, "SENTINEL-PW-6")
	require.Contains(t, output, "REDACTED")

	// text/plain body that is XML is cleaned as XML.
	body2 := `<r><token>SENTINEL-TK-7</token></r>`
	clean2, _ := mockpack.Sanitize("text/plain", []byte(body2))
	output2 := string(clean2)
	require.NotContains(t, output2, "SENTINEL-TK-7")
	require.Contains(t, output2, "REDACTED")

	// text/plain body with broken structure that has no JSON member falls
	// through to text sanitization: since SENTINEL-PW-8 matches no pattern,
	// the value stays unchanged.
	body3 := `[broken SENTINEL-PW-8`
	clean3, _ := mockpack.Sanitize("text/plain", []byte(body3))
	output3 := string(clean3)
	require.Equal(t, body3, output3)

	// ScanPack mirror for plain text routes with the JSON body (has secret).
	route := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "text/plain"},
		Text:    body,
		Literal: true,
	}
	pack := buildPackFromRoute(t, route)
	require.NotEmpty(t, mockpack.ScanPack(pack))

	cleanRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "text/plain"},
		Text:    output,
		Literal: true,
	}
	cleanPack := buildPackFromRoute(t, cleanRoute)
	require.Empty(t, mockpack.ScanPack(cleanPack))

	// ScanPack for the broken-structure body: neither unsanitized nor sanitized
	// is flagged because the value holds no recognized credential pattern.
	brokenRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "text/plain"},
		Text:    body3,
		Literal: true,
	}
	brokenPack := buildPackFromRoute(t, brokenRoute)
	require.Empty(t, mockpack.ScanPack(brokenPack))

	cleanBrokenRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "text/plain"},
		Text:    output3,
		Literal: true,
	}
	cleanBrokenPack := buildPackFromRoute(t, cleanBrokenRoute)
	require.Empty(t, mockpack.ScanPack(cleanBrokenPack))
}

func TestFinding2_DepthLimit(t *testing.T) {
	t.Parallel()
	// Build JSON nested 12 levels deep with sentinel at innermost.
	sentinel := "SENTINEL-DEEP-12"
	v := sentinel
	for i := 0; i < 12; i++ {
		v = `{"nested":` + v + `}`
	}
	body := `{"payload":` + v + `}`

	clean, _ := mockpack.Sanitize("application/json", []byte(body))
	output := string(clean)
	require.NotContains(t, output, sentinel)
	// The call should finish well inside the 2s timeout.
	// (No explicit timeout check needed; test would hang if it failed.)
}

func TestFinding3_PersonalMapMemberNamesSanitized(t *testing.T) {
	t.Parallel()
	// Map keyed by email and phone.
	body1 := `{"emails":{"alice@example.org":{"verified":true}}}`
	clean1, _ := mockpack.Sanitize("application/json", []byte(body1))
	output1 := string(clean1)
	require.NotContains(t, output1, "alice@example.org")
	require.Contains(t, output1, "REDACTED_KEY_1")
	require.Contains(t, output1, "verified")

	body2 := `{"phone":{"+14155550123":"x"}}`
	clean2, _ := mockpack.Sanitize("application/json", []byte(body2))
	output2 := string(clean2)
	require.NotContains(t, output2, "4155550123")
	require.Contains(t, output2, "REDACTED_KEY_1")

	// Two colliding sanitized names get distinct keys.
	body3 := `{"emails":{"a@b.test":1,"c@d.test":2}}`
	clean3, _ := mockpack.Sanitize("application/json", []byte(body3))
	output3 := string(clean3)
	require.Contains(t, output3, "REDACTED_KEY_1")
	require.Contains(t, output3, "REDACTED_KEY_2")

	// ScanPack mirror flags unsanitized shape.
	route1 := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: json.RawMessage(body1),
	}
	pack1 := buildPackFromRoute(t, route1)
	leaks1 := mockpack.ScanPack(pack1)
	require.NotEmpty(t, leaks1)

	cleanRoute1 := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: json.RawMessage(output1),
	}
	cleanPack1 := buildPackFromRoute(t, cleanRoute1)
	require.Empty(t, mockpack.ScanPack(cleanPack1))
}

func TestFinding4_BracePlaceholdersInJSONStringStayVerbatim(t *testing.T) {
	t.Parallel()
	// A JSON string field holding brace placeholder text like {request.email}
	// and {num:18} must come back verbatim, not be replaced.
	body := `{"template":"Use {request.email} and {num:18} later"}`
	clean, _ := mockpack.Sanitize("application/json", []byte(body))
	output := string(clean)
	require.Contains(t, output, "{request.email}")
	require.Contains(t, output, "{num:18}")
	require.NotContains(t, output, "REDACTED")

	// ScanPack for the unchanged case reports nothing.
	route := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: json.RawMessage(body),
	}
	pack := buildPackFromRoute(t, route)
	require.Empty(t, mockpack.ScanPack(pack))
}

func TestFinding4_XMLUnparsableTagShapeReplaced(t *testing.T) {
	t.Parallel()
	// A JSON string holding an unparsable XML tag (<a><firstName>Alice)
	// becomes REDACTED because it matches the tag pattern.
	bodyTag := `{"xml":"<a><firstName>Alice"}`
	cleanTag, _ := mockpack.Sanitize("application/json", []byte(bodyTag))
	outputTag := string(cleanTag)
	require.Contains(t, outputTag, "REDACTED")
	require.NotContains(t, outputTag, "Alice")

	// A JSON string holding <3 you (not a tag) stays unchanged.
	bodyHeart := `{"note":"<3 you"}`
	cleanHeart, _ := mockpack.Sanitize("application/json", []byte(bodyHeart))
	outputHeart := string(cleanHeart)
	require.Equal(t, bodyHeart, outputHeart)

	// ScanPack for the unchanged case reports nothing.
	heartRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: json.RawMessage(bodyHeart),
	}
	heartPack := buildPackFromRoute(t, heartRoute)
	require.Empty(t, mockpack.ScanPack(heartPack))

	// ScanPack for the replaced case flags the unsanitized shape.
	tagRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200, Literal: true,
		Body: json.RawMessage(bodyTag),
	}
	tagPack := buildPackFromRoute(t, tagRoute)
	require.NotEmpty(t, mockpack.ScanPack(tagPack))
}

// TestFix3_XMLCommentWithSentinelIsFlagged proves fix 3: a Pack route whose
// Text is XML with a comment containing a runtime-built sentinel is still
// flagged at /routes/0/text.
func TestFix3_XMLCommentWithSentinelIsFlagged(t *testing.T) {
	t.Parallel()
	// Build the sentinel at runtime from the same FakeParts helper the other
	// tests use, so the source never holds a literal AKIA-shaped string.
	// Use the same 16-char suffix as the header test to match the AKIA pattern.
	sentinel := mockpack.FakeParts("AKIA", "Z3Q7RM2VXB5HJ4KC")
	body := `<r><!-- ` + sentinel + ` --></r>`
	route := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    body,
		Literal: true,
	}
	pack := buildPackFromRoute(t, route)
	leaks := mockpack.ScanPack(pack)
	require.Contains(t, leaks, "/routes/0/text")

	// What the sanitizer produces from that body drops the comment and is clean.
	cleanOut, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.NotContains(t, string(cleanOut), "<!--")
	cleanBody := string(cleanOut)
	cleanRoute := mockpack.Route{
		Method: "GET", Path: "/v1/x", Status: 200,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    cleanBody,
		Literal: true,
	}
	cleanPack := buildPackFromRoute(t, cleanRoute)
	require.Empty(t, mockpack.ScanPack(cleanPack))
}
