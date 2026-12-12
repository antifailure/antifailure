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
