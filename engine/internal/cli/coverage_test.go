package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Route coverage, end to end through the functions that feed it and the command
// that prints it. The fixture is a small Next app with a page per shape, one API
// file exporting two methods, and a platform cron, so every route kind and every
// observation source has something to land on.

// covEpoch is the fixed time every coverage test runs at.
var covEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// coverageManifest is the fixture manifest. The policy block is appended by the
// test that needs one.
const coverageManifest = `version: 1
name: shop
services:
  - name: web
    port: 3000
    command: node server.js
  - name: daily
    kind: cron
    schedule: "0 3 * * *"
    health_path: /api/cron/daily
personas:
  - name: owner
    email: owner@example.test
    role: owner
    login: password
workflows:
  - name: browse-about
    description: Open the about page and read it.
    persona: owner
    start_path: /about
`

// coverageProject writes the fixture and returns its directory. The inventory it
// yields is six routes: pages /, /about and /posts/[id]; API GET and POST
// /api/orders; and the cron GET /api/cron/daily.
func coverageProject(t *testing.T, policy string) string {
	t.Helper()
	dir := t.TempDir()
	writeCoverageFile(t, filepath.Join(dir, "antifailure.yaml"), coverageManifest+policy)
	writeCoverageFile(t, filepath.Join(dir, "package.json"), `{"name": "shop", "dependencies": {"next": "14.2.5"}}`+"\n")
	writeCoverageFile(t, filepath.Join(dir, "app", "page.tsx"), "export default function Home() { return null }\n")
	writeCoverageFile(t, filepath.Join(dir, "app", "about", "page.tsx"), "export default function About() { return null }\n")
	writeCoverageFile(t, filepath.Join(dir, "app", "posts", "[id]", "page.tsx"), "export default function Post() { return null }\n")
	writeCoverageFile(t, filepath.Join(dir, "app", "api", "orders", "route.ts"),
		"export async function GET() { return Response.json([]) }\nexport async function POST() { return Response.json({}) }\n")
	return dir
}

func writeCoverageFile(t *testing.T, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

// coverageEnv is the Env coverage reads: a working directory and a fixed clock.
func coverageEnv(dir string) *Env {
	return &Env{WorkDir: dir, Clock: clock.NewFake(covEpoch), Getenv: func(string) string { return "" }}
}

// coverageStatus is the status of one route in a report, by method and pattern.
func coverageStatus(t *testing.T, rep *coverage.Report, method, pattern string) coverage.RouteStatus {
	t.Helper()
	for _, rs := range rep.Routes {
		if rs.Method == method && rs.Pattern == pattern {
			return rs
		}
	}
	require.FailNow(t, "route not in report", "%s %s", method, pattern)
	return coverage.RouteStatus{}
}

func loadCoverageManifest(t *testing.T, dir string) *schema.Manifest {
	t.Helper()
	m, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	return m
}

func TestCoverage_WorkflowObservationsExerciseRoutes(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	run := report.Run{
		Declared: 1,
		Workflows: []report.Workflow{{
			Name:    "browse-about",
			Verdict: "pass",
			Visited: []string{"http://localhost:3000/posts/42"},
			Requests: []explore.Request{
				{Method: "POST", Path: "/api/orders"},
			},
		}},
	}
	rep := buildCoverage(e, m, &run, covEpoch, "ci")

	require.Equal(t, 6, rep.Total)
	post := coverageStatus(t, rep, "POST", "/api/orders")
	require.Equal(t, coverage.StatusExercised, post.Status)
	require.Equal(t, []string{"workflow:browse-about"}, post.By)

	dyn := coverageStatus(t, rep, "GET", "/posts/[id]")
	require.Equal(t, coverage.StatusExercised, dyn.Status, "a concrete visited path lands on the dynamic route")
	require.Equal(t, []string{"workflow:browse-about"}, dyn.By)
}

func TestCoverage_StartPathOnlyTargetsAndDoesNotExercise(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}}}
	rep := buildCoverage(e, m, &run, covEpoch, "ci")

	about := coverageStatus(t, rep, "GET", "/about")
	require.Equal(t, coverage.StatusTargeted, about.Status)
	require.Equal(t, 0, rep.Exercised)
	require.Equal(t, 1, rep.Targeted)
	require.NotContains(t, rep.Notes, "the environment did not run, so no route was exercised",
		"a workflow ran, so the environment did run")
}

