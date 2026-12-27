package env

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestPageSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no inherited pipe")
	}
	runner := requireRunner(t)
	var good, bad atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.SetCookie(w, &http.Cookie{Name: "test", Value: "fixture", Path: "/", HttpOnly: true})
			http.Redirect(w, r, "/orders", http.StatusFound)
			return
		}
		if r.Header.Get("X-Antifailure-Load") != "" {
			if r.Method == "GET" && r.URL.Path == "/orders" && r.Header.Get("Cookie") == "test=final" {
				good.Add(1)
			} else {
				bad.Add(1)
			}
		}
		http.SetCookie(w, &http.Cookie{Name: "test", Value: "final", Path: "/", HttpOnly: true})
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>Orders</body></html>"))
	}))
	defer server.Close()
	o := orchestratorFor(t, t.TempDir(), &schema.Manifest{Name: "app", Workflows: []schema.Workflow{{Name: "orders", Description: "Open orders.", StartPath: "/start", Expect: []string{"Orders"}}}})
	var visits PageVisits
	raw, err := o.invokeRunner(visits.Record(t.Context()), runner, openingJob(t, o, server.URL))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "test=fixture")
	w := byWorkflow(t, raw)["orders"]
	require.Contains(t, w.Visited, "/orders", w.Outcome.Detail)
	sample, err := o.CheckPages(t.Context(), PageCheck{URL: server.URL, Visits: &visits, Workflows: []WorkflowResult{w}})
	require.NoError(t, err)
	require.Empty(t, sample.Skipped)
	require.Positive(t, good.Load())
	require.Zero(t, bad.Load())
}

func TestPageSelection(t *testing.T) {
	base := "http://app.test"
	visits := PageVisits{pages: map[pageKey]http.Header{}}
	for _, path := range []string{"/orders", "/help", "/logout", "/delete", "/bad?x", "//external", "/../unsafe"} {
		visits.pages[pageKey{base, "", path}] = http.Header{}
	}
	shape, _, _, _ := visits.shape(base, []WorkflowResult{{Visited: []string{"/orders", "/orders", "/never", "/logout", "/delete", "/bad?x", "//external", "/../unsafe"}}})
	var got []string
	for _, r := range shape.Routes {
		got = append(got, r.String())
	}
	require.Equal(t, []string{"GET /orders"}, got)
}

func TestPageTrafficFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "access.log", `1.2.3.4 - - [01/Jun/2026:12:00:00 +0000] "GET /users/a%40b.io HTTP/1.1" 200 12
1.2.3.4 - - [01/Jun/2026:12:00:00 +0000] "GET /file HTTP/1.1" 200 12
1.2.3.4 - - [01/Jun/2026:12:00:00 +0000] "GET /private HTTP/1.1" 200 12
1.2.3.4 - - [01/Jun/2026:12:00:00 +0000] "POST /buy HTTP/1.1" 200 12
`)
	o := loadOrchestrator(t, root, &schema.Load{Source: schema.LoadAccessLog, SafeRoutes: []string{"GET /**", "POST /buy"}, SourceConfig: map[string]string{"path": "access.log"}, UnsafeRoutes: []string{"GET /private"}})
	var bad atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/workflow" || r.Method != "GET" {
			bad.Add(1)
		}
	}))
	defer server.Close()
	visits := PageVisits{pages: map[pageKey]http.Header{{server.URL, "", "/workflow"}: {}}}
	sample, err := o.CheckPages(context.Background(), PageCheck{URL: server.URL, Visits: &visits, Workflows: []WorkflowResult{{Visited: []string{"/workflow"}}}})
	require.NoError(t, err)
	require.Empty(t, sample.Skipped)
	require.Empty(t, sample.Builds.RefusedCandidate)
	require.Equal(t, []string{"GET /workflow"}, sample.Builds.Candidate.Exercised)
	require.Zero(t, bad.Load())
}

// A base environment must use its own browser session even on localhost.
// Both servers check every request and the candidate cookie must stay put.
func TestPageSeparateSessions(t *testing.T) {
	var wrong, baseReads atomic.Int32
	site := func(value string) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Cookie") != "test="+value || r.Header.Get("X-Antifailure-Load") == "" {
				wrong.Add(1)
			}
			if value == "earlier" {
				baseReads.Add(1)
			}
		}))
		t.Cleanup(server.Close)
		return server
	}
	now, base := site("now"), site("earlier")
	o := loadOrchestrator(t, t.TempDir(), nil)
	w := []WorkflowResult{{Workflow: "read", Visited: []string{"/orders", "/not-shared"}}}
	visits := PageVisits{base: base.URL, workflows: w, pages: map[pageKey]http.Header{
		{now.URL, "read", "/orders"}:       {"Cookie": {"test=now"}},
		{base.URL, "read", "/orders"}:      {"Cookie": {"test=earlier"}},
		{now.URL, "read", "/not-shared"}:   {},
		{base.URL, "other", "/not-shared"}: {},
	}}
	sample, err := o.CheckPages(t.Context(), PageCheck{URL: now.URL, Visits: &visits, Workflows: w})
	require.NoError(t, err)
	require.Equal(t, 1, sample.LeftOut)
	require.Positive(t, baseReads.Load())
	require.Zero(t, wrong.Load())
}

