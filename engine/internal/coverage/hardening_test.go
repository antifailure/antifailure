package coverage

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Named tests for the coverage hardening pass. Each item of the brief has at
// least one test here, and the test names are the ones the report cites.

// writeNextRoot makes a project root that Next detects, with package.json naming
// next, and returns the root.
func writeNextRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "package.json"), `{"dependencies":{"next":"14.2.0"}}`)
	return root
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNamesKeepsTablesApart(t *testing.T) {
	for want, names := range map[string][]string{
		`orders, Order, Größe, v1.0-old, a$1`:                     {"orders", "Order", "Größe", "v1.0-old", "a$1"},
		`"a, b", " orders", "two words", "", "...", "say \"hi\""`: {"a, b", " orders", "two words", "", "...", `say "hi"`},
		"": nil,
	} {
		if got := Names(names); got != want {
			t.Errorf("Names(%q) is %s, want %s", names, got, want)
		}
	}
}

func TestSplitNamesReadsBackWhatNamesJoined(t *testing.T) {
	for _, names := range [][]string{
		{"orders"}, {"orders", "v1.0-old"},
		{"customers", "lines, old", `say "hi"`, "a, b", "two words", " x", `back\slash`, "line\nbreak", ""},
	} {
		if got := SplitNames(Names(names)); !slices.Equal(got, names) {
			t.Errorf("SplitNames(%s) is %q, want %q", Names(names), got, names)
		}
	}
	// What is no list of Names is still cut at its commas, and nothing of it is lost.
	for joined, want := range map[string][]string{
		"":                 {""},
		`"open, orders`:    {`"open`, "orders"},
		`"a"b, orders`:     {`"a"b`, "orders"},
		"`a, b`, 'c', two": {"`a", "b`", "'c'", "two"},
	} {
		if got := SplitNames(joined); !slices.Equal(got, want) {
			t.Errorf("SplitNames(%s) is %q, want %q", joined, got, want)
		}
	}
}

// TestSanitizeControlCharactersAndCap covers item 1: every control and bidi
// character becomes a space, runs collapse, and the value is capped.
func TestSanitizeControlCharactersAndCap(t *testing.T) {
	got := Sanitize("a\x1b[31mred\x1b[0m\r\nb\u202Ec\u2066d\u200Be\u0085f\tg")
	for _, bad := range []string{"\x1b", "\r", "\n", "\t", "\u202E", "\u2066", "\u200B", "\u0085"} {
		if strings.Contains(got, bad) {
			t.Errorf("Sanitize kept %q: %q", bad, got)
		}
	}
	if strings.Contains(got, "  ") {
		t.Errorf("Sanitize left a run of spaces: %q", got)
	}
	long := Sanitize(strings.Repeat("x", 500))
	if n := len([]rune(long)); n != sanitizeMaxRunes {
		t.Errorf("capped length = %d runes, want %d", n, sanitizeMaxRunes)
	}
	if !strings.HasSuffix(long, ellipsis) {
		t.Errorf("a cut value must end with an ellipsis: %q", long[len(long)-5:])
	}
}

// TestSanitizeNoEscapeOrNewlineInReportText covers item 1 at the output: a note
// and a route path with ESC, CR and LF print with no such character inside the
// item, on the terminal and in the Markdown.
func TestSanitizeNoEscapeOrNewlineInReportText(t *testing.T) {
	const hostile = "\x1b[31mred\x1b[0m\r\nfake line"
	inv := Inventory{
		Routes: []Route{{Kind: KindPage, Method: "GET", Pattern: "/p" + hostile, Source: "app/p/page.tsx"}},
		Notes:  []string{"note " + hostile},
	}
	rep := Compute(inv, nil, Options{})
	for name, out := range map[string]string{"text": rep.Text(0), "markdown": rep.Markdown(0)} {
		if strings.Contains(out, "\x1b") || strings.Contains(out, "\r") {
			t.Errorf("%s output kept an escape or carriage return:\n%q", name, out)
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "fake line") && !strings.Contains(line, "red") {
				t.Errorf("%s output broke the item across lines: %q", name, line)
			}
		}
	}
}

