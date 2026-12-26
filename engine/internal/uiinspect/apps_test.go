package uiinspect

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, body := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	return root
}

func enumerate(root string, m *schema.Manifest) coverage.Inventory {
	return coverage.Enumerate(root, m, coverage.DefaultDetectors()...)
}

func appsOf(root string, m *schema.Manifest, read bool, files ...string) (open string, why map[string]string) {
	why = map[string]string{}
	var names []string
	for _, a := range Apps(root, m, enumerate(root, m), files, read) {
		if a.Open {
			names = append(names, a.Service)
		}
		why[a.Service] = a.Why
	}
	return strings.Join(names, " "), why
}

const page = "export default function P() { return null }\n"

// A repository with a folder for each application and no Dockerfile, which is how most
// people keep two of them.
func folders() (map[string]string, *schema.Manifest) {
	files := map[string]string{
		"package.json":                 `{"name":"all","workspaces":["apps/*","packages/*"]}`,
		"apps/shop/package.json":       `{"name":"shop","dependencies":{"next":"16.0.0","@acme/ui":"*"}}`,
		"apps/shop/tsconfig.json":      `{"extends":"../../tsconfig.json"}`,
		"apps/shop/app/page.tsx":       page,
		"apps/shop/lib/price.ts":       "export const price = 1\n",
		"apps/site/package.json":       `{"name":"site","dependencies":{"next":"16.0.0","@acme/ui":"*"}}`,
		"apps/site/app/page.tsx":       `import { price } from "../lib/shared"` + "\n" + page,
		"apps/site/lib/shared.ts":      `export { price } from "../../shop/lib/price"` + "\n",
		"apps/shop/next.config.js":     `module.exports = { outputFileTracingRoot: "../../" }`,
		"apps/shop/lib/far.ts":         "export const far = 1\n",
		"shared/mid.ts":                `export { far } from "../apps/shop/lib/far"` + "\n",
		"apps/site/app/about/page.tsx": `import { far } from "../../../../shared/mid"` + "\n" + page,
		"packages/ui/package.json":     `{"name":"@acme/ui"}`,
		"packages/ui/button.tsx":       page,
		"packages/other/package.json":  `{"name":"@acme/other"}`,
		"packages/other/x.ts":          "export const x = 1\n",
	}
	return files, &schema.Manifest{Services: []schema.Service{
		{Name: "jobs", Path: "jobs", Kind: schema.ServiceWorker},
		{Name: "shop", Path: "apps/shop", Kind: schema.ServiceWeb},
		{Name: "site", Path: "./apps/site", Kind: schema.ServiceWeb},
	}}
}

