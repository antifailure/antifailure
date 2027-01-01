package golden

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Version is one published golden, as retention sees it.
type Version struct {
	ID          string
	CreatedAt   time.Time
	Verified    bool
	SealUnknown bool
	// Old says that an earlier version of af made it, so nothing can branch from it.
	Old bool
}

// ForRetention keeps uncertainty separate from permission to branch.
func ForRetention(g provider.GoldenVersion) Version {
	return Version{ID: g.ID, CreatedAt: g.CreatedAt, Verified: g.Verified, SealUnknown: g.SealUnknown, Old: g.FromOlderAF}
}

// Decision is what should happen to one version, and why.
//
// A reason on every version rather than only on the ones being removed,
// because "why is this still here" is asked as often as "why did that go", and
// a garbage collector that answers only one of them is one somebody turns off.
type Decision struct {
	Version Version
	Remove  bool
	Reason  string
}

// Sweep decides which versions to remove, newest first.
//
// It never proposes removing the newest verified version, whatever the count
// says. A retention setting is about disk, and a project with no branchable
// golden left cannot bring an environment up at all, which is a worse outcome
// than the disk it saved. A count below one is read as one for the same reason.
//
// It never decides anything about whether a version is referenced. That is the
// provider's refusal, because the provider is the only thing that knows
// whether a branch is still running; a second count kept here could disagree
// with it, and the disagreement would be resolved in favour of deleting the
// copy an environment is using.
func Sweep(versions []Version, keep int) []Decision {
	if keep < 1 {
		keep = 1
	}
	// In a shared pool an earlier af may still make copies, so the newest one is not
	// always one that can be used.
	current, old := make([]Version, 0, len(versions)), []Version(nil)
	for _, v := range versions {
		if v.Old {
			old = append(old, v)
		} else {
			current = append(current, v)
		}
	}
	_, usable := Newest(current)
	if !usable && len(current) > 0 && len(old) > 0 {
		// Each kind by itself. An old copy says nothing about a current one that could
		// not be checked.
		return append(Sweep(current, keep), Sweep(old, keep)...)
	}
	if usable && len(old) > 0 {
		out := Sweep(current, keep)
		for _, d := range SweepAll(old) {
			d.Reason = "an earlier version of af made it, and there is a newer kind of copy to use"
			out = append(out, d)
		}
		return out
	}
	sorted := append([]Version(nil), versions...)
	// Newest first, with the identifier as the tiebreak so that two versions
	// created in the same second are ordered the same way on every run.
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].CreatedAt.After(sorted[j].CreatedAt)
		}
		return sorted[i].ID > sorted[j].ID
	})

	haveVerified := false
	out := make([]Decision, 0, len(sorted))
	kept := 0
	for _, v := range sorted {
		switch {
		case v.SealUnknown && !haveVerified:
			out = append(out, Decision{Version: v, Reason: "its seal could not be verified and no newer verified copy exists"})
		case v.Verified && !haveVerified:
			haveVerified = true
			kept++
			out = append(out, Decision{Version: v, Reason: "it is the newest safe database copy, and removing it would leave nothing to make app copies from"})
		case !v.Verified:
			// Keep the verified budget independent of unusable versions.
			out = append(out, Decision{
				Version: v, Remove: true,
				Reason: "it is not verified, so nothing can branch from it",
			})
		case kept < keep:
			kept++
			out = append(out, Decision{
				Version: v,
				Reason:  fmt.Sprintf("it is within the %d this project retains", keep),
			})
		default:
			out = append(out, Decision{
				Version: v, Remove: true,
				Reason: fmt.Sprintf("this project retains %d and there are newer ones", keep),
			})
		}
	}
	return out
}

