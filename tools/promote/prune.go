package main

import (
	"flag"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"
)

// WHY PRUNE EXISTS. Every commit on main makes a build, so the release list
// grows without limit. Keeping the newest builds is enough for anyone who is
// not pinned to an old one, and a pin is an explicit `keep/<id>` tag, so the
// rule can be stated in one line: keep the newest three builds, keep the last
// build of each of the last seven days, keep whatever is latest, keep whatever
// is pinned, delete the rest.
//
// WHY THE DAILY ONES. Main makes some forty builds a day, so three of them are a
// few hours. last-release.yml compares main's engine with an older build every
// night, and could not see a change that was merged before the oldest of three.
//
// WHAT PRUNE NEVER TOUCHES. Only tags that start with build- and whose rest is
// a well formed build id are candidates. That covers the legacy v1.10.0
// releases and tags, which are history, and any malformed build- tag, which
// might be somebody else's. A release that does not match is not ours to
// delete, and the default is to leave it alone.
//
// WHAT A STALE DRAFT IS. A build is created as a draft before its assets go up.
// A publish that failed partway leaves the draft behind. Such a draft is
// deleted once it is six hours old. A younger draft may still be in progress
// and is left alone, and it does not count against the three.

// buildIDPattern is the id format from tools/buildid. It is copied here rather
// than imported, because the two are separate commands in one module and a
// shared import would couple the release path to a helper it does not need.
var buildIDPattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{7}$`)

const (
	buildTagPrefix = "build-"
	staleDraftAge  = 6 * time.Hour
)

// buildID returns the id part of a build tag, and whether the tag is a build
// tag at all. A tag that is not a well formed build is reported as false, and
// SelectPrune leaves it alone.
func buildID(tag string) (string, bool) {
	if !strings.HasPrefix(tag, buildTagPrefix) {
		return "", false
	}
	id := strings.TrimPrefix(tag, buildTagPrefix)
	return id, buildIDPattern.MatchString(id)
}

// SelectPrune returns the releases that should be deleted, oldest first.
//
// It is pure so every rule can be tested without a server. pinned is keyed by
// build id, not by tag, because that is how a keep/<id> tag is named. latestTag
// is kept no matter where it ranks, so the release customers are on is never
// deleted from under them. keep is how many of the newest published builds are
// kept on rank alone. Pinned builds and the latest do not use up a slot, they
// are simply kept in addition, and so is the newest published build of each of
// the last days days. A day is the date in the build id, which is in UTC, and
// today is the first of them.
func SelectPrune(releases []Release, latestTag string, pinned map[string]bool, keep, days int, now time.Time) []Release {
	var builds []Release
	for _, r := range releases {
		if _, ok := buildID(r.Tag); ok {
			builds = append(builds, r)
		}
	}
	// Newest first. Ids are fixed width, so comparing them as text is comparing
	// them in time.
	sort.SliceStable(builds, func(i, j int) bool {
		a, _ := buildID(builds[i].Tag)
		b, _ := buildID(builds[j].Tag)
		return a > b
	})

	var doomed []Release
	rank := 0
	// The last build of a day is the first one met, because they come newest
	// first.
	today := now.UTC().Truncate(24 * time.Hour)
	seen := map[string]bool{}
	lastOfDay := func(id string) bool {
		day, err := time.Parse("20060102", id[:8])
		if err != nil || seen[id[:8]] {
			return false
		}
		seen[id[:8]] = true
		return day.After(today.AddDate(0, 0, -days))
	}
	for _, r := range builds {
		id, _ := buildID(r.Tag)
		if r.Draft {
			// A draft with no creation time is kept. Deleting on a guess is how a
			// release in progress gets lost.
			if pinned[id] || r.Tag == latestTag || r.CreatedAt.IsZero() {
				continue
			}
			if now.Sub(r.CreatedAt) > staleDraftAge {
				doomed = append(doomed, r)
			}
			continue
		}
		rank++
		daily := lastOfDay(id)
		if rank <= keep || daily || r.Tag == latestTag || pinned[id] {
			continue
		}
		doomed = append(doomed, r)
	}

	sort.SliceStable(doomed, func(i, j int) bool {
		a, _ := buildID(doomed[i].Tag)
		b, _ := buildID(doomed[j].Tag)
		return a < b
	})
	return doomed
}

func pruneCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var c commonFlags
	registerCommon(fs, &c)
	keep := fs.Int("keep", 50, "how many of the newest published builds to keep")
	days := fs.Int("days", 0, "also keep the last build of each of this many days, today included")
	dryRun := fs.Bool("dry-run", false, "list what would be deleted and delete nothing")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !repoPattern.MatchString(c.repo) {
		_, _ = fmt.Fprintf(stderr, "promote prune: -repo must be owner/name, got %q\n", c.repo)
		return 2
	}
	if *keep < 1 {
		_, _ = fmt.Fprintf(stderr, "promote prune: -keep must be at least 1, got %d\n", *keep)
		return 2
	}
	if *days < 0 {
		_, _ = fmt.Fprintf(stderr, "promote prune: -days must not be negative, got %d\n", *days)
		return 2
	}
	client, err := newClient(c.repo, c.api)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "promote prune: %v\n", err)
		return 1
	}
	return prune(client, *keep, *days, *dryRun, time.Now(), stdout, stderr)
}

// prune reads the releases, works out what to delete, checks each candidate for
// a pin, and then deletes. The pin check runs on the candidates only, and the
// selection is run a second time with the pins, so a pinned build is never on
// the delete list.
func prune(c *gh, keep, days int, dryRun bool, now time.Time, stdout, stderr io.Writer) int {
	releases, err := c.listReleases()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "promote prune: listing releases: %v\n", err)
		return 1
	}
	latest, err := c.latestRelease()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "promote prune: reading the latest release: %v\n", err)
		return 1
	}
	latestTag := ""
	if latest != nil {
		latestTag = latest.Tag
	}

	pinned := map[string]bool{}
	for _, r := range SelectPrune(releases, latestTag, nil, keep, days, now) {
		id, _ := buildID(r.Tag)
		ok, err := c.tagExists("keep/" + id)
		if err != nil {
			// A pin that cannot be checked must stop the whole run. Deleting a
			// build someone pinned is the one mistake this command cannot undo.
			_, _ = fmt.Fprintf(stderr, "promote prune: checking whether %s is pinned: %v. Nothing was deleted.\n",
				r.Tag, err)
			return 1
		}
		if ok {
			pinned[id] = true
		}
	}

	doomed := SelectPrune(releases, latestTag, pinned, keep, days, now)
	for _, r := range doomed {
		if dryRun {
			_, _ = fmt.Fprintf(stdout, "would delete %s (release %d)\n", r.Tag, r.ID)
			continue
		}
		if err := c.deleteRelease(r); err != nil {
			_, _ = fmt.Fprintf(stderr, "promote prune: deleting %s: %v\n", r.Tag, err)
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "deleted %s (release %d)\n", r.Tag, r.ID)
	}
	verb := "deleted"
	if dryRun {
		verb = "would delete"
	}
	_, _ = fmt.Fprintf(stdout, "%s %d build release(s), keeping the newest %d, the last of each of %d days, the latest, and pinned builds\n",
		verb, len(doomed), keep, days)
	return 0
}