func TestAnAppIsLeftOutOnlyWhenTheChangeCannotReachIt(t *testing.T) {
	t.Parallel()
	files, m := folders()
	root := tree(t, files)
	for name, c := range map[string]struct {
		changed         []string
		open, app, says string
	}{
		"a page of the first":                 {[]string{"apps/shop/app/page.tsx"}, "shop", "site", "the change does not reach it"},
		"a page of the second":                {[]string{"apps/site/app/page.tsx"}, "site", "shop", "the change does not reach it"},
		"with a document and a test":          {[]string{"apps/site/app/page.tsx", "docs/a.md", ".changes/b.md", "test/x.test.ts", ".github/workflows/ci.yml"}, "site", "shop", "the change does not reach it"},
		"a file the other imports by a chain": {[]string{"apps/shop/lib/price.ts"}, "shop site", "site", "apps/site/lib/shared.ts uses apps/shop/lib/price.ts"},
		"a file it uses through a third":      {[]string{"apps/shop/lib/far.ts"}, "shop site", "site", "apps/site/app/about/page.tsx uses apps/shop/lib/far.ts"},
		"a package both name":                 {[]string{"packages/ui/button.tsx"}, "shop site", "shop", "apps/shop/package.json names the folder or the package of packages/ui/button.tsx"},
		"a file nobody is named for":          {[]string{"packages/other/x.ts"}, "shop site", "shop", "nothing says which application packages/other/x.ts belongs to"},
		"the manifest":                        {[]string{"apps/site/app/page.tsx", "antifailure.yaml"}, "shop site", "shop", "antifailure.yaml says how the applications are built or run"},
		"a worker":                            {[]string{"jobs/run.ts"}, "shop site", "shop", "nothing says which application jobs/run.ts belongs to"},
		"a migration of the second":           {[]string{"apps/site/db/migrations/1.sql"}, "shop site", "shop", "apps/site/db/migrations/1.sql changes the database"},
		"documents only":                      {[]string{"docs/a.md"}, "shop", "shop", "the change reaches no application, and this is the first one"},
		"a file that is gone":                 {[]string{"apps/site/app/old/page.tsx"}, "site", "shop", "the change does not reach it"},
		"nothing at all":                      {nil, "shop site", "site", "nobody could say what changed"},
	} {
		open, why := appsOf(root, m, true, c.changed...)
		require.Equal(t, c.open, open, name)
		require.Equal(t, c.says, why[c.app], name)
	}
	open, _ := appsOf(root, m, false, "apps/shop/app/page.tsx")
	require.Equal(t, "shop site", open, "a change that was cut short")
	why, yes := (&changeIn{read: true, graph: graph{truncated: true}}).reaches("site", []string{"apps/shop/app/page.tsx"})
	require.True(t, yes)
	require.Equal(t, "the repository has more source files than are read", why)
}

// What an import statement cannot show: another package used by its name, a folder
// named in a setting, and a service called while it runs.
func TestAnAppThatUsesAnotherIsOpenedWithIt(t *testing.T) {
	t.Parallel()
	for name, with := range map[string]func(files map[string]string, m *schema.Manifest) string{
		"by package": func(f map[string]string, _ *schema.Manifest) string {
			f["apps/shop/package.json"] = `{"name":"shop","dependencies":{"next":"16.0.0","site":"*"}}`
			return "apps/shop/package.json names the folder or the package of apps/site/app/page.tsx"
		},
		"by folder": func(f map[string]string, _ *schema.Manifest) string {
			f["apps/shop/tsconfig.json"] = `{"paths":{"@site/*":["../site/*"]}}`
			return "apps/shop/tsconfig.json names the folder or the package of apps/site/app/page.tsx"
		},
		"by a pattern above it": func(f map[string]string, _ *schema.Manifest) string {
			f["apps/shop/tailwind.config.js"] = `content: ["../**/*.tsx"]`
			return "apps/shop/tailwind.config.js names the folder or the package of apps/site/app/page.tsx"
		},
		"by depends_on": func(_ map[string]string, m *schema.Manifest) string {
			m.Services[1].DependsOn = []string{"jobs"}
			m.Services[0].DependsOn = []string{"site"}
			return "it uses site, and apps/site/app/page.tsx may be part of that"
		},
		"by address": func(_ map[string]string, m *schema.Manifest) string {
			m.Services[1].Env = []schema.EnvVar{{Name: "SITE", Value: "http://site:3000/x"}}
			return "it uses site, and apps/site/app/page.tsx may be part of that"
		},
	} {
		files, m := folders()
		says := with(files, m)
		open, why := appsOf(tree(t, files), m, true, "apps/site/app/page.tsx")
		require.Equal(t, "shop site", open, name)
		require.Equal(t, says, why["shop"], name)
	}
	files, m := folders()
	m.Services[1].Env = []schema.EnvVar{{Name: "SITE", Value: "http://site-map:3000"}}
	m.Services[1].DependsOn = []string{"jobs"}
	m.Services[0].DependsOn = []string{"shop"}
	open, _ := appsOf(tree(t, files), m, true, "apps/site/app/page.tsx")
	require.Equal(t, "site", open, "another name, and a circle that does not lead there")
}

