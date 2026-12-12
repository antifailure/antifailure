package coverage

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// lines renders each route as one comparable line. A test states the whole
// expected inventory this way, so a detector that drops, adds or misnames one
// route fails, where a count alone could still come out right by accident.
func lines(routes []Route) []string {
	out := make([]string, 0, len(routes))
	for _, r := range routes {
		out = append(out, string(r.Kind)+" "+r.Method+" "+r.Pattern+" "+r.Source)
	}
	return out
}

// checkLines requires the routes to be exactly the wanted lines, in order.
func checkLines(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("routes:\n got: %q\nwant: %q", got, want)
	}
}

// checkNotes requires exactly one note per wanted substring, each matched by a
// different note, and no note left over. Substrings keep the test on what a
// reader must be told rather than on the exact wording of a sentence.
func checkNotes(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d notes, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	used := make([]bool, len(got))
	for _, w := range want {
		matched := false
		for i, g := range got {
			if !used[i] && strings.Contains(g, w) {
				used[i] = true
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("no note contains %q; notes:\n%s", w, strings.Join(got, "\n"))
		}
	}
}

// checkDetected requires the detectors that found their framework to be exactly
// the wanted names.
func checkDetected(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("detected: got %q, want %q", got, want)
	}
}

// fakeDetector is a Detector whose answer the test chooses.
type fakeDetector struct {
	name   string
	routes []Route
	notes  []string
	found  bool
	err    error
}

func (f fakeDetector) Name() string { return f.name }

func (f fakeDetector) Detect(string) ([]Route, []string, bool, error) {
	return f.routes, f.notes, f.found, f.err
}

func TestEnumerateMergesDetectorsAndDeduplicates(t *testing.T) {
	a := fakeDetector{
		name:  "fake-a",
		found: true,
		routes: []Route{
			{Kind: KindPage, Method: "GET", Pattern: "/x", Source: "b.tsx"},
			{Kind: KindPage, Method: "GET", Pattern: "/x", Source: "a.tsx"},
			{Kind: KindAPI, Method: MethodANY, Pattern: "/x", Source: "api.ts"},
		},
	}
	b := fakeDetector{name: "fake-b", err: errors.New("boom")}

	inv := Enumerate("/no/such/root", nil, a, b)

	// The two identical page routes collapse to one, and the source kept is the
	// lexically first, so the answer does not depend on the order detectors ran.
	checkLines(t, lines(inv.Routes), []string{
		"api ANY /x api.ts",
		"page GET /x a.tsx",
	})
	checkDetected(t, inv.Detected, []string{"fake-a"})
	// The two page routes came from different files, so the collapse is also
	// reported.
	checkNotes(t, inv.Notes, []string{"fake-b could not be scanned", "share a method and path"})
	// The detector's own error text stays out of the note: it can carry a path or
	// a fragment of a file, and the note only needs to say what was lost.
	for _, n := range inv.Notes {
		if strings.Contains(n, "boom") {
			t.Errorf("the detector's error text reached a note: %q", n)
		}
	}
}

func TestEnumerateEmptyInventoryNamesWhatWasLookedFor(t *testing.T) {
	missing := fakeDetector{name: "fake-c", found: false}

	inv := Enumerate(t.TempDir(), nil, missing)

	if len(inv.Routes) != 0 {
		t.Errorf("an unrecognised framework must not invent routes, got %q", lines(inv.Routes))
	}
	checkDetected(t, inv.Detected, nil)
	// One note, carrying the three things a reader needs: that nothing was
	// recognised, which detectors were tried, and that the empty list is not a
	// claim about the application.
	checkNotes(t, inv.Notes, []string{"no supported framework was detected under"})
	for _, phrase := range []string{"looked for: fake-c", "this is not a claim that the application has no routes"} {
		if !strings.Contains(inv.Notes[0], phrase) {
			t.Errorf("note lacks %q: %q", phrase, inv.Notes[0])
		}
	}
}

func TestEnumerateWithNoDetectorsSaysSo(t *testing.T) {
	inv := Enumerate(t.TempDir(), nil)

	if len(inv.Routes) != 0 {
		t.Errorf("no detectors must give no routes, got %q", lines(inv.Routes))
	}
	checkNotes(t, inv.Notes, []string{"looked for: no detectors"})
}

func TestDefaultDetectorsAreTheThreeFrameworks(t *testing.T) {
	var names []string
	for _, d := range DefaultDetectors() {
		names = append(names, d.Name())
	}
	if want := []string{"next-app", "next-pages", "openapi"}; !slices.Equal(names, want) {
		t.Errorf("default detectors: got %q, want %q", names, want)
	}
}

