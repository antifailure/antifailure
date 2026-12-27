package manifest_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/manifest"
)

// Validation catches these because 'af doctor' is where somebody finds out
// their manifest is wrong, and a load run is twenty minutes into a pull
// request check. The engine refuses them again at run time, which is a
// different guarantee: it covers a manifest that reached the engine without
// being validated.

func TestParse_RejectsALoadSourceThatDoesNotExist(t *testing.T) {
	t.Parallel()
	// Datadog and New Relic were accepted by the schema and refused by the
	// engine, which is worse than not offering them: a key a person can set
	// that cannot work reads as a broken product rather than an unfinished
	// one.
	for _, source := range []string{"datadog", "newrelic", "splunk"} {
		body := minimal + "\nload:\n  enabled: true\n  source: " + source + "\n"
		msg := messages(problems(t, mustFail(t, body)))
		require.Contains(t, msg, "no load source called")
		require.Contains(t, msg, "otel")
		require.Contains(t, msg, "access_log")
	}
}

func TestParse_AcceptsTheTwoSourcesThatWork(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"otel", "access_log"} {
		m := mustParse(t, minimal+
			"\nload:\n  enabled: true\n  source: "+source+
			"\n  source_config:\n    path: traffic/sample\n")
		require.Equal(t, source, string(m.Load.Source))
	}
}

func TestParse_RejectsAFileSourceWithNoPath(t *testing.T) {
	t.Parallel()
	// Without it the run fails at the point of reading, which is after the
	// environment is up and several minutes have gone.
	body := minimal + "\nload:\n  enabled: true\n  source: otel\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))), "no path is configured")
}

func TestParse_RejectsAScenarioFileThatIsNotThere(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "antifailure.yaml"), nil, 0o600))

	body := minimal + "\nload:\n  enabled: true\n  scenarios:\n    - path: scenarios/missing.yaml\n"
	_, err := manifest.Parse([]byte(body), "antifailure.yaml", root)
	require.Contains(t, messages(problems(t, err)), "There is no file at scenarios/missing.yaml")
}

func TestParse_RejectsAScenarioWithNoPathAndABadStartAfter(t *testing.T) {
	t.Parallel()
	body := minimal + "\nload:\n  enabled: true\n  scenarios:\n    - path: \"\"\n" +
		"    - path: a.yaml\n      start_after: soon\n"
	msg := messages(problems(t, mustFail(t, body)))
	require.Contains(t, msg, "The scenario has no path.")
	require.Contains(t, msg, `The value "soon" is not a duration.`)
}

func TestParse_AcceptsAScenarioTheEngineWouldRun(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "scenarios"), 0o755))
	require.NoError(t, os.WriteFile(
		filepath.Join(root, "scenarios", "impatient_upgrade.yaml"), []byte("scenario: x\n"), 0o600))

	m, err := manifest.Parse([]byte(minimal+
		"\nload:\n  enabled: true\n  scenarios:\n"+
		"    - path: scenarios/impatient_upgrade.yaml\n      sessions: 50\n      iterations: 4\n"+
		"      start_after: 10s\n"), "antifailure.yaml", root)
	require.NoError(t, err)
	require.Len(t, m.Load.Scenarios, 1)
	require.Equal(t, 50, m.Load.Scenarios[0].Sessions)
	require.Equal(t, 4, m.Load.Scenarios[0].Iterations)
	require.Equal(t, "10s", m.Load.Scenarios[0].StartAfter)
}

// A threshold that cannot fire is the defect these cover. p95_increase divides
// a measured p95 by production's own p95 for that route, and only a trace
// export carries one, so under access_log or none the check was listed in the
// manifest and skipped every route it was meant to judge.

func TestParse_RefusesP95IncreaseUnderASourceWithNoBaseline(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]string{
		"access_log": "The load source is access_log and p95_increase is set.",
		"none":       "The load source is none and p95_increase is set.",
	} {
		body := minimal + "\nload:\n  enabled: true\n  source: " + source +
			"\n  source_config:\n    path: traffic/sample\n" +
			"  thresholds:\n    p95_increase: 0.25\n"
		msg := messages(problems(t, mustFail(t, body)))
		require.Contains(t, msg, want)
		require.Contains(t, msg, "can never fire")
	}
}