// The shape of this repository: two images, and the pages of one in a folder that only
// its Dockerfile names.
func TestTheDockerfileSaysWhatAnAppIsBuiltFrom(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"api/main.js": "", "deploy/api.Dockerfile": "FROM node\nCOPY api ./api\nCOPY console ./console\nCOPY shared ./shared\n",
		"console/package.json": `{"dependencies":{"next":"16.0.0"}}`, "console/app/page.tsx": page, "shared/x.ts": "",
		"www/package.json": `{"dependencies":{"next":"16.0.0","shared":"file:../shared"}}`, "www/app/page.tsx": page,
		"www/Dockerfile": "FROM node\nCOPY www ./www\nCOPY shared ./shared\n",
	}
	m := &schema.Manifest{Services: []schema.Service{
		{Name: "api", Path: "api", Kind: schema.ServiceWeb, Build: &schema.Build{Dockerfile: "deploy/api.Dockerfile"}},
		{Name: "site", Path: "www", Kind: schema.ServiceWeb},
	}}
	root := tree(t, files)
	for changed, want := range map[string]string{
		"console/app/page.tsx": "api", "api/main.js": "api", "www/app/page.tsx": "site", "shared/x.ts": "api site",
		"deploy/api.Dockerfile": "api site",
	} {
		open, _ := appsOf(root, m, true, changed)
		require.Equal(t, want, open, changed)
	}
	files["deploy/api.Dockerfile"] = "FROM node\nARG DIR\nCOPY $DIR console ./\n"
	open, why := appsOf(tree(t, files), m, true, "www/app/page.tsx")
	require.Equal(t, "api site", open)
	require.Equal(t, "its Dockerfile does not say whether www/app/page.tsx is part of it", why["api"])
}

// A web service without a page is an API. Opening it in a browser would report its
// answers as a broken page, and nobody can say which pages show what it changes.
func TestAServiceWithoutPagesIsNotOpened(t *testing.T) {
	t.Parallel()
	files, m := folders()
	files["apps/data/main.go"] = "package main\n"
	m.Services = append(m.Services, schema.Service{Name: "data", Path: "apps/data", Kind: schema.ServiceWeb})
	root := tree(t, files)
	open, why := appsOf(root, m, true, "apps/data/main.go")
	require.Equal(t, "shop site", open)
	require.Equal(t, "no page of it was found in the code", why["data"])

	// With one application there is nothing to choose, whatever changed.
	one := &schema.Manifest{Services: []schema.Service{m.Services[3], m.Services[1]}}
	open, why = appsOf(root, &schema.Manifest{Services: []schema.Service{m.Services[1], m.Services[3]}}, true, "apps/data/main.go")
	require.Equal(t, "shop", open)
	require.Empty(t, why["shop"])
	// The first one is always one of them, pages or not, as it always was.
	open, _ = appsOf(root, one, true, "apps/shop/app/page.tsx")
	require.Equal(t, "shop", open)
	open, why = appsOf(root, one, true, "apps/data/main.go")
	require.Equal(t, "data shop", open)
	require.Equal(t, "nothing says which application apps/data/main.go belongs to", why["shop"])
	require.Empty(t, Apps(root, &schema.Manifest{Services: m.Services[:1]}, coverage.Inventory{}, nil, false))
}

