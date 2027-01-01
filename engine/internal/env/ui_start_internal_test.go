package env

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// asked is what the runner is told about where to begin. The runner here only
// repeats what it was handed.
func asked(t *testing.T, o *Orchestrator) (doc uiDoc, missing []string) {
	t.Helper()
	doc, rep := inspectedWith(t, o, "", "")
	return doc, rep.Missing
}

// routesOf are the routes of a web service, or of the first one without a name.
func routesOf(o *Orchestrator, service string) []coverage.Route {
	if service == "" {
		service = o.opts.Manifest.OpenedService()
	}
	return coverage.Enumerate(o.opts.Root, o.opts.Manifest, coverage.DefaultDetectors()...).RoutesOf(service)
}

// inspectedWith is the same with findings, and the whole report.
func inspectedWith(t *testing.T, o *Orchestrator, service, findings string) (doc uiDoc, rep *uiinspect.Report) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		_, inCI := ciIdentity(os.Getenv)
		require.False(t, inCI, "node is missing, and in CI that is no reason to skip")
		t.Skip("node is not installed")
	}
	runner := filepath.Join(t.TempDir(), "runner.ts")
	require.NoError(t, os.WriteFile(runner, []byte(`import { readFileSync } from "node:fs";
console.log(JSON.stringify({ ui: { verdict: "pass", detail: JSON.stringify(JSON.parse(readFileSync(0, "utf8")).ui), findings: [`+findings+`] } }))`), 0o600))
	routes := routesOf(o, service)
	rep, err := o.inspectUI(context.Background(), runner, jobDocument{Artifacts: t.TempDir()}, service, routes, 1)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(rep.Detail), &doc), rep.Detail)
	return doc, rep
}

func TestOnlyTheDefaultGivesPageChecksMoreTime(t *testing.T) {
	o := pullRequest(t).orchestrator()
	doc, _ := asked(t, o)
	require.Equal(t, int64(180_000), doc.MaxMs)
	require.Equal(t, int64(540_000), doc.MoreMs)
	o.opts.Manifest.UI = &schema.UI{Duration: "3m"}
	doc, rep := inspectedWith(t, o, "", "")
	require.Equal(t, int64(180_000), doc.MaxMs)
	require.NotContains(t, rep.Detail, "moreMs")
}

func TestPageChecksShareHalfTheTimeLeft(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		duration string
		services int
		left     time.Duration
		want     time.Duration
		extra    time.Duration
	}{
		{"", 1, 30 * time.Minute, 3 * time.Minute, 9 * time.Minute},
		{"", 1, 10 * time.Minute, 3 * time.Minute, 2 * time.Minute},
		{"", 1, 6 * time.Minute, 3 * time.Minute, 0},
		{"", 1, 2 * time.Minute, time.Minute, 0},
		{"", 1, -time.Second, 0, 0},
		{"", 2, 20 * time.Minute, 3 * time.Minute, 2 * time.Minute},
		{"", 2, 15 * time.Minute, 3 * time.Minute, 45 * time.Second},
		{"24m", 2, 10 * time.Minute, 24 * time.Minute, 0},
	} {
		target, extra, err := inspectionTime(&schema.UI{Duration: tc.duration}, now, now.Add(tc.left), tc.services)
		require.NoError(t, err)
		require.Equal(t, tc.want.Milliseconds(), target, "%+v", tc)
		require.Equal(t, tc.extra.Milliseconds(), extra, "%+v", tc)
	}
}

func TestTheRunnerIsToldWhereTheWorkflowsStart(t *testing.T) {
	c := pullRequest(t)
	o := c.orchestrator()
	o.opts.Manifest.Workflows = []schema.Workflow{
		{Name: "a", StartPath: "/customers", Surface: schema.SurfaceWeb},
		{Name: "b", StartPath: "/orders"},
		{Name: "c", StartPath: "/customers"},
		{Name: "d", StartPath: "/not-a-page", Surface: schema.SurfaceDesktop},
	}
	doc, _ := asked(t, o)
	require.Equal(t, []string{"/customers", "/orders"}, doc.WorkflowStarts)
	require.False(t, doc.Home)
}

