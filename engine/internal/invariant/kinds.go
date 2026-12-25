package invariant

import "github.com/antifailure/antifailure/engine/pkg/schema"

// Rules returns the invariants that must hold, which are all of them except
// the must_happen ones. A must_happen statement selects what should exist, so
// asked as a rule it would report the very thing that was wanted.
func Rules(invs []schema.Invariant) []schema.Invariant { return pick(invs, false) }

// MustHappen returns the invariants that say what a run must have done.
func MustHappen(invs []schema.Invariant) []schema.Invariant { return pick(invs, true) }

func pick(invs []schema.Invariant, must bool) []schema.Invariant {
	var out []schema.Invariant
	for _, inv := range invs {
		if inv.MustHappen == must {
			out = append(out, inv)
		}
	}
	return out
}
