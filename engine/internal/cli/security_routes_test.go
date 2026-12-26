package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/security/injection"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
)

// runWithVisited builds a report.Run whose exploration reached the given URLs,
// the shape ci fills before the security collector runs.
func runWithVisited(base string, visited ...string) *report.Run {
	return &report.Run{
		URL: base,
		Exploration: &report.Exploration{
			Results: []explore.Exploration{{Visited: visited}},
		},
	}
}

// TestObservedRoutes_NilWhenNoExplorationSource proves the UNAVAILABLE state:
// nil means "no source to read", which the injection family reports as blocked.
// It must never be confused with an empty slice, which means "read, found
// nothing".
func TestObservedRoutes_NilWhenNoExplorationSource(t *testing.T) {
	require.Nil(t, observedRoutes(nil), "no run is no source")
	require.Nil(t, observedRoutes(&report.Run{}), "no exploration and no workflow is no source")
	require.Nil(t, observedRoutes(&report.Run{Workflows: []report.Workflow{{Name: "sign-up", Verdict: report.VerdictBlocked}}}),
		"a workflow that reached nothing is no source either")
	require.Nil(t,
		observedRoutes(&report.Run{Exploration: &report.Exploration{Unavailable: "the runner could not explore"}}),
		"an exploration that could not complete is not a source that found nothing")
}

// TestObservedRoutes_EmptyWhenNothingFuzzable proves the quiet-pass state:
// exploration ran but no route carried a query parameter, so the result is a
// non-nil, empty slice. The injection family reads that as a legitimate pass,
// not a block, so nil and empty must be distinguishable here.
func TestObservedRoutes_EmptyWhenNothingFuzzable(t *testing.T) {
	got := observedRoutes(runWithVisited("http://twin", "http://twin/", "http://twin/orders"))
	require.NotNil(t, got, "exploration ran, so this is EMPTY, not UNAVAILABLE")
	require.Empty(t, got, "no visited route carried a fuzzable query parameter")
}

// TestObservedRoutes_TemplatesAndExtractsParams proves the two value-stripping
// rules at once: a concrete id in the path becomes {id}, and the query yields
// parameter NAMES only, never their values.
func TestObservedRoutes_TemplatesAndExtractsParams(t *testing.T) {
	got := observedRoutes(runWithVisited("http://twin",
		"http://twin/api/orders/123?q=chair&limit=10"))
	require.Equal(t, []security.Route{{
		Method: http.MethodGet,
		Path:   "/api/orders/{id}",
		Params: []string{"limit", "q"},
	}}, got)
	// The values must not appear anywhere in the produced routes.
	for _, r := range got {
		require.NotContains(t, r.Path, "123", "a row id must not survive into a Route")
		for _, p := range r.Params {
			require.NotEqual(t, "chair", p, "a query VALUE must never become a param name")
			require.NotEqual(t, "10", p)
		}
	}
}

// TestObservedRoutes_TemplatesUUIDAndHex proves the other value-shaped segments
// are stripped, and that a genuine route word survives untouched.
func TestObservedRoutes_TemplatesUUIDAndHex(t *testing.T) {
	got := observedRoutes(runWithVisited("http://twin",
		"http://twin/users/2f1c8e90-4b7a-4c21-9f3d-1a2b3c4d5e6f/edit?field=name",
		"http://twin/objects/507f1f77bcf86cd799439011?view=raw",
		"http://twin/search?q=x"))
	paths := map[string]bool{}
	for _, r := range got {
		paths[r.Path] = true
	}
	require.True(t, paths["/users/{id}/edit"], "a UUID segment is templated, the route words survive")
	require.True(t, paths["/objects/{id}"], "a long hex object id is templated")
	require.True(t, paths["/search"], "a plain route word is not templated")
}

// TestObservedRoutes_DedupsAndUnionsParams proves two reaches of the same
// templated route collapse into one, carrying the union of the parameters seen.
func TestObservedRoutes_DedupsAndUnionsParams(t *testing.T) {
	got := observedRoutes(runWithVisited("http://twin",
		"http://twin/api/orders/1?q=a",
		"http://twin/api/orders/2?sort=desc",
		"http://twin/api/orders/3?q=b"))
	require.Len(t, got, 1, "three concrete ids collapse to one templated route")
	require.Equal(t, "/api/orders/{id}", got[0].Path)
	require.Equal(t, []string{"q", "sort"}, got[0].Params, "the params are the sorted union across reaches")
}

