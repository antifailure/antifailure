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
	for _, r := range inv.OpenedRoutes() {
		opened = append(opened, r.Source)
	}
	require.ElementsMatch(t, []string{"apps/shop/app/page.tsx", "apps/shop/app/pricing/page.tsx", "apps/shop/app/cart/page.tsx"}, opened)

	// One service inside the folder of another keeps its own.
	outer := &schema.Manifest{Services: []schema.Service{web("all", "apps", nil), web("site", "apps/site", nil)}}
	require.Equal(t, []string{"all /", "all /cart", "all /pricing", "site /", "site /about", "site /pricing"}, served(Enumerate(root, outer, DefaultDetectors()...)))

	// The run was at the shop. The site's page of the same name was not opened, and
	// neither was one that only the site has.
	rep := Compute(inv, []Visit{{Source: "w", Method: "GET", Path: "/pricing", Observed: true}, {Source: "w", Method: "GET", Path: "/about", Observed: true}}, Options{})
	require.Equal(t, 6, rep.Total)
	require.Equal(t, 1, rep.Exercised)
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
	for _, r := range inv.OpenedRoutes() {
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
		require.Equal(t, inv.Routes, inv.OpenedRoutes(), dir)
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