func TestCoverage_ExplorationVisitsAndRequestsCount(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	run := report.Run{
		Declared:  1,
		Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}},
		Exploration: &report.Exploration{
			Declared: []string{"wander"},
			Results: []explore.Exploration{{
				Name:    "wander",
				Visited: []string{"http://localhost:3000/"},
				Requests: []explore.Request{
					{Method: "GET", Path: "/api/orders?status=open"},
				},
			}},
		},
	}
	rep := buildCoverage(e, m, &run, covEpoch, "ci")

	require.Equal(t, coverage.StatusExercised, coverageStatus(t, rep, "GET", "/").Status)
	require.Equal(t, []string{"exploration:wander"}, coverageStatus(t, rep, "GET", "/").By)
	require.Equal(t, coverage.StatusExercised, coverageStatus(t, rep, "GET", "/api/orders").Status,
		"a query string is not part of the route")
}

func TestCoverage_UnavailableExplorationIsNotRead(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	run := report.Run{
		Declared:  1,
		Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}},
		Exploration: &report.Exploration{
			Unavailable: "the browser could not start",
			Results:     []explore.Exploration{{Name: "wander", Visited: []string{"http://localhost:3000/"}}},
		},
	}
	rep := buildCoverage(e, m, &run, covEpoch, "ci")
	require.Equal(t, coverage.StatusUntouched, coverageStatus(t, rep, "GET", "/").Status)
}

func TestCoverage_LoadRouteCountsOnlyWhenSent(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	run := report.Run{
		Declared:  1,
		Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}},
		Load: &report.Load{Routes: []report.LoadRoute{
			{Route: "POST /api/orders", Sent: 12},
			{Route: "GET /api/orders", Sent: 0},
		}},
	}
	rep := buildCoverage(e, m, &run, covEpoch, "ci")

	sent := coverageStatus(t, rep, "POST", "/api/orders")
	require.Equal(t, coverage.StatusExercised, sent.Status)
	require.Equal(t, []string{"load"}, sent.By)

	notSent := coverageStatus(t, rep, "GET", "/api/orders")
	require.Equal(t, coverage.StatusUntouched, notSent.Status, "a route the generator never sent is not reached")
}

func TestCoverage_CronFireCountsOnlyWithinTheRun(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)

	// One fire inside the window and one from two days before it.
	writeCronLedger(t, dir, []cronFire{
		{Name: "daily", At: covEpoch.Add(-48 * time.Hour)},
		{Name: "daily", At: covEpoch.Add(time.Minute)},
	})
	run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}}}
	rep := buildCoverage(e, m, &run, covEpoch, "ci")

	cron := coverageStatus(t, rep, "GET", "/api/cron/daily")
	require.Equal(t, coverage.StatusExercised, cron.Status)
	require.Equal(t, []string{"cron:daily"}, cron.By)

	// The same ledger read from a later start counts nothing: the only fire
	// inside the window is the one at covEpoch+1m, which is before this start.
	later := buildCoverage(e, m, &run, covEpoch.Add(time.Hour), "ci")
	require.Equal(t, coverage.StatusUntouched, coverageStatus(t, later, "GET", "/api/cron/daily").Status)
}

func TestCoverage_StaleProfileIsNotUsedForOrdering(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	writeProfile(t, dir, covEpoch.AddDate(0, 0, -60))
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}}}
	rep := buildCoverage(e, m, &run, covEpoch, "ci")

	require.False(t, rep.ProfileUsed)
	require.Zero(t, coverageStatus(t, rep, "POST", "/api/orders").Requests)
	require.True(t, containsNote(rep.Notes, "collected 60 days ago"), "notes: %v", rep.Notes)
}

