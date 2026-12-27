package coverage

import (
	"strings"
	"testing"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// TestManifestRoutes covers the three cron shapes and the web service that must
// not be inventoried as a route: an HTTP cron with a query string and an explicit
// method, an HTTP cron with the default method, a process cron, a cron with
// neither a path nor a command, and a manifest with no crons at all.
func TestManifestRoutes(t *testing.T) {
	tests := []struct {
		name  string
		m     *schema.Manifest
		want  []string
		notes []string
	}{
		{
			name: "http crons, process cron, and a web service that is not a route",
			m: &schema.Manifest{Version: 1, Services: []schema.Service{
				{Name: "web", Kind: schema.ServiceWeb, Port: 3000, HealthPath: "/api/health"},
				{Name: "nightly", Kind: schema.ServiceCron, HealthPath: "/api/cron/nightly?token=x", Method: "post"},
				{Name: "daily", Kind: schema.ServiceCron, HealthPath: "/api/cron/daily/"},
				{Name: "clean", Kind: schema.ServiceCron, Args: []string{"clean"}, HealthPath: "/ignored"},
				{Name: "reindex", Kind: schema.ServiceCron, Command: "node scripts/reindex.js"},
			}},
			want: []string{
				"cron POST /api/cron/nightly manifest:nightly",
				"cron GET /api/cron/daily manifest:daily",
				"cron EXEC cron:clean manifest:clean",
				"cron EXEC cron:reindex manifest:reindex",
			},
		},
		{
			name: "manifest with no crons",
			m: &schema.Manifest{Version: 1, Services: []schema.Service{
				{Name: "web", Kind: schema.ServiceWeb, Port: 3000, HealthPath: "/"},
				{Name: "worker", Kind: schema.ServiceWorker, Command: "node worker.js"},
			}},
		},
		{
			name: "cron with neither a path nor a command is noted, not guessed",
			m: &schema.Manifest{Version: 1, Services: []schema.Service{
				{Name: "orphan", Kind: schema.ServiceCron, Schedule: "0 * * * *"},
			}},
			notes: []string{`cron "orphan" declares neither a health_path nor a command`},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			routes, notes := manifestRoutes(tc.m)
			checkLines(t, lines(routes), tc.want)
			if len(notes) != len(tc.notes) {
				t.Fatalf("notes: got %q, want %q", notes, tc.notes)
			}
			for i := range notes {
				if !strings.Contains(notes[i], tc.notes[i]) {
					t.Errorf("note %d: got %q, want %q", i, notes[i], tc.notes[i])
				}
			}
		})
	}
}

// TestEnumerateAddsManifestCronsToFileRoutes pins that the manifest's crons join
// the routes found in the code, under the same sort and dedupe, and that a
// manifest does not hide a framework's own note.
func TestEnumerateAddsManifestCronsToFileRoutes(t *testing.T) {
	m := &schema.Manifest{Version: 1, Services: []schema.Service{
		{Name: "nightly", Kind: schema.ServiceCron, HealthPath: "/api/users"},
	}}

	inv := Enumerate("testdata/nextapp-basic", m, DefaultDetectors()...)

	checkLines(t, lines(inv.Routes), []string{
		"api GET /api/health app/api/health/route.ts",
		"api GET /api/users app/api/users/route.ts",
		"api POST /api/users app/api/users/route.ts",
		"cron GET /api/users manifest:nightly",
		"page GET / app/page.tsx",
		"page GET /about app/about/page.tsx",
		"page GET /blog/[slug] app/blog/[slug]/page.tsx",
	})
	checkDetected(t, inv.Detected, []string{"next-app"})
	if len(inv.Notes) != 0 {
		t.Errorf("a clean project and manifest must have no notes, got %q", inv.Notes)
	}
}

// TestEnumerateNilManifestReadsNoCrons pins that a project scanned without a
// manifest yields no cron routes at all.
func TestEnumerateNilManifestReadsNoCrons(t *testing.T) {
	inv := Enumerate("testdata/nextapp-basic", nil, DefaultDetectors()...)
	for _, r := range inv.Routes {
		if r.Kind == KindCron {
			t.Errorf("no manifest, yet a cron route: %+v", r)
		}
	}
}