// site is a clone whose main has a home page and one more page.
func site(t *testing.T) checkout {
	t.Helper()
	c := pullRequest(t)
	c.write("package.json", `{"dependencies":{"next":"15.0.0"}}`)
	c.write("app/page.tsx", "export default function Home() { return null }\n")
	c.write("app/orders/page.tsx", "export default function Orders() { return null }\n")
	c.commit()
	c.git("push", "-q", "origin", "HEAD:refs/heads/pages")
	c.env["GITHUB_BASE_REF"] = "pages"
	return c
}

func TestAHomePageTheChangeTookAwayIsStillExpected(t *testing.T) {
	for name, tc := range map[string]struct {
		do      func(checkout)
		home    bool
		changed []string
	}{
		"deleted": {func(c checkout) { c.git("rm", "-q", "app/page.tsx") }, true, []string{"/"}},
		"moved": {func(c checkout) {
			c.write("app/start/.keep", "")
			c.git("mv", "app/page.tsx", "app/start/page.tsx")
		}, true, []string{"/start", "/"}},
		"another page deleted": {func(c checkout) { c.git("rm", "-q", "app/orders/page.tsx") }, false, nil},
		"moved into a group, which is the same address": {func(c checkout) {
			c.write("app/(site)/.keep", "")
			c.git("mv", "app/page.tsx", "app/(site)/page.tsx")
		}, false, []string{"/"}},
	} {
		t.Run(name, func(t *testing.T) {
			c := site(t)
			tc.do(c)
			c.commit()
			doc, missing := asked(t, c.orchestrator())
			require.Equal(t, tc.home, doc.Home)
			require.Equal(t, tc.changed, doc.Changed)
			for _, m := range missing {
				require.NotContains(t, m, "could not be read")
			}
		})
	}
}

// A page can be written in Markdown, which is not code to the rest of the engine.
func TestAHomePageWrittenInMarkdownIsMissedToo(t *testing.T) {
	c := site(t)
	c.git("mv", "app/page.tsx", "app/page.mdx")
	c.commit()
	c.git("push", "-q", "origin", "HEAD:refs/heads/pages")
	c.git("rm", "-q", "app/page.mdx")
	doc, _ := asked(t, c.orchestrator())
	require.True(t, doc.Home, "not committed")
	c.commit()
	doc, _ = asked(t, c.orchestrator())
	require.True(t, doc.Home)
}

// Knowing that the home page is gone says nothing about the other pages.
func TestALostHomePageExcusesNoOtherPage(t *testing.T) {
	const defects = `{ kind: "dead_link", severity: "defect", url: "/" }, { kind: "text_clipped", severity: "defect", url: "/orders" }`
	levels := func(c checkout) map[string]report.Level {
		_, rep := inspectedWith(t, c.orchestrator(), "", defects)
		out := map[string]report.Level{}
		for _, f := range uiinspect.Findings(rep, nil, report.Configure(nil)) {
			out[f.Where] = f.Level
		}
		return out
	}
	c := site(t)
	c.git("rm", "-q", "app/page.tsx")
	c.commit()
	require.Equal(t, map[string]report.Level{"/": report.LevelFail, "/orders": report.LevelFail}, levels(c),
		"no page is tied to the change, so nothing is excused")
	c.write("app/start/page.tsx", "export default function Start() { return null }\n")
	c.commit()
	require.Equal(t, map[string]report.Level{"/": report.LevelFail, "/orders": report.LevelWarn}, levels(c),
		"the change is known to reach the start page and the lost one")
}

func TestFilesThatCannotBeReadAreNotAnAnswer(t *testing.T) {
	c := site(t)
	c.git("rm", "-q", "app/page.tsx")
	c.commit()
	o := c.orchestrator()
	o.ReadChange(context.Background(), "", false)
	c.git("update-ref", "-d", "refs/remotes/origin/pages")
	c.env["GITHUB_BASE_REF"] = ""
	for _, ref := range []string{"refs/remotes/origin/main", "refs/heads/main"} {
		c.git("update-ref", "-d", ref)
	}
	c.git("symbolic-ref", "-d", "refs/remotes/origin/HEAD")
	doc, missing := asked(t, o)
	require.False(t, doc.Home)
	require.Contains(t, missing, "The files from before the change could not be read, so a home page that it took away would not be noticed.")
}

