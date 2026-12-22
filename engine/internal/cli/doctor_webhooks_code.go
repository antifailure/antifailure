package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Limits on what this check reads. Past either one the code counts as not
// fully read, so the check says so and never says a route is missing.
const (
	webhookScanFiles = 20000
	webhookScanBytes = 2 << 20
)

// routesInCode are the routes an application adds by calling its framework, as
// Hono, Express, Fastify and the Koa routers do: app.post('/webhooks/stripe', h).
//
// The coverage inventory reads the frameworks that make a route out of a file.
// This repository serves its webhooks from Hono and its console from Next, so
// the inventory saw a framework, saw no webhook route, and doctor warned that
// two working routes would answer 404.
type routesInCode struct {
	// posts are the routes that answer a POST, in any service.
	posts []coverage.Route
	// read are the service directories where routes added this way were seen.
	read map[string]bool
	// unclear are the service directories that also add routes in a way that
	// cannot be read from the text. A route not seen there may still exist.
	unclear map[string]bool
}

var (
	reServerImport = regexp.MustCompile(`(?:\bfrom|\brequire\s*\(|\bimport)\s*['"](hono|express|fastify|polka|koa-router|@koa/router)(?:/[^'"]*)?['"]`)
	// A route has a path and then something to answer with, so the comma is
	// part of the shape.
	reRouteCall = regexp.MustCompile("\\.\\s*(get|post|put|patch|delete|all|use)\\s*\\(\\s*['\"`]([/*][^'\"`\\n]*)['\"`]\\s*,")
	reRouteOn   = regexp.MustCompile("\\.\\s*on\\s*\\(\\s*['\"`]([A-Za-z]+)['\"`]\\s*,\\s*['\"`](/[^'\"`\\n]*)['\"`]\\s*,")
	// What puts a route somewhere the text does not say: a path held in a
	// variable, a group of routes under a prefix, a decorator.
	reRouteUnclear = regexp.MustCompile("\\.\\s*(?:post|all)\\s*\\(\\s*[^'\"`\\s)]" +
		"|\\.\\s*on\\s*\\(\\s*[^'\"`\\s)]" +
		"|\\.\\s*(?:route|mount|basePath|register|prefix)\\s*\\(" +
		"|@(?:Post|All|Controller)\\s*\\(")
	reColonParam = regexp.MustCompile(`^:([A-Za-z0-9_]+)(?:\{[^}]*\})?$`)
)

// readRoutesInCode reads the JavaScript and TypeScript under root.
func readRoutesInCode(root string, services []string) routesInCode {
	out := routesInCode{read: map[string]bool{}, unclear: map[string]bool{}}
	// A directory of shared code belongs to every service, because any of them
	// may import it.
	mark := func(set map[string]bool, owner string) {
		if owner != "" {
			set[owner] = true
			return
		}
		for _, s := range services {
			set[s] = true
		}
	}
	// Doubts about code that count only in a service that uses one of these
	// frameworks. Whether that is so is known at the end: a service often adds
	// its routes in files that do not import the framework, and a large script
	// in the public folder of a Next app says nothing about its routes.
	var doubts []string
	framework := map[string]bool{}
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			doubts = append(doubts, ownerOf(services, path))
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != root && notTheApplication(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !isServerSource(d.Name()) {
			return nil
		}
		if files++; files > webhookScanFiles {
			doubts = append(doubts, "")
			return fs.SkipAll
		}
		owner := ownerOf(services, path)
		info, err := d.Info()
		if err != nil || info.Size() > webhookScanBytes {
			doubts = append(doubts, owner)
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			doubts = append(doubts, owner)
			return nil
		}
		src := withoutComments(string(raw))
		imported := reServerImport.FindStringSubmatch(src)
		if imported != nil {
			mark(framework, owner)
		}
		found, seen, prefixed := routeCalls(src, imported)
		if imported == nil {
			// Without the framework in sight app.post and axios.post look the
			// same, so what this file calls is a doubt and not a route.
			if seen || prefixed {
				doubts = append(doubts, owner)
			}
			return nil
		}
		if seen {
			mark(out.read, owner)
		}
		out.posts = append(out.posts, found...)
		if prefixed {
			mark(out.unclear, owner)
		}
		return nil
	})
	if err != nil {
		doubts = append(doubts, "")
	}
	for _, owner := range doubts {
		for _, s := range services {
			if (owner == "" || owner == s) && framework[s] {
				out.unclear[s] = true
			}
		}
	}
	return out
}

