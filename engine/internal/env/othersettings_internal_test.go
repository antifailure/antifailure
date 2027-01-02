package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/manifest"
)

const settingsYAML = `version: 1
name: shop
services:
  - name: web
    kind: web
    path: .
    port: 3000
    command: node server.js
    env:
      - name: HOOK
        value: "https://old.example"
egress:
  default: block
  rules:
    - host: pay.example
      mode: mock
      fixtures: mocks/pay.yaml
`

func replaced(s, old, by string) string { return strings.Replace(s, old, by, 1) }

func TestOtherSettings(t *testing.T) {
	seeded := settingsYAML + "database:\n  provider: docker\n  version: 17\n  seed: node db/fill.js\n"
	by := func(command string) string { return replaced(seeded, "node db/fill.js", command) }
	for name, c := range map[string]struct {
		was   string // the manifest of the base, or none
		is    string
		edits map[string]string
		says  string
	}{
		"only the code changed":   {settingsYAML, settingsYAML, map[string]string{"server.js": "new", "Dockerfile": "FROM b\nCOPY . .", "compose.yaml": "b"}, ""},
		"a comment is no setting": {settingsYAML, "# hello\n" + settingsYAML, nil, ""},
		"a setting adds a host": {settingsYAML, replaced(settingsYAML, "old.example", "hook.example"), nil,
			"antifailure.yaml is different in this change"},
		"another command":                      {settingsYAML, replaced(settingsYAML, "server.js", "other.js"), nil, "antifailure.yaml is different in this change"},
		"the base has none":                    {"", settingsYAML, nil, "the base branch has no antifailure.yaml"},
		"nobody can read the base":             {"services: [", settingsYAML, nil, "the antifailure.yaml of the base branch could not be read"},
		"nor this one":                         {settingsYAML, "services: [", nil, "could not be read again"},
		"a value for the services":             {settingsYAML, settingsYAML, map[string]string{".env": "HOOK=https://hook.example"}, ".env is different"},
		"a mock answer":                        {settingsYAML, settingsYAML, map[string]string{"mocks/pay.yaml": "b"}, "mocks/pay.yaml is different"},
		"the masking rules":                    {seeded, seeded, map[string]string{manifest.DefaultMaskingRules: "b"}, "is different"},
		"the script that fills the database":   {seeded, seeded, map[string]string{"db/fill.js": "b"}, "db/fill.js is different"},
		"a file with the name of it":           {by("node fill.js"), by("node fill.js"), map[string]string{"db/fill.js": "b"}, "db/fill.js is different"},
		"npm and a file of the app":            {by("npm run fill"), by("npm run fill"), map[string]string{"app/a.js": "b"}, ""},
		"npm after a value":                    {by("NODE_ENV=test npm run fill"), by("NODE_ENV=test npm run fill"), map[string]string{"package.json": "b"}, "package.json is different"},
		"one of two files in a word":           {by("load db/fill.js:lib/x.js"), by("load db/fill.js:lib/x.js"), map[string]string{"db/fill.js": "b"}, "db/fill.js is different"},
		"which node does not read":             {seeded, seeded, map[string]string{"package.json": "b", "dbs/a.js": "b"}, ""},
		"a job of another service":             {settingsYAML, settingsYAML, map[string]string{"../.gitlab-ci.yml": "b"}, ".gitlab-ci.yml is different"},
		"a script that a job runs":             {settingsYAML, settingsYAML, map[string]string{"../.github/scripts/env.sh": "b"}, "env.sh is different"},
		"harmless ISSUE_TEMPLATE/bug.yml":      {settingsYAML, settingsYAML, map[string]string{"../.github/ISSUE_TEMPLATE/bug.yml": "b"}, ""},
		"harmless PULL_REQUEST_TEMPLATE/a.txt": {settingsYAML, settingsYAML, map[string]string{"../.github/PULL_REQUEST_TEMPLATE/a.txt": "b"}, ""},
		"harmless FUNDING.yml":                 {settingsYAML, settingsYAML, map[string]string{"../.github/FUNDING.yml": "b"}, ""},
		"harmless dependabot.yml":              {settingsYAML, settingsYAML, map[string]string{"../.github/dependabot.yml": "b"}, ""},
		"harmless SECURITY.md":                 {settingsYAML, settingsYAML, map[string]string{"../.github/SECURITY.md": "b"}, ""},
		"a file beside the script":             {seeded, seeded, map[string]string{"db/hooks.json": "b"}, "db/hooks.json is different"},
		"a file in a folder it names":          {by("load --from=data"), by("load --from=data"), map[string]string{"data/big/hooks.json": "b"}, "data/big/hooks.json is different"},
		"a script at the top names no folder":  {by("node fill.js"), by("node fill.js"), map[string]string{"app/a.js": "b"}, ""},
		"a file about people":                  {settingsYAML, settingsYAML, map[string]string{"../.github/CODEOWNERS": "b"}, ""},
		"a text that an action can read":       {settingsYAML, settingsYAML, map[string]string{"../.github/actions/up/ask.md": "b"}, "ask.md is different"},
		"an action":                            {settingsYAML, settingsYAML, map[string]string{"../.github/actions/up/action.yml": "b"}, "action.yml is different"},
		"a job that is called a test":          {settingsYAML, settingsYAML, map[string]string{"../.github/workflows/test_api.yml": "b"}, "test_api.yml is different"},
	} {
		t.Run(name, func(t *testing.T) {
			// The project is a directory of its repository, as in a monorepo.
			top := checkout{t: t, root: t.TempDir()}
			root := filepath.Join(top.root, "shop")
			put := func(file, text string) {
				at := filepath.Join(root, file)
				require.NoError(t, os.MkdirAll(filepath.Dir(at), 0o755))
				require.NoError(t, os.WriteFile(at, []byte(text), 0o600))
			}
			top.git("init", "-q", "-b", "main")
			put("server.js", "old")
			put("mocks/pay.yaml", "old")
			for file := range c.edits {
				put(file, "old")
			}
			if c.was != "" {
				put(manifest.FileName, c.was)
			}
			top.commit()
			put(manifest.FileName, c.is)
			for file, text := range c.edits {
				put(file, text)
			}
			o := orchestrator(t, nil, nil)
			o.opts.Root = root
			got := o.otherSettings(t.Context(), "main")
			if c.says == "" {
				require.Empty(t, got)
				return
			}
			require.Contains(t, got, c.says)
			top.commit()
			require.Contains(t, o.otherSettings(t.Context(), "no-such-commit"), "could not be read")
			require.Equal(t, got, o.otherSettings(t.Context(), "main~1"), "committed or not")
		})
	}
	o := orchestrator(t, nil, nil)
	require.NotEmpty(t, o.otherSettings(t.Context(), "main"), "no repository")
}

