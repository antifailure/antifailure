package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// now is the fixed clock for every prune test, so a draft's age is a fact of
// the fixture and not of when the test happens to run.
var now = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

// buildRelease makes the i-th build of a series that starts at 2026-12-01 and
// moves forward one minute per build. Its id therefore sorts in the same order
// as its index, and its release id is 1000 plus the index.
func buildRelease(i int) Release {
	stamp := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Minute)
	id := stamp.Format("20060102-150405") + fmt.Sprintf("-%07x", i+1)
	return Release{
		ID:        int64(1000 + i),
		Tag:       "build-" + id,
		CreatedAt: now.Add(-30 * 24 * time.Hour),
	}
}

func buildSeries(n int) []Release {
	out := make([]Release, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, buildRelease(i))
	}
	return out
}

func tagsOf(rs []Release) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.Tag)
	}
	return out
}

// tagsAt names the builds at the given indices, in the order SelectPrune
// returns them, which is oldest first.
func tagsAt(indices ...int) []string {
	out := []string{}
	for _, i := range indices {
		out = append(out, buildRelease(i).Tag)
	}
	return out
}

func sameTags(t *testing.T, got []Release, want []string) {
	t.Helper()
	gotTags := tagsOf(got)
	if strings.Join(gotTags, "\n") != strings.Join(want, "\n") {
		t.Fatalf("deleted\n  got  %q\n  want %q", gotTags, want)
	}
}

// Each row is one retention rule, written as the list of builds it removes.
func TestSelectPrune(t *testing.T) {
	latestOf := func(rs []Release) string { return rs[len(rs)-1].Tag }
	series60 := buildSeries(60)

	t.Run("sixty builds keep fifty removes the ten oldest", func(t *testing.T) {
		got := SelectPrune(series60, latestOf(series60), nil, 50, 0, now)
		sameTags(t, got, tagsAt(0, 1, 2, 3, 4, 5, 6, 7, 8, 9))
	})

	t.Run("the latest is kept even when it is older than the cutoff", func(t *testing.T) {
		got := SelectPrune(series60, series60[0].Tag, nil, 50, 0, now)
		sameTags(t, got, tagsAt(1, 2, 3, 4, 5, 6, 7, 8, 9))
	})

	t.Run("a pinned build is kept, and only that one", func(t *testing.T) {
		pinned := map[string]bool{idOf(series60[3].Tag): true}
		got := SelectPrune(series60, latestOf(series60), pinned, 50, 0, now)
		sameTags(t, got, tagsAt(0, 1, 2, 4, 5, 6, 7, 8, 9))
	})

	t.Run("a pinned build does not use up one of the fifty", func(t *testing.T) {
		pinned := map[string]bool{idOf(series60[59].Tag): true}
		got := SelectPrune(series60, latestOf(series60), pinned, 50, 0, now)
		sameTags(t, got, tagsAt(0, 1, 2, 3, 4, 5, 6, 7, 8, 9))
	})

	t.Run("fewer builds than keep removes nothing", func(t *testing.T) {
		got := SelectPrune(buildSeries(30), latestOf(series60[:30]), nil, 50, 0, now)
		sameTags(t, got, nil)
	})

	t.Run("exactly keep builds removes nothing", func(t *testing.T) {
		s := buildSeries(50)
		got := SelectPrune(s, s[49].Tag, nil, 50, 0, now)
		sameTags(t, got, nil)
	})

	t.Run("legacy and malformed tags are never touched", func(t *testing.T) {
		extra := []Release{
			{ID: 1, Tag: "v1.10.0", CreatedAt: now.Add(-400 * 24 * time.Hour)},
			{ID: 2, Tag: "v1.0.0", CreatedAt: now.Add(-900 * 24 * time.Hour)},
			{ID: 3, Tag: "build-garbage", CreatedAt: now.Add(-400 * 24 * time.Hour)},
			{ID: 4, Tag: "build-20261201-0000-abcdef0", CreatedAt: now.Add(-400 * 24 * time.Hour)},
			{ID: 5, Tag: "build-20261201-000000-ABCDEF0", CreatedAt: now.Add(-400 * 24 * time.Hour)},
			{ID: 6, Tag: "build-20261201-000000-1a2b3c", CreatedAt: now.Add(-400 * 24 * time.Hour)},
		}
		all := append(append([]Release{}, extra...), series60...)
		got := SelectPrune(all, latestOf(series60), nil, 50, 0, now)
		sameTags(t, got, tagsAt(0, 1, 2, 3, 4, 5, 6, 7, 8, 9))
	})

	t.Run("a stale draft is removed", func(t *testing.T) {
		draft := Release{ID: 9000, Tag: "build-20261212-090000-abcdef1", Draft: true, CreatedAt: now.Add(-7 * time.Hour)}
		all := append(buildSeries(50), draft)
		got := SelectPrune(all, all[49].Tag, nil, 50, 0, now)
		sameTags(t, got, []string{draft.Tag})
	})

	t.Run("a fresh draft is kept", func(t *testing.T) {
		draft := Release{ID: 9000, Tag: "build-20261212-090000-abcdef1", Draft: true, CreatedAt: now.Add(-1 * time.Hour)}
		all := append(buildSeries(50), draft)
		got := SelectPrune(all, all[49].Tag, nil, 50, 0, now)
		sameTags(t, got, nil)
	})

	t.Run("a fresh draft does not count against keep", func(t *testing.T) {
		draft := Release{ID: 9000, Tag: "build-20261212-100000-abcdef1", Draft: true, CreatedAt: now.Add(-10 * time.Minute)}
		all := append(buildSeries(60), draft)
		got := SelectPrune(all, all[59].Tag, nil, 50, 0, now)
		sameTags(t, got, tagsAt(0, 1, 2, 3, 4, 5, 6, 7, 8, 9))
	})

	t.Run("a draft with no creation time is kept rather than guessed at", func(t *testing.T) {
		draft := Release{ID: 9000, Tag: "build-20261212-090000-abcdef1", Draft: true}
		all := append(buildSeries(50), draft)
		got := SelectPrune(all, all[49].Tag, nil, 50, 0, now)
		sameTags(t, got, nil)
	})

	t.Run("a pinned stale draft is kept", func(t *testing.T) {
		draft := Release{ID: 9000, Tag: "build-20261212-090000-abcdef1", Draft: true, CreatedAt: now.Add(-7 * time.Hour)}
		all := append(buildSeries(50), draft)
		pinned := map[string]bool{"20261212-090000-abcdef1": true}
		got := SelectPrune(all, all[49].Tag, pinned, 50, 0, now)
		sameTags(t, got, nil)
	})

	t.Run("the result is oldest first whatever the input order", func(t *testing.T) {
		shuffled := make([]Release, len(series60))
		for i, r := range series60 {
			shuffled[len(series60)-1-i] = r
		}
		got := SelectPrune(shuffled, latestOf(series60), nil, 50, 0, now)
		sameTags(t, got, tagsAt(0, 1, 2, 3, 4, 5, 6, 7, 8, 9))
	})
}

