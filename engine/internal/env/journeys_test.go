package env

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/personality"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestAlternativeJourneysDependOnReplies(t *testing.T) {
	for _, status := range []int{200, 503, 302} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var got []string
			var mu sync.Mutex
			copy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Cookie") != "" {
					t.Error("expected visitor navigation")
				}
				mu.Lock()
				got = append(got, r.URL.Path)
				mu.Unlock()
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("Set-Cookie", "color=blue")
				switch r.URL.Path {
				case "/calendar/week":
					w.Header().Set("Location", "/redirect")
					w.WriteHeader(status)
					fmt.Fprint(w, `<nav><a href="/calendar/month">Month</a>
        <a href="/calendar/first">First</a><a href="/calendar/second">Second</a>
        <a href="/calendar/third">Third</a><a href="/calendar/fourth">Fourth</a>
        <a href="/calendar/fifth">Fifth</a><a href="/calendar/sixth">Sixth</a>
        <a href="/calendar/seventh">Seventh</a>
        <a href="/calendar/agenda">Agenda</a><a href="/calendar/agenda">Agenda</a>
        <a href="/other">Other</a><a href="/calendar/year?view=all">Year</a></nav>`)
				case "/calendar/agenda":
					fmt.Fprint(w, `<nav><a href="/calendar/year">Year</a></nav>`)
				}
			}))
			defer copy.Close()
			tasks := []workflowDoc{{Name: "calendar", Alternatives: true, Description: "View Month, Week, Agenda, Year or Other.", StartPath: "/calendar", MaxSteps: 60, MaxMs: 600000}}
			run, err := decodeTestReport([]byte(`{"results":[{"workflow":"calendar","outcome":{"verdict":"pass"},"visited":["` + copy.URL + `/calendar/month?source"],"alternatives":["month","week","week","other-view"]},{"workflow":"outside","outcome":{"verdict":"pass"},"alternatives":["agenda"]}]}`))
			require.NoError(t, err)
			orchestratorFor(t, t.TempDir(), &schema.Manifest{Name: "app"}).followJourneys(t.Context(), copy.URL, tasks, run)
			want := []Journey{{1, 0, status, viewDigest("/calendar/week")}}
			paths := []string{"/calendar/week"}
			if status == 200 {
				want = append(want, Journey{1, 1, 200, viewDigest("/calendar/agenda")})
				paths = append(paths, "/calendar/agenda")
			}
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, paths, got)
			require.Equal(t, want, run.Journeys)
			require.Nil(t, run.Results[0].Alternatives)
			require.Nil(t, run.Results[1].Alternatives)
			found := ServerErrorFindings(run.Results)
			require.Equal(t, status == 503, len(found) > 0)
			for _, f := range found {
				require.Contains(t, f.Detail, "Antifailure opened it from a link of the app after task calendar passed. No task opened it.")
				require.NotContains(t, f.Detail, "met it on the way")
				require.NotContains(t, f.Fix, "meant to meet")
			}
		})
	}
}

func TestJourneyLimits(t *testing.T) {
	copy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer copy.Close()
	views := []string{"maps", "lists", "labels", "files", "charts", "tables", "notes", "calendar", "summary"}
	w := workflowDoc{Name: "reports", Alternatives: true, Description: "View maps lists labels files charts tables notes calendar summary"}
	o := orchestratorFor(t, t.TempDir(), &schema.Manifest{Name: "app"})
	run := func(ctx context.Context, w workflowDoc) []Journey {
		result := WorkflowResult{Workflow: "reports", DurationMs: 1, Alternatives: views, Steps: []string{"Sign in as visitor: ready", "Open the start page", "Press Maps"}}
		result.Outcome.Verdict = "pass"
		report := TestReport{Results: []WorkflowResult{result}}
		o.followJourneys(ctx, copy.URL, []workflowDoc{w}, &report)
		return report.Journeys
	}
	reads := run(t.Context(), w)
	require.Len(t, reads, 8)
	require.Equal(t, reads[0].Status, reads[1].Status)
	require.NotEqual(t, reads[0].Destination, reads[1].Destination)
	require.Regexp(t, "^[a-f0-9]{64}$", reads[0].Destination)
	encoded, err := json.Marshal(reads)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), copy.URL)
	for _, view := range views {
		require.NotContains(t, string(encoded), view)
	}
	w.MaxSteps = 2
	require.Equal(t, []Journey{{1, 0, 204, viewDigest("/maps")}}, run(t.Context(), w))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.Empty(t, run(ctx, w))
	w.MaxMs = 1
	require.Empty(t, run(t.Context(), w))
}