func TestCoverage_FreshProfileOrdersUntouchedByProductionShare(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	writeProfile(t, dir, covEpoch.Add(-24*time.Hour))
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}}}
	rep := buildCoverage(e, m, &run, covEpoch, "ci")

	require.True(t, rep.ProfileUsed)
	first := rep.Routes[0]
	require.Equal(t, coverage.StatusUntouched, first.Status)
	require.Equal(t, "POST", first.Method)
	require.Equal(t, "/api/orders", first.Pattern)
	require.InDelta(t, 0.9, first.Share, 1e-9)
}

// writeProfile writes a traffic profile collected at the given time. The POST to
// /api/orders carries 900 of the 1000 production requests.
func writeProfile(t *testing.T, dir string, collected time.Time) {
	t.Helper()
	body := fmt.Sprintf(`{
  "collected_at": %q,
  "source": "test fixture",
  "from": %q,
  "to": %q,
  "requests": 1000,
  "routes": [
    {"method": "POST", "path": "/api/orders", "requests": 900},
    {"method": "GET", "path": "/about", "requests": 100}
  ]
}
`, collected.Format(time.RFC3339), collected.Add(-7*24*time.Hour).Format(time.RFC3339), collected.Format(time.RFC3339))
	writeCoverageFile(t, filepath.Join(dir, ".antifailure", "traffic.json"), body)
}

func writeCronLedger(t *testing.T, dir string, fires []cronFire) {
	t.Helper()
	data, err := json.Marshal(fires)
	require.NoError(t, err)
	writeCoverageFile(t, filepath.Join(dir, ".antifailure", cronFireLedgerName), string(data))
}

func containsNote(notes []string, want string) bool {
	for _, n := range notes {
		if strings.Contains(n, want) {
			return true
		}
	}
	return false
}

func TestCoverage_AttachCoverageFailsTheRunOnlyUnderFail(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		policy  string
		finding bool
		level   report.Level
		verdict string
	}{
		{"fail level fails the verdict", "policy:\n  coverage:\n    level: fail\n    min_ratio: 0.9\n", true, report.LevelFail, report.VerdictFail},
		{"warn level does not", "policy:\n  coverage:\n    level: warn\n    min_ratio: 0.9\n", true, report.LevelWarn, report.VerdictWarn},
		{"no minimum raises nothing", "policy:\n  coverage:\n    level: fail\n", false, "", report.VerdictPass},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := coverageProject(t, tc.policy)
			e := coverageEnv(dir)
			m := loadCoverageManifest(t, dir)
			run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}}}

			attachCoverage(e, m, &run, covEpoch, report.Configure(m.Policy))

			require.NotNil(t, run.Coverage, "the section is always present")
			var got []report.Finding
			for _, f := range run.Findings {
				if f.Rule == report.RuleRouteCoverage {
					got = append(got, f)
				}
			}
			if !tc.finding {
				require.Empty(t, got)
				require.Equal(t, tc.verdict, run.Verdict())
				return
			}
			require.Len(t, got, 1)
			require.Equal(t, tc.level, got[0].Level)
			require.Equal(t, tc.verdict, run.Verdict())
		})
	}
}

func TestCoverage_NoEnvironmentStillReportsTheInventory(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	// The environment never came up: no workflow result, no exploration, no load.
	run := report.Run{Declared: 1}

	rep := buildCoverage(e, m, &run, covEpoch, "ci")

	require.Equal(t, 6, rep.Total)
	require.Equal(t, 0, rep.Exercised)
	// The start path still targets /about, which is a declared pointer and not
	// an observation. Everything else is untouched.
	require.Equal(t, 1, rep.Targeted)
	require.Equal(t, 5, rep.Untouched)
	require.True(t, containsNote(rep.Notes, "the environment did not run, so no route was exercised"), "notes: %v", rep.Notes)
}

func TestCoverage_TestRunCarriesWorkflowObservations(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	// The results af test gets back from the runner, with the observations the
	// runner now emits.
	var result env.WorkflowResult
	result.Workflow = "browse-about"
	result.Outcome.Verdict = "pass"
	result.Visited = []string{"http://localhost:3000/"}
	result.Requests = []env.ObservedRequest{{Method: "POST", Path: "/api/orders"}}

	rep := testCoverage(e, m, []env.WorkflowResult{result}, covEpoch)

	require.Equal(t, coverage.StatusExercised, coverageStatus(t, rep, "POST", "/api/orders").Status)
	require.Equal(t, coverage.StatusExercised, coverageStatus(t, rep, "GET", "/").Status)
}