// TestObservedRoutes_SkipsAssetsAndNonHTTP proves a stylesheet and a non-http
// scheme are not sourced as routes even when they carry a query.
func TestObservedRoutes_SkipsAssetsAndNonHTTP(t *testing.T) {
	got := observedRoutes(runWithVisited("http://twin",
		"http://twin/app.css?v=2",
		"http://twin/bundle.js?hash=abc",
		"mailto:someone@example.test?subject=hi",
		"http://twin/search?q=x"))
	require.Len(t, got, 1, "only the real route survives")
	require.Equal(t, "/search", got[0].Path)
}

// TestObservedRoutes_SourcesJourneyGotoMoves proves a navigation recorded only
// as a goto move (not a Visited page) is still sourced.
func TestObservedRoutes_SourcesJourneyGotoMoves(t *testing.T) {
	run := &report.Run{
		URL: "http://twin",
		Exploration: &report.Exploration{
			Results: []explore.Exploration{{
				Journey: []explore.Move{
					{Kind: "goto", URL: "http://twin/report?range=week"},
					{Kind: "click", Control: "Submit"},
				},
			}},
		},
	}
	got := observedRoutes(run)
	require.Len(t, got, 1)
	require.Equal(t, "/report", got[0].Path)
	require.Equal(t, []string{"range"}, got[0].Params)
}

// TestObservedRoutes_FeedsInjectionProbeToAFinding is the end-to-end proof of
// the whole seam this lane closes: an OBSERVED route with a query parameter is
// turned into a security.Route by observedRoutes, handed to the REAL injection
// family exactly as the collector hands it, and fuzzed against an endpoint that
// concatenates the parameter into SQL, which emits a proven finding. This is
// the producer -> Input.Routes -> consumer path firing live against HTTP, the
// path that was dead while Routes was nil.
func TestObservedRoutes_FeedsInjectionProbeToAFinding(t *testing.T) {
	srv := sqlInjectableServer()
	defer srv.Close()

	// The exploration reached the injectable route, as the browser would record
	// it: an absolute URL carrying the query parameter.
	run := runWithVisited(srv.URL, srv.URL+"/api/search?q=chair")
	routes := observedRoutes(run)
	require.Equal(t, []security.Route{{
		Method: http.MethodGet, Path: "/api/search", Params: []string{"q"},
	}}, routes, "the observed route is templated and carries the param name only")

	fam := injection.New()
	in := security.Input{
		Env:    security.Environment{BaseURL: run.URL},
		Policy: failOn(fam.Keys()),
	}.WithRunArtifacts(security.RunArtifacts{Routes: routes})

	findings, err := fam.Probe(context.Background(), in)
	require.NoError(t, err, "a wired route source is not blocked")
	require.NotEmpty(t, findings, "the injection family fuzzed the observed route and proved the SQL injection")
	for _, f := range findings {
		require.Equal(t, "/api/search", f.Where, "the finding names the observed route")
		require.NotContains(t, f.Detail, "chair", "no observed value crosses into a finding")
		require.NotContains(t, f.Detail, "pg_sleep", "no payload value crosses into a finding")
	}
}

// TestObservedRoutes_SafeServerFeedsNoFinding is the liveness arm of the seam:
// the identical wiring against a route that escapes its input must produce no
// finding, so the end-to-end path can say no.
func TestObservedRoutes_SafeServerFeedsNoFinding(t *testing.T) {
	srv := reflectingServer()
	defer srv.Close()

	run := runWithVisited(srv.URL, srv.URL+"/api/search?q=chair")
	routes := observedRoutes(run)
	require.NotEmpty(t, routes, "the route is still sourced")

	fam := injection.New()
	in := security.Input{
		Env:    security.Environment{BaseURL: run.URL},
		Policy: failOn(fam.Keys()),
	}.WithRunArtifacts(security.RunArtifacts{Routes: routes})

	findings, err := fam.Probe(context.Background(), in)
	require.NoError(t, err)
	require.Empty(t, findings, "a route that escapes its input proves nothing")
}

// failOn builds a policy that fails on every one of a family's keys, so a
// proven vector becomes a fail finding.
func failOn(specs []security.KeySpec) report.Policy {
	m := map[report.PolicyKey]report.Level{}
	for _, k := range specs {
		m[k.Key] = report.LevelFail
	}
	return report.Policy{Security: m}
}

// sqlInjectableServer concatenates the q parameter into a query, so a stray
// quote breaks the statement and leaks a Postgres error. It is the shape of a
// real SQL-injection-vulnerable endpoint, reduced to what the error-based
// vector proves.
func sqlInjectableServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		if strings.Contains(q, "'") {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `ERROR: syntax error at or near "'"`)
			return
		}
		fmt.Fprint(w, "you said: af_control")
	}))
}

