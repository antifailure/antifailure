package mockpack_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// TestPhoneSegmentWithDotsIsAPlaceholder guards the whole-segment phone check in
// segmentLeaks. A dotted phone number is cut into short parts by the delimiter
// split, so only the whole-segment check sees it as a phone.
func TestPhoneSegmentWithDotsIsAPlaceholder(t *testing.T) {
	t.Parallel()
	require.Equal(t, "/v1/lookup/{tok1}", mockpack.SanitizeHostPath("", "/v1/lookup/415.555.0123"))

	pack := buildPackFromRoute(t, mockpack.Route{
		Method:  "GET",
		Path:    "/v1/lookup/415.555.0123",
		Status:  200,
		Literal: true,
		Body:    json.RawMessage(`{"ok":true}`),
	})
	require.Contains(t, mockpack.ScanPack(pack), "/routes/0/path")

	// Ten digits with dots match the phone segment shape but no free-text phone
	// rule, and the delimiter split cuts them into parts too short to match. Only
	// the whole-segment check catches this one.
	require.Equal(t, "/v1/lookup/{tok1}", mockpack.SanitizeHostPath("", "/v1/lookup/4155.550.123"))

	dotted := buildPackFromRoute(t, mockpack.Route{
		Method:  "GET",
		Path:    "/v1/lookup/4155.550.123",
		Status:  200,
		Literal: true,
		Body:    json.RawMessage(`{"ok":true}`),
	})
	require.Contains(t, mockpack.ScanPack(dotted), "/routes/0/path")
}

// TestPhoneDigitsAfterADelimiterAreAPlaceholder guards the per-part phone check
// in segmentLeaks. The whole segment has letters and no plus sign, so only the
// part after the colon is phone-shaped.
func TestPhoneDigitsAfterADelimiterAreAPlaceholder(t *testing.T) {
	t.Parallel()
	require.Equal(t, "/v1/lookup/{tok1}", mockpack.SanitizeHostPath("", "/v1/lookup/tel:4155550123"))

	pack := buildPackFromRoute(t, mockpack.Route{
		Method:  "GET",
		Path:    "/v1/lookup/tel:4155550123",
		Status:  200,
		Literal: true,
		Body:    json.RawMessage(`{"ok":true}`),
	})
	require.Contains(t, mockpack.ScanPack(pack), "/routes/0/path")
}

// nestedAsStrings builds a JSON document of the given depth. Level 1 is the
// outermost document. Each level is a JSON object whose deepmarker member holds
// the next level as a JSON-encoded string, and the innermost level holds leaf.
func nestedAsStrings(t *testing.T, depth int) string {
	t.Helper()
	doc := `{"deepmarker":"leaf"}`
	for i := 1; i < depth; i++ {
		quoted, err := json.Marshal(doc)
		require.NoError(t, err)
		doc = `{"deepmarker":` + string(quoted) + `}`
	}
	return doc
}

// TestNestingPastTheDepthLimitIsReplacedWhole guards the depth limit in the
// nested JSON walk. Below the limit the sanitizer walks the document, and at the
// limit it replaces the rest whole, so the leaf value never comes back.
func TestNestingPastTheDepthLimitIsReplacedWhole(t *testing.T) {
	t.Parallel()

	deep := nestedAsStrings(t, 12)
	clean, _ := mockpack.Sanitize("application/json", []byte(deep))
	require.NotNil(t, clean)
	require.Contains(t, string(clean), "REDACTED")
	require.False(t, strings.Contains(string(clean), "leaf"),
		"the part below the depth limit was walked and not replaced whole")

	shallow := nestedAsStrings(t, 4)
	kept, _ := mockpack.Sanitize("application/json", []byte(shallow))
	require.NotNil(t, kept)
	require.Contains(t, string(kept), "leaf")
	require.NotContains(t, string(kept), "REDACTED")
}