// missingHome is what is said of "/" when it is missing and nothing in the
// project says that a page belongs there: the warning, and the limits.
func missingHome(t *testing.T, o *Orchestrator) (warned string, limits []string) {
	t.Helper()
	return missingHomeOf(t, o, "")
}

func missingHomeOf(t *testing.T, o *Orchestrator, service string) (warned string, limits []string) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		_, inCI := ciIdentity(os.Getenv)
		require.False(t, inCI, "node is missing, and in CI that is no reason to skip")
		t.Skip("node is not installed")
	}
	runner := filepath.Join(t.TempDir(), "runner.ts")
	require.NoError(t, os.WriteFile(runner, []byte(`console.log(JSON.stringify({ ui: { verdict: "skipped", homeMissing: 404, findings: [] } }))`), 0o600))
	routes := routesOf(o, service)
	rep, err := o.inspectUI(context.Background(), runner, jobDocument{Artifacts: t.TempDir()}, service, routes, 1)
	require.NoError(t, err)
	for _, f := range rep.Findings {
		require.Equal(t, "home_missing", f.Kind)
		warned += f.Detail
	}
	return warned, rep.Missing
}

// every takes each file for one of the application's.
func every(string) bool { return true }

const urls = `from django.urls import path
from . import views

urlpatterns = [
    path("", views.home),
    path("orders", views.orders),
]
`

// django is a clone of a project whose main has a page at "/", in a framework
// whose pages the engine cannot list.
func django(t *testing.T) checkout {
	t.Helper()
	c := pullRequest(t)
	c.write("server/urls.py", urls)
	c.write("server/views.py", "def home(r): pass\n")
	c.write("templates/home.html", "<h1>Home</h1>\n<p>Welcome to the shop</p>\n")
	c.write("tests/pages/home.html", "<h1>Home</h1>\n")
	c.commit()
	c.git("push", "-q", "origin", "HEAD:refs/heads/site")
	c.env["GITHUB_BASE_REF"] = "site"
	return c
}

const limit = `"/" answers 404, and no page was looked for there.`

