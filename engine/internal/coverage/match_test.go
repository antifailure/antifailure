package coverage

import (
	"path/filepath"
	"testing"
)

// matchRoutes is one inventory for the request cases below. The dynamic and
// catch-all routes come before the static ones they must lose to, so a Match that
// returned the first route in index order would fail the specificity cases.
var matchRoutes = []Route{
	{Kind: KindPage, Method: "GET", Pattern: "/docs/[...slug]"},   // 0
	{Kind: KindPage, Method: "GET", Pattern: "/docs/[id]"},        // 1
	{Kind: KindPage, Method: "GET", Pattern: "/docs/intro"},       // 2
	{Kind: KindPage, Method: "GET", Pattern: "/posts/[id]"},       // 3
	{Kind: KindPage, Method: "GET", Pattern: "/posts/new"},        // 4
	{Kind: KindPage, Method: "GET", Pattern: "/shop/[[...slug]]"}, // 5
	{Kind: KindAPI, Method: MethodANY, Pattern: "/api/echo"},      // 6
	{Kind: KindPage, Method: "GET", Pattern: "/"},                 // 7
	{Kind: KindPage, Method: "GET", Pattern: "/guide/[...rest]"},  // 8
	{Kind: KindPage, Method: "GET", Pattern: "/guide/[id]"},       // 9
}

// TestMatch is the request-to-route table. Each row is one request a test run
// might have made and the index of the single route Next would resolve it to, or
// -1 for none.
func TestMatch(t *testing.T) {
	tests := []struct {
		name   string
		method string
		url    string
		want   int
	}{
		{"static beats dynamic", "GET", "/posts/new", 4},
		{"dynamic when no static", "GET", "/posts/42", 3},
		{"static beats catch-all", "GET", "/docs/intro", 2},
		{"dynamic beats catch-all", "GET", "/docs/other", 1},
		{"catch-all takes one or more", "GET", "/docs/a/b", 0},
		{"catch-all needs one segment", "GET", "/docs", -1},
		{"dynamic beats an earlier catch-all", "GET", "/guide/x", 9},
		{"catch-all takes the rest when dynamic cannot", "GET", "/guide/x/y", 8},
		{"optional catch-all takes zero", "GET", "/shop", 5},
		{"optional catch-all takes many", "GET", "/shop/a/b", 5},
		{"trailing slash is the same request", "GET", "/posts/42/", 3},
		{"static with trailing slash", "GET", "/posts/new/", 4},
		{"host, query and fragment are stripped", "GET", "https://example.com/posts/42?tab=1#top", 3},
		{"query on the root", "GET", "/?q=1", 7},
		{"empty path is the root", "GET", "", 7},
		{"root", "GET", "/", 7},
		{"ANY matches a GET", "GET", "/api/echo", 6},
		{"ANY matches a POST", "POST", "/api/echo", 6},
		{"ANY matches a DELETE", "DELETE", "/api/echo", 6},
		{"method must match a GET route", "POST", "/posts/42", -1},
		{"HEAD is not GET", "HEAD", "/posts/42", -1},
		{"case-sensitive static", "GET", "/Posts/new", -1},
		{"extra segment is a miss", "GET", "/posts/42/extra", -1},
		{"empty middle segment is a miss", "GET", "/posts//42", -1},
		{"unknown path is a miss", "GET", "/missing", -1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			checkMatch(t, matchRoutes, tc.method, tc.url, tc.want)
		})
	}
}

// checkMatch requires Match to return exactly the wanted index, or nothing when
// the wanted index is -1, and never more than one route.
func checkMatch(t *testing.T, routes []Route, method, url string, want int) {
	t.Helper()
	got := Match(routes, method, url)
	if want < 0 {
		if len(got) != 0 {
			t.Errorf("%s %s: got %v, want no route", method, url, got)
		}
		return
	}
	if len(got) != 1 || got[0] != want {
		t.Errorf("%s %s: got %v, want [%d] (%s)", method, url, got, want, routes[want].Pattern)
	}
}

// TestMatchOptionalAndCatchAllOrder pins the order between two catch-alls and
// the zero-segment cases that need their own inventory to be unambiguous.
func TestMatchOptionalAndCatchAllOrder(t *testing.T) {
	// The optional catch-all comes first, so a first-match answer would pick it.
	routes := []Route{
		{Kind: KindPage, Method: "GET", Pattern: "/shop/[[...slug]]"},
		{Kind: KindPage, Method: "GET", Pattern: "/shop/[...rest]"},
	}
	checkMatch(t, routes, "GET", "/shop/a", 1)
	checkMatch(t, routes, "GET", "/shop", 0)
	checkMatch(t, routes, "GET", "/", -1)

	// With only the optional catch-all, the bare segment is the zero case.
	only := []Route{{Kind: KindPage, Method: "GET", Pattern: "/shop/[[...slug]]"}}
	checkMatch(t, only, "GET", "/shop", 0)
	checkMatch(t, only, "GET", "/shop/x/y", 0)
}