func TestInspectionsOfSeveralAppsAreOneReport(t *testing.T) {
	t.Parallel()
	first := &Report{Verdict: "blocked", Detail: "One.", Missing: []string{"a"}, NotOpened: []string{"The pages of x were not opened: y."}}
	second := &Report{Service: "site", Verdict: "blocked", Detail: inspectionStopped + "secret.", Missing: []string{"Did not finish b", "c"}}
	require.Nil(t, Join([]*Report{nil}))
	require.Nil(t, (*Report)(nil).NotChecked())
	got := Join([]*Report{nil, first, second})
	require.Same(t, first, got)
	require.Equal(t, []string{"The pages of x were not opened: y.", "a", "site: Did not finish b", "site: c"}, got.NotChecked())
	require.Equal(t, []string{"site: The inspection of the interface stopped before the end", "site: Did not finish b"}, Unfinished(got))
	got.Redact(func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(s, "secret", "[gone]"), " y.", " z.")
	})
	require.Equal(t, "Interface: One. Interface of site: "+inspectionStopped+"[gone].", Summary(got, nil))
	require.Equal(t, []string{"The pages of x were not opened: z."}, got.NotOpened)

	// The runner cannot fill in what only the engine knows.
	rep, err := Decode(json.RawMessage(`{"verdict":"pass","service":"x","not_opened":["x"],"also":[{"verdict":"pass"}]}`))
	require.NoError(t, err)
	require.Empty(t, rep.Service)
	require.Empty(t, rep.NotOpened)
	require.Empty(t, rep.Also)
}

// A change to a tool, or to anything else that no image holds, cannot reach either
// application. The first one is opened, as it always was.
func TestAFileInNoImageOpensOnlyTheFirstApp(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"api/main.js": "", "deploy/api.Dockerfile": "FROM node\nCOPY api ./api\nCOPY console ./console\n",
		"console/package.json": `{"dependencies":{"next":"16.0.0"}}`, "console/app/page.tsx": page,
		"www/package.json": `{"dependencies":{"next":"16.0.0"}}`, "www/app/page.tsx": page, "www/Dockerfile": "FROM node\nCOPY www ./www\n",
		"jobs/run.js": "", "jobs/Dockerfile": "FROM node\nCOPY lib ./\n", "lib/x.js": "",
	}
	docker := func(file string) *schema.Build { return &schema.Build{Dockerfile: file} }
	manifest := func(more ...schema.Service) *schema.Manifest {
		return &schema.Manifest{
			Services: append([]schema.Service{
				{Name: "api", Path: "api", Kind: schema.ServiceWeb, Build: docker("deploy/api.Dockerfile")},
				{Name: "site", Path: "www", Kind: schema.ServiceWeb, Build: docker("www/Dockerfile")},
			}, more...),
			Database: &schema.Database{MaskingRules: "rules/mask.yaml"},
			Egress:   &schema.Egress{Rules: []schema.EgressRule{{Host: "x.test", Fixtures: "./mocks"}}},
		}
	}
	jobs := schema.Service{Name: "jobs", Path: "jobs", Kind: schema.ServiceWorker, Build: docker("jobs/Dockerfile")}
	cron := schema.Service{Name: "nightly", Kind: schema.ServiceCron, HealthPath: "/x", Schedule: "0 3 * * *"}
	root := tree(t, files)
	for name, c := range map[string]struct {
		m       *schema.Manifest
		changed []string
		want    string
	}{
		"in no image":                   {manifest(), []string{"engine/main.go", ".changes/a.md"}, "api"},
		"with a worker that has none":   {manifest(jobs, cron), []string{"engine/main.go"}, "api"},
		"and a page of the second":      {manifest(), []string{"engine/main.go", "www/app/page.tsx"}, "api site"},
		"in the image of a worker":      {manifest(jobs), []string{"lib/x.js"}, "api site"},
		"in the folder of a worker":     {manifest(jobs), []string{"jobs/README"}, "api site"},
		"a worker without a Dockerfile": {manifest(schema.Service{Name: "w", Path: "w", Kind: schema.ServiceWorker}), []string{"engine/main.go"}, "api site"},
		"a ready image":                 {manifest(schema.Service{Name: "r", Kind: schema.ServiceWorker, Build: &schema.Build{Strategy: schema.BuildImage, Image: "r"}}), []string{"engine/main.go"}, "api site"},
		"the manifest":                  {manifest(), []string{"antifailure.yaml"}, "api site"},
		"what the manifest names":       {manifest(), []string{"mocks/a/x.json"}, "api site"},
		"the masking rules":             {manifest(), []string{"rules/mask.yaml"}, "api site"},
		".dockerignore":                 {manifest(), []string{".dockerignore"}, "api site"},
		"a folder named like a kind":    {manifest(), []string{"web/x.go", "block/x.go"}, "api"},
		"a Dockerfile":                  {manifest(), []string{"www/Dockerfile"}, "api site"},
		"another Dockerfile":            {manifest(), []string{"other/Dockerfile.dev"}, "api site"},
	} {
		open, _ := appsOf(root, c.m, true, c.changed...)
		require.Equal(t, c.want, open, name)
	}
	_, why := appsOf(root, manifest(), true, "engine/main.go")
	require.Equal(t, "no image holds engine/main.go, and this is the first one", why["api"])
	require.Equal(t, InNoImage, why["site"])
	_, why = appsOf(root, manifest(), true, "console/app/page.tsx")
	require.Equal(t, NotReached, why["site"], "said only when there was such a file")
}