func TestAMissingHomePageIsMentionedOnlyWhenTheChangeCouldHaveRemovedIt(t *testing.T) {
	without := strings.Replace(urls, "    path(\"\", views.home),\n", "", 1)
	for name, tc := range map[string]struct {
		do   func(checkout)
		want string
	}{
		"an API change with neither": {func(c checkout) { c.write("server/views.py", "def home(r): return 1\n") }, ""},
		"no change":                  {func(checkout) {}, ""},
		"a deleted template":         {func(c checkout) { c.git("rm", "-q", "templates/home.html") }, "this change deletes templates/home.html"},
		"a moved template":           {func(c checkout) { c.git("mv", "templates/home.html", "templates/start.html") }, "this change moves templates/home.html"},
		"an edited template":         {func(c checkout) { c.write("templates/home.html", "<h1>Hi</h1>\n") }, "this change edits templates/home.html"},
		"a new template":             {func(c checkout) { c.write("templates/new.html", "<h1>Hi</h1>\n") }, ""},
		"a page of the tests":        {func(c checkout) { c.git("rm", "-q", "tests/pages/home.html") }, ""},
		"a removed root route":       {func(c checkout) { c.write("server/urls.py", without) }, "this change takes away a route for it in server/urls.py"},
		"another route removed": {func(c checkout) {
			c.write("server/urls.py", strings.Replace(urls, "    path(\"orders\", views.orders),\n", "", 1))
		}, ""},
		"a root route moved down": {func(c checkout) {
			c.write("server/urls.py", strings.Replace(without, "views.orders),\n", "views.orders),\n    path(\"\", views.home),\n", 1))
		}, ""},
		"a root route moved to another file": {func(c checkout) {
			c.write("server/urls.py", without)
			c.write("server/pages.py", "pages = [\n  path(\"\", views.home),\n]\n")
		}, ""},
	} {
		for _, committed := range []bool{true, false} {
			t.Run(name+map[bool]string{true: ", committed", false: ", not committed"}[committed], func(t *testing.T) {
				c := django(t)
				tc.do(c)
				if committed {
					c.commit("--allow-empty")
				}
				warned, limits := missingHome(t, c.orchestrator())
				if tc.want == "" {
					require.Empty(t, warned)
					require.Contains(t, limits, limit)
					return
				}
				require.Contains(t, warned, tc.want)
				require.NotContains(t, limits, limit)
			})
		}
	}
	t.Run("the main branch at night", func(t *testing.T) {
		c := django(t)
		c.git("checkout", "-q", "main")
		c.env["GITHUB_BASE_REF"] = ""
		warned, limits := missingHome(t, c.orchestrator())
		require.Empty(t, warned)
		require.Contains(t, limits, limit)
	})
	t.Run("a change nobody can read", func(t *testing.T) {
		c := pullRequest(t)
		for _, ref := range []string{"refs/remotes/origin/main", "refs/heads/main"} {
			c.git("update-ref", "-d", ref)
		}
		c.git("symbolic-ref", "-d", "refs/remotes/origin/HEAD")
		warned, _ := missingHome(t, c.orchestrator())
		require.Contains(t, warned, "the change could not be read")
	})
	t.Run("a framework whose pages are known", func(t *testing.T) {
		c := site(t)
		c.write("public/old.html", "<p>x</p>")
		c.commit()
		c.git("push", "-q", "origin", "HEAD:refs/heads/pages")
		c.git("rm", "-q", "public/old.html")
		c.commit()
		warned, limits := missingHome(t, c.orchestrator())
		require.Empty(t, warned)
		require.Contains(t, limits, limit)
	})
}

// two is a project with two web services, each in a folder of its own.
func two(c checkout) *Orchestrator {
	o := c.orchestrator()
	for _, name := range []string{"site", "api"} {
		o.opts.Manifest.Services = append(o.opts.Manifest.Services, schema.Service{Name: name, Kind: schema.ServiceWeb, Path: name})
	}
	o.opts.Manifest.Workflows = []schema.Workflow{{Name: "a", StartPath: "/orders"}}
	return o
}

// Each of two applications has a "/" of its own, and a change takes away the one
// it touches.
func TestAHomePageIsMissedInTheApplicationThatLostIt(t *testing.T) {
	c := pullRequest(t)
	for _, app := range []string{"site", "api"} {
		c.write(app+"/urls.py", urls)
		c.write(app+"/templates/home.html", "<h1>Home</h1>\n")
	}
	c.commit()
	c.git("push", "-q", "origin", "HEAD:refs/heads/both")
	c.env["GITHUB_BASE_REF"] = "both"
	warned := func(service string) string { w, _ := missingHomeOf(t, two(c), service); return w }

	c.git("rm", "-q", "api/templates/home.html")
	c.commit()
	require.Empty(t, warned(""))
	require.Contains(t, warned("api"), "this change deletes api/templates/home.html")

	c.git("reset", "-q", "--hard", "origin/both")
	c.write("site/urls.py", strings.Replace(urls, "    path(\"\", views.home),\n", "", 1))
	require.Contains(t, warned(""), "a route for it in site/urls.py")
	require.Empty(t, warned("api"))

	// Given to the other application, it is gone from this one all the same.
	c.write("api/more.py", "    path(\"\", views.home),\n")
	require.Contains(t, warned(""), "a route for it in site/urls.py", "not committed")
	require.Empty(t, warned("api"))
	c.commit()
	require.Contains(t, warned(""), "a route for it in site/urls.py")
	require.Empty(t, warned("api"))
}

