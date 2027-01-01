package cli

import (
	"cmp"
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

// migrateScripts are the names a package.json gives the script that brings a
// database up to date, the likeliest first.
var migrateScripts = []string{
	"migrate", "db:migrate", "migrate:up", "db:migrate:up", "migrate:latest", "migrate:deploy", "migrate:prod",
}

// ownProgram is a script that runs one file of the project and nothing more: no
// option, no variable in front, no second command. An option can empty the
// database or load the address of another one, and a list of the bad ones would
// never be complete.
var ownProgram = regexp.MustCompile(`^(node|tsx) ((?:\./)?[A-Za-z0-9_][A-Za-z0-9_./-]*)$`)

// applyCommands are the migration tools of Node projects with the one command
// that applies what is there, and the package each comes from.
var applyCommands = map[string]string{
	"node-pg-migrate up":       "node-pg-migrate",
	"db-migrate up":            "db-migrate",
	"knex migrate:latest":      "knex",
	"prisma migrate deploy":    "prisma",
	"drizzle-kit migrate":      "drizzle-kit",
	"sequelize-cli db:migrate": "sequelize-cli",
	"sequelize db:migrate":     "sequelize-cli",
}

// ownMigrateScript is the command that runs the migrate script of the package in
// dir, or nothing when it has none, or none that is known to only apply what is
// there. A script is read as it stands. One that calls another, or that npm runs
// something before or after, is left alone.
func ownMigrateScript(fsys fs.FS, dir string) string {
	dir = strings.Trim(path.Clean("/"+dir), "/")
	raw, err := fs.ReadFile(fsys, path.Join(dir, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		Main            string            `json:"main"`
		Scripts         map[string]string `json:"scripts"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal(raw, &pkg) != nil {
		return ""
	}
	installed := func(name string) bool { return pkg.Dependencies[name] != "" || pkg.DevDependencies[name] != "" }
	there := func(name string) bool {
		info, err := fs.Stat(fsys, name)
		return err == nil && info.Mode().IsRegular()
	}
	// The file that runs the app never ends, and af up would wait for it.
	bare := func(name string) string {
		name = path.Join(dir, name)
		return strings.TrimSuffix(name, path.Ext(name))
	}
	runsTheApp := map[string]bool{bare(cmp.Or(pkg.Main, "index.js")): true}
	for name, script := range pkg.Scripts {
		if first, _, _ := strings.Cut(name, ":"); first == "start" || first == "dev" || first == "serve" {
			for _, word := range strings.Fields(script) {
				runsTheApp[bare(word)] = true
			}
		}
	}
	for _, name := range migrateScripts {
		script := strings.Join(strings.Fields(pkg.Scripts[name]), " ")
		if script == "" || pkg.Scripts["pre"+name] != "" || pkg.Scripts["post"+name] != "" {
			continue
		}
		known := installed(applyCommands[strings.TrimPrefix(script, "npx ")])
		if m := ownProgram.FindStringSubmatch(script); m != nil && !strings.Contains(m[2], "..") {
			file := path.Join(dir, m[2])
			known = !runsTheApp[bare(m[2])] && (m[1] == "node" || installed("tsx")) &&
				(path.Ext(file) != "" && there(file) || path.Ext(file) == "" && there(file+".js"))
		}
		if known {
			return scriptRunner(there) + " " + name
		}
	}
	return ""
}

// scriptRunner is how the project's package manager runs a script, by the
// lockfile that only that manager writes. Detection asks the same for the start
// command.
func scriptRunner(there func(string) bool) string {
	switch {
	case there("pnpm-lock.yaml"):
		return "pnpm run"
	case there("yarn.lock"):
		return "yarn run"
	case there("bun.lockb"), there("bun.lock"):
		return "bun run"
	}
	return "npm run"
}
