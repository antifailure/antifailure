package mockpack_test

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// TestFragment_OutsideCredentialIsNeverKept verifies that a fragment with
// outside text holding a credential is replaced whole (the credential is never
// kept). The two cases here are the ones from the old test; after the fix the
// whole fragment is replaced, so we only assert that the output is non-nil, the
// sentinel is gone, and REDACTED appears.
func TestFragment_OutsideCredentialIsNeverKept(t *testing.T) {
	t.Parallel()

	// Case 1: <b>x</b> then password: SENTINEL
	s1 := sentinel("FI")
	body1 := `<b>x</b> then password: ` + s1
	clean1, _ := mockpack.Sanitize("text/plain", []byte(body1))
	require.NotNil(t, clean1, "sanitize returned nil for case 1")
	out1 := string(clean1)
	require.NotContains(t, out1, s1, "sentinel was not removed in case 1")
	require.Contains(t, out1, "REDACTED", "REDACTED placeholder missing in case 1")

	// Case 2: <b>hi</b> to user and password: SENTINEL, a leading tag again, with text on both sides of a second tag
	s2 := sentinel("FK")
	body2 := `<b>hi</b> to <i>user</i> and password: ` + s2
	clean2, _ := mockpack.Sanitize("text/plain", []byte(body2))
	require.NotNil(t, clean2, "sanitize returned nil for case 2")
	out2 := string(clean2)
	require.NotContains(t, out2, s2, "sentinel was not removed in case 2")
	require.Contains(t, out2, "REDACTED", "REDACTED placeholder missing in case 2")
}

// TestFragment_CleanOutsideTextIsKept verifies that a fragment with clean
// outside text (no credential) is preserved unchanged. The three inputs here
// have no secrets or personal data in the outside text, so they should come
// back verbatim when sanitized as text/plain.
func TestFragment_CleanOutsideTextIsKept(t *testing.T) {
	t.Parallel()

	inputs := []string{
		`<b>x</b> then more words`,
		`Say <b>hi</b> there`,
		`<b>one</b> <i>two</i>`,
	}

	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			clean, _ := mockpack.Sanitize("text/plain", []byte(input))
			require.NotNil(t, clean, "sanitize returned nil for input: %q", input)
			out := string(clean)
			require.Equal(t, input, out, "clean outside text was not preserved: input=%q output=%q", input, out)
		})
	}
}

// TestFragment_DeepEscapedNestingIsReplacedWhole verifies that XML escaped inside
// XML many layers deep is replaced whole while shallow nesting is kept. Each
// layer adds an entity layer, so the encoding check (three layers) ends such a
// value first. The depth guards are exercised by the JSON and fragment layers of
// the table (S9).
func TestFragment_DeepEscapedNestingIsReplacedWhole(t *testing.T) {
	t.Parallel()

	// Build 12 layers of escaped XML (deeper than the three entity layers the encoding check peels)
	inner := `<r>DEEPMARK</r>`
	var buf bytes.Buffer
	for i := 0; i < 12; i++ {
		buf.Reset()
		buf.WriteString(`<r>`)
		xml.EscapeText(&buf, []byte(inner))
		buf.WriteString(`</r>`)
		inner = buf.String()
	}
	body12 := inner

	clean12, _ := mockpack.Sanitize("text/plain", []byte(body12))
	require.NotNil(t, clean12, "sanitize returned nil for 12 layers")
	out12 := string(clean12)
	require.NotContains(t, out12, "DEEPMARK", "DEEPMARK was not removed at 12 layers")

	// Build 3 layers of escaped XML (within maxNestDepth)
	inner = `<r>DEEPMARK</r>`
	buf.Reset()
	for i := 0; i < 3; i++ {
		buf.Reset()
		buf.WriteString(`<r>`)
		xml.EscapeText(&buf, []byte(inner))
		buf.WriteString(`</r>`)
		inner = buf.String()
	}
	body3 := inner

	clean3, _ := mockpack.Sanitize("text/plain", []byte(body3))
	require.NotNil(t, clean3, "sanitize returned nil for 3 layers")
	out3 := string(clean3)
	// Shallow nesting should preserve DEEPMARK. If the sanitizer changes it,
	// report the actual output rather than altering the assertion.
	require.Contains(t, out3, "DEEPMARK", "DEEPMARK was unexpectedly removed at depth 3; output: %s", out3)
}

// TestFragment_WordNeverAppearsInOutputThatLackedIt verifies that the word
// "fragment" never appears in sanitized output unless the input already
// contained the literal substring "<fragment>" (exactly) or the word "fragment".
func TestFragment_WordNeverAppearsInOutputThatLackedIt(t *testing.T) {
	t.Parallel()

	inputs := []string{
		`Use <b>bold</b> text`,
		`<p>Hello</p> and <i>more</i> after`,
		`a</fragment><fragment>b`,
		`<b>x</b></fragment>y`,
		`</i>z`,
		`<b>x</b> then </fragment><fragment> more`,
	}

	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			clean, _ := mockpack.Sanitize("text/plain", []byte(input))
			require.NotNil(t, clean, "sanitize returned nil for input: %q", input)
			out := string(clean)

			hasLiteralFragment := strings.Contains(input, "<fragment>")

			if !hasLiteralFragment {
				require.NotContains(t, out, "fragment", "output contains 'fragment' but input lacked '<fragment>' and 'fragment': input=%q output=%q", input, out)
			}
			// For inputs containing a literal <fragment>...</fragment> pair that is well formed,
			// nothing is asserted beyond non-nil (handled by the require.NotNil above).
		})
	}
}

