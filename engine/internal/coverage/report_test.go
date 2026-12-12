package coverage

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// fixtureInventory is a small application: three pages, one dynamic page, an
// API pair and one cron. Every test that needs a realistic inventory uses it, so
// the expected numbers are easy to check by eye.
func fixtureInventory() Inventory {
	return Inventory{
		Routes: []Route{
			{Kind: KindPage, Method: "GET", Pattern: "/", Source: "app/page.tsx", Framework: "nextapp"},
			{Kind: KindPage, Method: "GET", Pattern: "/posts/[id]", Source: "app/posts/[id]/page.tsx", Framework: "nextapp"},
			{Kind: KindPage, Method: "GET", Pattern: "/posts/new", Source: "app/posts/new/page.tsx", Framework: "nextapp"},
			{Kind: KindPage, Method: "GET", Pattern: "/about", Source: "app/about/page.tsx", Framework: "nextapp"},
			{Kind: KindAPI, Method: "POST", Pattern: "/api/posts", Source: "app/api/posts/route.ts", Framework: "nextapp"},
			{Kind: KindAPI, Method: "GET", Pattern: "/api/posts/[id]", Source: "app/api/posts/[id]/route.ts", Framework: "nextapp"},
			{Kind: KindCron, Method: "GET", Pattern: "/api/cron/digest", Source: "manifest:web", Framework: "manifest"},
		},
		Detected: []string{"nextapp"},
	}
}

// statusOf finds one route in the report by method and pattern.
func statusOf(t *testing.T, rep Report, method, pattern string) RouteStatus {
	t.Helper()
	for _, rs := range rep.Routes {
		if rs.Method == method && rs.Pattern == pattern {
			return rs
		}
	}
	t.Fatalf("route %s %s is not in the report", method, pattern)
	return RouteStatus{}
}

// pagesInventory is n page routes, /r0 to /r(n-1), for the ratio cases.
func pagesInventory(n int) Inventory {
	var inv Inventory
	for i := 0; i < n; i++ {
		inv.Routes = append(inv.Routes, Route{Kind: KindPage, Method: "GET", Pattern: fmt.Sprintf("/r%d", i), Source: "app", Framework: "nextapp"})
	}
	return inv
}

// TestComputeClassifiesEachRoute covers the three statuses in one run. The
// observed visit with no method is a GET, the declared visit is only a pointer,
// and the POST and the dynamic page show the matcher at work on the request side.
func TestComputeClassifiesEachRoute(t *testing.T) {
	visits := []Visit{
		{Source: "workflow:signup", Method: "GET", Path: "/", Observed: true},
		{Source: "workflow:signup", Method: "GET", Path: "/about", Observed: false},
		{Source: "exploration:browse", Path: "https://example.com/posts/42/?tab=1", Observed: true},
		{Source: "load", Method: "POST", Path: "/api/posts", Observed: true},
	}
	rep := Compute(fixtureInventory(), visits, Options{})

	want := map[string]Status{
		"GET /":                StatusExercised,
		"GET /posts/[id]":      StatusExercised,
		"POST /api/posts":      StatusExercised,
		"GET /about":           StatusTargeted,
		"GET /posts/new":       StatusUntouched,
		"GET /api/posts/[id]":  StatusUntouched,
		"GET /api/cron/digest": StatusUntouched,
	}
	for key, status := range want {
		var method, pattern string
		fmt.Sscanf(key, "%s %s", &method, &pattern)
		if got := statusOf(t, rep, method, pattern).Status; got != status {
			t.Errorf("%s: status %q, want %q", key, got, status)
		}
	}
	if rep.Total != 7 || rep.Exercised != 3 || rep.Targeted != 1 || rep.Untouched != 3 {
		t.Errorf("counts total/exercised/targeted/untouched = %d/%d/%d/%d, want 7/3/1/3",
			rep.Total, rep.Exercised, rep.Targeted, rep.Untouched)
	}
	if rep.Ratio != 3.0/7.0 {
		t.Errorf("ratio %v, want 3/7", rep.Ratio)
	}
	if by := statusOf(t, rep, "GET", "/about").By; !reflect.DeepEqual(by, []string{"workflow:signup"}) {
		t.Errorf("/about By = %q, want the declaring workflow", by)
	}
	if by := statusOf(t, rep, "GET", "/posts/[id]").By; !reflect.DeepEqual(by, []string{"exploration:browse"}) {
		t.Errorf("/posts/[id] By = %q, want the exploration", by)
	}
}