// reflectingServer echoes its input verbatim: the worst case that is still not
// exploitable, so a reflected payload must never read as a proven one.
func reflectingServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "you said: %s", r.URL.Query().Get("q"))
	}))
}

// runWithRequests builds a report.Run whose exploration recorded the given
// reached requests, the shape the runner now emits and ci fills before the
// security collector runs.
func runWithRequests(base string, reqs ...explore.Request) *report.Run {
	return &report.Run{
		URL: base,
		Exploration: &report.Exploration{
			Results: []explore.Exploration{{Requests: reqs}},
		},
	}
}

// TestObservedRoutes_SourcesPostRequestMethodAndParam proves the seam this lane
// adds: a reached request carries its own method, so a POST or fetch API route
// is sourced as the POST it was and not flattened to a GET, with the same value
// stripping as a navigation.
func TestObservedRoutes_SourcesPostRequestMethodAndParam(t *testing.T) {
	got := observedRoutes(runWithRequests("http://twin",
		explore.Request{Method: "POST", Path: "/api/orders/123?status=open"}))
	require.Equal(t, []security.Route{{
		Method: http.MethodPost, Path: "/api/orders/{id}", Params: []string{"status"},
	}}, got, "the POST route keeps its method, templates the id, and carries the param name only")
	for _, r := range got {
		require.NotContains(t, r.Path, "123", "a row id must not survive into a Route")
		for _, p := range r.Params {
			require.NotContains(t, p, "open", "a query value must not survive into a Route")
		}
	}
}

// TestObservedRoutes_SamePathTwoMethodsAreTwoRoutes proves the method is part of
// a route's identity: the same path reached by a GET navigation and by a POST
// request is two routes, so the fuzzer exercises each method rather than
// collapsing them and missing the write path.
func TestObservedRoutes_SamePathTwoMethodsAreTwoRoutes(t *testing.T) {
	run := &report.Run{
		URL: "http://twin",
		Exploration: &report.Exploration{
			Results: []explore.Exploration{{
				Visited:  []string{"http://twin/api/orders?q=chair"},
				Requests: []explore.Request{{Method: "POST", Path: "/api/orders?q=chair"}},
			}},
		},
	}
	got := observedRoutes(run)
	require.Equal(t, []security.Route{
		{Method: http.MethodGet, Path: "/api/orders", Params: []string{"q"}},
		{Method: http.MethodPost, Path: "/api/orders", Params: []string{"q"}},
	}, got, "one path reached by two methods is two routes")
}

// TestObservedRoutes_FeedsPostRequestToInjectionFinding is the end-to-end proof
// for the POST path: a reached POST request with a query parameter becomes a
// POST security.Route, is handed to the REAL injection family, and fuzzed
// against an endpoint that concatenates the parameter into SQL, which emits a
// proven finding. This is the request producer -> Input.Routes -> consumer path
// firing live, the path that was GET-only before the runner emitted methods.
func TestObservedRoutes_FeedsPostRequestToInjectionFinding(t *testing.T) {
	srv := sqlInjectableServer()
	defer srv.Close()

	run := runWithRequests(srv.URL,
		explore.Request{Method: "POST", Path: "/api/search?q=chair"})
	routes := observedRoutes(run)
	require.Equal(t, []security.Route{{
		Method: http.MethodPost, Path: "/api/search", Params: []string{"q"},
	}}, routes, "the observed POST route is sourced as a POST")

	fam := injection.New()
	in := security.Input{
		Env:    security.Environment{BaseURL: run.URL},
		Policy: failOn(fam.Keys()),
	}.WithRunArtifacts(security.RunArtifacts{Routes: routes})

	findings, err := fam.Probe(context.Background(), in)
	require.NoError(t, err, "a wired request source is not blocked")
	require.NotEmpty(t, findings, "the injection family fuzzed the observed POST route and proved the SQL injection")
	for _, f := range findings {
		require.Equal(t, "/api/search", f.Where, "the finding names the observed route")
		require.NotContains(t, f.Detail, "chair", "no observed value crosses into a finding")
	}
}

// TestObservedRoutes_SafePostRequestFeedsNoFinding is the liveness arm of the
// POST seam: the identical wiring against a route that escapes its input must
// produce no finding, so the POST end-to-end path can say no.
func TestObservedRoutes_SafePostRequestFeedsNoFinding(t *testing.T) {
	srv := reflectingServer()
	defer srv.Close()

	routes := observedRoutes(runWithRequests(srv.URL,
		explore.Request{Method: "POST", Path: "/api/search?q=chair"}))
	require.NotEmpty(t, routes, "the POST route is still sourced")

	fam := injection.New()
	in := security.Input{
		Env:    security.Environment{BaseURL: srv.URL},
		Policy: failOn(fam.Keys()),
	}.WithRunArtifacts(security.RunArtifacts{Routes: routes})

	findings, err := fam.Probe(context.Background(), in)
	require.NoError(t, err)
	require.Empty(t, findings, "a route that escapes its input proves nothing")
}

