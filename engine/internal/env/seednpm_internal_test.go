package env

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestOldPersonaPackages(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a script cannot stand before a program there")
	}
	const command = "node deploy/users.mjs"
	const local = `{"dependencies":{"db":"file:../db"}}`
	lock := `{"lockfileVersion":3,"packages":{"":{},"node_modules/db":{"resolved":"https://registry.npmjs.org/db/-/db-1.0.0.tgz","integrity":"sha512-` + strings.Repeat("A", 86) + `=="}}}`
	tools := checkout{t: t, root: t.TempDir()}
	tools.write("npm", `#!/bin/sh
set -eu
test "$*" = "ci --offline --ignore-scripts --no-audit --no-fund --userconfig=/dev/null"
test ! -e node_modules
test ! -e cache-miss
mkdir node_modules
cp package-lock.json node_modules/db
`)
	require.NoError(t, os.Chmod(filepath.Join(tools.root, "npm"), 0700))
	t.Setenv("PATH", tools.root+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NODE_PATH", "")
	t.Setenv("NODE_OPTIONS", "")
	for name, bad := range map[string]string{
		"unrelated package":       "",
		"local dependency":        "web/packages/app/package.json",
		"missing digest":          "web/package-lock.json",
		"cache miss":              "web/cache-miss",
		"overriding lock":         "web/npm-shrinkwrap.json",
		"escaping link":           "web/package-lock.json",
		"installed local package": "console/node_modules/db",
		"overlapping locks":       "web/apps/api/package-lock.json",
	} {
		t.Run(name, func(t *testing.T) {
			p := pullRequest(t)
			p.write(".gitignore", "node_modules/\n")
			p.write("console/package.json", local)
			p.write("deploy/users.mjs", "base")
			p.write("web/package.json", "{}")
			p.write("web/apps/api/package.json", "{}")
			p.write("web/package-lock.json", lock)
			p.write("sdk/typescript/package.json", "{}")
			p.write("sdk/uninstalled/package.json", local)
			p.write("sdk/typescript/package-lock.json", lock)
			switch name {
			case "missing digest":
				p.write(bad, strings.Replace(lock, "sha512-", "", 1))
			case "escaping link":
				p.write(bad, strings.Replace(lock, `"":{}`, `"":{}, "node_modules/shared":{"link":true,"resolved":"../shared"}`, 1))
			case "local dependency":
				p.write(bad, local)
			default:
				if bad != "" {
					p.write(bad, "{}")
				}
			}
			p.commit()
			p.write("deploy/users.mjs", "head")
			p.write("web/node_modules/db", "head package")
			p.write("web/apps/api/node_modules/db", "nested workspace")
			p.write("sdk/typescript/node_modules/db", "head SDK")
			o := p.orchestrator()
			o.opts.Manifest.Auth = &schema.Auth{Adapter: schema.AuthSeed, Seed: command}
			o.opts.Manifest.Personas = []schema.Persona{{Login: schema.LoginMagicLink}}
			tree, _, clean, err := o.oldTree(t.Context(), "HEAD", command)
			if bad != "" {
				require.Error(t, err)
				require.Empty(t, tree)
				return
			}
			require.NoError(t, err)
			defer clean()
			require.FileExists(t, filepath.Join(tree, "web/node_modules/db"))
			require.FileExists(t, filepath.Join(tree, "sdk/typescript/node_modules/db"))
			require.NoFileExists(t, filepath.Join(tree, "console/node_modules/db"))
			for path, want := range map[string]string{
				filepath.Join(tree, "deploy/users.mjs"):      "base",
				filepath.Join(tree, "web/node_modules/db"):   lock,
				filepath.Join(p.root, "deploy/users.mjs"):    "head",
				filepath.Join(p.root, "web/node_modules/db"): "head package",
			} {
				body, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, want, string(body))
			}
		})
	}
}
