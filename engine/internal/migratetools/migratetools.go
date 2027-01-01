// Package migratetools says whether the image built for a service can run the
// service's migrate command.
//
// The failure it exists for: af init on a Supabase app wrote
// `migrate: supabase db push`, and the image af generates for a Node service
// holds neither the Supabase CLI nor psql. The command can only run inside that
// image, before the service starts, so af up built everything, branched a
// database, and then died in a container with "command not found" in a log
// nobody was reading. Nothing in the manifest said the command could never run.
//
// This is pure analysis of the manifest and the repository. It starts nothing
// and asks no daemon, so it can run before a single resource exists.
package migratetools

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Gap is one migrate command the image built for a service cannot run.
type Gap struct {
	// Service is the service name.
	Service string
	// Command is the whole migrate command as written.
	Command string
	// Binary is the program the image lacks, such as psql.
	Binary string
	// Image describes the image in plain words.
	Image string
	// Generated is that af writes the Dockerfile of this image itself.
	Generated bool
}

// knownClientTools are database client programs that an image af generates
// never carries.
//
// The list is closed on purpose. An open check, "any program not on a short
// allow list", would refuse a project's own scripts and every tool its
// dependencies install, and a refusal that is wrong half the time is switched
// off by the first person it fails. A program is named here only when it is
// certain that no generated image holds it.
var knownClientTools = map[string]bool{
	"psql": true, "pg_dump": true, "pg_restore": true, "pg_isready": true,
	"supabase": true, "mysql": true, "mongosh": true, "sqlite3": true,
	"flyway": true, "liquibase": true, "goose": true, "dbmate": true,
	"atlas": true, "sqitch": true, "redis-cli": true, "clickhouse-client": true,
}

// postgresClients are the programs the postgresql client package installs.
var postgresClients = map[string]bool{
	"psql": true, "pg_dump": true, "pg_restore": true, "pg_isready": true,
}

// prefixWords come before the program in a simple command and are not it.
var prefixWords = map[string]bool{"exec": true, "sudo": true, "time": true, "env": true}

var (
	commandSplit = regexp.MustCompile(`&&|\|\||;|\||\n`)
	assignment   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
)

// Check returns one Gap per distinct missing program in svc.Migrate, in order
// of first appearance. fsys is the repository root.
//
// An image that cannot be inspected, a prebuilt one or a Dockerfile that cannot
// be read, yields no gap: unknown is not a gap, and refusing on a guess would
// block a manifest that works.
func Check(fsys fs.FS, svc schema.Service) []Gap {
	if strings.TrimSpace(svc.Migrate) == "" {
		return nil
	}
	if svc.Build != nil && svc.Build.Strategy == schema.BuildImage {
		return nil
	}

	var programs []string
	commands := map[string]string{}
	seen := map[string]bool{}
	for _, cmd := range []string{svc.CreateIfEmpty, svc.Migrate} {
		for _, part := range commandSplit.Split(cmd, -1) {
			p := programOf(part)
			if !knownClientTools[p] || seen[p] {
				continue
			}
			seen[p] = true
			programs = append(programs, p)
			commands[p] = cmd
		}
	}
	if len(programs) == 0 {
		return nil
	}

	has, image, generated := imageHolds(fsys, svc)
	var gaps []Gap
	for _, p := range programs {
		if has(p) {
			continue
		}
		gaps = append(gaps, Gap{Service: svc.Name, Command: commands[p], Binary: p, Image: image, Generated: generated})
	}
	return gaps
}

// programOf names the first word of a simple command that is not a variable
// assignment or a prefix such as exec, or "" for an empty command.
func programOf(simple string) string {
	for _, word := range strings.Fields(simple) {
		if assignment.MatchString(word) || prefixWords[word] {
			continue
		}
		// A path such as ./scripts/migrate.sh is the project's own script and
		// is not in knownClientTools, so it is never a gap.
		return word
	}
	return ""
}

// imageHolds returns a predicate that says whether the service's image holds a
// program, and a plain description of that image.
func imageHolds(fsys fs.FS, svc schema.Service) (holds func(string) bool, image string, generated bool) {
	dir := strings.Trim(path.Clean("/"+svc.Path), "/")
	dockerfile := ""
	switch {
	case svc.Build != nil && svc.Build.Dockerfile != "":
		dockerfile = svc.Build.Dockerfile
	case dir == "" && exists(fsys, "Dockerfile"):
		dockerfile = "Dockerfile"
	case dir != "" && exists(fsys, path.Join(dir, "Dockerfile")):
		dockerfile = path.Join(dir, "Dockerfile")
	}

	if dockerfile != "" {
		raw, err := fs.ReadFile(fsys, strings.TrimPrefix(dockerfile, "./"))
		if err != nil {
			return func(string) bool { return true }, "the image built from " + dockerfile, false
		}
		text := strings.ToLower(string(raw))
		return func(program string) bool {
			if mentions(text, program) {
				return true
			}
			if postgresClients[program] {
				for _, w := range []string{"postgresql-client", "postgresql", "libpq-dev", "postgres"} {
					if mentions(text, w) {
						return true
					}
				}
			}
			return false
		}, "the image built from " + dockerfile, false
	}

	// A generated image: the only thing a project can add to it is an npm
	// dependency, and only the Supabase CLI ships that way.
	node := firstExisting(fsys, dir, "package.json")
	image = "the image af generates"
	switch {
	case node != "":
		image = "the Node image af generates from package.json"
	case firstExisting(fsys, dir, "requirements.txt") != "" ||
		firstExisting(fsys, dir, "pyproject.toml") != "" ||
		firstExisting(fsys, dir, "Pipfile") != "" ||
		firstExisting(fsys, dir, "uv.lock") != "":
		image = "the Python image af generates"
	}
	return func(program string) bool {
		return program == "supabase" && dependsOn(fsys, node, "supabase")
	}, image, true
}

func mentions(text, word string) bool {
	return regexp.MustCompile(`(^|[^a-z0-9_-])` + regexp.QuoteMeta(word) + `([^a-z0-9_-]|$)`).MatchString(text)
}

func exists(fsys fs.FS, name string) bool {
	info, err := fs.Stat(fsys, name)
	return err == nil && !info.IsDir()
}

// firstExisting returns dir/name, or the root's name, whichever exists.
func firstExisting(fsys fs.FS, dir, name string) string {
	if dir != "" && exists(fsys, path.Join(dir, name)) {
		return path.Join(dir, name)
	}
	if exists(fsys, name) {
		return name
	}
	return ""
}

func dependsOn(fsys fs.FS, packageJSON, name string) bool {
	raw, err := fs.ReadFile(fsys, packageJSON)
	if err != nil {
		return false
	}
	var doc struct {
		Dependencies    map[string]json.RawMessage `json:"dependencies"`
		DevDependencies map[string]json.RawMessage `json:"devDependencies"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	_, a := doc.Dependencies[name]
	_, b := doc.DevDependencies[name]
	return a || b
}