// TestObservedRoutes_ReducedAddressesYieldTheSameRoutes proves that the routes
// read from an address reduced by urlshape are the routes read from the address
// it came from. The engine reduces every visit before it reads routes from it,
// so a reduction that changed a route would change what the injection family
// fuzzes without anyone having decided that.
func TestObservedRoutes_ReducedAddressesYieldTheSameRoutes(t *testing.T) {
	addresses := []string{
		"http://twin/api/orders/123?q=chair&limit=10",
		"http://twin/users/2f1c8e90-4b7a-4c21-9f3d-1a2b3c4d5e6f/edit?field=name",
		"http://twin/objects/507f1f77bcf86cd799439011?view=raw",
		"http://twin/search?q=x#token=abc",
		"http://twin/api/orders/1?q=a",
	}
	for _, raw := range addresses {
		want := observedRoutes(runWithVisited("http://twin", raw))
		got := observedRoutes(runWithVisited("http://twin", urlshape.Reduce(raw)))
		require.Equal(t, want, got, "the routes read from %q changed once it was reduced", raw)
	}
	reduced := observedRoutes(runWithVisited("http://twin", urlshape.Reduce("http://twin/objects/507f1f77bcf86cd799439011?view=raw")))
	require.Equal(t, []security.Route{{
		Method: http.MethodGet,
		Path:   "/objects/{id}",
		Params: []string{"view"},
	}}, reduced, "a token segment templates to the id it replaced")
}

// TestObservedRoutes_AbsoluteInputReducedKeepsItsRoute proves that an absolute
// address, reduced with its host dropped, still yields the route it had. The
// engine reads a route from the path and the query names, and the reduction
// keeps both, so the host a tenant's address carried is the only thing lost and
// no route moves with it.
func TestObservedRoutes_AbsoluteInputReducedKeepsItsRoute(t *testing.T) {
	raw := "https://tenant-a.example/api/orders/123?q=chair&limit=10"
	reduced := urlshape.Reduce(raw)
	require.Equal(t, "/api/orders/123?q=&limit=", reduced, "the host must not survive the reduction")
	want := observedRoutes(runWithVisited("http://twin", raw))
	got := observedRoutes(runWithVisited("http://twin", reduced))
	require.Equal(t, want, got, "the route read from %q changed once it was reduced", raw)
	require.Len(t, got, 1)
	require.Equal(t, "/api/orders/{id}", got[0].Path)
}

// Most projects declare workflows and no exploration. The probe was handed nothing
// for them, so every change of their code ended as "could not tell".
func TestObservedRoutes_ReadsWhatTheWorkflowsReached(t *testing.T) {
	workflows := []report.Workflow{
		{Name: "blocked", Verdict: report.VerdictBlocked},
		{Name: "search", Verdict: report.VerdictPass, Visited: []string{"http://twin/", "http://twin/orders?q=chair"},
			Requests: []explore.Request{{Method: "POST", Path: "/api/orders/123?dry=1"}}},
	}
	want := []security.Route{
		{Method: "GET", Path: "/orders", Params: []string{"q"}},
		{Method: "POST", Path: "/api/orders/{id}", Params: []string{"dry"}},
	}
	require.Equal(t, want, observedRoutes(&report.Run{Workflows: workflows}), "no exploration is declared")
	require.Equal(t, want, observedRoutes(&report.Run{Workflows: workflows,
		Exploration: &report.Exploration{Unavailable: "the runner could not explore"}}), "the exploration never completed")

	both := observedRoutes(&report.Run{Workflows: workflows, Exploration: &report.Exploration{Results: []explore.Exploration{
		{Visited: []string{"http://twin/orders?page=2", "http://twin/help?topic=refunds"}},
	}}})
	require.Equal(t, []security.Route{
		{Method: "GET", Path: "/help", Params: []string{"topic"}},
		{Method: "GET", Path: "/orders", Params: []string{"page", "q"}},
		want[1],
	}, both, "an address that both reached is one route with the parameters of both")

	quiet := observedRoutes(&report.Run{Workflows: []report.Workflow{{Name: "home", Visited: []string{"http://twin/"}}}})
	require.NotNil(t, quiet, "the application was reached, so this is a quiet pass and not a check that could not run")
	require.Empty(t, quiet)
}