// The names in a pull request are its author's, and a reason is printed and reported.
func TestAFileNameCannotWriteALineOfItsOwn(t *testing.T) {
	t.Parallel()
	files, m := folders()
	files["apps/site/uses.json"] = `"../shop/crème brûlée 2.tsx"`
	root := tree(t, files)
	for name, want := range map[string]string{
		"apps/shop/a\n::error::b.tsx":  "apps/shop/a ::error::b.tsx is part of it",
		"apps/shop/a\x1b[31mb.tsx":     "apps/shop/a [31mb.tsx is part of it",
		"apps/shop/a\u202eb\u200f.tsx": "apps/shop/a b .tsx is part of it",
		"apps/shop/crème brûlée 2.tsx": "apps/shop/crème brûlée 2.tsx is part of it",
	} {
		_, why := appsOf(root, m, true, name)
		require.Equal(t, want, why["shop"])
	}
	// Every other reason with a name in it.
	const bad = "\n::error::b"
	for _, f := range []string{"other/x" + bad, "apps/site/db/migrations/x" + bad, "x" + bad + "/Dockerfile", "packages/ui/x" + bad} {
		_, why := appsOf(root, m, true, f)
		require.Contains(t, why["shop"], " ::error::b", f)
		require.NotContains(t, why["shop"], "\n", f)
	}
}

// The files read here are a pull request's as well, and one can be a link to anywhere.
func TestAFileThatCannotBeReadIsADoubt(t *testing.T) {
	t.Parallel()
	outside := filepath.Join(t.TempDir(), "outside.json")
	require.NoError(t, os.WriteFile(outside, []byte(`{"name":"hidden-word-1234"}`), 0o644))
	for name, c := range map[string]struct{ at, app, says string }{
		"a setting":         {"apps/shop/linked.json", "shop", "apps/shop/linked.json could not be read"},
		"another's package": {"apps/site/lib/package.json", "shop", "the package of apps/site/lib/shared.ts could not be read"},
	} {
		files, m := folders()
		root := tree(t, files)
		changed := "apps/site/lib/shared.ts"
		open, _ := appsOf(root, m, true, changed)
		require.Equal(t, "site", open, "before")
		if err := os.Symlink(outside, filepath.Join(root, filepath.FromSlash(c.at))); err != nil {
			t.Skipf("no links here: %v", err)
		}
		open, why := appsOf(root, m, true, changed)
		require.Equal(t, "shop site", open, name)
		require.Equal(t, c.says, why[c.app], name)
	}
	files, m := folders()
	files["apps/shop/package-lock.json"] = strings.Repeat("x", 300<<10)
	open, _ := appsOf(tree(t, files), m, true, "apps/site/app/page.tsx")
	require.Equal(t, "site", open, "a list of versions is long and names nothing new")
	files["apps/shop/big.json"] = strings.Repeat("x", 300<<10)
	open, why := appsOf(tree(t, files), m, true, "apps/site/app/page.tsx")
	require.Equal(t, "shop site", open)
	require.Equal(t, "apps/shop/big.json could not be read", why["shop"])
}
