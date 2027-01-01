package env

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	reportpkg "github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func builtFrom(name string, kind schema.ServiceKind, image string, needs ...string) schema.Service {
	s := schema.Service{Name: name, Kind: kind, DependsOn: needs, Build: &schema.Build{Strategy: schema.BuildDockerfile}}
	if image != "" {
		s.Build = &schema.Build{Strategy: schema.BuildImage, Image: image}
	}
	return s
}

// shopRepo is a repository that publishes acme/shop: its git remote has the name.
func shopRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	all := map[string]string{
		"package.json": `{"name":"storefront"}`, "Dockerfile": "FROM node\nCOPY . .\n",
		".git/config": "[remote \"origin\"]\n\turl = https://someone:hunter2@github.com/acme/shop.git\n",
	}
	for name, body := range files {
		all[name] = body
	}
	for name, body := range all {
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
	return root
}

// markedReport runs the rule over a healthy run and returns what a person reads.
func markedReport(t *testing.T, root string, services []schema.Service, opened string) (*TestReport, string) {
	t.Helper()
	o := &Orchestrator{opts: Options{Root: root, Manifest: &schema.Manifest{
		Services: services, Workflows: []schema.Workflow{{Name: "login"}},
	}}}
	report := passingReport("login")
	o.markNotBuilt(report, []provider.RunningService{{Name: opened, Kind: "web", URL: "http://127.0.0.1:1"}})
	run := reportpkg.Run{Declared: 1, Notes: report.Notes}
	for _, r := range report.Results {
		run.Workflows = append(run.Workflows, reportpkg.Workflow{Name: r.Workflow, Verdict: r.Outcome.Verdict, Detail: r.Outcome.Detail})
	}
	return report, run.Markdown()
}

// Every shape a workflow's page can come from, and whether its pass can be about
// the change. The first is the one that was reported as a pass, from a manifest
// that is older than any question af init asks.
func TestMarkNotBuilt_APassNeedsSomethingFromTheChange(t *testing.T) {
	t.Parallel()
	const web, worker = schema.ServiceWeb, schema.ServiceWorker
	for _, cell := range []struct {
		name     string
		services []schema.Service
		verdict  string
	}{
		{"our own published image", []schema.Service{builtFrom("app", web, "ghcr.io/acme/shop:1")}, "unverified"},
		{"somebody else's image", []schema.Service{builtFrom("app", web, "grafana/grafana:1")}, "unverified"},
		{"a published page beside a built worker", []schema.Service{
			builtFrom("app", web, "acme/shop:1"), builtFrom("jobs", worker, "")}, "unverified"},
		{"a gateway in front of a built service", []schema.Service{
			builtFrom("app", web, "caddy:2", "mid"), builtFrom("mid", worker, "acme/mid", "api"),
			builtFrom("api", worker, "")}, "pass"},
		{"images that need each other", []schema.Service{
			builtFrom("app", web, "a", "b"), builtFrom("b", worker, "b", "app")}, "unverified"},
		{"another page is built", []schema.Service{
			builtFrom("app", web, "caddy:2"), builtFrom("shop", web, "")}, "pass"},
		{"everything is built", []schema.Service{builtFrom("app", web, "")}, "pass"},
		{"no build is named", []schema.Service{{Name: "app", Kind: web}}, "pass"},
		{"a Dockerfile that is only the release", []schema.Service{{Name: "app", Kind: web,
			Build: &schema.Build{Strategy: schema.BuildDockerfile, Dockerfile: "release.Dockerfile"}}}, "unverified"},
		{"the same, found by its directory", []schema.Service{{Name: "app", Kind: web, Path: "release"}}, "unverified"},
		{"the stage that is only the release", []schema.Service{{Name: "app", Kind: web,
			Build: &schema.Build{Dockerfile: "stages.Dockerfile", Target: "release"}}}, "unverified"},
		{"the service is not in the manifest", []schema.Service{builtFrom("shop", web, "")}, "unverified"},
	} {
		t.Run(cell.name, func(t *testing.T) {
			t.Parallel()
			release := "FROM ghcr.io/acme/shop:latest\nENV A=1\n"
			root := shopRepo(t, map[string]string{
				"release.Dockerfile": release, "release/Dockerfile": release,
				"stages.Dockerfile": "FROM ghcr.io/acme/shop AS release\nFROM node AS dev\nCOPY . .\n",
			})
			report, _ := markedReport(t, root, cell.services, "app")
			require.Equal(t, cell.verdict, report.Results[0].Outcome.Verdict)
			if cell.verdict == "unverified" {
				require.Equal(t, 0, report.Passed)
				require.Equal(t, 1, report.Unverified)
				require.Contains(t, report.Results[0].Outcome.Detail, "The environment opens app")
			}
		})
	}
}