// Three builds on each of ten days, and today is the last of them.
func TestSelectPruneKeepsOneBuildOfEachDay(t *testing.T) {
	build := func(daysAgo, hour int) Release {
		id := now.AddDate(0, 0, -daysAgo).Format("20060102") + fmt.Sprintf("-%02d0000-%07x", hour, daysAgo*100+hour)
		return Release{ID: int64(daysAgo*100 + hour), Tag: "build-" + id, CreatedAt: now}
	}
	var all []Release
	for day := 9; day >= 0; day-- {
		all = append(all, build(day, 1), build(day, 12), build(day, 23))
	}
	pinned := build(8, 12)
	latest := build(9, 1)
	draft := build(3, 23)
	draft.Tag, draft.Draft = strings.Replace(draft.Tag, "-230000-", "-235959-", 1), true
	legacy := Release{ID: 1, Tag: "v1.10.0", CreatedAt: now.AddDate(-1, 0, 0)}
	all = append(all, draft, legacy)

	kept := func(keep, days int, at time.Time) []string {
		doomed := map[string]bool{}
		for _, r := range SelectPrune(all, latest.Tag, map[string]bool{idOf(pinned.Tag): true}, keep, days, at) {
			doomed[r.Tag] = true
		}
		out := []string{}
		for _, r := range all {
			if !doomed[r.Tag] {
				out = append(out, r.Tag)
			}
		}
		return out
	}
	check := func(got []string, want ...Release) {
		t.Helper()
		if strings.Join(got, "\n") != strings.Join(tagsOf(want), "\n") {
			t.Fatalf("kept\n  got  %q\n  want %q", got, tagsOf(want))
		}
	}
	// The latest and the pinned one stay however old they are. A draft is not the
	// build of its day, and it stays only because it is young.
	check(kept(3, 7, now), latest, pinned, build(6, 23), build(5, 23), build(4, 23), build(3, 23), build(2, 23),
		build(1, 23), build(0, 1), build(0, 12), build(0, 23), draft, legacy)
	// Without days the rule is what it was.
	check(kept(3, 0, now), latest, pinned, build(0, 1), build(0, 12), build(0, 23), draft, legacy)
	// A minute after midnight the oldest day goes, whatever zone the clock is in,
	// and the draft is stale by then.
	midnight := time.Date(2026, 12, 13, 0, 1, 0, 0, time.UTC).In(time.FixedZone("west", -5*3600))
	check(kept(3, 7, midnight), latest, pinned, build(5, 23), build(4, 23), build(3, 23), build(2, 23),
		build(1, 23), build(0, 1), build(0, 12), build(0, 23), legacy)
}

