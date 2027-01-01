package env

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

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
				if r.URL.Path == "/calendar/week" {
					w.Header().Set("Location", "/redirect")
					w.WriteHeader(status)
					fmt.Fprint(w, `<nav><a href="/calendar/month">Month</a>
        <a href="/calendar/agenda">Agenda</a><a href="/calendar/agenda">Agenda</a>
        <a href="/other">Other</a><a href="/calendar/year?view=all">Year</a></nav>`)
				} else if r.URL.Path == "/calendar/agenda" {
					fmt.Fprint(w, `<nav><a href="/calendar/year">Year</a></nav>`)
				}
			}))
			defer copy.Close()
			tasks := []workflowDoc{{Name: "calendar", Alternatives: true, Description: "View Month, Week, Agenda, Year or Other.", StartPath: "/calendar", MaxSteps: 60, MaxMs: 600000}}
			run, err := decodeTestReport([]byte(`{"results":[{"workflow":"calendar","outcome":{"verdict":"pass"},"visited":["` + copy.URL + `/calendar/month?source"],"alternatives":["month","week","week","other-view"]},{"workflow":"outside","outcome":{"verdict":"pass"},"alternatives":["agenda"]}]}`))
			require.NoError(t, err)
			orchestratorFor(t, t.TempDir(), &schema.Manifest{Name: "app"}).followJourneys(t.Context(), copy.URL, tasks, run)
			want := []Journey{{1, 0, status}}
			paths := []string{"/calendar/week"}
			if status == 200 {
				want = append(want, Journey{1, 1, 200})
				paths = append(paths, "/calendar/agenda")
			}
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, paths, got)
			require.Equal(t, want, run.Journeys)
			require.Nil(t, run.Results[0].Alternatives)
			require.Nil(t, run.Results[1].Alternatives)
			require.Equal(t, status == 503, len(ServerErrorFindings(run.Results)) > 0)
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
	require.Len(t, run(t.Context(), w), 8)
	w.MaxSteps = 2
	require.Equal(t, []Journey{{1, 0, 204}}, run(t.Context(), w))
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
	m.Egress.Rules[0].Mode = schema.ModeAllow
	require.False(t, localJourneys(m, base))
	m.Personas = []schema.Persona{{Name: "visitor", Login: schema.LoginNone}}
	require.True(t, visitorJourney(m, workflowDoc{Persona: "visitor", StartPath: "/reports"}))
	m.Personas[0].Login = schema.LoginPassword
	require.False(t, visitorJourney(m, workflowDoc{Persona: "visitor", StartPath: "/reports"}))
}

func TestJourneyFromBrowserToNewView(t *testing.T) {
	runner := requireRunner(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	m := &schema.Manifest{Name: "guide", Workflows: []schema.Workflow{{Name: "guide", Description: "View Maps or Places.", StartPath: "/guide", Expect: []string{`"Map ready"`}}},
		Load: &schema.Load{SafeRoutes: []string{"GET /guide/*"}, UnsafeRoutes: []string{"GET /guide/lakes"}}}
	o := orchestratorFor(t, t.TempDir(), m)
	job := openingJob(t, o, server.URL)
	job.Workflows[0].Alternatives = localJourneys(m, server.URL) && visitorJourney(m, job.Workflows[0])
	raw, err := o.invokeRunner(t.Context(), runner, job)
	require.NoError(t, err)
	report, err := decodeTestReport(raw)
	require.NoError(t, err)
	require.Equal(t, []string{"places"}, report.Results[0].Alternatives, string(raw))
	o.followJourneys(t.Context(), server.URL, job.Workflows, report)
	require.Equal(t, []Journey{{1, 0, 200}, {1, 1, 503}}, report.Journeys)
	require.Equal(t, []ServerError{{Page: "/guide/gardens", Status: 503}}, report.Results[0].ServerErrors)
}