// An image beside a healthy application. Whether the report may say ready to merge
// depends on who makes it, and on nothing the manifest's author had to know.
func TestMarkNotBuilt_AnImageBesideTheApplication(t *testing.T) {
	t.Parallel()
	external := builtFrom("side", schema.ServiceWorker, "acme/storefront:1")
	external.Build.External = true
	claimed := builtFrom("side", schema.ServiceWorker, "ghcr.io/acme/shop:1")
	claimed.Build.External = true
	sibling := builtFrom("side", schema.ServiceWorker, "ghcr.io/acme/postgres-with-extension:1")
	sibling.Build.External = true
	unread := builtFrom("side", schema.ServiceWorker, "${REGISTRY}/tool:1")
	unread.Build.External = true
	for _, cell := range []struct {
		name  string
		side  schema.Service
		ready bool
	}{
		{"a mail catcher", builtFrom("side", schema.ServiceWorker, "axllent/mailpit:1"), true},
		{"our own worker", builtFrom("side", schema.ServiceWorker, "ghcr.io/acme/shop:1"), false},
		{"our own worker behind a Dockerfile", schema.Service{Name: "side", Kind: schema.ServiceWorker, Path: "side"}, false},
		{"only the project's name", builtFrom("side", schema.ServiceWorker, "acme/storefront:1"), false},
		{"a person said it is not ours", external, true},
		{"that answer does not change what we publish", claimed, false},
		{"a name with a variable", builtFrom("side", schema.ServiceWorker, "${REGISTRY}/tool:1"), false},
		{"a person cannot answer for a name nobody can read", unread, false},
		{"our own image as an argument's default", schema.Service{Name: "side", Kind: schema.ServiceWorker, Path: "default"}, false},
		{"an argument with no default", schema.Service{Name: "side", Kind: schema.ServiceWorker, Path: "bare"}, false},
		{"our own image as the manifest's argument", schema.Service{Name: "side", Kind: schema.ServiceWorker,
			Build: &schema.Build{Dockerfile: "catcher/Dockerfile", Args: map[string]string{"BASE": "ghcr.io/acme/shop:1"}}}, false},
		{"somebody else's image as a default", schema.Service{Name: "side", Kind: schema.ServiceWorker, Path: "catcher"}, true},
		{"the owner's other image, from another repository", sibling, true},
		{"the owner's other image", builtFrom("side", schema.ServiceWorker, "ghcr.io/acme/worker:1"), false},
		{"the same name from another owner", builtFrom("side", schema.ServiceWorker, "quay.io/shop/shop:1"), false},
		{"nothing published", builtFrom("side", schema.ServiceWorker, ""), true},
	} {
		t.Run(cell.name, func(t *testing.T) {
			t.Parallel()
			root := shopRepo(t, map[string]string{
				"side/Dockerfile": "FROM ghcr.io/acme/shop:1\n", "bare/Dockerfile": "ARG BASE\nFROM ${BASE}\n",
				"default/Dockerfile": "ARG BASE=ghcr.io/acme/shop:1\nFROM ${BASE}\n", "catcher/Dockerfile": "ARG BASE=axllent/mailpit:1\nFROM ${BASE}\n",
			})
			report, page := markedReport(t, root, []schema.Service{builtFrom("app", schema.ServiceWeb, ""), cell.side}, "app")
			require.Equal(t, "pass", report.Results[0].Outcome.Verdict)
			require.Equal(t, cell.ready, strings.Contains(page, "Antifailure: Ready to merge"), page)
			if cell.side.Build == nil || cell.side.Build.Image != "" {
				require.Contains(t, page, "side (", "the image is named either way")
				require.NotContains(t, strings.Join(report.Notes, " "), "that somebody else makes", "that is more than anybody knows")
				if strings.HasPrefix(cell.name, "the owner's other image") && !cell.ready {
					require.Contains(t, page, "If the image of side is not built from this repository, set external: true under its build")
				}
			}
		})
	}
}

// With no web service there is no page to doubt. Test itself stops before this,
// with AF-AGT-001.
func TestMarkNotBuilt_AProjectWithNoPage(t *testing.T) {
	t.Parallel()
	for image, ready := range map[string]bool{"axllent/mailpit:1": true, "ghcr.io/acme/shop:1": false} {
		o := &Orchestrator{opts: Options{Root: shopRepo(t, nil), Manifest: &schema.Manifest{
			Services:  []schema.Service{builtFrom("jobs", schema.ServiceWorker, ""), builtFrom("side", schema.ServiceWorker, image)},
			Workflows: []schema.Workflow{{Name: "login", Surface: schema.SurfaceDesktop}},
		}}}
		report := passingReport("login")
		o.markNotBuilt(report, []provider.RunningService{{Name: "jobs", Kind: "worker"}})
		require.Equal(t, "pass", report.Results[0].Outcome.Verdict)
		page := reportpkg.Run{Declared: 1, Notes: report.Notes, Workflows: []reportpkg.Workflow{{Name: "login", Verdict: "pass"}}}.Markdown()
		require.Equal(t, ready, strings.Contains(page, "Antifailure: Ready to merge"), page)
		require.Contains(t, page, "side (")
	}
}