// TestObservedBeatsDeclared checks that one observation makes a route exercised
// whatever order the visits arrive in, and that a source that both declared and
// observed a route is listed once.
func TestObservedBeatsDeclared(t *testing.T) {
	declared := Visit{Source: "workflow:a", Method: "GET", Path: "/about", Observed: false}
	observed := Visit{Source: "exploration:b", Method: "GET", Path: "/about", Observed: true}
	orders := map[string][]Visit{
		"declared first": {declared, observed},
		"observed first": {observed, declared},
	}
	for name, visits := range orders {
		rep := Compute(fixtureInventory(), visits, Options{})
		rs := statusOf(t, rep, "GET", "/about")
		if rs.Status != StatusExercised {
			t.Errorf("%s: status %q, want exercised", name, rs.Status)
		}
		if !reflect.DeepEqual(rs.By, []string{"exploration:b", "workflow:a"}) {
			t.Errorf("%s: By %q, want observed sources first then declared", name, rs.By)
		}
		if rep.Exercised != 1 || rep.Targeted != 0 {
			t.Errorf("%s: exercised %d targeted %d, want 1 and 0", name, rep.Exercised, rep.Targeted)
		}
	}

	same := []Visit{
		{Source: "workflow:a", Method: "GET", Path: "/about", Observed: false},
		{Source: "workflow:a", Method: "GET", Path: "/about", Observed: true},
	}
	rs := statusOf(t, Compute(fixtureInventory(), same, Options{}), "GET", "/about")
	if !reflect.DeepEqual(rs.By, []string{"workflow:a"}) {
		t.Errorf("one source both declaring and observing: By %q, want it listed once", rs.By)
	}
}

// TestUnmatchedObservations drops static assets, counts a real route the
// inventory does not have, and treats method and path as one key so the same
// path under two methods counts twice and the same path with a query counts once.
// A declared visit that matches nothing is not an observation and is not counted.
func TestUnmatchedObservations(t *testing.T) {
	visits := []Visit{
		{Source: "load", Method: "GET", Path: "/api/unknown", Observed: true},
		{Source: "load", Method: "GET", Path: "/api/unknown?page=2", Observed: true},
		{Source: "load", Method: "POST", Path: "/api/unknown", Observed: true},
		{Source: "load", Method: "GET", Path: "/_next/static/chunks/main.js", Observed: true},
		{Source: "load", Method: "GET", Path: "/favicon.ico", Observed: true},
		{Source: "load", Method: "GET", Path: "/fonts/inter.woff2", Observed: true},
		{Source: "load", Method: "GET", Path: "/logo.svg", Observed: true},
		{Source: "load", Method: "GET", Path: "/img/hero.PNG", Observed: true},
		{Source: "load", Method: "GET", Path: "/styles/app.css", Observed: true},
		{Source: "load", Method: "GET", Path: "/maps/app.js.map", Observed: true},
		{Source: "workflow:x", Method: "GET", Path: "/api/gone", Observed: false},
	}
	rep := Compute(fixtureInventory(), visits, Options{})
	wantList := []string{"GET /api/unknown", "POST /api/unknown"}
	if !reflect.DeepEqual(rep.UnmatchedObserved, wantList) {
		t.Errorf("UnmatchedObserved %q, want %q", rep.UnmatchedObserved, wantList)
	}
	if rep.UnmatchedObservedCount != 2 {
		t.Errorf("UnmatchedObservedCount %d, want 2", rep.UnmatchedObservedCount)
	}
	if rep.Exercised != 0 {
		t.Errorf("unmatched visits made %d routes exercised, want 0", rep.Exercised)
	}
}