func TestJourneyEligibility(t *testing.T) {
	m := &schema.Manifest{Egress: &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{{Mode: schema.ModeMock}}}}
	const base = "http://127.0.0.1:9000"
	require.True(t, localJourneys(m, base))
	require.False(t, localJourneys(m, "https://example.test"))
	db := guideManifest(t, "")
	require.Len(t, db.Datastores, 1)
	db.Datastores[0].SourceURLEnv = "SOURCE"
	require.False(t, localJourneys(db, base))
	db.Datastores[0].SourceURLEnv = ""
	db.Datastores = append(db.Datastores, schema.Datastore{Name: "cache"})
	require.False(t, localJourneys(db, base))
	m.Egress.Rules[0].Mode = schema.ModeAllow
	require.False(t, localJourneys(m, base))
	m.Personas = []schema.Persona{{Name: "visitor", Login: schema.LoginNone}}
	require.True(t, visitorJourney(m, workflowDoc{Persona: "visitor", StartPath: "/reports"}))
	m.Personas[0].Login = schema.LoginPassword
	require.False(t, visitorJourney(m, workflowDoc{Persona: "visitor", StartPath: "/reports"}))
}

func guideManifest(t *testing.T, database string) *schema.Manifest {
	t.Helper()
	path := filepath.Join(t.TempDir(), "antifailure.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`version: 1
name: guide
services:
  - name: web
    port: 3000
egress:
  default: block
personas:
  - name: visitor
    email: visitor@example.test
    login: none
workflows:
  - name: guide
    description: View Maps or Places.
    persona: visitor
    start_path: /guide
    expect: ['"Map ready"']
load:
  safe_routes: ['GET /guide/*']
  unsafe_routes: ['GET /guide/lakes']
`+database), 0600))
	m, err := manifest.Load(path)
	require.NoError(t, err)
	return m
}

func TestJourneyFromBrowserToNewView(t *testing.T) {
	for _, tc := range []struct {
		name, database string
		allowed        bool
	}{
		{"default", "", true},
		{"no database", "database: {provider: none}", true},
		{"source configured", "database: {source_url_env: SAMPLE_SOURCE}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := guideManifest(t, tc.database)
			runner := requireRunner(t)
			var mu sync.Mutex
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				w.Header().Set("Content-Type", "text/html")
				switch r.URL.Path {
				case "/guide":
					fmt.Fprint(w, `<nav><a href="/guide/maps">Maps</a><a href="/guide/places">Places</a></nav>`)
				case "/guide/maps":
					fmt.Fprint(w, "<h1>Map ready</h1>")
				case "/guide/places":
					fmt.Fprint(w, `<nav><a href="/guide/gardens">Gardens</a><a href="/guide/lakes">Lakes</a></nav>`)
				case "/guide/gardens":
					w.WriteHeader(http.StatusServiceUnavailable)
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
				}
			}))
			defer server.Close()
			o := orchestratorFor(t, t.TempDir(), m)
			job := runnerJob{Runner: runner, BaseURL: server.URL, Artifacts: filepath.Join(t.TempDir(), "artifacts"), WorkDir: o.opts.Root, Workflows: o.workflowDocs(nil), Personas: o.personaDocs(nil), Attempts: 1, Headless: true}
			report, err := o.driveTasks(t.Context(), job, true)
			require.NoError(t, err)
			require.Equal(t, 1, report.Passed)
			require.Equal(t, "pass", report.Results[0].Outcome.Verdict)
			mu.Lock()
			defer mu.Unlock()
			t.Logf("requests: %v; alternatives: %v", paths, report.Journeys)
			if !tc.allowed {
				require.Empty(t, report.Journeys)
				require.NotEmpty(t, report.Notes)
				require.Contains(t, report.Notes[len(report.Notes)-1], "Skipped alternative views")
				require.Equal(t, []string{"/guide", "/guide/maps"}, paths)
				return
			}
			require.Equal(t, []string{"/guide", "/guide/maps", "/guide/places", "/guide/gardens"}, paths)
			require.Equal(t, []Journey{{1, 0, 200, viewDigest("/guide/places")}, {1, 1, 503, viewDigest("/guide/gardens")}}, report.Journeys)
			require.Equal(t, []ServerError{{Page: "/guide/gardens", Status: 503, Opened: true}}, report.Results[0].ServerErrors)
		})
	}
}

func TestActorBranchesFromObservedNavigation(t *testing.T) {
	runner := requireRunner(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/guide":
			fmt.Fprint(w, `<nav><a href="/guide/maps">Maps</a><a href="/guide/places">Places</a>
    <a href="/guide/lakes">Lakes</a><a href="/guide/trails">Trails</a></nav>`)
		case "/guide/maps":
			fmt.Fprint(w, "<h1>Map ready</h1>")
		case "/guide/places":
			fmt.Fprint(w, "<h1>Places</h1>")
		case "/guide/trails":
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `<nav><a href="/guide/gardens">Gardens</a></nav>`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		id       string
		explicit bool
		want     []Journey
	}{
		{"explorer", true, []Journey{{1, 0, 503, viewDigest("/guide/trails")}, {1, 0, 200, viewDigest("/guide/places")}}},
		{"goal_oriented", true, []Journey{{1, 0, 200, viewDigest("/guide/places")}, {1, 0, 503, viewDigest("/guide/trails")}}},
		{"explorer", false, []Journey{{1, 0, 200, viewDigest("/guide/places")}}},
	} {
		m := guideManifest(t, "")
		if !tc.explicit {
			m.Load.SafeRoutes = nil
		}
		o := orchestratorFor(t, t.TempDir(), m)
		div := personality.Resolve(&schema.Diversity{Enabled: true}, []personality.WorkflowRef{{Name: "guide", Personality: tc.id}}, "fixed")
		for range 2 {
			job := runnerJob{Runner: runner, BaseURL: server.URL, Artifacts: filepath.Join(t.TempDir(), "artifacts"), WorkDir: o.opts.Root, Workflows: o.workflowDocs(nil), Personas: o.personaDocs(nil), Attempts: 1, Headless: true, Diversity: &div}
			report, err := o.driveTasks(t.Context(), job, true)
			require.NoError(t, err)
			require.Equal(t, 1, report.Passed, "%+v", report.Results)
			require.Equal(t, tc.id, report.Results[0].Personality)
			require.Equal(t, tc.want, report.Journeys)
			require.Equal(t, tc.explicit, len(report.Results[0].ServerErrors) > 0)
			t.Logf("%s explicit section: %t, branches: %v", tc.id, tc.explicit, report.Journeys)
		}
	}
}

func TestActorBranchesShareBudget(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	o := orchestratorFor(t, t.TempDir(), guideManifest(t, ""))
	task := workflowDoc{Name: "guide", Alternatives: true, DiscoverViews: true, Description: "Read Places.", StartPath: "/guide"}
	var report TestReport
	for _, id := range []string{"explorer", "goal_oriented"} {
		result := WorkflowResult{Workflow: "guide", Personality: id, Alternatives: []string{"places", "trails", "gardens", "parks", "hotels", "trains", "buses", "museums", "galleries"}}
		result.Outcome.Verdict = "pass"
		report.Results = append(report.Results, result)
	}
	o.followJourneys(t.Context(), server.URL, []workflowDoc{task}, &report)
	require.Len(t, report.Journeys, journeyLimit)
	require.Equal(t, Journey{1, 0, 204, viewDigest("/guide/trails")}, report.Journeys[0])
	require.Equal(t, Journey{2, 0, 204, viewDigest("/guide/places")}, report.Journeys[1])
}