func TestAPageFileIsMissedInTheApplicationThatLostIt(t *testing.T) {
	c := pullRequest(t)
	for _, app := range []string{"site", "api"} {
		c.write(app+"/package.json", `{"dependencies":{"next":"15.0.0"}}`)
		c.write(app+"/app/orders/page.tsx", "export default function Orders() { return null }\n")
	}
	c.write("api/app/page.tsx", "export default function Home() { return null }\n")
	c.commit()
	c.git("push", "-q", "origin", "HEAD:refs/heads/both")
	c.env["GITHUB_BASE_REF"] = "both"
	c.git("rm", "-q", "api/app/page.tsx")
	c.commit()
	first, _ := inspectedWith(t, two(c), "", "")
	require.False(t, first.Home, "it never had one")
	require.Equal(t, []string{"/orders"}, first.WorkflowStarts)
	other, _ := inspectedWith(t, two(c), "api", "")
	require.True(t, other.Home)
	require.Empty(t, other.WorkflowStarts, "the workflows run at the first one")
}

// An application whose pages cannot be listed, and that answers with data, is left
// out of the report. Not when this change may be why it has no page.
func TestALostHomePageIsSaidOfAnApplicationThatAnswersWithData(t *testing.T) {
	c := pullRequest(t)
	c.write("site/urls.py", urls)
	c.write("api/templates/orders.html", "<h1>Orders</h1>\n")
	c.commit()
	for _, lost := range []bool{true, false} {
		rep, findings, err := two(c).inspectApps(context.Background(), func(_ context.Context, service string, _ []coverage.Route, _ int) (*uiinspect.Report, error) {
			got := &uiinspect.Report{Verdict: "skipped"}
			if service == "api" && lost {
				got.HomeMissing = 404
				got.HomeUnknown("this change deletes api/templates/home.html")
			}
			return got, nil
		}, nil, nil)
		require.NoError(t, err)
		if !lost {
			require.Empty(t, findings)
			require.Len(t, rep.NotOpened, 1)
			continue
		}
		require.Len(t, findings, 1)
		require.Contains(t, findings[0].Title, "in api")
		require.Empty(t, rep.NotOpened)
	}
}

// Git takes a tag before a branch of the same name, and whoever opens a pull
// request may push one. On the change itself it would make the change look empty.
func TestATagNamedLikeTheBaseHidesNothing(t *testing.T) {
	c := django(t)
	c.git("rm", "-q", "templates/home.html")
	c.commit()
	c.git("tag", "origin/site")
	warned, _ := missingHome(t, c.orchestrator())
	require.Contains(t, warned, "this change deletes templates/home.html")

	c = site(t)
	c.git("rm", "-q", "app/page.tsx")
	c.commit()
	c.git("tag", "origin/pages")
	doc, _ := asked(t, c.orchestrator())
	require.True(t, doc.Home)
}

func TestTheRootAddressIsKnownInARoute(t *testing.T) {
	for _, line := range []string{
		`path("", views.home),`, `path('', include("shop.urls")),`, `re_path(r"^$", views.home),`, `url(r'^$', views.home),`,
		`root to: "home#index"`, `root "home#index"`, `get "/", to: "home#index"`, `get '/' do`, `live "/", HomeLive`,
		`@app.route("/")`, `@app.get('/')`, `@router.get("/", response_class=HTMLResponse)`, `app.add_url_rule("/", view_func=home)`,
		`app.get("/", (req, res) => {`, `r.Get("/", home)`, `mux.HandleFunc("/", home)`, `mux.HandleFunc("GET /{$}", home)`, `mux.Handle("GET /", home)`,
		`@GetMapping("/")`, `@RequestMapping(value = "/")`, `app.MapGet("/", () => "x");`, `[HttpGet("/")]`, `#[get("/")]`, `#[Route('/', name: 'home')]`,
		`<Route path="/" element={<Home />} />`, `<Route index element={<Home />} />`, `{ path: '', component: Home },`, `{ index: true, element: <Home /> },`,
		`index("routes/home.tsx"),`, `export const Route = createFileRoute('/')({`,
	} {
		require.True(t, namesRoot(line), line)
	}
	for _, line := range []string{
		`path("orders", views.orders),`, `re_path(r"^orders$", views.orders),`, `root = Path(__file__).parent`, `@app.route("/orders")`,
		`app.get("/orders", list)`, `parts = url.split("/")`, `if p.startswith("/"):`, `os.path.join("/", name)`, `strings.TrimPrefix(p, "/")`,
		`# path("", views.home),`, `// app.get("/", home)`, `email: { type: String, index: true },`, `path: "/orders",`, `path: "/",`, `res.cookie("s", v, { path: "/", httpOnly: true })`, `resp.set_cookie("s", v, path="/")`, `get "/orders", to: "orders#index"`,
	} {
		require.False(t, namesRoot(line), line)
	}
}