// TestUnmatchedObservedIsCapped keeps the first twenty distinct unmatched keys in
// sorted order and still reports the full count.
func TestUnmatchedObservedIsCapped(t *testing.T) {
	var visits []Visit
	for i := 24; i >= 0; i-- {
		visits = append(visits, Visit{Source: "load", Method: "GET", Path: fmt.Sprintf("/api/missing/%02d", i), Observed: true})
	}
	rep := Compute(fixtureInventory(), visits, Options{})
	if rep.UnmatchedObservedCount != 25 {
		t.Errorf("UnmatchedObservedCount %d, want 25", rep.UnmatchedObservedCount)
	}
	if len(rep.UnmatchedObserved) != 20 {
		t.Fatalf("len(UnmatchedObserved) %d, want 20", len(rep.UnmatchedObserved))
	}
	if rep.UnmatchedObserved[0] != "GET /api/missing/00" || rep.UnmatchedObserved[19] != "GET /api/missing/19" {
		t.Errorf("kept %q ... %q, want the first and last of the sorted twenty",
			rep.UnmatchedObserved[0], rep.UnmatchedObserved[19])
	}
}

// TestRatioAndMinimum pins the arithmetic. Equal to the minimum is not below it,
// and an empty inventory is never below a minimum and never reads as a ratio.
func TestRatioAndMinimum(t *testing.T) {
	tests := []struct {
		name      string
		total     int
		exercised int
		min       float64
		ratio     float64
		below     bool
	}{
		{"empty inventory is never below", 0, 0, 0.5, 0, false},
		{"empty inventory with no minimum", 0, 0, 0, 0, false},
		{"equal to the minimum is not below", 4, 1, 0.25, 0.25, false},
		{"under the minimum is below", 4, 1, 0.5, 0.25, true},
		{"just under the minimum is below", 3, 1, 0.34, 1.0 / 3.0, true},
		{"zero exercised, no minimum", 4, 0, 0, 0, false},
		{"zero exercised with a minimum is below", 4, 0, 0.1, 0, true},
		{"full coverage is not below", 4, 4, 1, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := pagesInventory(tt.total)
			var visits []Visit
			for i := 0; i < tt.exercised; i++ {
				visits = append(visits, Visit{Source: "workflow:w", Method: "GET", Path: fmt.Sprintf("/r%d", i), Observed: true})
			}
			rep := Compute(inv, visits, Options{MinRatio: tt.min})
			if rep.Ratio != tt.ratio {
				t.Errorf("ratio %v, want %v", rep.Ratio, tt.ratio)
			}
			if rep.BelowMinimum != tt.below {
				t.Errorf("BelowMinimum %v, want %v", rep.BelowMinimum, tt.below)
			}
			if rep.MinRatio != tt.min {
				t.Errorf("MinRatio %v, want %v", rep.MinRatio, tt.min)
			}
		})
	}
}

// TestComputeEmptyInventory must not panic, must not read as zero or full
// coverage, and must say why there is no ratio.
func TestComputeEmptyInventory(t *testing.T) {
	inv := Inventory{Notes: []string{"no supported framework was detected"}}
	rep := Compute(inv, nil, Options{MinRatio: 0.5})
	if rep.Total != 0 || rep.Ratio != 0 || rep.BelowMinimum {
		t.Errorf("total %d ratio %v below %v, want 0, 0 and false", rep.Total, rep.Ratio, rep.BelowMinimum)
	}
	if len(rep.Routes) != 0 || len(rep.ByKind) != 0 {
		t.Errorf("routes %v byKind %v, want none", rep.Routes, rep.ByKind)
	}
	want := []string{
		"no supported framework was detected",
		"the inventory is empty, so no coverage ratio can be stated",
	}
	if !reflect.DeepEqual(rep.Notes, want) {
		t.Errorf("notes %q, want %q", rep.Notes, want)
	}

	none := Compute(Inventory{}, []Visit{{Source: "load", Method: "GET", Path: "/x", Observed: true}}, Options{})
	if none.UnmatchedObservedCount != 1 {
		t.Errorf("observed visit against an empty inventory counted %d, want 1", none.UnmatchedObservedCount)
	}
}