func TestParse_RefusesP95IncreaseWhenNoSourceIsNamedAtAll(t *testing.T) {
	t.Parallel()
	// normalizeLoad turns an absent source into none, and an author who never
	// wrote a source is in exactly the position the message describes.
	body := minimal + "\nload:\n  enabled: true\n  thresholds:\n    p95_increase: 0.5\n"
	require.Contains(t, messages(problems(t, mustFail(t, body))),
		"The load source is none and p95_increase is set.")
}

func TestParse_AcceptsP95IncreaseUnderTheSourceThatCarriesABaseline(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+"\nload:\n  enabled: true\n  source: otel\n"+
		"  source_config:\n    path: traffic/production.otlp.json\n"+
		"  thresholds:\n    p95_increase: 0.25\n")
	require.InDelta(t, 0.25, m.Load.Thresholds.P95Increase, 1e-9)
}

func TestParse_AcceptsAccessLogWithAThresholdThatNeedsNoBaseline(t *testing.T) {
	t.Parallel()
	// error_rate is computed from the run's own responses, so it works under
	// every source. Refusing the whole thresholds block would have been the
	// easy fix and the wrong one.
	m := mustParse(t, minimal+"\nload:\n  enabled: true\n  source: access_log\n"+
		"  source_config:\n    path: ops/access.log\n"+
		"  thresholds:\n    error_rate: 0.02\n")
	require.InDelta(t, 0.02, m.Load.Thresholds.ErrorRate, 1e-9)
}

func TestNormalize_DoesNotDefaultP95IncreaseWhereItCannotBeMeasured(t *testing.T) {
	t.Parallel()
	// The half the validator cannot see. Nobody wrote this threshold, so
	// refusing the manifest would be refusing the engine's own choice; the
	// fix is for the engine to stop making it.
	for _, source := range []string{"access_log", "none"} {
		m := mustParse(t, minimal+"\nload:\n  enabled: true\n  source: "+source+
			"\n  source_config:\n    path: traffic/sample\n")
		require.Zero(t, m.Load.Thresholds.P95Increase,
			"source %s carries no baseline, so a default threshold is one that can never fire", source)
		require.InDelta(t, 0.01, m.Load.Thresholds.ErrorRate, 1e-9,
			"source %s still gets the threshold it can measure", source)
	}

	m := mustParse(t, minimal+"\nload:\n  enabled: true\n  source: otel\n"+
		"  source_config:\n    path: traffic/production.otlp.json\n")
	require.InDelta(t, 0.25, m.Load.Thresholds.P95Increase, 1e-9)
}

func TestParse_RefusesQueryCountIncreaseBecauseNothingReadsIt(t *testing.T) {
	t.Parallel()
	// It reached the schema, the Go type and the normalizer, and no load run
	// counts statements. Every source, because the problem is not the source.
	for _, source := range []string{"otel", "access_log", "none"} {
		body := minimal + "\nload:\n  enabled: true\n  source: " + source +
			"\n  source_config:\n    path: traffic/sample\n" +
			"  thresholds:\n    query_count_increase: 0.2\n"
		msg := messages(problems(t, mustFail(t, body)))
		require.Contains(t, msg, "Nothing measures query_count_increase.")
		require.Contains(t, msg, "insights.query_regression")
	}
}

func TestParse_RefusesAProjectForTheProviderThatHasNone(t *testing.T) {
	t.Parallel()
	// The same rule as query_count_increase above, one field along. pgurl has
	// no account and therefore no project: the server it uses is named by
	// api_key_env, because for that provider the connection string is the
	// credential. Accepting the field and reading nothing is how somebody
	// writes it, commits it, and believes it.
	body := minimal + "\ndatabase:\n  provider: pgurl\n  project: my-project\n"
	msg := messages(problems(t, mustFail(t, body)))
	require.Contains(t, msg, "The pgurl provider has no project")
	require.Contains(t, msg, "database.api_key_env")

	// And the providers that do have one keep it.
	require.NotNil(t, mustParse(t, minimal+
		"\ndatabase:\n  provider: neon\n  project: my-project\n").Database)
}