// idOf is the test's own copy of the id rule, so a test that is wrong about the
// tag format cannot pass by agreeing with the code under test.
func idOf(tag string) string {
	return strings.TrimPrefix(tag, "build-")
}

// Pagination runs against the fake, so the code walks real pages and the
// writes are checked on the wire. Forty per page means three requests reach
// the end: two that return rows and one that returns an empty page.
func TestPruneOverTheWire(t *testing.T) {
	cases := []struct {
		name      string
		pinIndex  int // -1 for none
		dryRun    bool
		pinBroken bool
		wantExit  int
		deleted   []int
	}{
		{name: "plain run deletes the ten oldest", pinIndex: -1, wantExit: 0, deleted: []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}},
		{name: "a pinned build among the oldest is kept", pinIndex: 3, wantExit: 0, deleted: []int{0, 1, 2, 4, 5, 6, 7, 8, 9}},
		{name: "dry run deletes nothing", pinIndex: -1, dryRun: true, wantExit: 0},
		{name: "a pin that cannot be checked stops the run", pinIndex: -1, pinBroken: true, wantExit: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeGitHub(t)
			series := buildSeries(60)
			// Old and malformed rows ride along, and must never be deleted.
			legacy := Release{ID: 1, Tag: "v1.10.0", CreatedAt: now.Add(-400 * 24 * time.Hour)}
			all := append([]Release{legacy}, series...)

			f.on("GET /repos/"+repo+"/releases?per_page=100&page=1", releasePage(all[:40]))
			f.on("GET /repos/"+repo+"/releases?per_page=100&page=2", releasePage(all[40:]))
			f.on("GET /repos/"+repo+"/releases?per_page=100&page=3", reply{http.StatusOK, "[]"})
			f.on("GET /repos/"+repo+"/releases/latest", release(series[59].ID, series[59].Tag, false))

			for _, r := range series {
				f.on(fmt.Sprintf("DELETE /repos/%s/releases/%d", repo, r.ID), reply{http.StatusNoContent, ""})
				f.on("DELETE /repos/"+repo+"/git/refs/tags/"+r.Tag, notFound())
			}

			for i, r := range series {
				key := "GET /repos/" + repo + "/git/ref/tags/keep/" + idOf(r.Tag)
				switch {
				case c.pinBroken && i == 0:
					f.on(key, reply{http.StatusInternalServerError, `{"message":"boom"}`})
				case i == c.pinIndex:
					f.on(key, reply{http.StatusOK, `{"ref":"refs/tags/keep/x"}`})
				default:
					f.on(key, notFound())
				}
			}

			args := []string{"prune", "-keep", "50"}
			if c.dryRun {
				args = append(args, "-dry-run")
			}
			code, out, errb := runPromote(t, f, args...)
			assertExit(t, code, c.wantExit, errb)

			var want []string
			for _, i := range c.deleted {
				want = append(want,
					fmt.Sprintf("DELETE /repos/%s/releases/%d", repo, series[i].ID),
					"DELETE /repos/"+repo+"/git/refs/tags/"+series[i].Tag,
				)
			}
			if c.pinBroken {
				want = nil
			}
			if c.dryRun {
				want = nil
				if strings.Count(out, "would delete build-") != 10 {
					t.Fatalf("dry run did not list the ten builds: %s", out)
				}
			}
			assertWrites(t, f, want...)
			assertNothingUnrouted(t, f)
		})
	}
}

// releasePage encodes a slice of releases the way the list endpoint does.
func releasePage(rs []Release) reply {
	b, _ := json.Marshal(rs)
	return reply{http.StatusOK, string(b)}
}

func TestPruneRefusesKeepBelowOne(t *testing.T) {
	f := newFakeGitHub(t)
	code, _, _ := runPromote(t, f, "prune", "-keep", "0")
	assertExit(t, code, 2, "")
	assertNoWrites(t, f)
	if len(f.reads) != 0 {
		t.Fatalf("a refused prune still read %q", f.reads)
	}
}