// TestNotesEchoProfileNote checks the note order: the inventory's notes, then the
// profile note, and no empty-inventory note when there are routes.
func TestNotesEchoProfileNote(t *testing.T) {
	inv := fixtureInventory()
	inv.Notes = []string{"skipped one file"}
	rep := Compute(inv, nil, Options{ProfileNote: "the production profile is older than seven days"})
	want := []string{"skipped one file", "the production profile is older than seven days"}
	if !reflect.DeepEqual(rep.Notes, want) {
		t.Errorf("notes %q, want %q", rep.Notes, want)
	}
}

// TestProfileOrderingByShare is the ordering the report promises: untouched
// routes come first and, within them, the one carrying most production traffic
// leads. The exercised route with no traffic goes last.
func TestProfileOrderingByShare(t *testing.T) {
	inv := Inventory{Routes: []Route{
		{Kind: KindPage, Method: "GET", Pattern: "/x", Source: "app"},
		{Kind: KindPage, Method: "GET", Pattern: "/y", Source: "app"},
		{Kind: KindPage, Method: "GET", Pattern: "/z", Source: "app"},
		{Kind: KindAPI, Method: "GET", Pattern: "/api/c", Source: "app"},
		{Kind: KindPage, Method: "GET", Pattern: "/e", Source: "app"},
	}}
	profile := []ProfileRoute{
		{Method: "GET", Path: "/y", Requests: 5},
		{Method: "GET", Path: "/z", Requests: 35},
		{Method: "GET", Path: "/x", Requests: 60},
		{Method: "GET", Path: "/e", Requests: 0},
	}
	visits := []Visit{{Source: "workflow:w", Method: "GET", Path: "/e", Observed: true}}
	rep := Compute(inv, visits, Options{Profile: profile})

	var got []string
	for _, rs := range rep.Routes {
		got = append(got, rs.Pattern)
	}
	want := []string{"/x", "/z", "/y", "/api/c", "/e"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order %q, want %q", got, want)
	}
	if rs := statusOf(t, rep, "GET", "/x"); rs.Share != 0.6 || rs.Requests != 60 {
		t.Errorf("/x share %v requests %d, want 0.6 and 60", rs.Share, rs.Requests)
	}
	if rs := statusOf(t, rep, "GET", "/y"); rs.Share != 0.05 {
		t.Errorf("/y share %v, want 0.05", rs.Share)
	}
	if !rep.ProfileUsed || rep.ProfileUnmatched != 0 {
		t.Errorf("ProfileUsed %v ProfileUnmatched %d, want true and 0", rep.ProfileUsed, rep.ProfileUnmatched)
	}
}

// TestOrderingTies covers the fallback: kind, then pattern, then method. The kind
// order is page, api, cron. A profile whose only matched route is /z gives every
// other untouched route a share of zero, which tests the tie break.
func TestOrderingTies(t *testing.T) {
	inv := Inventory{Routes: []Route{
		{Kind: KindAPI, Method: "GET", Pattern: "/api/b", Source: "app"},
		{Kind: KindPage, Method: "GET", Pattern: "/z", Source: "app"},
		{Kind: KindPage, Method: "GET", Pattern: "/a", Source: "app"},
	}}
	names := func(rep Report) []string {
		var out []string
		for _, rs := range rep.Routes {
			out = append(out, rs.Pattern)
		}
		return out
	}

	noProfile := Compute(inv, nil, Options{})
	if got, want := names(noProfile), []string{"/a", "/z", "/api/b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("no profile: %q, want %q", got, want)
	}

	allUnmatched := Compute(inv, nil, Options{Profile: []ProfileRoute{{Method: "GET", Path: "/nowhere", Requests: 9}}})
	if allUnmatched.ProfileUsed || allUnmatched.ProfileUnmatched != 1 {
		t.Errorf("profile matching nothing: used %v unmatched %d, want false and 1", allUnmatched.ProfileUsed, allUnmatched.ProfileUnmatched)
	}
	if got, want := names(allUnmatched), []string{"/a", "/z", "/api/b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("profile matching nothing: %q, want %q", got, want)
	}

	tied := Compute(inv, nil, Options{Profile: []ProfileRoute{{Method: "GET", Path: "/z", Requests: 10}}})
	if got, want := names(tied), []string{"/z", "/a", "/api/b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("share 1.0 then a tie at zero: %q, want %q", got, want)
	}
}