// TestMatchTokenSegmentNeverStatic covers item 4(a): a :token segment matches a
// dynamic segment and a catch-all, and never a static one.
func TestMatchTokenSegmentNeverStatic(t *testing.T) {
	routes := []Route{
		{Kind: KindPage, Method: "GET", Pattern: "/a/[id]"},
		{Kind: KindPage, Method: "GET", Pattern: "/a/static"},
		{Kind: KindPage, Method: "GET", Pattern: "/b/[...rest]"},
	}
	if got := matchedPattern(routes, "GET", "/a/:token"); got != "/a/[id]" {
		t.Errorf(":token on /a/[id]: got %q", got)
	}
	if got := matchedPattern(routes, "GET", "/a/:token"); got == "/a/static" {
		t.Errorf(":token matched the static route")
	}
	if got := matchedPattern(routes, "GET", "/b/:token/:token"); got != "/b/[...rest]" {
		t.Errorf(":token through a catch-all: got %q", got)
	}
	// A static route that is literally named :token is never taken by a request
	// that carries a minted value in that position.
	literal := []Route{{Kind: KindPage, Method: "GET", Pattern: "/c/:token"}}
	if got := matchedPattern(literal, "GET", "/c/:token"); got != "" {
		t.Errorf(":token matched a static route named :token: %q", got)
	}
}

// TestMatchNormalizesQueryFragmentAndHost covers item 4(b): the query and the
// fragment are removed first, a protocol-relative value keeps only its path, and
// an encoded absolute URL in a query never becomes the path.
func TestMatchNormalizesQueryFragmentAndHost(t *testing.T) {
	routes := []Route{
		{Kind: KindPage, Method: "GET", Pattern: "/login"},
		{Kind: KindPage, Method: "GET", Pattern: "/admin"},
		{Kind: KindPage, Method: "GET", Pattern: "/x"},
	}
	cases := map[string]string{
		"/login?next=https://h/admin":            "/login",
		"//host/x":                               "/x",
		"/login?next=https%3A%2F%2Fh%2Fadmin":    "/login",
		"https://evil.example/login?next=/admin": "/login",
	}
	for raw, want := range cases {
		if got := matchedPattern(routes, "GET", raw); got != want {
			t.Errorf("%q: matched %q, want %q", raw, got, want)
		}
	}
	if got := matchedPattern(routes, "GET", "/login?next=https://h/admin"); got == "/admin" {
		t.Errorf("a URL inside the query matched /admin")
	}
	if got := matchedPattern([]Route{{Kind: KindPage, Method: "GET", Pattern: "/a"}}, "GET", "/a#https://h/b"); got != "/a" {
		t.Errorf("/a#https://h/b: matched %q, want /a", got)
	}
}

// TestCatchAllMatchesInTimeLimit covers item 4(c): a pattern with several
// catch-alls against a long path finishes quickly, because each state is
// computed once.
func TestCatchAllMatchesInTimeLimit(t *testing.T) {
	route := Route{Kind: KindPage, Method: "GET", Pattern: "/[...a]/[...b]/[...c]/[...d]/x"}
	path := "/" + strings.TrimSuffix(strings.Repeat("s/", 60), "/")
	start := time.Now()
	if route.Matches("GET", path) {
		t.Fatalf("the path does not end in x and must not match")
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("matching took %v, want under 50ms", elapsed)
	}
	// A pattern with many catch-alls, which no split enumeration could finish.
	stress := Route{Kind: KindPage, Method: "GET", Pattern: "/" + strings.TrimSuffix(strings.Repeat("[...c]/", 12), "/") + "/x"}
	start = time.Now()
	stress.Matches("GET", path+"/y")
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("stress pattern took %v, want under 50ms", elapsed)
	}
}

