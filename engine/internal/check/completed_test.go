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

func TestCompletedContentionTurns(t *testing.T) {
	digest := strings.Repeat("0", 64)
	path := CompletedPath{Actions: []string{"actor-1", "actor-65535", "inspect-views"},
		Observations: []string{digest, digest, digest, digest}, Verdict: VerdictFail}
	if !path.Valid() {
		t.Fatal("generated contention turns must be replayable")
	}
	for _, invalid := range []string{"actor-0", "actor-01", "actor-65536", "1", "actor-first"} {
		path.Actions[0] = invalid
		if path.Valid() {
			t.Errorf("accepted invalid turn %q", invalid)
		}
	}
}