// TestProfilePathStyles checks that concrete, brace and colon paths, with a host
// and a query string, all land on the dynamic route, and that a line matching
// nothing is counted without changing the shares.
func TestProfilePathStyles(t *testing.T) {
	inv := fixtureInventory()
	profile := []ProfileRoute{
		{Method: "GET", Path: "/posts/123", Requests: 10},
		{Method: "GET", Path: "/posts/{id}", Requests: 20},
		{Method: "GET", Path: "https://shop.example.com/posts/:id?ref=x", Requests: 30},
		{Method: "GET", Path: "/posts/new", Requests: 4},
		{Method: "GET", Path: "/nope", Requests: 5},
	}
	rep := Compute(inv, nil, Options{Profile: profile})

	dyn := statusOf(t, rep, "GET", "/posts/[id]")
	if dyn.Requests != 60 {
		t.Errorf("/posts/[id] requests %d, want 60 from the three styles", dyn.Requests)
	}
	if statusOf(t, rep, "GET", "/posts/new").Requests != 4 {
		t.Errorf("/posts/new should take its own static line")
	}
	if rep.ProfileUnmatched != 1 {
		t.Errorf("ProfileUnmatched %d, want 1", rep.ProfileUnmatched)
	}
	if want := 60.0 / 64.0; dyn.Share != want {
		t.Errorf("/posts/[id] share %v, want %v (matched total is 64, the unmatched line is left out)", dyn.Share, want)
	}
	found := false
	for _, n := range rep.Notes {
		if strings.Contains(n, "1 production route(s) matched no route") {
			found = true
		}
	}
	if !found {
		t.Errorf("notes %q lack the unmatched profile line", rep.Notes)
	}
}

// TestComputeIsDeterministic runs the same inputs twice, and again with the
// visits in another order, and requires identical reports.
func TestComputeIsDeterministic(t *testing.T) {
	inv := fixtureInventory()
	visits := []Visit{
		{Source: "workflow:a", Method: "GET", Path: "/about", Observed: false},
		{Source: "exploration:b", Method: "GET", Path: "/about", Observed: true},
		{Source: "load", Method: "POST", Path: "/api/posts", Observed: true},
		{Source: "load", Method: "GET", Path: "/api/unknown", Observed: true},
	}
	opts := Options{Profile: []ProfileRoute{{Method: "GET", Path: "/posts/9", Requests: 3}, {Method: "POST", Path: "/api/posts", Requests: 7}}}

	first := Compute(inv, visits, opts)
	second := Compute(inv, visits, opts)
	if !reflect.DeepEqual(first, second) {
		t.Errorf("two runs differ:\n%+v\n%+v", first, second)
	}
	reversed := []Visit{visits[3], visits[2], visits[1], visits[0]}
	if third := Compute(inv, reversed, opts); !reflect.DeepEqual(first, third) {
		t.Errorf("visit order changed the report:\n%+v\n%+v", first, third)
	}
}

// TestByKindCounts checks the per-kind table, including that a kind with no
// routes is left out.
func TestByKindCounts(t *testing.T) {
	inv := Inventory{Routes: []Route{
		{Kind: KindPage, Method: "GET", Pattern: "/a", Source: "app"},
		{Kind: KindPage, Method: "GET", Pattern: "/b", Source: "app"},
		{Kind: KindCron, Method: "GET", Pattern: "/api/cron/x", Source: "manifest:w"},
	}}
	visits := []Visit{{Source: "load", Method: "GET", Path: "/a", Observed: true}}
	rep := Compute(inv, visits, Options{})
	want := []KindTotals{
		{Kind: KindPage, Total: 2, Exercised: 1, Targeted: 0, Untouched: 1},
		{Kind: KindCron, Total: 1, Exercised: 0, Targeted: 0, Untouched: 1},
	}
	if !reflect.DeepEqual(rep.ByKind, want) {
		t.Errorf("ByKind %+v, want %+v", rep.ByKind, want)
	}
}