// TestCatchAllNotFinalMatchesNothing covers item 4(c): a catch-all that is not
// the last segment takes no request.
func TestCatchAllNotFinalMatchesNothing(t *testing.T) {
	r := Route{Kind: KindPage, Method: "GET", Pattern: "/[...a]/x"}
	if r.Matches("GET", "/one/x") {
		t.Errorf("a catch-all that is not final matched a request")
	}
}

// TestLargeInventoryDoesNotPanic covers item 4(c) and the route cap: a 100000
// route inventory is cut to maxRoutes with one note and does not panic.
func TestLargeInventoryDoesNotPanic(t *testing.T) {
	routes := make([]Route, 0, 100000)
	for i := 0; i < 100000; i++ {
		routes = append(routes, Route{Kind: KindAPI, Method: "GET", Pattern: fmt.Sprintf("/r%d", i), Source: "gen.ts"})
	}
	inv := Enumerate(t.TempDir(), nil, bigDetector{routes: routes})
	if len(inv.Routes) != maxRoutes {
		t.Fatalf("kept %d routes, want %d", len(inv.Routes), maxRoutes)
	}
	noted := 0
	for _, n := range inv.Notes {
		if strings.Contains(n, "more than") && strings.Contains(n, "routes") {
			noted++
		}
	}
	if noted != 1 {
		t.Errorf("want one cap note, got %d in %v", noted, inv.Notes)
	}
	_ = Compute(inv, []Visit{{Method: "GET", Path: "/r5", Observed: true}}, Options{})
}

// bigDetector returns a fixed set of routes, for the cap test.
type bigDetector struct{ routes []Route }

func (bigDetector) Name() string { return "big" }
func (d bigDetector) Detect(string) ([]Route, []string, bool, error) {
	return d.routes, nil, true, nil
}

// TestSymlinkedAppDirOutsideRootIsRefused covers item 5: an app directory that
// is a symlink to a directory outside the project yields no routes and a note.
func TestSymlinkedAppDirOutsideRootIsRefused(t *testing.T) {
	root := writeNextRoot(t)
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "page.tsx"), "export default function P() { return null }\n")
	if err := os.Symlink(outside, filepath.Join(root, "app")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	inv := Enumerate(root, nil, NextApp{})
	if len(inv.Routes) != 0 {
		t.Errorf("routes read through an outside symlink: %v", lines(inv.Routes))
	}
	if !containsNote(inv.Notes, "resolves outside the project") {
		t.Errorf("no note for the refused app directory: %v", inv.Notes)
	}
}