func TestFinalAttemptPages(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no inherited pipe")
	}
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			path := "/home"
			if attempts.Add(1) == 1 {
				path = "/orders"
			}
			http.SetCookie(w, &http.Cookie{Name: "test", Value: path[1:], Path: "/"})
			http.Redirect(w, r, path, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/orders" {
			w.WriteHeader(500)
		}
		_, _ = w.Write([]byte("<h1>" + r.URL.Path + "</h1>"))
	}))
	defer srv.Close()
	o := orchestratorFor(t, t.TempDir(), &schema.Manifest{Name: "app", Workflows: []schema.Workflow{{Name: "retry", Description: "Open home.", StartPath: "/start", Expect: []string{"home"}}}})
	job := openingJob(t, o, srv.URL)
	job.Attempts = 2
	var visits PageVisits
	raw, err := o.invokeRunner(visits.Record(t.Context()), requireRunner(t), job)
	require.NoError(t, err)
	w := byWorkflow(t, raw)["retry"]
	require.Equal(t, int32(2), attempts.Load())
	require.Contains(t, w.Visited, "/orders")
	shape, h, _, _ := visits.shape(srv.URL, []WorkflowResult{w})
	require.Len(t, shape.Routes, 1)
	require.True(t, h["GET /home"].Get("Cookie") == "test=home")
}

func TestConfiguredRedirect(t *testing.T) {
	for _, target := range []string{"/account/access?next=orders", "/login"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target, http.StatusFound)
		}))
		defer srv.Close()
		o := orchestratorFor(t, t.TempDir(), &schema.Manifest{Name: "app", Personas: []schema.Persona{{Name: "member", SignInPath: "/account/access"}}, Workflows: []schema.Workflow{{Name: "read", Persona: "member"}}})
		visits := PageVisits{pages: map[pageKey]http.Header{{srv.URL, "read", "/orders"}: {}}}
		got, err := o.CheckPages(t.Context(), PageCheck{URL: srv.URL, Visits: &visits, Workflows: []WorkflowResult{{Workflow: "read", Visited: []string{"/orders"}}}})
		require.NoError(t, err)
		require.Equal(t, "the page sent us elsewhere", got.Skipped)
	}
}

func TestCaptureMissing(t *testing.T) {
	o := loadOrchestrator(t, t.TempDir(), nil)
	got, err := o.CheckPages(t.Context(), PageCheck{URL: "http://app.test", Workflows: []WorkflowResult{{Visited: []string{"/orders"}}}})
	require.NoError(t, err)
	require.Contains(t, got.Skipped, "capture")
}

func TestWorkflowSignInPage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no inherited pipe")
	}
	for _, next := range []string{"/entry", "/orders"} {
		t.Run(next[1:], func(t *testing.T) {
			var replay, posts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				if r.Header.Get("X-Antifailure-Load") != "" {
					replay.Add(1)
					http.Redirect(w, r, "/entry?next=orders", http.StatusFound)
					return
				}
				if r.Method == "POST" {
					posts.Add(1)
					http.SetCookie(w, &http.Cookie{Name: "test", Value: "ok", Path: "/"})
				} else if r.URL.Path == "/entry" {
					if r.Header.Get("Cookie") == "" {
						_, _ = w.Write([]byte(`<form method="post"><label>Email<input type="email"></label><label>Password<input type="password"></label><button>Sign in</button></form>`))
						return
					}
					if next != "/entry" {
						http.Redirect(w, r, next, http.StatusFound)
						return
					}
				}
				_, _ = w.Write([]byte("<h1>Dashboard</h1>"))
			}))
			defer srv.Close()
			o := orchestratorFor(t, t.TempDir(), &schema.Manifest{Name: "app", Workflows: []schema.Workflow{{Name: "read", StartPath: "/entry", Expect: []string{"Dashboard"}}}})
			job := openingJob(t, o, srv.URL)
			job.Personas[0].Login = "password"
			job.Personas[0].Password = "fixture"
			var visits PageVisits
			raw, err := o.invokeRunner(visits.Record(t.Context()), requireRunner(t), job)
			require.NoError(t, err)
			w := byWorkflow(t, raw)["read"]
			require.Contains(t, w.Visited, next)
			got, err := o.CheckPages(t.Context(), PageCheck{URL: srv.URL, Visits: &visits, Workflows: []WorkflowResult{w}})
			require.NoError(t, err)
			require.Equal(t, int32(1), posts.Load())
			if next == "/entry" {
				require.Zero(t, replay.Load())
			} else {
				require.Equal(t, int32(2), replay.Load())
			}
			require.NotEmpty(t, got.Skipped)
		})
	}
}

func TestAccountPathParts(t *testing.T) {
	for _, part := range []string{"LogIN", "SI_GN-IN", "S-S_O", "LOG_OUT", "Sign-Out", "LoG_oFf"} {
		require.False(t, pagePath("/area/"+part+"/step"), part)
	}
	require.True(t, pagePath("/signinvoices"))
}
