package urlshape

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// goldenPair is one row of the table the runner's tests read too.
type goldenPair struct {
	In  string `json:"in"`
	Out string `json:"out"`
	Why string `json:"why"`
}

func readGolden(t *testing.T) []goldenPair {
	t.Helper()
	body, err := os.ReadFile("testdata/reduce.golden.json")
	require.NoError(t, err)
	var pairs []goldenPair
	require.NoError(t, json.Unmarshal(body, &pairs))
	require.NotEmpty(t, pairs)
	return pairs
}

// The same table the runner's reduceURL is held to. A row that moves on one
// side and not the other fails one of the two suites.
func TestReduceMatchesTheSharedGolden(t *testing.T) {
	for _, pair := range readGolden(t) {
		require.Equal(t, pair.Out, Reduce(pair.In), "input %q (%s)", pair.In, pair.Why)
	}
}

// A value never survives reduction, whatever the input looks like.
func TestReduceNeverKeepsAValueOrAFragment(t *testing.T) {
	valueShape := regexp.MustCompile(`=[^&]`)
	for _, pair := range readGolden(t) {
		require.False(t, valueShape.MatchString(Reduce(pair.In)), "a value survived %q", pair.In)
	}
	require.Equal(t, "/search?q=&page=", Reduce("/search?q=chairs&page=2&q=shoes"))
	require.NotContains(t, Reduce("https://x.test/a?x=1#token=secret"), "secret")
	require.NotContains(t, Reduce("https://x.test/a?x=1#token=secret"), "#")
}

func TestReduceKeepsARelativePathRelative(t *testing.T) {
	require.Equal(t, "/v/:token", Reduce("/v/Zm9vYmFyYmF6cXV4MTIz"))
}

// scrubGolden reads the text table the runner's scrubReported is held to too.
type scrubPair struct {
	In  string `json:"in"`
	Out string `json:"out"`
	Why string `json:"why"`
}

// The same table the runner's scrubReported is held to. A row that moves on one
// side and not the other fails one of the two suites.
func TestScrubTextMatchesTheSharedGolden(t *testing.T) {
	body, err := os.ReadFile("testdata/scrub.golden.json")
	require.NoError(t, err)
	var pairs []scrubPair
	require.NoError(t, json.Unmarshal(body, &pairs))
	require.NotEmpty(t, pairs)
	for _, pair := range pairs {
		require.Equal(t, pair.Out, ScrubText(pair.In), "input %q (%s)", pair.In, pair.Why)
	}
}

// A value inside a sentence is removed, whatever the sentence around it says.
func TestScrubTextNeverKeepsAValueInsideASentence(t *testing.T) {
	got := ScrubText("Signed in: the last address was https://x.test/v/Zx9Qw3Lp7Rt2Mv8Nb5Kc4?token=Zx9Qw3Lp7Rt2Mv8Nb5Kc4#access_token=Zx9Qw3Lp7Rt2Mv8Nb5Kc4 ok")
	require.NotContains(t, got, "Zx9Qw3Lp7Rt2Mv8Nb5Kc4")
	require.True(t, strings.HasSuffix(got, " ok"), "the words after the address were lost: %q", got)
}

// Reduce replaces a whole segment or a whole parameter name that holds the
// secret marker, in its raw form, in its percent-encoded form, and after
// decoding, without regard to letter case.
func TestReduceHidesTheSecretMarker(t *testing.T) {
	require.Equal(t, "/v/:token/x?:token=", Reduce("/v/abc[redacted]def/x?a[redacted]=1"))
	require.Equal(t, "/v/:token", Reduce("/v/abc%5Bredacted%5Ddef"))
	require.Equal(t, "/v/:token", Reduce("/v/ABC[Redacted]DEF"))
	require.Equal(t, "/v/:token/x", Reduce("/v/(482913)/x"))
	require.Equal(t, "/v/:token", Reduce("/v/~482913~"))
}

