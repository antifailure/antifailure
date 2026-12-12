package coverage

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// untouchedPage is an inventory page no run reached, which is the only kind of
// route DraftWorkflows drafts for.
func untouchedPage(pattern string) RouteStatus {
	return RouteStatus{
		Route:  Route{Kind: KindPage, Method: "GET", Pattern: pattern, Source: "app" + pattern + "/page.tsx", Framework: "nextapp"},
		Status: StatusUntouched,
	}
}

// draftsOf reduces drafts to the fields a test compares, in order.
func draftsOf(drafts []Draft) [][3]string {
	var out [][3]string
	for _, d := range drafts {
		out = append(out, [3]string{d.Workflow.Name, d.Workflow.StartPath, d.Group})
	}
	return out
}

// The grouping and ordering rules, on one inventory that exercises each of them:
// a group with three routes, groups of one, the home page, a dynamic-only group
// at the root and a dynamic-only group under a static segment. Non-pages and
// reached pages are in the input and must not appear in any group.
func TestDraftWorkflows_GroupingAndOrder(t *testing.T) {
	t.Parallel()
	routes := []RouteStatus{
		untouchedPage("/"),
		untouchedPage("/about"),
		untouchedPage("/pricing"),
		untouchedPage("/pricing/faq"),
		untouchedPage("/pricing/annual"),
		untouchedPage("/blog/[slug]"),
		untouchedPage("/blog/archive"),
		untouchedPage("/blog/rss"),
		untouchedPage("/contact"),
		untouchedPage("/dashboard"),
		untouchedPage("/dashboard/settings"),
		untouchedPage("/dashboard/billing"),
		untouchedPage("/[slug]"),
		untouchedPage("/posts/[id]"),
		{Route: Route{Kind: KindAPI, Method: "GET", Pattern: "/api/health"}, Status: StatusUntouched},
		{Route: Route{Kind: KindPage, Method: "GET", Pattern: "/reached"}, Status: StatusExercised},
	}

	got := DraftWorkflows(routes, nil, nil, "", 0)

	want := [][3]string{
		{"cover-blog", "/blog/rss", "blog"},
		{"cover-dashboard", "/dashboard", "dashboard"},
		{"cover-pricing", "/pricing", "pricing"},
		{"cover-about", "/about", "about"},
		{"cover-contact", "/contact", "contact"},
		{"cover-home", "/", "home"},
	}
	if gotDrafts := draftsOf(got.Drafts); !reflect.DeepEqual(gotDrafts, want) {
		t.Fatalf("drafts = %q, want %q", gotDrafts, want)
	}
	wantNotes := []string{
		"page group dynamic has only dynamic routes, which need an example id to open. Add a workflow for it by hand: /[slug]",
		"page group posts has only dynamic routes, which need an example id to open. Add a workflow for it by hand: /posts/[id]",
	}
	if !reflect.DeepEqual(got.Notes, wantNotes) {
		t.Errorf("notes = %q, want %q", got.Notes, wantNotes)
	}
	if got.Skipped != 0 {
		t.Errorf("Skipped = %d, want 0 with no limit", got.Skipped)
	}
	// Routes keeps every pattern the stub covers, dynamic included. The
	// description never offers a dynamic page for a visit.
	blog := got.Drafts[0]
	if !reflect.DeepEqual(blog.Routes, []string{"/blog/[slug]", "/blog/archive", "/blog/rss"}) {
		t.Errorf("blog routes = %q", blog.Routes)
	}
	if strings.Contains(blog.Workflow.Description, "[slug]") {
		t.Errorf("a dynamic page was offered to visit: %q", blog.Workflow.Description)
	}
}

