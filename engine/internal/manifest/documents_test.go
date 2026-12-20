package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// A file is one manifest.
//
// The decoder reads the first YAML document and stops. Everything after the
// "---" that ends it was accepted without being read, so a section written
// there changed nothing, a typo in it was reported by nobody, and the
// environment was not the one the file described. It is the silently ignored
// key, a whole document of them.

func TestParse_RefusesASecondDocumentRatherThanIgnoringIt(t *testing.T) {
	t.Parallel()
	_, err := parse(t, minimal+`---
egress:
  default: allow
`)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFMAN002))
	ps := problems(t, err)
	require.Len(t, ps, 1)
	require.Contains(t, ps[0].Message, "second YAML document")
	require.Contains(t, ps[0].Hint, "one document")
	// Where the ignored section starts, which is where to look.
	require.Equal(t, 8, ps[0].Line, messages(ps))
	require.Equal(t, 1, ps[0].Column, messages(ps))
}

// The second document was not validated at all, so a key that would be
// refused anywhere in the first went through in the second.
func TestParse_RefusesAnUnknownKeyHiddenInASecondDocument(t *testing.T) {
	t.Parallel()
	_, err := parse(t, minimal+"---\nsecurty:\n  scan: true\n")
	require.Error(t, err)
	require.Contains(t, err.Error(), "second YAML document")
}

// Whatever a later document holds, nothing would read it, so the refusal does
// not depend on its shape or on where it sits: a mapping on the separator's
// own line, a bare value, an empty collection, and a document that comes
// after an empty one are all content somebody wrote and nothing used.
func TestParse_RefusesWhateverALaterDocumentHolds(t *testing.T) {
	t.Parallel()
	for _, tail := range []string{
		"--- {egress: {default: allow}}\n",
		"---\nfalse\n",
		"---\n\"\"\n",
		"---\n{}\n",
		"---\n[]\n",
		"---\n---\negress:\n  default: allow\n",
		"---\n# nothing here\n---\negress:\n  default: allow\n",
		"...\n---\negress:\n  default: allow\n",
	} {
		_, err := parse(t, minimal+tail)
		require.Error(t, err, "%q", tail)
		require.Contains(t, err.Error(), "second YAML document", "%q", tail)
	}
}

// And it was not parsed either: text after the separator that is not YAML at
// all loaded as a valid manifest. It is refused as the syntax error it is, in
// the parser's words, because there is no document there to point at.
func TestParse_RefusesASecondDocumentThatDoesNotParse(t *testing.T) {
	t.Parallel()
	_, err := parse(t, minimal+"---\n  - [unclosed\n")
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFMAN002))
	require.Contains(t, err.Error(), "line ")
	require.NotContains(t, err.Error(), "second YAML document")
}

// A separator with nothing after it holds no keys, so nothing is ignored, and
// a file ending in one has always loaded as written. So has a file that
// begins with one, which is the first document's own start marker.
func TestParse_AcceptsSeparatorsThatHoldNothing(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		minimal + "---\n",
		minimal + "---",
		minimal + "...\n",
		minimal + "---\n# nothing but a comment\n",
		minimal + "---\n---\n",
		minimal + "---\n~\n",
		"---" + minimal,
		"---" + minimal + "---\n",
	} {
		m, err := parse(t, body)
		require.NoError(t, err, "%q", body)
		require.Equal(t, "shop", m.Name)
	}
}