// TestSymlinkedOpenAPIOutsideRootIsRefused covers item 5: an openapi.yaml that is
// a symlink to a file outside the project is refused.
func TestSymlinkedOpenAPIOutsideRootIsRefused(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "spec.yaml")
	writeTestFile(t, outside, "paths:\n  /x:\n    get: {}\n")
	if err := os.Symlink(outside, filepath.Join(root, "openapi.yaml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	inv := Enumerate(root, nil, OpenAPI{})
	if len(inv.Routes) != 0 {
		t.Errorf("a symlinked document was read: %v", lines(inv.Routes))
	}
	if !containsNote(inv.Notes, "openapi.yaml could not be read") {
		t.Errorf("no note for the refused document: %v", inv.Notes)
	}
}

// TestOversizedOpenAPIIsRefused covers item 5: a 5 MiB document is refused with
// a note and nothing is parsed from it.
func TestOversizedOpenAPIIsRefused(t *testing.T) {
	root := t.TempDir()
	body := "paths:\n  /x:\n    get: {}\n# " + strings.Repeat("p", 5<<20) + "\n"
	writeTestFile(t, filepath.Join(root, "openapi.yaml"), body)
	inv := Enumerate(root, nil, OpenAPI{})
	if len(inv.Routes) != 0 {
		t.Errorf("an oversized document contributed routes: %v", lines(inv.Routes))
	}
	if !containsNote(inv.Notes, "openapi.yaml could not be read") {
		t.Errorf("no note for the oversized document: %v", inv.Notes)
	}
}

// TestOpenAPIParseErrorDoesNotLeakText covers item 5: a parse error whose text
// holds a secret-looking string does not put that string in a note.
func TestOpenAPIParseErrorDoesNotLeakText(t *testing.T) {
	root := t.TempDir()
	secret := "sk_live_" + strings.Repeat("Q9", 40)
	writeTestFile(t, filepath.Join(root, "openapi.yaml"), "paths: [ "+secret+" : : \n  - {\n")
	inv := Enumerate(root, nil, OpenAPI{})
	for _, n := range inv.Notes {
		if strings.Contains(n, secret) || strings.Contains(n, "Q9Q9") {
			t.Errorf("a parse error leaked into a note: %q", n)
		}
	}
	if !containsNote(inv.Notes, "openapi.yaml could not be parsed") {
		t.Errorf("no parse note: %v", inv.Notes)
	}
}

// TestOpenAPIOperationCap covers item 5: a document past 20000 operations keeps
// 20000 and says so once.
func TestOpenAPIOperationCap(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	b.WriteString("paths:\n")
	for i := 0; i < maxOperations+1; i++ {
		fmt.Fprintf(&b, "  /p%d:\n    get: {}\n", i)
	}
	writeTestFile(t, filepath.Join(root, "openapi.yaml"), b.String())
	inv := Enumerate(root, nil, OpenAPI{})
	if len(inv.Routes) != maxOperations {
		t.Errorf("kept %d operations, want %d", len(inv.Routes), maxOperations)
	}
	if !containsNote(inv.Notes, "more than 20000 operations") {
		t.Errorf("no cap note: %v", inv.Notes)
	}
}

// TestOpenAPIParameterNamesCannotBeCatchAll covers item 6: a parameter written
// {...rest} becomes one dynamic segment, and it matches one segment only.
func TestOpenAPIParameterNamesCannotBeCatchAll(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "openapi.yaml"), "paths:\n  /x/{...rest}:\n    get: {}\n")
	inv := Enumerate(root, nil, OpenAPI{})
	if len(inv.Routes) != 1 {
		t.Fatalf("routes: %v", lines(inv.Routes))
	}
	p := inv.Routes[0].Pattern
	if p != "/x/[_rest]" {
		t.Errorf("pattern = %q, want /x/[_rest]", p)
	}
	if inv.Routes[0].Matches("GET", "/x/a/b") {
		t.Errorf("the escaped parameter matched two segments")
	}
	if !inv.Routes[0].Matches("GET", "/x/a") {
		t.Errorf("the escaped parameter did not match one segment")
	}
}

func matchedPattern(routes []Route, method, path string) string {
	idx := Match(routes, method, path)
	if len(idx) == 0 {
		return ""
	}
	return routes[idx[0]].Pattern
}

func containsNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

func TestRoutesWithControlCharactersAreLeftOutOfTheInventory(t *testing.T) {
	det := fakeDetector{name: "fake", found: true, routes: []Route{
		{Kind: KindPage, Method: "GET", Pattern: "/ok", Source: "a"},
		{Kind: KindPage, Method: "GET", Pattern: "/bad\x1b[31m\nworkflows:", Source: "b"},
	}}
	inv := Enumerate(t.TempDir(), nil, det)
	if len(inv.Routes) != 1 || inv.Routes[0].Pattern != "/ok" {
		t.Fatalf("routes = %+v", inv.Routes)
	}
	found := false
	for _, n := range inv.Notes {
		if strings.Contains(n, "control character") && !strings.ContainsAny(n, "\x1b\n") {
			found = true
		}
	}
	if !found {
		t.Fatalf("notes = %q", inv.Notes)
	}
}