func TestCoverage_OlderRunnerEmitsNoObservation(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)
	// An older runner emits neither field. That is no observation, so the route
	// the workflow would have reached stays untouched rather than read as
	// reached or as visited nothing.
	var result env.WorkflowResult
	result.Workflow = "browse-about"
	result.Outcome.Verdict = "pass"

	rep := testCoverage(e, m, []env.WorkflowResult{result}, covEpoch)
	require.Equal(t, 0, rep.Exercised)
}

func TestCoverage_StoredReportRoundTripsAndTheCommandPrintsIt(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)

	// Before any run, the command says so plainly and exits nonzero.
	before := runCoverage(t, dir, "coverage")
	require.NotZero(t, before.code)
	require.Contains(t, before.stdout, "No run has stored a coverage report yet. Run `af ci` or `af test` first.")

	run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}}}
	buildCoverage(e, m, &run, covEpoch, "ci")
	_, err := os.Stat(filepath.Join(dir, ".antifailure", coverageFileName))
	require.NoError(t, err, "the stored report is written by the run")

	text := runCoverage(t, dir, "coverage")
	require.Zero(t, text.code, text.stderr)
	require.Contains(t, text.stdout, "0 of 6 routes exercised")
	require.Contains(t, text.stdout, "Not exercised:")

	js := runCoverage(t, dir, "coverage", "-o", "json")
	require.Zero(t, js.code, js.stderr)
	var got coverage.Report
	require.NoError(t, json.Unmarshal([]byte(js.stdout), &got))
	require.Equal(t, 6, got.Total)
	require.Zero(t, got.Exercised)
}

func TestCoverage_RefreshPicksUpACronFireRecordedAfterTheReport(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	e := coverageEnv(dir)
	m := loadCoverageManifest(t, dir)

	run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "browse-about", Verdict: "pass"}}}
	buildCoverage(e, m, &run, covEpoch, "ci")
	require.Equal(t, coverage.StatusUntouched, coverageStatus(t, runCoverageReport(t, dir), "GET", "/api/cron/daily").Status)

	// af cron run records a fire. The stored report does not know about it until
	// it is refreshed.
	e.Clock = clock.NewFake(covEpoch.Add(time.Hour))
	recordCronFire(e, "daily")
	require.Equal(t, coverage.StatusUntouched, coverageStatus(t, runCoverageReport(t, dir), "GET", "/api/cron/daily").Status)

	refreshed := runCoverage(t, dir, "coverage", "--refresh", "-o", "json")
	require.Zero(t, refreshed.code, refreshed.stderr)
	var got coverage.Report
	require.NoError(t, json.Unmarshal([]byte(refreshed.stdout), &got))
	require.Equal(t, coverage.StatusExercised, coverageStatus(t, &got, "GET", "/api/cron/daily").Status)
}

// runCoverageReport reads the stored report the way af coverage does.
func runCoverageReport(t *testing.T, dir string) *coverage.Report {
	t.Helper()
	s, err := loadCoverage(dir)
	require.NoError(t, err)
	return &s.Report
}

type coverageResult struct {
	code   int
	stdout string
	stderr string
}

func runCoverage(t *testing.T, dir string, args ...string) coverageResult {
	t.Helper()
	var out, errW bytes.Buffer
	code := Execute(context.Background(), args, Options{
		Stdout:  &out,
		Stderr:  &errW,
		Getenv:  func(string) string { return "" },
		Clock:   clock.NewFake(covEpoch),
		WorkDir: dir,
	})
	return coverageResult{code: code, stdout: out.String(), stderr: errW.String()}
}

