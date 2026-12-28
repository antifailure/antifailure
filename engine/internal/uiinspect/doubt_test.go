package uiinspect

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const (
	shopPage = "apps/shop/app/page.tsx"
	sitePage = "apps/site/app/page.tsx"
)

// A source file that was not read may import anything. Left out in silence, the list
// of who uses what looks complete, and an application that uses the changed file
// through it is not opened.
func TestAFileThatWasLeftOutOpensWhoeverMayUseIt(t *testing.T) {
	t.Parallel()
	big := "import '../../site/app/page'\n" + strings.Repeat("/", maxScopeBytes)
	link := func(root, to, at string) {
		if err := os.Symlink(filepath.Join(root, to), filepath.Join(root, at)); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	for name, c := range map[string]struct {
		prepare       func(t *testing.T, root string)
		changed, open string
	}{
		"nothing left out":              {func(*testing.T, string) {}, sitePage, "site"},
		"too large, in the other":       {func(t *testing.T, r string) { put(t, r, "apps/shop/lib/big.ts", big) }, sitePage, "shop site"},
		"too large, in the changed one": {func(t *testing.T, r string) { put(t, r, "apps/site/lib/big.ts", big) }, sitePage, "site"},
		"too large, in no application":  {func(t *testing.T, r string) { put(t, r, "shared/big.ts", big) }, sitePage, "shop site"},
		"too large, and imported by the other": {func(t *testing.T, r string) {
			put(t, r, "apps/site/lib/big.ts", big)
			put(t, r, "apps/shop/lib/uses.ts", "import '../../site/lib/big'\n")
		}, sitePage, "shop site"},
		"a link to a file":     {func(_ *testing.T, r string) { link(r, "shared/mid.ts", "apps/shop/lib/linked.ts") }, sitePage, "shop site"},
		"a link to a folder":   {func(_ *testing.T, r string) { link(r, "apps/site", "apps/shop/lib/linked") }, sitePage, "shop site"},
		"a link to nothing":    {func(_ *testing.T, r string) { link(r, "gone.ts", "apps/shop/lib/linked.ts") }, sitePage, "shop site"},
		"a link to a document": {func(_ *testing.T, r string) { link(r, "package.json", "apps/shop/lib/linked.md") }, sitePage, "site"},
		"a file that may not be read": {func(t *testing.T, r string) {
			put(t, r, "apps/shop/lib/closed.ts", "")
			shut(t, filepath.Join(r, "apps/shop/lib/closed.ts"))
		}, sitePage, "shop site"},
		"a folder that may not be read": {func(t *testing.T, r string) {
			put(t, r, "apps/shop/lib/closed/a.ts", "")
			shut(t, filepath.Join(r, "apps/shop/lib/closed"))
		}, sitePage, "shop site"},
	} {
		t.Run(name, func(t *testing.T) {
			files, m := folders()
			root := tree(t, files)
			c.prepare(t, root)
			open, _ := appsOf(root, m, true, c.changed)
			require.Equal(t, c.open, open)
		})
	}
	require.Equal(t, []string{"."}, graphOf(filepath.Join(t.TempDir(), "gone"), nil).left, "a walk that failed at once")
}

func put(t *testing.T, root, name, body string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
}

func shut(t *testing.T, name string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("nothing can be shut here")
	}
	require.NoError(t, os.Chmod(name, 0))
	t.Cleanup(func() { _ = os.Chmod(name, 0o755) })
}