// trimNonAlnum means wrapping punctuation is not part of a segment's shape: a
// wrapped minted value is still minted, and a wrapped route word is still a
// route word.
func TestLooksMintedIgnoresWrappingPunctuation(t *testing.T) {
	require.True(t, looksMinted("(482913)"))
	require.True(t, looksMinted("~482913~"))
	// The marker itself is caught by containsRedacted, not by the shape check:
	// once wrapped in brackets it trims to an eight letter word.
	require.False(t, looksMinted("[redacted]"))
	require.False(t, looksMinted("(page)"))
	require.False(t, looksMinted("~INV2026~"))
}

// A token whose last character is punctuation that is not stripped as a
// wrapper still counts at its full length: the original text is checked as well
// as the stripped text, so a 20 character token ending in '_', '-' or '=' is minted.
func TestLooksMintedChecksTheOriginalAsWellAsTheStrippedText(t *testing.T) {
	require.True(t, looksMinted("Zx9Qw3Lp7Rt2Mv8Nb5K_"))
	require.True(t, looksMinted("Zx9Qw3Lp7Rt2Mv8Nb5K-"))
	require.True(t, looksMinted("Zx9Qw3Lp7Rt2Mv8Nb5K="))
	require.Equal(t, "/v/:token", Reduce("/v/Zx9Qw3Lp7Rt2Mv8Nb5K_"))
	require.Equal(t, "/v/:token", Reduce("/v/Zx9Qw3Lp7Rt2Mv8Nb5K="))
	// Nineteen characters of letters and digits is still a route word.
	require.False(t, looksMinted("Zx9Qw3Lp7Rt2Mv8Nb5K"))
}

// A percent-encoded segment is checked decoded as well as raw, and each form is
// also checked with its wrapping punctuation stripped.
func TestLooksMintedDecodesThePercentEncodedSegment(t *testing.T) {
	require.True(t, looksMinted("%28482913%29"))
	require.True(t, looksMinted("%7B482913%7D"))
	require.True(t, looksMinted("%60482913%60"))
	require.Equal(t, "/v/:token/x", Reduce("/v/%28482913%29/x"))
	require.Equal(t, "/v/:token/x", Reduce("/v/%7B482913%7D/x"))
	require.Equal(t, "/v/:token/x", Reduce("/v/%60482913%60/x"))
	// A decoded word that is not minted stays a word.
	require.Equal(t, "/page/%28invoice%29", Reduce("/page/%28invoice%29"))
}

// The trailing set takes a backtick and a closing brace, and a brace is peeled
// only when no unmatched opening brace precedes it.
func TestScrubTextPeelsBacktickAndBrace(t *testing.T) {
	require.Equal(t, "fetch(`/verify/:token`)", ScrubText("fetch(`/verify/482913`)"))
	require.Equal(t, "Open /verify/:token} now", ScrubText("Open /verify/482913} now"))
	require.Equal(t, "Open /v/:token", ScrubText("Open /v/{482913}"))
	require.Equal(t, "fetch({/verify/:token})", ScrubText("fetch({/verify/482913})"))
}

func TestPublic_KeepsNoEscapedSegment(t *testing.T) {
	for in, want := range map[string]string{
		"/orders": "/orders", "/orders/:id?page=": "/orders/:id?page=",
		"/people/%D0%90%D0%BD%D0%BD%D0%B0/edit?tab=": "/people/:token/edit?tab=",
	} {
		require.Equal(t, want, Public(in))
	}
}

func TestPage_LeavesOutWhatNamesOneRecord(t *testing.T) {
	for in, want := range map[string]string{
		"/": "/", "/reports": "/reports", "/orders/12": "/orders/:id", "/orders/12/edit?tab=1": "/orders/:id/edit",
		"/customers/Jane-Doe-1984-02-11": "/customers/:id", "/people/a@b.test": "/people/:id", "/v/:token": "/v/:id",
		"/api/v2/oauth2": "/api/v2/oauth2", "/customers/M%C3%BCller": "/customers/:id",
	} {
		if got := Page(in); got != want {
			t.Errorf("Page(%q) = %q, want %q", in, got, want)
		}
	}
}
