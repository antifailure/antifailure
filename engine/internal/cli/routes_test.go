package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
)

// A base rule that calls code a document leaves no fact of code in the profile.
// The review reads the file all the same, so it has to be started.
func TestRoutesFollowTheListOfReaders(t *testing.T) {
	require.True(t, profileTouchesCode(profileOf(change.CodeReview)))
	require.False(t, profileTouchesDependency(profileOf(change.CodeReview)))
	require.True(t, profileTouchesDependency(profileOf(change.DependencyCheck)))
	require.False(t, profileTouchesCode(profileOf(change.DependencyCheck)))
}

func profileOf(r change.Reader) *change.Profile {
	return change.Analyze(change.Options{Files: []change.File{{Path: "x.md", Kind: change.KindFile, For: []change.Reader{r}}}})
}