// TestMatchPrefersStaticSegmentsLeftToRight pins that the first place two
// patterns differ decides the comparison, even when a later segment would favour
// the other route.
func TestMatchPrefersStaticSegmentsLeftToRight(t *testing.T) {
	routes := []Route{
		{Kind: KindPage, Method: "GET", Pattern: "/[a]/static"},
		{Kind: KindPage, Method: "GET", Pattern: "/static/[b]"},
	}
	// /static/static matches both. The static first segment wins, because it is
	// the first place they differ.
	checkMatch(t, routes, "GET", "/static/static", 1)
}

// TestMatchTieBreaks pins the three rules for routes equally specific: an exact
// method beats ANY, a handler beats a cron on the same path, and the earlier
// index wins otherwise.
func TestMatchTieBreaks(t *testing.T) {
	t.Run("exact method beats ANY", func(t *testing.T) {
		routes := []Route{
			{Kind: KindAPI, Method: MethodANY, Pattern: "/x"},
			{Kind: KindPage, Method: "GET", Pattern: "/x"},
		}
		checkMatch(t, routes, "GET", "/x", 1)
		checkMatch(t, routes, "POST", "/x", 0)
	})
	t.Run("handler beats cron on the same path", func(t *testing.T) {
		routes := []Route{
			{Kind: KindCron, Method: "POST", Pattern: "/api/cron"},
			{Kind: KindAPI, Method: "POST", Pattern: "/api/cron"},
		}
		checkMatch(t, routes, "POST", "/api/cron", 1)
	})
	t.Run("earlier index wins when nothing else separates them", func(t *testing.T) {
		routes := []Route{
			{Kind: KindAPI, Method: "GET", Pattern: "/x", Source: "a"},
			{Kind: KindPage, Method: "GET", Pattern: "/x", Source: "b"},
		}
		checkMatch(t, routes, "GET", "/x", 0)
	})
}

// TestProcessCronNeverMatches pins that a process cron's pattern, which is not a
// path, is unreachable by any request, including one that spells it out.
func TestProcessCronNeverMatches(t *testing.T) {
	routes := []Route{{Kind: KindCron, Method: "EXEC", Pattern: "cron:reindex"}}
	checkMatch(t, routes, "GET", "/cron:reindex", -1)
	checkMatch(t, routes, "EXEC", "cron:reindex", -1)
}

// TestRouteMatchesAgreesWithMatch pins that the single-route method and the
// inventory function answer the same question for one route.
func TestRouteMatchesAgreesWithMatch(t *testing.T) {
	r := Route{Kind: KindPage, Method: "GET", Pattern: "/posts/[id]"}
	if !r.Matches("GET", "https://h.example/posts/7/?x=1") {
		t.Error("Matches: a request with host, slash and query should match")
	}
	if r.Matches("POST", "/posts/7") {
		t.Error("Matches: a GET route must not match a POST")
	}
	if r.Matches("GET", "/posts") {
		t.Error("Matches: a dynamic segment needs a value")
	}
}

// TestMatchGroupRemovedFromPattern runs the matcher against the awkward fixture's
// real inventory. A route group is not part of the URL, so /pricing is the page
// and /marketing/pricing is nothing.
func TestMatchGroupRemovedFromPattern(t *testing.T) {
	inv := Enumerate(filepath.Join("testdata", "nextapp-awkward"), nil, NextApp{})

	checkMatchInventory(t, inv.Routes, "GET", "/pricing", "/pricing")
	checkMatchInventory(t, inv.Routes, "GET", "/marketing/pricing", "")
	checkMatchInventory(t, inv.Routes, "GET", "/photo/9", "/photo/[id]")
	checkMatchInventory(t, inv.Routes, "GET", "/feed/photo/9", "")
	checkMatchInventory(t, inv.Routes, "GET", "/api/ping", "/api/ping")
	checkMatchInventory(t, inv.Routes, "POST", "/api/ping", "/api/ping")
}

// checkMatchInventory requires the request to land on the route with the wanted
// pattern, or on nothing when want is empty.
func checkMatchInventory(t *testing.T, routes []Route, method, url, want string) {
	t.Helper()
	got := Match(routes, method, url)
	if want == "" {
		if len(got) != 0 {
			t.Errorf("%s %s: got %q, want nothing", method, url, routes[got[0]].Pattern)
		}
		return
	}
	if len(got) != 1 || routes[got[0]].Pattern != want {
		t.Errorf("%s %s: got %v, want pattern %q", method, url, got, want)
	}
}
