package mockpack_test

import (
	"encoding/xml"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// The tests here count work, never wall clock time, so they hold on a slow or a
// loaded machine. Each sentinel is joined at run time, so no literal has the
// shape of a real credential.

// xmlSentinel is a credential value that only exists once the pieces are joined.
func xmlSentinel() string { return strings.Join([]string{"SENT", "INEL", "VAL"}, "") }

// sameNamedAttrDoc returns the start tag of one element with n attributes that
// share a local name, each under its own prefix and namespace declaration.
func sameNamedAttrDoc(n int) string {
	var b strings.Builder
	b.WriteString("<r")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, ` xmlns:a%d="u%d"`, i, i)
	}
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, ` a%d:id="1"`, i)
	}
	b.WriteString(">")
	return b.String()
}

// attrNames returns the distinct attribute names of the first element of a
// document, read back with encoding/xml.
func attrNames(t *testing.T, doc []byte) map[string]bool {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(string(doc)))
	for {
		tok, err := dec.Token()
		require.NoError(t, err)
		if start, ok := tok.(xml.StartElement); ok {
			names := map[string]bool{}
			for _, a := range start.Attr {
				names[a.Name.Local] = true
			}
			return names
		}
	}
}

// textRoute wraps one XML body as a route, so ScanPack reads it the way a pack
// is read in production.
func textRoute(text string) mockpack.Pack {
	return mockpack.Pack{Routes: []mockpack.Route{{
		Method:  "GET",
		Path:    "/models",
		Status:  200,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    text,
		Literal: true,
	}}}
}

func TestManySameNamedAttributesAreRefused(t *testing.T) {
	t.Parallel()
	sentinel := xmlSentinel()
	doc := []byte(sameNamedAttrDoc(50000) + "<password>" + sentinel + "</password></r>")

	out, _ := mockpack.Sanitize("application/xml", doc)
	require.NotContains(t, string(out), sentinel)

	// With the deadline already past, the run stops at its first step.
	past, steps, _ := mockpack.SanitizeWithDeadlineForTest("application/xml", doc, time.Now().Add(-time.Hour))
	require.Nil(t, past)
	require.LessOrEqual(t, steps, 200)

	// With a far deadline the element is refused for having too many attributes,
	// before any of them is renamed.
	far, steps, _ := mockpack.SanitizeWithDeadlineForTest("application/xml", doc, time.Now().Add(time.Hour))
	require.Nil(t, far)
	require.LessOrEqual(t, steps, 5000)
}

func TestManySameNamedAttributesWithinTheCapAreRenamedOnce(t *testing.T) {
	t.Parallel()
	const n = 900
	doc := []byte(sameNamedAttrDoc(n) + "</r>")

	out, _ := mockpack.Sanitize("application/xml", doc)
	require.NotNil(t, out)
	require.Len(t, attrNames(t, out), n, "each renamed attribute keeps a distinct name")

	_, steps, renames := mockpack.SanitizeWithDeadlineForTest("application/xml", doc, time.Now().Add(time.Hour))
	require.LessOrEqual(t, steps, 5000)
	// Each attribute is renamed by at most two steps of the loop.
	require.LessOrEqual(t, renames, 2*n, "renames for %d same-named attributes", n)
	t.Logf("same-named attributes: %d, renames: %d", n, renames)
}

// mixedSuffixDoc holds 400 attributes named id, id_2 ... id_400 and then 400
// attributes named id under distinct prefixes, so the prefixed ones must skip the
// suffixes that are already taken.
func mixedSuffixDoc() string {
	var b strings.Builder
	b.WriteString("<r")
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&b, ` xmlns:a%d="u%d"`, i, i)
	}
	b.WriteString(` id="1"`)
	for k := 2; k <= 400; k++ {
		fmt.Fprintf(&b, ` id_%d="1"`, k)
	}
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&b, ` a%d:id="1"`, i)
	}
	b.WriteString("></r>")
	return b.String()
}

