package uiinspect

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// onlyServer are the endings of languages no browser runs.
var onlyServer = map[string]bool{
	".go": true, ".py": true, ".rb": true, ".java": true, ".kt": true, ".groovy": true, ".php": true, ".rs": true,
	".cs": true, ".vb": true, ".fs": true, ".ex": true, ".exs": true, ".erl": true, ".clj": true, ".scala": true, ".pl": true, ".pm": true,
}

// scripts are the endings of the language both sides run. true is a file that can draw a
// page, and then only the file itself can say that it runs on the server.
var scripts = map[string]bool{
	".ts": false, ".mts": false, ".cts": false, ".js": false, ".mjs": false, ".cjs": false, ".tsx": true, ".jsx": true,
}

var (
	serverName = regexp.MustCompile(`(?:\.server|/\+server|^\+server)\.[cm]?[jt]sx?$`)
	useServer  = regexp.MustCompile(`(?m)^\s*["']use server["'];?\s*$`)
	useClient  = regexp.MustCompile(`^(?:\s|//[^\n]*\n|/\*(?s:.*?)\*/)*["']use client["']`)
	// serverPart are the packages that only a server uses.
	serverPart = regexp.MustCompile(`^(?:(?:node:)?(?:http|https|http2|net)|express|fastify|koa|hono|@hono/node-server|@nestjs/.+|@hapi/hapi|restify|polka|h3|` +
		`@trpc/server|server-only|next/server|next/headers|pg|postgres|mysql2?|better-sqlite3|mongoose|mongodb|@prisma/client|knex|typeorm|sequelize)$`)
)

// TouchesServer reports whether a change is known to touch code that runs on the server.
//
// It decides whether wrong answers are typed into the forms of the change, which can
// start the version before it. So in doubt the answer is no: a file that says nothing of
// where it runs, and one that could not be read, count as the page's own.
func TouchesServer(root string, m *schema.Manifest, files []string, routes []coverage.Route) bool {
	handlers := map[string]bool{}
	for _, r := range routes {
		if r.Kind == coverage.KindAPI {
			handlers[path.Clean(r.Source)] = true
		}
	}
	var read *graph
	for _, f := range files {
		f = path.Clean(filepath.ToSlash(f))
		surface := change.SurfaceOf(f, m)
		if surface == change.SurfaceSchema {
			return true
		}
		if surface != change.SurfaceCode && surface != change.SurfaceAuth {
			continue
		}
		ext := strings.ToLower(path.Ext(f))
		if onlyServer[ext] {
			return true
		}
		draws, script := scripts[ext]
		if !script {
			continue
		}
		if read == nil {
			g := graphOf(root, skipDirs)
			read = &g
		}
		if _, ok := read.text[f]; !ok {
			// The pages need no such ending, so what they import was not read there.
			read.text[f] = bodyOf(filepath.Join(root, filepath.FromSlash(f)))
		}
		if read.serves(f, handlers) {
			return true
		}
		if !draws && read.servedBy(f, handlers) {
			return true
		}
	}
	return false
}

// bodyOf is a source file, and empty when it is too long or cannot be read.
func bodyOf(p string) string {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxScopeBytes {
		return ""
	}
	body, err := os.ReadFile(p) //nolint:gosec // The path is a changed file of the project's own tree.
	if err != nil {
		return ""
	}
	return string(body)
}

// serves is whether a file says of itself that it runs on the server.
func (g *graph) serves(f string, handlers map[string]bool) bool {
	body := g.text[f]
	if useClient.MatchString(body) {
		return false
	}
	if handlers[f] || serverName.MatchString(f) || useServer.MatchString(body) {
		return true
	}
	for _, m := range importOf.FindAllStringSubmatch(body, -1) {
		if serverPart.MatchString(m[1]) {
			return true
		}
	}
	return false
}

// servedBy is whether such a file imports this one, directly or through others.
func (g *graph) servedBy(f string, handlers map[string]bool) bool {
	seen := map[string]bool{f: true}
	if useClient.MatchString(g.text[f]) {
		return false
	}
	for queue := g.importers[f]; len(queue) > 0; queue = queue[1:] {
		at := queue[0]
		if seen[at] {
			continue
		}
		seen[at] = true
		if g.serves(at, handlers) {
			return true
		}
		// What a page part for the browser imports runs in the browser.
		if !useClient.MatchString(g.text[at]) {
			queue = append(queue, g.importers[at]...)
		}
	}
	return false
}