func TestEnumerateKeepsKindOrder(t *testing.T) {
	// Sorting is by kind first, so the three kinds appear as api, cron, page
	// no matter which detector reported them or in what order.
	d := fakeDetector{
		name:  "fake",
		found: true,
		routes: []Route{
			{Kind: KindPage, Method: "GET", Pattern: "/", Source: "p"},
			{Kind: KindCron, Method: "GET", Pattern: "/api/cron", Source: "manifest:c"},
			{Kind: KindAPI, Method: "GET", Pattern: "/api/a", Source: "a"},
		},
	}

	inv := Enumerate(".", nil, d)

	checkLines(t, lines(inv.Routes), []string{
		"api GET /api/a a",
		"cron GET /api/cron manifest:c",
		"page GET / p",
	})
}

// sharedNotes is the notes that mention a route shared across sources.
func sharedNotes(notes []string) []string {
	var out []string
	for _, n := range notes {
		if strings.Contains(n, "share a method and path") {
			out = append(out, n)
		}
	}
	return out
}

// TestEnumerateNotesRoutesSharedAcrossSources covers the case where two apps
// in one repository both declare GET /. The route is counted once, and the
// inventory says so, naming the count and the examples.
func TestEnumerateNotesRoutesSharedAcrossSources(t *testing.T) {
	d := fakeDetector{
		name:  "fake",
		found: true,
		routes: []Route{
			{Kind: KindPage, Method: "GET", Pattern: "/", Source: "apps/web/app/page.tsx"},
			{Kind: KindPage, Method: "GET", Pattern: "/", Source: "apps/admin/app/page.tsx"},
			{Kind: KindAPI, Method: "POST", Pattern: "/api/x", Source: "apps/web/app/api/x/route.ts"},
			{Kind: KindAPI, Method: "POST", Pattern: "/api/x", Source: "apps/admin/app/api/x/route.ts"},
		},
	}
	inv := Enumerate("/no/such/root", nil, d)

	if len(inv.Routes) != 2 {
		t.Fatalf("routes %d, want 2 (each shared route counted once)", len(inv.Routes))
	}
	want := "2 routes share a method and path across more than one source (for example GET /, POST /api/x), such as several apps in one repository, and are counted once, so reaching one counts for all of them."
	got := sharedNotes(inv.Notes)
	if !reflect.DeepEqual(got, []string{want}) {
		t.Errorf("shared-route notes %q, want exactly %q", got, want)
	}
}

// TestEnumerateSameSourceDuplicatesAreNotNoted checks that a route declared twice
// by one file collapses silently: it is one route, and no note is written.
func TestEnumerateSameSourceDuplicatesAreNotNoted(t *testing.T) {
	d := fakeDetector{
		name:  "fake",
		found: true,
		routes: []Route{
			{Kind: KindPage, Method: "GET", Pattern: "/about", Source: "app/about/page.tsx"},
			{Kind: KindPage, Method: "GET", Pattern: "/about", Source: "app/about/page.tsx"},
		},
	}
	inv := Enumerate("/no/such/root", nil, d)
	if len(inv.Routes) != 1 {
		t.Errorf("routes %d, want 1", len(inv.Routes))
	}
	if got := sharedNotes(inv.Notes); len(got) != 0 {
		t.Errorf("same-source duplicate produced a shared-route note: %q", got)
	}
}

// TestEnumerateNoDuplicatesNoSharedNote checks a clean inventory gets no note of
// this kind.
func TestEnumerateNoDuplicatesNoSharedNote(t *testing.T) {
	d := fakeDetector{
		name:  "fake",
		found: true,
		routes: []Route{
			{Kind: KindPage, Method: "GET", Pattern: "/a", Source: "a.tsx"},
			{Kind: KindPage, Method: "GET", Pattern: "/b", Source: "b.tsx"},
		},
	}
	inv := Enumerate("/no/such/root", nil, d)
	if len(inv.Routes) != 2 {
		t.Errorf("routes %d, want 2", len(inv.Routes))
	}
	if got := sharedNotes(inv.Notes); len(got) != 0 {
		t.Errorf("clean inventory produced a shared-route note: %q", got)
	}
}

// TestEnumerateSharedNoteNamesThreeExamples checks the note names at most three
// distinct examples in sorted order, and still gives the full count.
func TestEnumerateSharedNoteNamesThreeExamples(t *testing.T) {
	var routes []Route
	for _, p := range []string{"/d", "/b", "/a", "/c"} {
		routes = append(routes,
			Route{Kind: KindPage, Method: "GET", Pattern: p, Source: "one/" + p},
			Route{Kind: KindPage, Method: "GET", Pattern: p, Source: "two/" + p},
		)
	}
	inv := Enumerate("/no/such/root", nil, fakeDetector{name: "fake", found: true, routes: routes})
	got := sharedNotes(inv.Notes)
	want := "4 routes share a method and path across more than one source (for example GET /a, GET /b, GET /c), such as several apps in one repository, and are counted once, so reaching one counts for all of them."
	if !reflect.DeepEqual(got, []string{want}) {
		t.Errorf("note %q, want %q", got, want)
	}
}