// TestFragment_EmailInOneElementIsCleanedInPlace verifies that an email address
// inside a single element is cleaned in place, and surrounding elements are preserved.
func TestFragment_EmailInOneElementIsCleanedInPlace(t *testing.T) {
	t.Parallel()

	// Build the email at runtime to avoid a literal credential in the source.
	email := "mail " + "a" + "@" + "b.example.test"

	// Case 1: application/xml - wrapped in a root element
	xmlBody := `<r><p>` + email + `</p><p>x</p></r>`
	cleanXML, _ := mockpack.Sanitize("application/xml", []byte(xmlBody))
	require.NotNil(t, cleanXML, "sanitize returned nil for application/xml")
	outXML := string(cleanXML)
	require.NotContains(t, outXML, "a@b.example.test", "real email address was not removed in XML")
	require.Contains(t, outXML, "user@example.test", "placeholder email missing in XML")
	require.Contains(t, outXML, "<p>x</p>", "clean element <p>x</p> was not preserved in XML")

	// Case 2: text/plain - fragment without a root
	textBody := `<p>` + email + `</p><p>x</p>`
	cleanText, _ := mockpack.Sanitize("text/plain", []byte(textBody))
	require.NotNil(t, cleanText, "sanitize returned nil for text/plain")
	outText := string(cleanText)
	require.NotContains(t, outText, "a@b.example.test", "real email address was not removed in text/plain")
	require.Contains(t, outText, "user@example.test", "placeholder email missing in text/plain")
	require.Contains(t, outText, "<p>x</p>", "clean element <p>x</p> was not preserved in text/plain")
}

// TestCrossBoundaryWorkBudgetFailsClosed verifies that the cross-boundary
// work budget bounds the work and fails closed when exhausted.
func TestCrossBoundaryWorkBudgetFailsClosed(t *testing.T) {
	// Case 1: one finding that spans many gaps.
	// Build: <r><e>sk_</e> + 300 x <e>aaaaaaaaaa</e> + </r>
	// Joined text: sk_aaaaaaaaaa... (token shape spanning 300 gaps, no own span).
	// With default budget, the document must be replaced whole (Sanitize returns nil).
	var b strings.Builder
	b.WriteString("<r><e>sk_</e>")
	for i := 0; i < 300; i++ {
		b.WriteString("<e>aaaaaaaaaa</e>")
	}
	b.WriteString("</r>")
	body := b.String()
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.Nil(t, clean, "document with one finding spanning many gaps must be dropped (out == nil)")

	// Case 2: a clean document with 300 <e>word</e> elements plus 300 emails
	// each inside one run, so nothing spans a gap.
	// With default budget: must come back non-nil and without any real address.
	// With budget set to 1: must come back nil (budget exhausted = leak).
	// Local part uses LETTERS ONLY so digits don't join with "word" into a 32+ mixed token.
	b.Reset()
	for i := 0; i < 300; i++ {
		b.WriteString("<e>word</e>")
	}
	for i := 0; i < 300; i++ {
		b.WriteString("<e>")
		fmt.Fprintf(&b, "%c%c@b.example.test", 'a'+i%26, 'a'+(i/26)%26)
		b.WriteString("</e>")
	}
	body2 := "<r>" + b.String() + "</r>"

	// Default budget: should pass (non-nil, no real addresses).
	clean2, _ := mockpack.Sanitize("application/xml", []byte(body2))
	require.NotNil(t, clean2, "clean document must not be dropped with default budget")
	out2 := string(clean2)
	for i := 0; i < 300; i++ {
		local := fmt.Sprintf("%c%c@b.example.test", 'a'+i%26, 'a'+(i/26)%26)
		require.NotContains(t, out2, local, "real email must be removed")
		require.Contains(t, out2, "user@example.test", "placeholder email must be present")
	}

	// Budget = 1: should fail closed (nil).
	restore := mockpack.SetCrossGapWorkBudgetForTest(1)
	defer restore()
	clean3, _ := mockpack.Sanitize("application/xml", []byte(body2))
	require.Nil(t, clean3, "document must be dropped when budget exhausted (budget=1)")
}

// TestFragment_NameThenEmailSiblingsStayInPlace verifies that when a name
// element and an email element are siblings, the email is cleaned in place
// and the name element is preserved.
func TestFragment_NameThenEmailSiblingsStayInPlace(t *testing.T) {
	t.Parallel()

	// Build the email at runtime to avoid a literal credential in the source.
	email := "a" + "@" + "b.example.test"
	xmlBody := `<r><a>Bob</a><b>` + email + `</b></r>`

	clean, _ := mockpack.Sanitize("application/xml", []byte(xmlBody))
	require.NotNil(t, clean, "sanitize returned nil")
	out := string(clean)
	require.NotContains(t, out, "a@b.example.test", "real email address was not removed")
	require.Contains(t, out, "user@example.test", "placeholder email missing")
	require.Contains(t, out, "<a>Bob</a>", "name element <a>Bob</a> was not preserved")
}

// TestEscapedCredentialElementInOneRunStaysInPlace verifies that an escaped
// credential element held whole by one element is cleaned in place and its
// sibling is kept.
func TestEscapedCredentialElementInOneRunStaysInPlace(t *testing.T) {
	t.Parallel()

	v := sentinel("AX9")
	body := `<r><a>&lt;password&gt;` + v + `&lt;/password&gt;</a><b>keepme</b></r>`
	clean, _ := mockpack.Sanitize("application/xml", []byte(body))
	require.NotNil(t, clean, "sanitize returned nil")
	out := string(clean)
	require.NotContains(t, out, v, "sentinel was not removed")
	require.Contains(t, out, "<b>keepme</b>", "sibling element <b>keepme</b> was not preserved")
}