// SweepProject decides about one project's copies in a listing that can hold those of
// others, which it counts and leaves alone. The database and each datastore, whose
// versions are named store.version, are swept apart.
func SweepProject(goldens []provider.GoldenVersion, mine string, keep int, all bool) (decisions []Decision, others int) {
	var stores []string
	byStore := map[string][]Version{}
	for _, g := range goldens {
		if !g.FromOlderAF && (g.Provenance == "" || g.Provenance != mine) {
			others++
			continue
		}
		store, _, ok := strings.Cut(g.ID, ".gv_")
		if !ok {
			store = ""
		}
		if byStore[store] == nil {
			stores = append(stores, store)
		}
		byStore[store] = append(byStore[store], ForRetention(g))
	}
	for _, store := range stores {
		if all {
			decisions = append(decisions, SweepAll(byStore[store])...)
		} else {
			decisions = append(decisions, Sweep(byStore[store], keep)...)
		}
	}
	return decisions, others
}

// Stale reports whether the newest golden is old enough that branching it is
// testing data production has moved on from.
//
// A zero creation time is stale: there is no golden, which is the most stale a
// project can be. A maximum age of zero is not a maximum age at all and never
// makes anything stale, so a project that has not configured one is never
// interrupted by a refresh it did not ask for.
func Stale(newest time.Time, maxAge time.Duration, now time.Time) bool {
	if maxAge <= 0 {
		return false
	}
	if newest.IsZero() {
		return true
	}
	return now.Sub(newest) > maxAge
}

// Newest returns the most recent verified version, and false when there is
// none. An unverified version is not a candidate: it was never publishable, so
// it is neither what an environment branches nor what makes a project fresh.
func Newest(versions []Version) (Version, bool) {
	var best Version
	found := false
	for _, v := range versions {
		if !v.Verified {
			continue
		}
		if !found || v.CreatedAt.After(best.CreatedAt) {
			best, found = v, true
		}
	}
	return best, found
}

// SweepAll decides that every version should be removed, newest first.
//
// This is used when a project wants to remove all its goldens, including the
// newest verified one. The newest verified version gets a specific reason
// explaining that it is being removed because all goldens were asked for;
// other versions get the generic "all goldens of this project were asked for"
// reason. The ordering and tiebreak are the same as Sweep (newest first, ID
// descending for equal timestamps).
func SweepAll(versions []Version) []Decision {
	sorted := append([]Version(nil), versions...)
	// Newest first, with the identifier as the tiebreak so that two versions
	// created in the same second are ordered the same way on every run.
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].CreatedAt.After(sorted[j].CreatedAt)
		}
		return sorted[i].ID > sorted[j].ID
	})

	// Find the newest verified version (first verified in the sorted list).
	newestVerifiedIdx := -1
	for i, v := range sorted {
		if v.Verified {
			newestVerifiedIdx = i
			break
		}
	}

	out := make([]Decision, 0, len(sorted))
	for i, v := range sorted {
		reason := "all goldens of this project were asked for"
		if i == newestVerifiedIdx {
			reason = "all goldens of this project were asked for, the newest verified one included"
		}
		out = append(out, Decision{
			Version: v,
			Remove:  true,
			Reason:  reason,
		})
	}
	return out
}

// LeftByStoppedRuns splits off the goldens that af ci had the version before a change
// fill, which is what oldSeed names, and removes them whatever the project retains. One
// of the last day can belong to a run that goes on, so it stays unless everything goes.
func LeftByStoppedRuns(
	goldens []provider.GoldenVersion, oldSeed string, now time.Time, all bool,
) (rest []provider.GoldenVersion, left []Decision) {
	for _, g := range goldens {
		if oldSeed == "" || g.Provenance != oldSeed {
			rest = append(rest, g)
			continue
		}
		d := Decision{Version: ForRetention(g), Reason: "a run of af ci may still use it"}
		if all || now.Sub(g.CreatedAt) > 24*time.Hour {
			d.Remove, d.Reason = true, "a run of af ci that was stopped left it"
		}
		left = append(left, d)
	}
	return rest, left
}