// routeCalls are the routes one file adds that answer a POST, whether it adds
// a route for any method, and whether it adds some whose path the text does not
// give.
func routeCalls(src string, imported []string) (out []coverage.Route, seen, unclear bool) {
	unclear = reRouteUnclear.MatchString(src)
	add := func(path string) {
		pattern, ok := patternOf(path)
		if !ok {
			unclear = true
			return
		}
		out = append(out, coverage.Route{Kind: coverage.KindAPI, Method: coverage.MethodANY, Pattern: pattern})
	}
	for _, m := range reRouteCall.FindAllStringSubmatch(src, -1) {
		if m[1] != "use" {
			seen = true
		}
		switch m[1] {
		case "post", "all":
			add(m[2])
		case "use":
			// Hono only runs middleware here. The others put a whole router
			// under the prefix.
			if imported == nil || imported[1] != "hono" {
				unclear = true
			}
		}
	}
	for _, m := range reRouteOn.FindAllStringSubmatch(src, -1) {
		seen = true
		if strings.EqualFold(m[1], "POST") || strings.EqualFold(m[1], "ALL") {
			add(m[2])
		}
	}
	return out, seen, unclear
}

// patternOf writes a framework's path the way the inventory does, so one
// matcher serves both. It answers false for a path that is not all there, and
// for a bare wildcard, which is as often a 404 page as it is a handler.
func patternOf(path string) (string, bool) {
	if strings.Contains(path, "${") || strings.Trim(path, "/*") == "" && strings.Contains(path, "*") {
		return "", false
	}
	segs := strings.Split(strings.Trim(path, "/"), "/")
	for i, s := range segs {
		switch {
		case s == "*" && i == len(segs)-1:
			segs[i] = "[...rest]"
		case reColonParam.MatchString(s):
			segs[i] = "[" + reColonParam.FindStringSubmatch(s)[1] + "]"
		case strings.ContainsAny(s, ":*(){}[]?+"):
			return "", false
		}
	}
	return "/" + strings.Join(segs, "/"), true
}

// deliveredTo are the directories of the services a delivery can go to, which
// is the project itself when the manifest names no such service.
func deliveredTo(root string, m *schema.Manifest) []string {
	var out []string
	for _, s := range m.Services {
		if s.Kind == schema.ServiceWeb {
			out = append(out, filepath.Join(root, filepath.FromSlash(s.Path)))
		}
	}
	if len(out) == 0 {
		return []string{filepath.Clean(root)}
	}
	return out
}

// ownerOf is the innermost of the directories that holds path, or empty.
func ownerOf(dirs []string, path string) string {
	best := ""
	for _, d := range dirs {
		if (path == d || strings.HasPrefix(path, d+string(filepath.Separator))) && len(d) > len(best) {
			best = d
		}
	}
	return best
}

// notTheApplication are the directories that hold no code the service runs.
func notTheApplication(name string) bool {
	switch name {
	case "node_modules", "dist", "test", "tests", "__tests__":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func isServerSource(name string) bool {
	if strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") || strings.HasSuffix(name, ".d.ts") {
		return false
	}
	switch filepath.Ext(name) {
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return true
	}
	return false
}

// withoutComments blanks the comments of a JavaScript file, so a route that is
// commented out is not a route. It follows strings while it does, because
// '/trpc/*' would otherwise open a comment and hide every route after it.
func withoutComments(src string) string {
	out := []byte(src)
	var quote byte
	for i := 0; i < len(out); i++ {
		c := out[i]
		switch {
		case quote != 0:
			switch {
			case c == '\\':
				i++
			case c == quote, c == '\n' && quote != '`':
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '/' && i+1 < len(out) && out[i+1] == '/':
			for ; i < len(out) && out[i] != '\n'; i++ {
				out[i] = ' '
			}
		case c == '/' && i+1 < len(out) && out[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			stop := len(out)
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
			i--
		}
	}
	return string(out)
}