func TestMarkNotBuilt_NoLoginIsPrinted(t *testing.T) {
	t.Parallel()
	image := "someone:hunter2@registry.example.com/acme/shop:1"
	for _, services := range [][]schema.Service{
		{builtFrom("app", schema.ServiceWeb, image)},
		{builtFrom("app", schema.ServiceWeb, ""), builtFrom("side", schema.ServiceWorker, image)},
	} {
		report, page := markedReport(t, shopRepo(t, nil), services, "app")
		said, err := json.Marshal(report)
		require.NoError(t, err)
		require.Contains(t, string(said), "registry.example.com/acme/shop:1")
		require.NotContains(t, string(said)+page, "hunter2")
	}
}

func TestMarkNotBuilt_OnlyABrowserPassIsChanged(t *testing.T) {
	t.Parallel()
	o := &Orchestrator{opts: Options{Manifest: &schema.Manifest{
		Services:  []schema.Service{builtFrom("app", schema.ServiceWeb, "acme/app:1")},
		Workflows: []schema.Workflow{{Name: "broken"}, {Name: "window", Surface: schema.SurfaceDesktop}},
	}}}
	report := passingReport("broken", "window", "command")
	report.Results[0].Outcome.Verdict = "fail"
	o.markNotBuilt(report, []provider.RunningService{{Name: "app", Kind: "web", URL: "http://127.0.0.1:1"}})
	require.Equal(t, "fail", report.Results[0].Outcome.Verdict)
	require.Equal(t, "pass", report.Results[1].Outcome.Verdict, "a desktop window is not the image's page")
	require.Equal(t, "pass", report.Results[2].Outcome.Verdict, "a terminal workflow opens no page")
	require.Len(t, report.Notes, 1, "no workflow says it, so the run does")
	require.Contains(t, report.Notes[0], "nothing here was built from this repository")
}

// The rule above is worth nothing if Test does not call it, and Test needs a
// running environment, so the call is read from its source.
func TestMarkNotBuilt_TestCallsItBeforeTheVerdictsAreReported(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("test.go")
	require.NoError(t, err)
	marked := strings.Index(string(src), "o.markNotBuilt(report, status.Services)")
	require.Positive(t, marked, "nothing calls it")
	require.Less(t, marked, strings.Index(string(src), "o.reportVerdicts(rs, id, report.Results)"))
}

func TestOptionalMissingCodeCannotProveAPass(t *testing.T) {
	o := &Orchestrator{opts: Options{Root: shopRepo(t, nil), Manifest: &schema.Manifest{
		Services:  []schema.Service{builtFrom("web", schema.ServiceWeb, "acme/shop:1"), builtFrom("side", schema.ServiceWeb, "")},
		Workflows: []schema.Workflow{{Name: "login"}},
	}}}
	report := passingReport("login")
	o.markNotBuilt(report, []provider.RunningService{{Name: "web", Kind: "web", URL: "http://web.test"}, {Name: "side", State: provider.NotStarted}})
	require.Equal(t, 1, report.Unverified)
}

func TestHelperCoverage(t *testing.T) {
	for _, state := range []string{"running", provider.NotStarted} {
		t.Run(state, func(t *testing.T) {
			o := &Orchestrator{opts: Options{Root: shopRepo(t, nil), Manifest: &schema.Manifest{
				Services:  []schema.Service{builtFrom("web", schema.ServiceWeb, ""), builtFrom("jobs", schema.ServiceWorker, "")},
				Workflows: []schema.Workflow{{Name: "home"}},
			}}}
			report := passingReport("home")
			o.markNotBuilt(report, []provider.RunningService{
				{Name: "jobs", Kind: "worker", State: state},
				{Name: "web", Kind: "web", URL: "http://web.test", State: "running"},
			})
			require.Equal(t, 1, report.Passed)
			if state == provider.NotStarted {
				require.Contains(t, strings.Join(report.Notes, " "), "jobs did not start")
				require.Contains(t, strings.Join(report.Notes, " "), "not checked")
			} else {
				require.Empty(t, report.Notes)
			}
		})
	}
}