func TestCoverage_RecordCronFireKeepsTheNewestTwoHundred(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e := coverageEnv(dir)
	for i := 0; i < 205; i++ {
		e.Clock = clock.NewFake(covEpoch.Add(time.Duration(i) * time.Second))
		recordCronFire(e, fmt.Sprintf("job-%03d", i))
	}
	fires := readCronFireLedger(filepath.Join(dir, ".antifailure", cronFireLedgerName))
	require.Len(t, fires, cronFireLedgerKeep)
	require.Equal(t, "job-005", fires[0].Name, "the five oldest fell off")
	require.Equal(t, "job-204", fires[len(fires)-1].Name)
}

func TestCoverage_CorruptCronLedgerReadsAsEmptyAndRecovers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	e := coverageEnv(dir)
	writeCoverageFile(t, filepath.Join(dir, ".antifailure", cronFireLedgerName), "{not json")

	require.Empty(t, readCronFires(e, covEpoch))

	recordCronFire(e, "daily")
	fires := readCronFires(e, covEpoch)
	require.Len(t, fires, 1)
	require.Equal(t, "daily", fires[0].Name)
}

// A fire for a name the manifest no longer declares is dropped rather than
// becoming a visit.
func TestCoverage_FiresForUndeclaredOrRoutelessCronsAreDropped(t *testing.T) {
	t.Parallel()
	dir := coverageProject(t, "")
	m := loadCoverageManifest(t, dir)
	visits := coverageVisits(m, nil, []cronFire{{Name: "gone", At: covEpoch}})
	for _, v := range visits {
		require.NotEqual(t, "cron:gone", v.Source)
	}
	require.Empty(t, filterVisits(visits, func(v coverage.Visit) bool { return v.Observed }))
}

func filterVisits(in []coverage.Visit, keep func(coverage.Visit) bool) []coverage.Visit {
	var out []coverage.Visit
	for _, v := range in {
		if keep(v) {
			out = append(out, v)
		}
	}
	return out
}

func TestCoverage_TestRunTranslatesWorkflowObservationsIntoTheReport(t *testing.T) {
	t.Parallel()
	// reportWorkflows is the one place a runner result becomes a report workflow,
	// so the observations it carries must survive the translation.
	results := []env.WorkflowResult{{
		Workflow: "browse-about",
		Visited:  []string{"/about"},
		Requests: []env.ObservedRequest{{Method: "GET", Path: "/api/orders"}},
	}}
	got := reportWorkflows(results)
	require.Len(t, got, 1)
	require.Equal(t, []string{"/about"}, got[0].Visited)
	require.Equal(t, []explore.Request{{Method: "GET", Path: "/api/orders"}}, got[0].Requests)
}

// The first web service has no route in its code and the second has all of them, so
// there is no share. A run that was asked for one must say so.
func TestCoverage_AMinimumWithNoShareIsUnfinished(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeCoverageFile(t, filepath.Join(dir, "shop", "package.json"), `{"name": "shop", "dependencies": {"next": "14.2.5"}}`+"\n")
	writeCoverageFile(t, filepath.Join(dir, "shop", "app", "page.tsx"), "export default function Home() { return null }\n")
	m := &schema.Manifest{
		Services: []schema.Service{{Name: "api", Path: "api", Kind: schema.ServiceWeb}, {Name: "shop", Path: "shop", Kind: schema.ServiceWeb}},
		Policy:   &schema.Policy{Coverage: &schema.CoveragePolicy{Level: schema.PolicyFail, MinRatio: 0.5}},
	}
	attach := func() report.Run {
		run := report.Run{Declared: 1, Workflows: []report.Workflow{{Name: "buy", Verdict: "pass"}}}
		attachCoverage(coverageEnv(dir), m, &run, covEpoch, report.Configure(m.Policy))
		return run
	}
	run := attach()
	require.Len(t, run.Unfinished, 1)
	require.NotContains(t, run.Markdown(), "### Antifailure: Ready to merge")
	require.Contains(t, run.Markdown(), "The 1 route of shop is not counted")

	m.Policy = nil
	run = attach()
	require.Empty(t, run.Unfinished)
	require.Contains(t, run.Markdown(), "### Antifailure: Ready to merge")
}