func TestMixedSuffixRenamesStayLinear(t *testing.T) {
	t.Parallel()
	doc := []byte(mixedSuffixDoc())
	out, _ := mockpack.Sanitize("application/xml", doc)
	require.NotNil(t, out)
	require.Len(t, attrNames(t, out), 800, "every attribute keeps a distinct name")

	_, _, renames := mockpack.SanitizeWithDeadlineForTest("application/xml", doc, time.Now().Add(time.Hour))
	require.LessOrEqual(t, renames, 2*800, "renames for 800 attributes")
	t.Logf("mixed suffixes: 800 attributes, renames: %d", renames)
}

func TestSplitCharacterDataIsCoalesced(t *testing.T) {
	t.Parallel()
	sentinel := xmlSentinel()
	bodies := map[string]string{
		"comment":     "<r><note>pass<!-- -->word: hun" + "<![CDATA[" + sentinel + "]]></note></r>",
		"cdata-mixed": "<r><note>pass<![CDATA[word: hun]]>" + sentinel + "</note></r>",
		"pi":          "<r><note>pass<?pi x?>word: hun" + sentinel + "</note></r>",
		"all-three":   "<r><note>pass<!-- c -->word: hun<?pi?>" + sentinel + "</note></r>",
	}
	for name, body := range bodies {
		body := body
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, _ := mockpack.Sanitize("application/xml", []byte(body))
			require.NotContains(t, string(out), sentinel)
			require.Empty(t, mockpack.ScanPack(textRoute(string(out))), "cleaned output")
			require.NotEmpty(t, mockpack.ScanPack(textRoute(body)), "raw body")
		})
	}
}

func TestAdjacentCDATASectionsAreCoalesced(t *testing.T) {
	t.Parallel()
	sentinel := xmlSentinel()
	body := "<r><note><![CDATA[pass]]><![CDATA[word: " + sentinel + "]]></note></r>"

	out, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.NotContains(t, string(out), sentinel)
	require.Empty(t, mockpack.ScanPack(textRoute(string(out))), "cleaned output")
	require.NotEmpty(t, mockpack.ScanPack(textRoute(body)), "raw body")
}

func TestOrdinaryXMLKeepsItsText(t *testing.T) {
	t.Parallel()
	body := "<models><model>gpt-4o</model><model>gpt-4o-mini</model></models>"

	out, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.NotNil(t, out)
	require.Contains(t, string(out), "<model>gpt-4o</model>")
	require.Contains(t, string(out), "<model>gpt-4o-mini</model>")
	require.Empty(t, mockpack.ScanPack(textRoute(string(out))))
}

// distinctAttrDoc returns a well formed element with n attributes whose names are
// all different.
func distinctAttrDoc(n int) string {
	var b strings.Builder
	b.WriteString("<r")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, ` a%d="1"`, i)
	}
	b.WriteString("></r>")
	return b.String()
}

// lateClock reads as a time before the deadline on its first call and after it on
// every later call, so a run stops at its first check after that first step.
func lateClock(deadline time.Time) func() time.Time {
	calls := 0
	return func() time.Time {
		calls++
		if calls == 1 {
			return deadline.Add(-time.Minute)
		}
		return deadline.Add(time.Minute)
	}
}

func TestPastDeadlineStopsAtTheFirstStep(t *testing.T) {
	t.Parallel()
	doc := []byte(distinctAttrDoc(900))
	out, steps, _ := mockpack.SanitizeWithDeadlineForTest("application/xml", doc, time.Now().Add(-time.Hour))
	require.Nil(t, out)
	require.LessOrEqual(t, steps, 3)
}