// TestMarkdownExact pins the whole PR comment for a small fixture, including the
// cap on untouched routes and the covered list, and the fixed honesty sentence.
func TestMarkdownExact(t *testing.T) {
	inv := Inventory{
		Routes: []Route{
			{Kind: KindPage, Method: "GET", Pattern: "/", Source: "app", Framework: "nextapp"},
			{Kind: KindPage, Method: "GET", Pattern: "/a", Source: "app", Framework: "nextapp"},
			{Kind: KindPage, Method: "GET", Pattern: "/b", Source: "app", Framework: "nextapp"},
			{Kind: KindPage, Method: "GET", Pattern: "/c", Source: "app", Framework: "nextapp"},
			{Kind: KindAPI, Method: "GET", Pattern: "/api/x", Source: "app", Framework: "nextapp"},
			{Kind: KindCron, Method: "GET", Pattern: "/api/cron/digest", Source: "manifest:web", Framework: "manifest"},
		},
		Notes: []string{"inventory note"},
	}
	visits := []Visit{
		{Source: "workflow:home", Method: "GET", Path: "/", Observed: true},
		{Source: "load", Method: "GET", Path: "/api/x", Observed: true},
	}
	got := Compute(inv, visits, Options{}).Markdown(2)
	want := "## Route coverage\n\n" +
		"2 of 6 routes exercised (33%)\n\n" +
		"| Kind | Routes | Exercised | Targeted | Untouched |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| Pages | 4 | 1 | 0 | 3 |\n" +
		"| API | 1 | 1 | 0 | 0 |\n" +
		"| Cron | 1 | 0 | 0 | 1 |\n\n" +
		"### Not exercised\n\n" +
		"**Pages**\n\n" +
		"- `GET /a`\n" +
		"- `GET /b`\n" +
		"- and 1 more\n\n" +
		"**Cron**\n\n" +
		"- `GET /api/cron/digest`\n\n" +
		"### Covered by\n\n" +
		"**Pages**\n\n" +
		"- `GET /`: `workflow:home`\n\n" +
		"**API**\n\n" +
		"- `GET /api/x`: `load`\n\n" +
		"### Notes\n\n" +
		"- inventory note\n\n" +
		"This counts routes the run reached out of the routes found in the source. It does not say the routes were tested well, and routes that no detector can see are not counted.\n"
	if got != want {
		t.Errorf("Markdown mismatch\n got:\n%s\nwant:\n%s", got, want)
	}
}

// TestMarkdownTargetedAndUnmatched checks the summary clause for targeted routes
// and the section that says what was observed but is not in the inventory.
func TestMarkdownTargetedAndUnmatched(t *testing.T) {
	inv := fixtureInventory()
	visits := []Visit{
		{Source: "workflow:signup", Method: "GET", Path: "/about", Observed: false},
		{Source: "load", Method: "GET", Path: "/api/unknown", Observed: true},
	}
	got := Compute(inv, visits, Options{}).Markdown(0)
	if !strings.Contains(got, "\n0 of 7 routes exercised (0%), 1 only targeted by a workflow's start path\n") {
		t.Errorf("summary line missing the targeted clause:\n%s", got)
	}
	if !strings.Contains(got, "### Observed but not in the inventory\n\n1 distinct request(s) reached a path no route in the source takes:\n\n- `GET /api/unknown`\n") {
		t.Errorf("unmatched section missing:\n%s", got)
	}
}