// Each of these uses a file of the other application, and none of them is an import
// that can be followed to a source file.
func TestAUseThatIsNoOrdinaryImportIsSeen(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ at, text, changed string }{
		"a picture":                       {"apps/shop/lib/a.ts", `import logo from "../../site/logo.png"`, "apps/site/logo.png"},
		"data by the short form":          {"apps/shop/lib/a.ts", `import data from "@/site/data.json"`, "apps/site/data.json"},
		"a file that is gone":             {"apps/shop/lib/a.ts", `import { x } from "../../site/lib/gone"`, "apps/site/lib/gone.ts"},
		"a gone file by its built name":   {"apps/shop/lib/a.ts", `import { x } from "../../site/lib/gone.js"`, "apps/site/lib/gone.ts"},
		"a folder that is gone":           {"apps/shop/lib/a.ts", `import { x } from "../../site/lib/gone"`, "apps/site/lib/gone/index.ts"},
		"a gone folder by the short form": {"apps/shop/lib/a.ts", `import { x } from "@/site/lib/gone"`, "apps/site/lib/gone/index.ts"},
		"a path in a stylesheet":          {"apps/shop/lib/a.css", `a { background: url(../../site/logo.png) }`, "apps/site/logo.png"},
		"a path built while it runs":      {"apps/shop/lib/a.ts", "const load = (n) => import(`../../site/pages/${n}`)", "apps/site/pages/a.ts"},
		"a path from the top":             {"apps/shop/lib/a.ts", `import { x } from "apps/site/lib/shared"`, "apps/site/lib/shared.ts"},
		"a package in single quotes":      {"apps/shop/next.config.mjs", `export default { transpilePackages: ['site'] }`, sitePage},
		"source in a folder build":        {"apps/shop/build/a.ts", `import { x } from "../../site/app/page"`, sitePage},
	} {
		files, m := folders()
		files["apps/site/logo.png"], files["apps/site/data.json"] = "", "{}"
		open, _ := appsOf(tree(t, files), m, true, c.changed)
		require.Equal(t, "site", open, "%s, before", name)
		files[c.at] = c.text
		open, _ = appsOf(tree(t, files), m, true, c.changed)
		require.Equal(t, "shop site", open, name)
	}
}

func TestAServiceUsedWhileItRunsIsPartOfTheDoubt(t *testing.T) {
	t.Parallel()
	for name, with := range map[string]func(files map[string]string, m *schema.Manifest){
		"a setting without an address": func(_ map[string]string, m *schema.Manifest) {
			m.Services[1].Env = []schema.EnvVar{{Name: "HOST", Value: "site:3000"}}
		},
		"through a setting of a third": func(_ map[string]string, m *schema.Manifest) {
			m.Services[1].DependsOn = []string{"jobs"}
			m.Services[0].Env = []schema.EnvVar{{Name: "SITE", Value: "http://site"}}
		},
		"a build argument": func(_ map[string]string, m *schema.Manifest) {
			m.Services[1].Build = &schema.Build{Args: map[string]string{"SITE": "https://site.internal/x"}}
		},
		// The change is to a file of site that the worker's image holds as well.
		"a worker that holds the file": func(f map[string]string, m *schema.Manifest) {
			f["jobs/Dockerfile"] = "FROM node\nCOPY apps/site ./\n"
			m.Services[1].DependsOn = []string{"jobs"}
		},
		"a worker nobody can look into": func(f map[string]string, m *schema.Manifest) {
			f["jobs/Dockerfile"] = "FROM node\nCOPY $DIR ./\n"
			m.Services[1].DependsOn = []string{"jobs"}
		},
	} {
		files, m := folders()
		with(files, m)
		open, _ := appsOf(tree(t, files), m, true, sitePage)
		require.Equal(t, "shop site", open, name)
	}
}