func TestDraftWorkflows_LimitCountsWhatWasLeftOut(t *testing.T) {
	t.Parallel()
	routes := []RouteStatus{
		untouchedPage("/blog/archive"), untouchedPage("/blog/rss"), untouchedPage("/blog"),
		untouchedPage("/dashboard"), untouchedPage("/dashboard/settings"),
		untouchedPage("/pricing"),
		untouchedPage("/about"),
	}
	cases := []struct {
		name    string
		limit   int
		drafted []string
		skipped int
		note    string
	}{
		{"unlimited", 0, []string{"cover-blog", "cover-dashboard", "cover-about", "cover-pricing"}, 0, ""},
		{"two groups", 2, []string{"cover-blog", "cover-dashboard"}, 2, "2 more page groups have no workflow yet and were not drafted because of the limit"},
		{"one group", 1, []string{"cover-blog"}, 3, "3 more page groups have no workflow yet and were not drafted because of the limit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DraftWorkflows(routes, nil, nil, "", tc.limit)
			var names []string
			for _, d := range got.Drafts {
				names = append(names, d.Workflow.Name)
			}
			if !reflect.DeepEqual(names, tc.drafted) {
				t.Errorf("drafted %q, want %q", names, tc.drafted)
			}
			if got.Skipped != tc.skipped {
				t.Errorf("Skipped = %d, want %d", got.Skipped, tc.skipped)
			}
			if tc.note == "" {
				if len(got.Notes) != 0 {
					t.Errorf("notes = %q, want none", got.Notes)
				}
				return
			}
			if len(got.Notes) == 0 || got.Notes[len(got.Notes)-1] != tc.note {
				t.Errorf("notes = %q, want last note %q", got.Notes, tc.note)
			}
		})
	}
}

// An existing workflow is read, never changed, and never duplicated. Two ways to
// collide: the stub's name is taken, or a workflow already starts at the group's
// start path, with a trailing slash the comparison must ignore.
func TestDraftWorkflows_ExistingWorkflowsAreNeverOverwritten(t *testing.T) {
	t.Parallel()
	routes := []RouteStatus{
		untouchedPage("/about"),
		untouchedPage("/pricing"), untouchedPage("/pricing/faq"),
	}
	existing := []schema.Workflow{
		{Name: "cover-about", Description: "a person wrote this", StartPath: "/team", Expect: []string{"Our team"}},
		{Name: "sign-in", Description: "signs in", StartPath: "/pricing/", Tags: []string{"auth"}},
	}
	before := make([]schema.Workflow, len(existing))
	copy(before, existing)
	for i := range existing {
		before[i].Expect = append([]string(nil), existing[i].Expect...)
		before[i].Tags = append([]string(nil), existing[i].Tags...)
	}

	got := DraftWorkflows(routes, existing, nil, "", 0)

	if len(got.Drafts) != 0 {
		t.Fatalf("drafted %q, want nothing: both groups are covered", draftsOf(got.Drafts))
	}
	wantNotes := []string{
		"page group pricing already covered by workflow sign-in",
		"page group about not drafted: a workflow named cover-about already exists",
	}
	if !reflect.DeepEqual(got.Notes, wantNotes) {
		t.Errorf("notes = %q, want %q", got.Notes, wantNotes)
	}
	if !reflect.DeepEqual(existing, before) {
		t.Errorf("existing workflows changed:\n got %+v\nwant %+v", existing, before)
	}
}

