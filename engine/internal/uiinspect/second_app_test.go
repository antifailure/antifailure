package uiinspect

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Each of these files changes the second application, and was taken for one that no image
// holds. Only the first application was opened then.
func TestAFileThatMayReachTheSecondAppOpensIt(t *testing.T) {
	t.Parallel()
	const site = "FROM node\nCOPY www ./www\n"
	type prepare func(files map[string]string, m *schema.Manifest)
	mocks := func(f map[string]string, m *schema.Manifest) {
		f["shared/x.json"], f["other/x.json"] = "{}", "{}"
		m.Egress = &schema.Egress{Rules: []schema.EgressRule{{Host: "x.test", Fixtures: "mocks/x.json"}}}
	}
	copies := func(what string) prepare {
		return func(f map[string]string, m *schema.Manifest) {
			f["libs/kit/src/a.js"], f["libs/kit/test/a.js"], f["libs/two/src/a.js"] = "", "", ""
			f["www/Dockerfile"] = site + "COPY " + what + " ./libs/\n"
		}
	}
	inner := func(f map[string]string, m *schema.Manifest) {
		f["images/site/Dockerfile"], f["images/site/public/price.txt"] = "FROM node\nCOPY public ./\n", "10"
		f["images/site/.dockerignore"] = "public/price.txt\n"
		m.Services[1].Build = &schema.Build{Context: "images/site", Dockerfile: "images/site/Dockerfile"}
	}
	for name, c := range map[string]struct {
		with    prepare
		links   map[string]string
		changed string
		want    string
	}{
		"nothing special":        {changed: "tools/x.js", want: "api"},
		"another file of a tool": {with: mocks, changed: "other/x.json", want: "api"},

		"a Dockerfile with another name": {with: func(f map[string]string, m *schema.Manifest) {
			f["images/Containerfile"] = site
			m.Services[1].Build.Dockerfile = "./images/Containerfile"
		}, changed: "images/Containerfile", want: "api site"},
		"a Dockerfile behind a link": {with: func(f map[string]string, m *schema.Manifest) {
			f["images/site.txt"] = site
			delete(f, "www/Dockerfile")
			m.Services[1].Build = nil
		}, links: map[string]string{"www/Dockerfile": "../images/site.txt"}, changed: "images/site.txt", want: "api site"},

		"a file that is a link":    {with: mocks, links: map[string]string{"mocks/x.json": "../shared/x.json"}, changed: "shared/x.json", want: "api site"},
		"beside what a link names": {with: mocks, links: map[string]string{"mocks/x.json": "../shared/x.json"}, changed: "other/x.json", want: "api"},
		"the link itself":          {with: mocks, links: map[string]string{"mocks/x.json": "../shared/x.json"}, changed: "mocks/x.json", want: "api site"},
		"a link to a link":         {with: mocks, links: map[string]string{"mocks/x.json": "../tools/m", "tools/m": "../shared/x.json"}, changed: "shared/x.json", want: "api site"},
		"the link in the middle":   {with: mocks, links: map[string]string{"mocks/x.json": "../tools/m", "tools/m": "../shared/x.json"}, changed: "tools/m", want: "api site"},
		"a file gone behind a link": {with: func(f map[string]string, m *schema.Manifest) {
			mocks(f, m)
			delete(f, "shared/x.json")
		}, links: map[string]string{"mocks/x.json": "../shared/x.json"}, changed: "shared/x.json", want: "api site"},
		"a link in a folder that is named": {with: func(f map[string]string, m *schema.Manifest) {
			mocks(f, m)
			m.Egress.Rules[0].Fixtures = "mocks"
		}, links: map[string]string{"mocks/x.json": "../shared/x.json"}, changed: "shared/x.json", want: "api site"},
		"a folder that is a link":         {with: mocks, links: map[string]string{"mocks": "shared"}, changed: "shared/x.json", want: "api site"},
		"a link in a circle":              {with: mocks, links: map[string]string{"mocks/x.json": "x.json"}, changed: "tools/x.js", want: "api site"},
		"a link from the top of the disk": {with: mocks, links: map[string]string{"mocks/x.json": "/elsewhere/x.json"}, changed: "tools/x.js", want: "api site"},
		"a link out of the repository":    {with: mocks, links: map[string]string{"mocks/x.json": "../../elsewhere.json"}, changed: "tools/x.js", want: "api site"},

		"the .env at the top":               {changed: ".env", want: "api site"},
		"what the .env at the top leads to": {with: func(f map[string]string, _ *schema.Manifest) { f["settings/prices"] = "A=1" }, links: map[string]string{".env": "settings/prices"}, changed: "settings/prices", want: "api site"},
		"another .env":                      {changed: "tools/.env", want: "api"},

		"a submodule above what is copied": {with: copies("libs/kit/src"), changed: "libs/kit", want: "site"},
		"a submodule below a pattern":      {with: copies("libs/*/src"), changed: "libs/kit", want: "site"},
		"a submodule that is not copied":   {with: copies("libs/kit/src"), changed: "libs/two", want: "api"},
		"a file beside a pattern":          {with: copies("libs/*/src"), changed: "libs/kit/test/a.js", want: "api"},
		"a file left out beside an exception": {with: func(f map[string]string, m *schema.Manifest) {
			copies("libs/kit/src")(f, m)
			f[".dockerignore"] = "libs\n!**/*.md\n"
		}, changed: "libs/kit/src/a.js", want: "api"},
		"a submodule with the service in it": {with: func(f map[string]string, m *schema.Manifest) {
			f["repo/www/a.js"], f["images/Dockerfile"] = "", "FROM node\nCOPY lib ./\n"
			m.Services[1] = schema.Service{Name: "site", Path: "repo/www", Kind: schema.ServiceWeb, Build: &schema.Build{Dockerfile: "images/Dockerfile"}}
			f["repo/www/app/page.tsx"], f["repo/www/package.json"] = page, `{"dependencies":{"next":"16.0.0"}}`
		}, changed: "repo", want: "api site"},
		"a submodule with what the manifest names": {with: mocks, changed: "mocks", want: "api site"},
		"a submodule only kept by an exception": {with: func(f map[string]string, m *schema.Manifest) {
			copies("libs/kit/src")(f, m)
			f[".dockerignore"] = "libs/kit\n!libs/kit/src\n"
		}, changed: "libs/kit", want: "site"},

		"a submodule with the context in it": {with: func(f map[string]string, m *schema.Manifest) {
			inner(f, m)
			m.Services[1].Build.Dockerfile = "images/site/Dockerfile"
			f[".dockerignore"] = "x\n"
		}, changed: "images", want: "api site"},

		"left out by an ignore file nobody reads": {with: inner, changed: "images/site/public/price.txt", want: "site"},
		"left out by the ignore file at the top": {with: func(f map[string]string, m *schema.Manifest) {
			inner(f, m)
			f["images/site/public/a.txt"], f[".dockerignore"] = "", "public/price.txt\n"
		}, changed: "images/site/public/price.txt", want: "api"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{
				"api/main.js": "", "deploy/api.Dockerfile": "FROM node\nCOPY api ./api\nCOPY console ./console\n",
				"console/package.json": `{"dependencies":{"next":"16.0.0"}}`, "console/app/page.tsx": page,
				"www/package.json": `{"dependencies":{"next":"16.0.0"}}`, "www/app/page.tsx": page, "www/Dockerfile": site,
				"lib/x.js": "", "tools/x.js": "",
			}
			m := &schema.Manifest{Services: []schema.Service{
				{Name: "api", Path: "api", Kind: schema.ServiceWeb, Build: &schema.Build{Dockerfile: "deploy/api.Dockerfile"}},
				{Name: "site", Path: "www", Kind: schema.ServiceWeb, Build: &schema.Build{Dockerfile: "www/Dockerfile"}},
			}}
			if c.with != nil {
				c.with(files, m)
			}
			root := tree(t, files)
			for at, to := range c.links {
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, at)), 0o755))
				if err := os.Symlink(filepath.FromSlash(to), filepath.Join(root, filepath.FromSlash(at))); err != nil {
					t.Skipf("no links here: %v", err)
				}
			}
			open, _ := appsOf(root, m, true, c.changed)
			require.Equal(t, c.want, open)
		})
	}
}