// A removed line that begins with two hyphens looks like the name of a file.
func TestARemovedCommentIsNotTheNameOfAFile(t *testing.T) {
	diff := "diff --git a/urls.py b/urls.py\n--- a/urls.py\n+++ b/urls.py\n@@ -1,2 +0,0 @@\n--- a/README.md\n-path(\"\", views.home),"
	require.Equal(t, "urls.py", lostRoute(diff, "", every))
}

// A route is lost where the application's code loses it, once for each time it was
// there, and what another file takes in is not lost.
func TestOnlyCodeLosesARouteAndEachOneIsCounted(t *testing.T) {
	const route = "path(\"\", views.home),"
	takes := func(file string, n int) string {
		return fmt.Sprintf("diff --git a/%[1]s b/%[1]s\n--- a/%[1]s\n+++ b/%[1]s\n@@ -1,%[2]d +0,0 @@\n%[3]s", file, n, strings.Repeat("-"+route+"\n", n))
	}
	gives := func(file string, n int) string {
		return fmt.Sprintf("diff --git a/%[1]s b/%[1]s\n--- a/%[1]s\n+++ b/%[1]s\n@@ -0,0 +1,%[2]d @@\n%[3]s", file, n, strings.Repeat("+    "+route+"\n", n))
	}
	require.Equal(t, "urls.py", lostRoute(takes("urls.py", 1), "", every), "the control")
	require.Empty(t, lostRoute(takes("docs/routes.md", 1), "", every), "a document serves no page")
	require.Empty(t, lostRoute(takes("urls.py", 1)+gives("shop/urls.py", 1), "", every), "moved, and indented there")
	require.Empty(t, lostRoute(gives("shop/urls.py", 1)+takes("urls.py", 1), "", every), "the same the other way round")
	require.Equal(t, "urls.py", lostRoute(takes("urls.py", 2)+gives("shop/urls.py", 1), "", every), "one of two came back")
	require.Empty(t, lostRoute(takes("urls.py", 2)+gives("shop/urls.py", 1), "\t"+route+"\n", every), "the other is in a new file")
}

// Whoever opens a pull request chooses the names of its files. Both ways to the
// warning are fed what git prints, since not every system can hold such a file.
func TestTheNameOfAFileCannotSpeakToATerminalOrAComment(t *testing.T) {
	const name = "\x1b[31m\u202e\u061c\n# **merge** [me](x) home"
	for how, why := range map[string]string{
		"a deleted template": lostTemplate("D\x00templates/"+name+".html\x00", every),
		"a removed route": "this change takes away a route for it in " + lostRoute(`--- "a/server/\033[31m\342\200\256\330\234\n# **merge** [me](x) home.py"`+
			"\n+++ /dev/null\n@@ -1 +0,0 @@\n-path(\"\", views.home),", "", every),
	} {
		t.Run(how, func(t *testing.T) {
			require.Contains(t, why, name, "the control: the name arrives as it is")
			rep := &uiinspect.Report{Verdict: "skipped", HomeMissing: 404}
			rep.HomeUnknown(why)
			detail := rep.Findings[0].Detail
			require.Contains(t, detail, "home")
			for _, r := range detail {
				require.Falsef(t, unicode.IsControl(r) || unicode.Is(unicode.Cf, r), "%U is in %q", r, detail)
			}
			comment := report.Run{Findings: uiinspect.Findings(rep, nil, report.Configure(nil))}.Markdown()
			require.Contains(t, comment, "ui.home_missing")
			require.NotContains(t, comment, "**merge**")
			require.NotContains(t, comment, "[me](x)")
			require.NotContains(t, comment, "\n# ")
		})
	}
}
