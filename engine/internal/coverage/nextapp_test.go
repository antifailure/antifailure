package coverage

import (
	"path/filepath"
	"testing"
)

// TestNextAppFixtures runs every detector over each fixture tree. Detecting the
// whole default set, rather than one detector, also shows that a fixture for one
// framework yields nothing from another.
func TestNextAppFixtures(t *testing.T) {
	tests := []struct {
		name     string
		fixture  string
		want     []string
		notes    []string
		detected []string
	}{
		{
			name:    "basic app with pages and handlers",
			fixture: "nextapp-basic",
			want: []string{
				"api GET /api/health app/api/health/route.ts",
				"api GET /api/users app/api/users/route.ts",
				"api POST /api/users app/api/users/route.ts",
				"page GET / app/page.tsx",
				"page GET /about app/about/page.tsx",
				"page GET /blog/[slug] app/blog/[slug]/page.tsx",
			},
			detected: []string{"next-app"},
		},
		{
			name:    "awkward app: groups, slots, intercepts, catch-alls, src variant",
			fixture: "nextapp-awkward",
			want: []string{
				"api ANY /api/ping app/api/ping/route.ts",
				"page GET / app/page.tsx",
				"page GET /docs/[...slug] app/docs/[...slug]/page.tsx",
				"page GET /feed app/feed/page.tsx",
				"page GET /photo/[id] app/photo/[id]/page.tsx",
				"page GET /pricing app/(marketing)/pricing/page.tsx",
				"page GET /shop/[[...slug]] app/shop/[[...slug]]/page.tsx",
				"page GET /team src/app/team/page.tsx",
			},
			notes: []string{
				"skipped parallel route slot app/feed/@modal",
				"skipped intercepting route app/feed/(.)photo",
				"app/api/ping/route.ts exports no HTTP method",
			},
			detected: []string{"next-app"},
		},
		{
			name:    "pages router",
			fixture: "nextpages",
			want: []string{
				"api ANY /api/hello pages/api/hello.ts",
				"page GET / pages/index.tsx",
				"page GET /posts pages/posts/index.tsx",
				"page GET /posts/[id] pages/posts/[id].tsx",
			},
			notes: []string{
				"pages/_app.tsx is present but is not a route",
				"pages/_document.tsx is present but is not a route",
				"pages/404.tsx is present but is not a route",
			},
			detected: []string{"next-pages"},
		},
		{
			name:    "monorepo app with its own next dependency, beside one that is not Next",
			fixture: "monorepo",
			want: []string{
				"page GET / apps/web/app/page.tsx",
			},
			notes: []string{
				"skipped apps/docs/app",
			},
			detected: []string{"next-app"},
		},
		{
			name:    "app directory that is not a Next project",
			fixture: "not-next",
			want:    nil,
			notes: []string{
				"skipped app",
				"no supported framework was detected under",
			},
			detected: nil,
		},
		{
			name:     "next.config beside the app directory is enough without a package.json",
			fixture:  "nextconfig-only",
			want:     []string{"page GET / app/page.tsx"},
			detected: []string{"next-app"},
		},
		{
			name:     "empty directory",
			fixture:  "empty",
			want:     nil,
			notes:    []string{"no supported framework was detected under"},
			detected: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inv := Enumerate(filepath.Join("testdata", tc.fixture), nil, DefaultDetectors()...)
			checkLines(t, lines(inv.Routes), tc.want)
			checkNotes(t, inv.Notes, tc.notes)
			checkDetected(t, inv.Detected, tc.detected)
		})
	}
}

// TestNextAppSourceIsForwardSlashRelative pins the Source form for a nested
// route: relative to the root, with forward slashes on every platform.
func TestNextAppSourceIsForwardSlashRelative(t *testing.T) {
	inv := Enumerate(filepath.Join("testdata", "monorepo"), nil, NextApp{})
	if len(inv.Routes) != 1 {
		t.Fatalf("want one route, got %q", lines(inv.Routes))
	}
	if got := inv.Routes[0].Source; got != "apps/web/app/page.tsx" {
		t.Errorf("source: got %q, want %q", got, "apps/web/app/page.tsx")
	}
}

// TestRouteExportMethods covers the three export shapes Next accepts, the
// comment stripping, and the word boundary that keeps a longer identifier from
// counting as a method.
func TestRouteExportMethods(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{"exported async function", "export async function GET(req) {}", []string{"GET"}},
		{"exported plain function", "export function POST() {}", []string{"POST"}},
		{"exported const", "export const DELETE = handler", []string{"DELETE"}},
		{"export list with alias", "export { handler as GET, handler as PUT }", []string{"GET", "PUT"}},
		{"bare name in export list", "export { GET }", []string{"GET"}},
		{"canonical order regardless of source order", "export const POST = a\nexport async function GET() {}", []string{"GET", "POST"}},
		{"duplicates collapse", "export function GET() {}\nexport const GET = 1", []string{"GET"}},
		{"longer identifier is not a method", "export const GETTER = 1\nexport function GETALL() {}", nil},
		{"helper with no method", "export function helper() { return 1 }", nil},
		{"commented-out handler is not counted", "// export async function GET() {}\n/* export const POST = 1 */", nil},
		{"default export object is not an export list", "export default { GET: 1 }", nil},
		{"lowercase verb is not a method", "export function get() {}", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := routeExportMethods(tc.src)
			if !slicesEqual(got, tc.want) {
				t.Errorf("routeExportMethods:\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

// slicesEqual compares two string slices, with nil and empty treated as equal.
func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
