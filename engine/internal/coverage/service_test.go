package coverage

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// project writes files, and a Next application for each folder in apps with the
// pages it is given.
func project(t *testing.T, files map[string]string, apps map[string][]string) string {
	t.Helper()
	root := t.TempDir()
	write := func(p, body string) {
		full := filepath.Join(root, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	for dir, pages := range apps {
		write(dir+"/package.json", `{"dependencies":{"next":"16.0.0"}}`)
		for _, p := range pages {
			write(dir+"/app/"+p+"/page.tsx", "export default function P() { return null }\n")
		}
	}
	for p, body := range files {
		write(p, body)
	}
	return root
}

func web(name, dir string, b *schema.Build) schema.Service {
	return schema.Service{Name: name, Path: dir, Kind: schema.ServiceWeb, Build: b}
}

func served(inv Inventory) []string {
	var out []string
	for _, r := range inv.Routes {
		out = append(out, r.Service+" "+r.Pattern)
	}
	sort.Strings(out)
	return out
}

// Two applications in one repository, each with its own /pricing. They were one
// route, and the run opened whichever address came first.
func TestTwoWebServicesKeepTheirOwnPages(t *testing.T) {
	t.Parallel()
	root := project(t, nil, map[string][]string{"apps/shop": {"", "pricing", "cart"}, "apps/site": {"", "pricing", "about"}})
	m := &schema.Manifest{Services: []schema.Service{web("shop", "apps/shop", nil), web("site", "./apps/site/", nil)}}
	inv := Enumerate(root, m, DefaultDetectors()...)
	require.Equal(t, []string{"shop /", "shop /cart", "shop /pricing", "site /", "site /about", "site /pricing"}, served(inv))
	require.Equal(t, "shop", inv.Opened)

	var opened []string
	for _, r := range inv.RoutesOf(inv.Opened) {
		opened = append(opened, r.Source)
	}
	require.ElementsMatch(t, []string{"apps/shop/app/page.tsx", "apps/shop/app/pricing/page.tsx", "apps/shop/app/cart/page.tsx"}, opened)

	// One service inside the folder of another keeps its own.
	outer := &schema.Manifest{Services: []schema.Service{web("all", "apps", nil), web("site", "apps/site", nil)}}
	require.Equal(t, []string{"all /", "all /cart", "all /pricing", "site /", "site /about", "site /pricing"}, served(Enumerate(root, outer, DefaultDetectors()...)))

	// The run was at the shop. The site's page of the same name was not opened, and
	// neither was one that only the site has.
	rep := Compute(inv, []Visit{{Source: "w", Method: "GET", Path: "/pricing", Observed: true}, {Source: "w", Method: "GET", Path: "/about", Observed: true}}, Options{})
	require.Equal(t, 3, rep.Total, "the share is of the pages at the address that was opened")
	require.Equal(t, 1, rep.Exercised)
	require.InDelta(t, 1.0/3, rep.Ratio, 0.001)
	require.Equal(t, 3, rep.ByKind[0].Total)
	require.Contains(t, rep.Notes, "The 3 routes of site are not counted, because the workflows open shop")
	for _, r := range rep.Routes {
		require.Equal(t, r.Service == "shop" && r.Pattern == "/pricing", r.Status == StatusExercised, "%s %s", r.Service, r.Pattern)
	}
	require.Equal(t, []string{"GET /about"}, rep.UnmatchedObserved)
}

// The shape of this repository: the API's image holds the console, which is in
// another folder, and nothing under the API's own path imports it.
func TestTheDockerfileSaysWhichPagesAServiceHas(t *testing.T) {
	t.Parallel()
	const dockerfile = "FROM node AS console\nCOPY --chown=node:node console/package.json \\\n  # a comment between\n  console/ ./\n" +
		"FROM node\ncopy [\"api\", \"./api\"]\nCOPY --from=console /console/out ./console-out\n"
	apps := map[string][]string{"console": {"", "runs"}, "www": {"", "pricing"}, "lab": {"try"}}
	docker := &schema.Build{Strategy: "dockerfile", Dockerfile: "deploy/api.Dockerfile"}
	files := map[string]string{"api/main.js": "", "site.tar.gz": "x", "api/dist/index.html": "", "empty.Dockerfile": "FROM scratch\n"}
	enumerate := func(dockerfile, ignore string, services ...schema.Service) Inventory {
		t.Helper()
		all := map[string]string{"deploy/api.Dockerfile": dockerfile}
		for k, v := range files {
			all[k] = v
		}
		if ignore != "" {
			all[".dockerignore"] = ignore
		}
		return Enumerate(project(t, all, apps), &schema.Manifest{Services: services}, DefaultDetectors()...)
	}
	api, www := web("api", "api", docker), web("site", "www", nil)
	apart := []string{" /try", "api /", "api /runs", "site /", "site /pricing"}
	const note = "which web service serves the 1 route in lab/, so they count for every one"

	inv := enumerate(dockerfile, "", api, www)
	require.Equal(t, apart, served(inv))
	require.Contains(t, strings.Join(inv.Notes, "\n"), note)
	var opened []string
	for _, r := range inv.RoutesOf(inv.Opened) {
		opened = append(opened, r.Service+" "+r.Pattern)
	}
	require.ElementsMatch(t, []string{"api /", "api /runs", " /try"}, opened, "a page nobody claims is opened with every service")

	require.Equal(t, apart, served(enumerate("FROM node\nCOPY . .\n", "lab\n", api, www)), ".dockerignore keeps the lab out")
	require.Equal(t, []string{"api /", "api /runs", "api /try", "site /", "site /pricing"}, served(enumerate("FROM node\nCOPY . .\n", "", api, www)))
	require.Equal(t, apart, served(enumerate("FROM node\nCOPY con*le ./\nCOPY api ./\n", "", api, www)))
	image := web("cache", "", &schema.Build{Strategy: schema.BuildImage, Image: "redis"})
	require.Equal(t, apart, served(enumerate(dockerfile, "", image, api, www)), "a ready image holds none of our files")
	worker := schema.Service{Name: "worker", Path: "."}
	require.Equal(t, apart, served(enumerate(dockerfile, "", api, www, worker)), "a worker serves no page")

	// Whatever cannot be read for certain names nobody, and a page keeps counting for
	// every service.
	unsure := []string{" /", " /runs", " /try", "site /", "site /pricing"}
	for name, body := range map[string]string{
		"a variable":           "FROM node\nCOPY $DIR console ./\n",
		"a here document":      "FROM node\nCOPY console ./\nCOPY <<EOF /x\nEOF\n",
		"an archive":           "FROM node\nCOPY console ./\nADD site.tar.gz ./\n",
		"an address":           "FROM node\nCOPY console ./\nADD https://example.com/x ./\n",
		"a bind mount":         "FROM node\nCOPY console ./\nRUN --mount=type=bind,target=/src make\n",
		"an exclusion":         "FROM node\nCOPY --exclude=x console ./\n",
		"built somewhere else": "FROM nginx\nCOPY console ./\nCOPY site-export /usr/share/nginx/html\n",
		"a build's own folder": "FROM nginx\nCOPY console ./\nCOPY api/dist /usr/share/nginx/html\n",
		"a path that leaves":   "FROM node\nCOPY console ./\nCOPY ../x ./\n",
		"no destination":       "FROM node\nCOPY console ./\nCOPY api\n",
	} {
		require.Equal(t, unsure, served(enumerate(body, "", api, www)), name)
	}
	gone := web("api", "api", &schema.Build{Strategy: "dockerfile", Dockerfile: "gone.Dockerfile"})
	require.Equal(t, unsure, served(enumerate(dockerfile, "", gone, web("admin", "admin", docker), www)), "a Dockerfile that is not there may have held it too")
	require.Equal(t, unsure, served(enumerate(dockerfile, "", api, web("admin", "admin", docker), www)), "two images hold the console")
	top := web("top", ".", &schema.Build{Strategy: "dockerfile", Dockerfile: "empty.Dockerfile"})
	require.Equal(t, unsure, served(enumerate(dockerfile, "", api, top, www)), "a service at the top may have any page")
}

func TestABuildContextOfItsOwn(t *testing.T) {
	t.Parallel()
	root := project(t, map[string]string{"apps/Dockerfile": "FROM node\nCOPY ui ./\n"}, map[string][]string{"apps/ui": {"cart"}, "ui": {"other"}})
	shop := web("shop", "server", &schema.Build{Strategy: "dockerfile", Dockerfile: "apps/Dockerfile", Context: "apps"})
	m := &schema.Manifest{Services: []schema.Service{shop, web("site", "www", nil)}}
	require.Equal(t, []string{" /other", "shop /cart"}, served(Enumerate(root, m, DefaultDetectors()...)))
}

// With one web service no manifest changes its meaning: every page is that one's,
// wherever it lies and whatever the Dockerfile copies, and nothing new is said.
func TestOneWebServiceHasEveryPage(t *testing.T) {
	t.Parallel()
	root := project(t, map[string]string{"api/Dockerfile": "FROM scratch\n"}, map[string][]string{"console": {"", "runs"}, "www": {"pricing"}})
	require.Equal(t, []string{" /", " /pricing", " /runs"}, served(Enumerate(root, nil, DefaultDetectors()...)))
	before := Enumerate(root, &schema.Manifest{}, DefaultDetectors()...)
	for _, dir := range []string{"", ".", "api", "www"} {
		m := &schema.Manifest{Services: []schema.Service{{Name: "jobs", Path: "console"}, web("web", dir, nil)}}
		inv := Enumerate(root, m, DefaultDetectors()...)
		require.Equal(t, []string{"web /", "web /pricing", "web /runs"}, served(inv), dir)
		require.Equal(t, inv.Routes, inv.RoutesOf(inv.Opened), dir)
		require.Equal(t, before.Notes, inv.Notes, dir)
		visits := []Visit{{Method: "GET", Path: "/pricing", Observed: true}, {Method: "GET", Path: "/runs", Observed: true}}
		require.Equal(t, Compute(before, visits, Options{}).Exercised, Compute(inv, visits, Options{}).Exercised, dir)
	}
}

// A scheduled job runs in a service of its own, and a run starts it there.
func TestAScheduledJobCountsWhereverItLives(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{Services: []schema.Service{web("web", ".", nil), {Name: "nightly", Kind: schema.ServiceCron, HealthPath: "/jobs/nightly", Schedule: "0 3 * * *"}}}
	inv := Enumerate(project(t, nil, nil), m, DefaultDetectors()...)
	require.Equal(t, []string{"nightly /jobs/nightly"}, served(inv))
	require.Equal(t, 1, Compute(inv, []Visit{{Source: "cron", Method: inv.Routes[0].Method, Path: "/jobs/nightly", Observed: true}}, Options{}).Exercised)
}

// The share says how much of the opened service a run reached. Another service in the
// repository must not lower it, or a project fails its minimum for pages that no run of
// it could open.
func TestAnotherServiceDoesNotLowerTheShare(t *testing.T) {
	t.Parallel()
	root := project(t, nil, map[string][]string{"shop": {"", "cart"}, "site": {"", "a", "b", "c"}, "lab": {"try"}})
	shop := web("shop", "shop", nil)
	visits := []Visit{{Method: "GET", Path: "/", Observed: true}, {Method: "GET", Path: "/cart", Observed: true}, {Method: "GET", Path: "/try", Observed: true}}
	nightly := schema.Service{Name: "nightly", Kind: schema.ServiceCron, HealthPath: "/jobs/nightly", Schedule: "0 3 * * *"}
	compute := func(services ...schema.Service) Report {
		return Compute(Enumerate(root, &schema.Manifest{Services: services}, DefaultDetectors()...), visits, Options{MinRatio: 0.7})
	}
	two := compute(shop, web("site", "site", nil))
	require.Equal(t, 3, two.Total, "its own two, and the one nobody claims")
	require.Equal(t, 3, two.Exercised)
	require.False(t, two.BelowMinimum)
	// The minimum still says no: a page of the opened service that was not reached
	// counts, and so does a scheduled job.
	other := compute(web("site", "site", nil), shop)
	require.Equal(t, 5, other.Total)
	require.Equal(t, 2, other.Exercised)
	require.True(t, other.BelowMinimum)
	require.Contains(t, other.Notes, "The 2 routes of shop are not counted, because the workflows open site")
	require.Equal(t, 4, compute(shop, web("site", "site", nil), nightly).Total)

	none := compute(web("api", "api", nil), shop, web("site", "site", nil), web("lab", "lab", nil))
	require.Zero(t, none.Total)
	require.False(t, none.BelowMinimum)
	require.Contains(t, none.Notes, "The 1 route of lab is not counted, because the workflows open api")
	require.Contains(t, none.Notes, "no route was found in the service the workflows open, so no coverage ratio can be stated")
}

// Whoever opens a pull request writes the Dockerfile, .dockerignore and what they link
// to. A link out of the project could make this read any file of the machine.
func TestAFileOutsideTheProjectIsNeverRead(t *testing.T) {
	t.Parallel()
	const secret = "COPY console ./ hidden-word-1234\n"
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.WriteFile(outside, []byte("FROM node\n"+secret), 0o644))
	docker := &schema.Build{Strategy: "dockerfile", Dockerfile: "Dockerfile"}
	m := &schema.Manifest{Services: []schema.Service{web("api", "api", docker), web("site", "www", nil)}}
	apps := map[string][]string{"console": {"runs"}, "www": {"pricing"}}
	files := func() map[string]string {
		return map[string]string{"api/main.js": "", "real/Dockerfile": "FROM node\nCOPY console ./\n", "real/ignore": "console\n"}
	}
	known, unknown := []string{"api /runs", "site /pricing"}, []string{" /runs", "site /pricing"}
	link := func(root, to, name string) {
		if err := os.Symlink(to, filepath.Join(root, name)); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	for name, c := range map[string]struct {
		prepare func(root string)
		want    []string
	}{
		"a Dockerfile linked out of the project": {func(root string) { link(root, outside, "Dockerfile") }, unknown},
		"a Dockerfile linked inside it":          {func(root string) { link(root, filepath.Join("real", "Dockerfile"), "Dockerfile") }, known},
		"a Dockerfile linked to nothing":         {func(root string) { link(root, "gone", "Dockerfile") }, unknown},
		"a .dockerignore linked out": {func(root string) {
			link(root, filepath.Join("real", "Dockerfile"), "Dockerfile")
			link(root, outside, ".dockerignore")
		}, unknown},
		"a .dockerignore linked inside it": {func(root string) {
			link(root, filepath.Join("real", "Dockerfile"), "Dockerfile")
			link(root, filepath.Join("real", "ignore"), ".dockerignore")
		}, unknown},
		"a .dockerignore linked to nothing": {func(root string) {
			link(root, filepath.Join("real", "Dockerfile"), "Dockerfile")
			link(root, "gone", ".dockerignore")
		}, unknown},
	} {
		root := project(t, files(), apps)
		c.prepare(root)
		inv := Enumerate(root, m, DefaultDetectors()...)
		require.Equal(t, c.want, served(inv), name)
		require.NotContains(t, strings.Join(inv.Notes, "\n"), "hidden-word", name)
	}
	// The one that ignores the console is read, and says so for sure.
	root := project(t, files(), apps)
	link(root, filepath.Join("real", "Dockerfile"), "Dockerfile")
	link(root, filepath.Join("real", "ignore"), ".dockerignore")
	require.Equal(t, no, contentsOf(root, m.Services[0]).has("console/app/runs/page.tsx"))
}

func TestAnOversizedFileIsNotRead(t *testing.T) {
	t.Parallel()
	docker := &schema.Build{Strategy: "dockerfile", Dockerfile: "Dockerfile"}
	m := &schema.Manifest{Services: []schema.Service{web("api", "api", docker), web("site", "www", nil)}}
	apps := map[string][]string{"console": {"runs"}, "www": {"pricing"}}
	const body = "FROM node\nCOPY console ./\n"
	fill := func(to int64) string { return strings.Repeat("#", int(to)-len(body)-1) + "\n" }
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"at the limit":             {map[string]string{"Dockerfile": body + fill(maxSourceBytes)}, "api /runs"},
		"a Dockerfile above it":    {map[string]string{"Dockerfile": body + fill(maxSourceBytes+1)}, " /runs"},
		"a .dockerignore above it": {map[string]string{"Dockerfile": body, ".dockerignore": fill(maxSourceBytes + 100)}, " /runs"},
	} {
		c.files["api/main.js"] = ""
		require.Contains(t, served(Enumerate(project(t, c.files, apps), m, DefaultDetectors()...)), c.want, name)
	}
}