// TestMarkdownEmptyRules checks when Markdown and Text say nothing at all: only
// when there is no inventory and no note.
func TestMarkdownEmptyRules(t *testing.T) {
	if got := (Report{}).Markdown(5); got != "" {
		t.Errorf("empty report Markdown %q, want empty", got)
	}
	if got := (Report{}).Text(5); got != "" {
		t.Errorf("empty report Text %q, want empty", got)
	}
	noRoutes := Compute(Inventory{Notes: []string{"nothing detected"}}, nil, Options{})
	md := noRoutes.Markdown(5)
	if !strings.Contains(md, "0 of 0 routes exercised\n") || !strings.Contains(md, "- nothing detected\n") {
		t.Errorf("empty inventory with a note should still render the note:\n%s", md)
	}
	if strings.Contains(md, "%") {
		t.Errorf("an empty inventory must not state a percentage:\n%s", md)
	}
}

// TestTextExact pins the terminal rendering of the same fixture as TestMarkdownExact.
func TestTextExact(t *testing.T) {
	inv := Inventory{
		Routes: []Route{
			{Kind: KindPage, Method: "GET", Pattern: "/", Source: "app", Framework: "nextapp"},
			{Kind: KindPage, Method: "GET", Pattern: "/a", Source: "app", Framework: "nextapp"},
			{Kind: KindPage, Method: "GET", Pattern: "/b", Source: "app", Framework: "nextapp"},
			{Kind: KindPage, Method: "GET", Pattern: "/c", Source: "app", Framework: "nextapp"},
			{Kind: KindAPI, Method: "GET", Pattern: "/api/x", Source: "app", Framework: "nextapp"},
			{Kind: KindCron, Method: "GET", Pattern: "/api/cron/digest", Source: "manifest:web", Framework: "manifest"},
		},
		Notes: []string{"inventory note"},
	}
	visits := []Visit{
		{Source: "workflow:home", Method: "GET", Path: "/", Observed: true},
		{Source: "load", Method: "GET", Path: "/api/x", Observed: true},
	}
	got := Compute(inv, visits, Options{}).Text(2)
	want := "Route coverage\n" +
		"  2 of 6 routes exercised (33%)\n" +
		"  Pages: 4 routes, 1 exercised, 0 targeted, 3 untouched\n" +
		"  API: 1 route, 1 exercised, 0 targeted, 0 untouched\n" +
		"  Cron: 1 route, 0 exercised, 0 targeted, 1 untouched\n" +
		"\n  Not exercised:\n" +
		"    Pages\n" +
		"      GET /a\n" +
		"      GET /b\n" +
		"      and 1 more\n" +
		"    Cron\n" +
		"      GET /api/cron/digest\n" +
		"\n  Covered by:\n" +
		"    Pages\n" +
		"      GET /: workflow:home\n" +
		"    API\n" +
		"      GET /api/x: load\n" +
		"\n  Notes:\n" +
		"    - inventory note\n" +
		"\nThis counts routes the run reached out of the routes found in the source. It does not say the routes were tested well, and routes that no detector can see are not counted.\n"
	if got != want {
		t.Errorf("Text mismatch\n got:\n%s\nwant:\n%s", got, want)
	}
	if strings.ContainsAny(got, "#|*") {
		t.Errorf("Text carries markdown syntax:\n%s", got)
	}
}

// TestShareInMarkdown checks that a route's production share is shown in the
// not-exercised list, so a reader sees what an untested route costs.
func TestShareInMarkdown(t *testing.T) {
	inv := Inventory{Routes: []Route{
		{Kind: KindPage, Method: "GET", Pattern: "/admin", Source: "app"},
		{Kind: KindPage, Method: "GET", Pattern: "/home", Source: "app"},
	}}
	profile := []ProfileRoute{{Method: "GET", Path: "/admin", Requests: 3}, {Method: "GET", Path: "/home", Requests: 1}}
	got := Compute(inv, nil, Options{Profile: profile}).Markdown(0)
	if !strings.Contains(got, "- `GET /admin` (75.0% of production requests)\n- `GET /home` (25.0% of production requests)\n") {
		t.Errorf("shares missing or misordered:\n%s", got)
	}
}