func TestLaterClockStopsAMidRunDocument(t *testing.T) {
	t.Parallel()
	deadline := time.Now().Add(time.Hour)
	children := []byte("<r>" + strings.Repeat("<c/>", 2000) + "</r>")
	attrs := []byte(distinctAttrDoc(900))

	out, _ := mockpack.SanitizeWithClockForTest("application/xml", children, deadline, lateClock(deadline))
	require.Nil(t, out, "2000 child elements, stopped mid-run")
	out, _ = mockpack.SanitizeWithClockForTest("application/xml", attrs, deadline, lateClock(deadline))
	require.Nil(t, out, "900 attributes, stopped mid-run")

	// Controls: the same documents on the normal path, with a far deadline.
	out, _, _ = mockpack.SanitizeWithDeadlineForTest("application/xml", children, time.Now().Add(time.Hour))
	require.NotNil(t, out, "control: child elements")
	out, _, _ = mockpack.SanitizeWithDeadlineForTest("application/xml", attrs, time.Now().Add(time.Hour))
	require.NotNil(t, out, "control: attributes")
}

func TestOverAttributeCapIsFlaggedByScan(t *testing.T) {
	t.Parallel()
	over := mockpack.Pack{Routes: []mockpack.Route{{
		Path: "/x", Status: 200, Literal: true,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    distinctAttrDoc(1100),
	}}}
	require.NotEmpty(t, mockpack.ScanPack(over), "1,100 attributes on one element")
	under := mockpack.Pack{Routes: []mockpack.Route{{
		Path: "/x", Status: 200, Literal: true,
		Headers: map[string]string{"Content-Type": "application/xml"},
		Text:    distinctAttrDoc(900),
	}}}
	require.Empty(t, mockpack.ScanPack(under), "900 attributes on one element")
}

func TestSplitCharacterDataIsCoalescedInPlace(t *testing.T) {
	t.Parallel()
	sent := xmlSentinel()
	want := "<r><note>password: REDACTED</note></r>"
	for name, body := range map[string]string{
		"comment": "<r><note>pass<!-- -->word: " + sent + "</note></r>",
		"cdata":   "<r><note>pass<![CDATA[word]]>: " + sent + "</note></r>",
		"pi":      "<r><note>pass<?x y?>word: " + sent + "</note></r>",
	} {
		out, _ := mockpack.Sanitize("application/xml", []byte(body))
		require.NotNil(t, out, name)
		require.Equal(t, want, string(out), name)
	}
}

func TestPastDeadlineAtTopOfNestedReplacesTheTail(t *testing.T) {
	t.Parallel()
	parts := make([]string, 0, 3000)
	for i := 0; i < 3000; i++ {
		parts = append(parts, fmt.Sprintf(`"s%d"`, i))
	}
	body := []byte("[" + strings.Join(parts, ",") + "]")
	deadline := time.Now().Add(time.Hour)

	// The clock is before the deadline on its first read and after it on every
	// later read, so the strings after the first check are replaced.
	out, _ := mockpack.SanitizeWithClockForTest("application/json", body, deadline, lateClock(deadline))
	require.NotNil(t, out, "the array is still a document")
	require.Greater(t, strings.Count(string(out), "REDACTED"), 2000, "the tail after the stop")

	// Control: with a far deadline every string is kept.
	out, _, _ = mockpack.SanitizeWithDeadlineForTest("application/json", body, time.Now().Add(time.Hour))
	require.JSONEq(t, string(body), string(out))
}

func TestEncodedNameAcrossElementsIsFlaggedByScan(t *testing.T) {
	t.Parallel()
	sent := xmlSentinel()
	for _, doc := range []string{
		"<r><a>password%3A</a><b>" + sent + "</b></r>",
		"<r><a>pass%77ord:</a><b>" + sent + "</b></r>",
		// Neither element holds a hidden name on its own. Only the joined run reads
		// as password, so only the split check flags this shape.
		"<r><a>pass%77</a><b>ord: " + sent + "</b></r>",
	} {
		pack := mockpack.Pack{Routes: []mockpack.Route{{
			Path: "/x", Status: 200, Literal: true,
			Headers: map[string]string{"Content-Type": "application/xml"},
			Text:    doc,
		}}}
		require.NotEmpty(t, mockpack.ScanPack(pack), "raw %q", doc)
	}
}