// A persona is set only when the start path sits under a protected prefix, on a
// whole path segment: /dashboard covers /dashboard/x and not /dashboards.
func TestDraftWorkflows_PersonaOnlyUnderAProtectedPrefix(t *testing.T) {
	t.Parallel()
	routes := []RouteStatus{
		untouchedPage("/dashboard"), untouchedPage("/dashboard/settings"),
		untouchedPage("/dashboards"),
		untouchedPage("/pricing"),
	}
	protected := []string{"/dashboard"}

	cases := []struct {
		name       string
		persona    string
		personas   map[string]string
		wantSetFor []string
	}{
		{"persona named", "member", map[string]string{"cover-dashboard": "member"}, []string{"cover-dashboard"}},
		{"no persona declared", "", map[string]string{}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DraftWorkflows(routes, nil, protected, tc.persona, 0)
			set := map[string]string{}
			for _, d := range got.Drafts {
				if d.Workflow.Persona != "" {
					set[d.Workflow.Name] = d.Workflow.Persona
				}
			}
			if !reflect.DeepEqual(set, tc.personas) {
				t.Errorf("personas set = %v, want %v", set, tc.personas)
			}
		})
	}

	// The boundary, with a persona name available: /dashboards is not under
	// /dashboard, and /pricing is not protected.
	got := DraftWorkflows(routes, nil, protected, "member", 0)
	for _, d := range got.Drafts {
		switch d.Workflow.StartPath {
		case "/dashboard":
			if d.Workflow.Persona != "member" {
				t.Errorf("/dashboard persona = %q, want member", d.Workflow.Persona)
			}
		case "/dashboards", "/pricing":
			if d.Workflow.Persona != "" {
				t.Errorf("%s persona = %q, want none", d.Workflow.StartPath, d.Workflow.Persona)
			}
		}
	}
}

// Two groups that slug to the same name get numbered names, and a number that
// is already taken is skipped over.
func TestDraftWorkflows_SlugCollisionsAreNumbered(t *testing.T) {
	t.Parallel()
	routes := []RouteStatus{
		untouchedPage("/foo_bar"),
		untouchedPage("/foo-bar"),
		untouchedPage("/Foo Bar"),
	}
	got := DraftWorkflows(routes, nil, nil, "", 0)
	var names []string
	for _, d := range got.Drafts {
		names = append(names, d.Workflow.Name)
	}
	// "/Foo Bar" is not a page the inventory would emit, but the slug rule must
	// still hold for any group name a framework hands over.
	want := []string{"cover-foo-bar", "cover-foo-bar-2", "cover-foo-bar-3"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("names = %q, want %q", names, want)
	}
}

// The description names up to six other static pages, then says how many more,
// and says nothing about a dynamic page it cannot open.
func TestDraftWorkflows_DescriptionTruncatesThePatternList(t *testing.T) {
	t.Parallel()
	routes := []RouteStatus{untouchedPage("/docs")}
	for _, c := range "abcdefghi" {
		routes = append(routes, untouchedPage("/docs/"+string(c)))
	}
	routes = append(routes, untouchedPage("/docs/[slug]"))

	got := DraftWorkflows(routes, nil, nil, "", 0)
	if len(got.Drafts) != 1 {
		t.Fatalf("drafts = %d, want 1", len(got.Drafts))
	}
	want := "DRAFT for review, not a tested workflow. Open /docs, then visit the other pages in this group (/docs/a, /docs/b, /docs/c, /docs/d, /docs/e, /docs/f, and 3 more). Check that each loads without an error and shows what a visitor would expect. Edit this text to say what a person should be able to do here, and fill in expect before relying on it."
	if got := got.Drafts[0].Workflow.Description; got != want {
		t.Errorf("description\n got %q\nwant %q", got, want)
	}
}

// A group whose only static page is its start path says so, and does not invite
// a visit to any other page.
func TestDraftWorkflows_SinglePageDescription(t *testing.T) {
	t.Parallel()
	got := DraftWorkflows([]RouteStatus{untouchedPage("/about")}, nil, nil, "", 0)
	want := "DRAFT for review, not a tested workflow. Open /about. Check that it loads without an error and shows what a visitor would expect. Edit this text to say what a person should be able to do here, and fill in expect before relying on it."
	if len(got.Drafts) != 1 || got.Drafts[0].Workflow.Description != want {
		t.Fatalf("description = %q, want %q", got.Drafts[0].Workflow.Description, want)
	}
}

