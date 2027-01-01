package check

import (
	"strings"
	"testing"
)

func TestCompletedPathCountsRootAgainstReplayLimit(t *testing.T) {
	digest := strings.Repeat("a", 64)
	path := CompletedPath{Verdict: VerdictPass, Observations: []string{digest}}
	for range maxPrefixes - 1 {
		path.Actions = append(path.Actions, "option-1")
		path.Observations = append(path.Observations, digest)
	}
	if !path.Valid() {
		t.Fatal("one full replay batch should fit")
	}
	path.Actions = append(path.Actions, "option-1")
	path.Observations = append(path.Observations, digest)
	if path.Valid() {
		t.Fatal("replay would need another batch")
	}
}