func TestPublished(t *testing.T) {
	service := func(name, build string) string {
		return "  - name: " + name + "\n    kind: worker\n    path: .\n    command: run\n    build: {" + build + "}\n"
	}
	ours, mail := service("jobs", "strategy: image, image: shop:latest"), service("mail", "strategy: image, image: mail:1, external: true")
	code, bare := service("web", "strategy: dockerfile, dockerfile: Dockerfile"), service("copy", "strategy: dockerfile, dockerfile: Bare")
	for name, c := range map[string]struct {
		services string
		names    []string
		same     bool
	}{
		"only code":                   {code, nil, false},
		"one image beside the code":   {code + ours, []string{"jobs"}, false},
		"one that is not ours":        {code + mail, nil, false},
		"nothing but images":          {ours + mail, []string{"jobs"}, true},
		"a Dockerfile without a copy": {bare, []string{"copy"}, true},
	} {
		root := t.TempDir()
		for file, text := range map[string]string{"Dockerfile": "FROM a:1\nCOPY . .\n", "Bare": "FROM shop:latest\n",
			manifest.FileName: "version: 1\nname: shop\nservices:\n" + c.services} {
			require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(text), 0o600))
		}
		m, err := manifest.Load(filepath.Join(root, manifest.FileName))
		require.NoError(t, err, name)
		o := orchestrator(t, nil, nil)
		o.opts.Root, o.opts.Manifest = root, m
		names, same := o.published()
		require.Equal(t, c.names, names, name)
		require.Equal(t, c.same, same != "", name)
		require.Equal(t, c.same, strings.Contains(same, "external: true"), name)
	}
}