// Every stub has the same shape: a draft tag, no expect for a person to find
// already written, and the fields the manifest reads.
func TestDraftWorkflows_StubShape(t *testing.T) {
	t.Parallel()
	got := DraftWorkflows([]RouteStatus{untouchedPage("/pricing"), untouchedPage("/pricing/faq")}, nil, nil, "", 0)
	if len(got.Drafts) != 1 {
		t.Fatalf("drafts = %d, want 1", len(got.Drafts))
	}
	w := got.Drafts[0].Workflow
	if w.Expect != nil {
		t.Errorf("expect = %q, want nil so the person writes it", w.Expect)
	}
	if !reflect.DeepEqual(w.Tags, []string{"draft", "coverage"}) {
		t.Errorf("tags = %q", w.Tags)
	}
	if w.Persona != "" || w.Surface != "" || w.Budget != nil {
		t.Errorf("unexpected fields set: persona %q surface %q", w.Persona, w.Surface)
	}
	if !strings.HasPrefix(w.Description, "DRAFT for review, not a tested workflow.") {
		t.Errorf("description lacks the draft marker: %q", w.Description)
	}
}

// Drafting the same input twice gives the same output, in the same order.
func TestDraftWorkflows_IsDeterministic(t *testing.T) {
	t.Parallel()
	routes := []RouteStatus{
		untouchedPage("/a"), untouchedPage("/b/x"), untouchedPage("/b"), untouchedPage("/c/[id]"),
		untouchedPage("/dashboard"), untouchedPage("/dashboard/x"), untouchedPage("/foo_bar"), untouchedPage("/foo-bar"),
	}
	existing := []schema.Workflow{{Name: "sign-up", StartPath: "/a"}}
	first := DraftWorkflows(routes, existing, []string{"/dashboard"}, "member", 3)
	for i := 0; i < 20; i++ {
		again := DraftWorkflows(routes, existing, []string{"/dashboard"}, "member", 3)
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d differs:\n got %+v\nwant %+v", i, again, first)
		}
	}
}

func TestProtectedPrefixes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		fixture  string
		prefixes []string
		note     string
	}{
		{"matcher array with wildcards and groups", "middleware-array", []string{"/account", "/admin", "/dashboard"}, ""},
		{"single string matcher", "middleware-string", []string{"/settings"}, ""},
		{"negative lookahead catch-all is noted", "middleware-catchall", nil, catchAllNote},
		{"no middleware file is not an error", "middleware-none", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			prefixes, note := ProtectedPrefixes(filepath.Join("testdata", tc.fixture))
			if !reflect.DeepEqual(prefixes, tc.prefixes) {
				t.Errorf("prefixes = %q, want %q", prefixes, tc.prefixes)
			}
			if note != tc.note {
				t.Errorf("note = %q, want %q", note, tc.note)
			}
		})
	}
}

// A matcher that starts with a wildcard covers the whole site, so it is noted as
// a catch-all rather than read as a prefix. A literal "/" covers only the home
// page and is ignored.
func TestProtectedPrefixes_WildcardFromTheRootAndLiteralRoot(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		source   string
		prefixes []string
		note     string
	}{
		{"wildcard from root", `export const config = { matcher: "/:path*" }`, nil, catchAllNote},
		{"literal root ignored", `export const config = { matcher: ['/', '/pricing'] }`, []string{"/pricing"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "middleware.ts"), tc.source)
			prefixes, note := ProtectedPrefixes(dir)
			if !reflect.DeepEqual(prefixes, tc.prefixes) || note != tc.note {
				t.Errorf("got %q %q, want %q %q", prefixes, note, tc.prefixes, tc.note)
			}
		})
	}
}

// A monorepo keeps its middleware one level down, in the app that serves it.
func TestProtectedPrefixes_FindsMonorepoMiddleware(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "apps", "web", "middleware.ts"),
		`export const config = { matcher: ['/workspace/:path*'] }`)
	writeFile(t, filepath.Join(dir, "node_modules", "middleware.ts"),
		`export const config = { matcher: ['/wrong'] }`)
	prefixes, note := ProtectedPrefixes(dir)
	if !reflect.DeepEqual(prefixes, []string{"/workspace"}) || note != "" {
		t.Errorf("got %q %q, want [/workspace] empty", prefixes, note)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