func TestParse_RefusesAXataProjectWithoutBothHalves(t *testing.T) {
	t.Parallel()
	// Xata addresses a project by an organization and a project identifier,
	// both path segments of every call the provider makes, and neither can be
	// discovered from the other. A manifest holding one of them would validate,
	// commit, and fail at the first refresh with a 404 about a path nobody
	// wrote, so it is refused here instead.
	for _, project := range []string{"my-project", "my-org/", "/my-project", "a/b/c"} {
		body := minimal + "\ndatabase:\n  provider: xata\n  project: " + project + "\n"
		msg := messages(problems(t, mustFail(t, body)))
		require.Contains(t, msg, "The xata provider addresses a project by organization and project",
			"database.project %q is not <organization>/<project>", project)
	}

	require.NotNil(t, mustParse(t, minimal+
		"\ndatabase:\n  provider: xata\n  project: my-org/my-project\n").Database,
		"and a project naming both halves is accepted")
}

func TestNormalize_LeavesQueryCountIncreaseAloneWhenNobodySetIt(t *testing.T) {
	t.Parallel()
	// The normalizer used to fill it in, which meant every manifest carried a
	// threshold nothing read.
	m := mustParse(t, minimal+"\nload:\n  enabled: true\n  source: otel\n"+
		"  source_config:\n    path: traffic/production.otlp.json\n")
	require.Zero(t, m.Load.Thresholds.QueryCountIncrease)
}

// TestParse_ARouteListKeepsItsMethod is the regression for a defect that made
// every documented safe and unsafe route inert.
//
// The documentation's own example is `safe_routes: ["GET /*", "POST
// /api/search"]` and `unsafe_routes: ["POST /api/payments/*", "DELETE /*"]`.
// Normalisation prefixed anything not starting with a slash with one, so
// "DELETE /*" became "/DELETE /*", and the matcher splits a pattern on its
// first space and compares the method exactly. "/DELETE" is not "DELETE", so
// the pattern matched nothing.
//
// The safe list failing that way is loud: nothing is allowed, so the run
// refuses everything and says so. The unsafe list failing that way is silent
// and is the reason this is a defect rather than an annoyance: an unsafe list
// that matches nothing refuses nothing, and a run under a permissive safe list
// sends the deletes the author wrote it to prevent.
func TestParse_ARouteListKeepsItsMethod(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+`
load:
  enabled: true
  source: access_log
  source_config:
    path: traffic/sample
  safe_routes: ["GET /*", "POST /api/search", "/health/"]
  unsafe_routes: ["DELETE /**", "post /api/payments/*"]
`)
	require.Equal(t, []string{"GET /*", "POST /api/search", "/health"}, m.Load.SafeRoutes)
	// The method is upper cased, because the matcher compares it without
	// regard to case and two spellings of one method in a stored list is a
	// difference a reader has to decide is meaningless.
	require.Equal(t, []string{"DELETE /**", "POST /api/payments/*"}, m.Load.UnsafeRoutes)
}

// TestParse_ARouteThatIsNotAMethodIsStillAPath keeps the fix from reading a
// path with a space in it as a method.
func TestParse_ARouteThatIsNotAMethodIsStillAPath(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+`
load:
  enabled: true
  source: access_log
  source_config:
    path: traffic/sample
  safe_routes: ["/api/v1/../v2/things", "things", "SUBSCRIBE /events"]
`)
	require.Equal(t, []string{"/api/v2/things", "/things", "/SUBSCRIBE /events"},
		m.Load.SafeRoutes,
		"only a method the matcher would compare is split off; anything else stays a path, "+
			"which is what it was before this fix and what a strange entry should stay")
}

