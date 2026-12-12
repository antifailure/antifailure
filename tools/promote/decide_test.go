package main

import "testing"

// Decide is the whole judgement, so it gets the whole table. The row with no
// current latest is the one that must promote whatever the relation says,
// because there is no comparison to make.
func TestDecide(t *testing.T) {
	current := &Latest{ReleaseID: 50, Tag: "build-20261211-100000-1111111", SHA: "1111111111111111111111111111111111111111"}
	cases := []struct {
		name     string
		current  *Latest
		relation string
		want     Decision
	}{
		{"no latest, relation ignored", nil, "", DecisionPromote},
		{"no latest, relation not even asked", nil, "diverged", DecisionPromote},
		{"build ahead of latest", current, "ahead", DecisionPromote},
		{"build is the latest commit", current, "identical", DecisionAlreadyLive},
		{"build is behind a newer latest", current, "behind", DecisionSkipNewerLive},
		{"build and latest diverged", current, "diverged", DecisionRefuseDiverged},
		{"a status nobody has defined yet", current, "stale", DecisionRefuseUnknown},
		{"empty status is not a pass", current, "", DecisionRefuseUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Decide(c.current, c.relation); got != c.want {
				t.Fatalf("Decide(%+v, %q) = %s, want %s", c.current, c.relation, got, c.want)
			}
		})
	}
}

// Only a diverged or unrecognised answer is a failure. A skip is the normal
// result of two builds finishing out of order, and must not fail the workflow.
func TestExitCodes(t *testing.T) {
	cases := map[Decision]int{
		DecisionPromote:        0,
		DecisionAlreadyLive:    0,
		DecisionSkipNewerLive:  0,
		DecisionRefuseDiverged: 1,
		DecisionRefuseUnknown:  1,
	}
	for d, want := range cases {
		if got := exitCode(d); got != want {
			t.Fatalf("exitCode(%s) = %d, want %d", d, got, want)
		}
	}
}

func TestSameLatest(t *testing.T) {
	a := &Latest{ReleaseID: 1, Tag: "build-x", SHA: "s"}
	b := &Latest{ReleaseID: 1, Tag: "build-x", SHA: "s"}
	c := &Latest{ReleaseID: 2, Tag: "build-x", SHA: "s"}
	if !sameLatest(a, b) {
		t.Fatal("equal latests reported as different")
	}
	if sameLatest(a, c) {
		t.Fatal("a different release reported as the same latest")
	}
	if !sameLatest(nil, nil) {
		t.Fatal("two missing latests reported as different")
	}
	if sameLatest(nil, a) || sameLatest(a, nil) {
		t.Fatal("a missing latest reported as the same as a present one")
	}
}