func TestWhatTheManifestNamesOpensAll(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		with    func(m *schema.Manifest)
		changed string
	}{
		"a pattern": {func(m *schema.Manifest) {
			m.Egress = &schema.Egress{Rules: []schema.EgressRule{{Fixtures: "apps/site/mocks/**/*.json"}}}
		}, "apps/site/mocks/a/b.json"},
		"a word in a command":         {func(m *schema.Manifest) { m.Services[0].Command = "node apps/site/run.mjs --all" }, "apps/site/run.mjs"},
		"a word after an equals sign": {func(m *schema.Manifest) { m.Services[0].Command = "node --import=./apps/site/run.mjs x" }, "apps/site/run.mjs"},
		"a manifest that cannot be written out": {func(m *schema.Manifest) {
			m.Policy = &schema.Policy{Coverage: &schema.CoveragePolicy{MinRatio: math.NaN()}}
		}, sitePage},
	} {
		files, m := folders()
		root := tree(t, files)
		open, _ := appsOf(root, m, true, c.changed)
		require.Equal(t, "site", open, "%s, before", name)
		c.with(m)
		open, _ = appsOf(root, m, true, c.changed)
		require.Equal(t, "shop site", open, name)
	}
	files, m := folders()
	m.Change = &schema.Change{Rules: []schema.ChangeRule{{Path: "apps/site/**", Surface: "code"}}}
	m.Services[0].Command = "node jobs/run.mjs apps"
	open, _ := appsOf(tree(t, files), m, true, sitePage)
	require.Equal(t, "site", open, "a rule that only sorts files, and a plain word in a command")
}

func TestCodeInAFolderCalledDocsIsNoDocument(t *testing.T) {
	t.Parallel()
	files, m := folders()
	open, _ := appsOf(tree(t, files), m, true, sitePage, "docs/render.ts")
	require.Equal(t, "shop site", open)
	open, _ = appsOf(tree(t, files), m, true, sitePage, "docs/render.png")
	require.Equal(t, "site", open)
}

// Only pages of some frameworks can be listed. An application of another one has none
// in the list, and was taken for an API that needs no look.
func TestAnAppWhosePagesCannotBeListedIsNoAPI(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		file, open string
	}{
		"a component":       {"apps/data/src/routes/+page.svelte", "shop site data"},
		"a template":        {"apps/data/templates/index.html.j2", "shop site data"},
		"an email":          {"apps/data/emails/welcome.html", "shop site"},
		"a page for a test": {"apps/data/test/page.html", "shop site"},
		"only a server":     {"apps/data/main.go", "shop site"},
		"a page of another": {"apps/other/page.html", "shop site"},
	} {
		files, m := folders()
		files[c.file] = ""
		m.Services = append(m.Services, schema.Service{Name: "data", Path: "apps/data", Kind: schema.ServiceWeb})
		open, _ := appsOf(tree(t, files), m, true, "apps/data/x.go")
		require.Equal(t, c.open, open, name)
	}
	// It is left out like any other when the change is elsewhere.
	files, m := folders()
	files["apps/data/a.svelte"] = ""
	m.Services = append(m.Services, schema.Service{Name: "data", Path: "apps/data", Kind: schema.ServiceWeb})
	open, why := appsOf(tree(t, files), m, true, sitePage)
	require.Equal(t, "site", open)
	require.Equal(t, NotReached, why["data"])
	for _, a := range Apps(tree(t, files), m, enumerate(tree(t, files), m), []string{"antifailure.yaml"}, true) {
		require.Equal(t, a.Service == "data", a.Unlisted, a.Service)
	}

	// A service with no folder of its own is judged by its image, without the folders of
	// the others in it.
	m.Services[3] = schema.Service{Name: "data", Kind: schema.ServiceWeb, Build: &schema.Build{Dockerfile: "data.Dockerfile"}}
	files["data.Dockerfile"] = "FROM node\nCOPY . .\n"
	delete(files, "apps/data/a.svelte")
	delete(files, "packages/ui/button.tsx")
	_, why = appsOf(tree(t, files), m, true, sitePage)
	require.Equal(t, NoPage, why["data"])
	files["views/a.html"] = ""
	_, why = appsOf(tree(t, files), m, true, sitePage)
	require.NotEqual(t, NoPage, why["data"])
	delete(files, "views/a.html")
	files["data.Dockerfile"] = "FROM node\nCOPY $X .\n"
	files["packages/ui/button.tsx"] = ""
	_, why = appsOf(tree(t, files), m, true, sitePage)
	require.NotEqual(t, NoPage, why["data"], "an image nobody can look into may hold any page")
}