// TestParse_TheUnsafeListActuallyRefusesTheRoutesItNames crosses the boundary
// the defect lived on.
//
// The two tests above are about the strings the manifest holds. This one is
// about the only thing that matters: what the load generator does with them.
// A structural assertion that a list contains the right words guards against a
// regression of something already known and discovers nothing, so it is paired
// with the real matcher rather than left on its own.
func TestParse_TheUnsafeListActuallyRefusesTheRoutesItNames(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+`
load:
  enabled: true
  source: access_log
  source_config:
    path: traffic/sample
  safe_routes: ["/**"]
  unsafe_routes: ["DELETE /**", "POST /api/payments/*"]
`)
	shape := load.Shape{Routes: []load.Route{
		{Method: "GET", Path: "/customers", Weight: 1},
		{Method: "DELETE", Path: "/customers/{id}", Weight: 1},
		{Method: "POST", Path: "/api/payments/charge", Weight: 1},
		{Method: "POST", Path: "/api/search", Weight: 1},
	}}
	sendable, refused := shape.Safe(m.Load.SafeRoutes, m.Load.UnsafeRoutes)

	sent := []string{}
	for _, r := range sendable.Routes {
		sent = append(sent, r.String())
	}
	held := []string{}
	for _, r := range refused {
		held = append(held, r.String())
	}
	require.Equal(t, []string{"GET /customers", "POST /api/search"}, sent)
	require.Equal(t, []string{"DELETE /customers/{id}", "POST /api/payments/charge"}, held,
		"an unsafe list that matches nothing refuses nothing, and a permissive safe list "+
			"then sends the deletes the author wrote the entry to prevent")
}

// TestParse_ADeleteThatCarriesAnIDIsStillARefusedDelete carries the
// documentation's own strings through the real matcher against a realistic
// path.
//
// The tests above assert what normalizeRoute produced and stop there, and an
// assertion about the normaliser is not an assertion about the decision. That
// gap hid a second defect one layer past the first, found by golden-isolation
// reviewing the fix: `*` covers exactly one segment, so `DELETE /*` matches
// `DELETE /orders` and not `DELETE /orders/42`, and a delete almost always
// carries an id.
//
// The safe list has to be permissive across methods for this to be visible at
// all, and that is the shape the hazard lives in rather than a contrivance. A
// safe list naming a method already refuses every delete on its own, so the
// unsafe list is doing nothing there either way; it is the manifest that says
// "send everything except these" where the unsafe list is the only thing
// holding a delete back. Getting this wrong there is silent, which is why the
// documentation now writes `**` and this is the guard.
//
// The fix was the documentation rather than the matcher: making `*` span
// segments would change what every deployed manifest already means.
func TestParse_ADeleteThatCarriesAnIDIsStillARefusedDelete(t *testing.T) {
	t.Parallel()
	m := mustParse(t, minimal+`
load:
  enabled: true
  source: access_log
  source_config:
    path: traffic/sample
  safe_routes: ["/**"]
  unsafe_routes: ["POST /api/payments/**", "DELETE /**"]
`)
	shape := load.Shape{Routes: []load.Route{
		{Method: "GET", Path: "/api/orders", Weight: 1},
		{Method: "DELETE", Path: "/orders", Weight: 1},
		{Method: "DELETE", Path: "/orders/42", Weight: 1},
		{Method: "DELETE", Path: "/api/orders/42", Weight: 1},
		{Method: "POST", Path: "/api/payments/charge", Weight: 1},
	}}
	sendable, refused := shape.Safe(m.Load.SafeRoutes, m.Load.UnsafeRoutes)

	sent := []string{}
	for _, r := range sendable.Routes {
		sent = append(sent, r.String())
	}
	held := []string{}
	for _, r := range refused {
		held = append(held, r.String())
	}
	require.Equal(t, []string{"GET /api/orders"}, sent)
	require.Equal(t, []string{
		"DELETE /orders", "DELETE /orders/42", "DELETE /api/orders/42",
		"POST /api/payments/charge",
	}, held,
		"a delete almost always carries an id, so an unsafe list that only blocks the "+
			"top level blocks the one case nobody sends")
}

func TestServiceCannotRequestPgurlAdmin(t *testing.T) {
	for _, body := range []string{
		minimal + "    env:\n      - name: PGURL_ADMIN_URL\ndatabase:\n  provider: pgurl\n",
		minimal + "    env:\n      - name: OTHER\n        from: MY_ADMIN\ndatabase:\n  provider: pgurl\n  api_key_env: MY_ADMIN\n",
	} {
		require.Contains(t, messages(problems(t, mustFail(t, body))), "pgurl admin login")
	}
}
