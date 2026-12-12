package coverage

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// NextApp finds the routes of a Next.js App Router project.
//
// An app directory is looked for at app/, src/app/, and one level of monorepo
// nesting: */app, apps/*/app and */src/app. Each one found is a candidate, and
// it is scanned only when it belongs to a Next project (see isNextProject).
// Inside it, a page.* file is a page and a route.* file is an API handler with
// one route per exported HTTP method.
//
// Path rules follow the App Router. A route group, written (name), is removed
// from the URL. A parallel slot, written @name, is not a URL and its whole
// subtree is skipped with a note. An intercepting segment, written (.), (..),
// (..)(..) or (...), shows another route inside the current one, and its
// target is the real route, so that subtree is skipped with a note. A private
// folder beginning with an underscore is ignored, as are dot directories and
// node_modules. Dynamic segments such as [id], [...slug] and [[...slug]] are
// kept as written.
type NextApp struct{}

// Name is the detector's name in inventories and notes.
func (NextApp) Name() string { return "next-app" }

// appPageExts are the extensions a page file may have.
var appPageExts = map[string]bool{".tsx": true, ".ts": true, ".jsx": true, ".js": true, ".mdx": true}

// appRouteExts are the extensions a route handler file may have.
var appRouteExts = map[string]bool{".ts": true, ".js": true, ".tsx": true, ".jsx": true}

// httpMethodNames are the verbs an App Router route file may export.
var httpMethodNames = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}

var (
	reExportFunc   = regexp.MustCompile(`\bexport\s+(?:async\s+)?function\s+(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\b`)
	reExportVar    = regexp.MustCompile(`\bexport\s+(?:const|let|var)\s+(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\b`)
	reExportList   = regexp.MustCompile(`\bexport\s*\{([^}]*)\}`)
	reBlockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	reLineComment  = regexp.MustCompile(`//[^\n]*`)
)

// Detect scans every app directory the project has. A candidate that is not
// part of a Next project is skipped with a note, so an unrelated app/ folder
// is reported as skipped rather than silently counted.
func (NextApp) Detect(root string) ([]Route, []string, bool, error) {
	dirs, err := appDirCandidates(root)
	if err != nil {
		return nil, nil, false, err
	}
	var routes []Route
	var notes []string
	found := false
	for _, dir := range dirs {
		ok, gateNotes := isNextProject(root, dir)
		notes = append(notes, gateNotes...)
		if !ok {
			notes = append(notes, fmt.Sprintf("skipped %s: it is not part of a Next project (no next dependency in the nearest package.json and no next.config beside it)", relSlash(root, dir)))
			continue
		}
		found = true
		scan := &appScan{root: root}
		if err := scan.visit(dir, nil); err != nil {
			notes = append(notes, fmt.Sprintf("could not read %s: %v; its routes are not in the inventory", relSlash(root, dir), err))
		}
		routes = append(routes, scan.routes...)
		notes = append(notes, scan.notes...)
	}
	return routes, notes, found, nil
}

// appDirCandidates lists the app directories under root, in a stable order and
// without duplicates. root/src/app matches both the fixed path and the */app
// glob, so the set is what keeps it from being scanned twice.
func appDirCandidates(root string) ([]string, error) {
	fixed := []string{filepath.Join(root, "app"), filepath.Join(root, "src", "app")}
	esc := globEscape(root)
	globs := []string{
		filepath.Join(esc, "*", "app"),
		filepath.Join(esc, "apps", "*", "app"),
		filepath.Join(esc, "*", "src", "app"),
	}
	var dirs []string
	seen := map[string]bool{}
	add := func(p string) {
		p = filepath.Clean(p)
		if seen[p] || !isDir(p) {
			return
		}
		for _, part := range strings.Split(relSlash(root, p), "/") {
			if skippedDir(part) {
				return
			}
		}
		seen[p] = true
		dirs = append(dirs, p)
	}
	for _, p := range fixed {
		add(p)
	}
	for _, g := range globs {
		matches, err := filepath.Glob(g)
		if err != nil {
			return nil, fmt.Errorf("list app directories: %w", err)
		}
		for _, m := range matches {
			add(m)
		}
	}
	return dirs, nil
}

// appScan walks one app directory and accumulates what it finds.
type appScan struct {
	root   string
	routes []Route
	notes  []string
}

// visit reads dir, whose URL so far is urlSegs. Files in dir are considered
// before its subdirectories, so the notes come out in a predictable order.
func (s *appScan) visit(dir string, urlSegs []string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		ext := filepath.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		switch {
		case stem == "page" && appPageExts[ext]:
			s.routes = append(s.routes, Route{
				Kind:      KindPage,
				Method:    "GET",
				Pattern:   urlPattern(urlSegs),
				Source:    relSlash(s.root, filepath.Join(dir, name)),
				Framework: NextApp{}.Name(),
			})
		case stem == "route" && appRouteExts[ext]:
			s.addRouteFile(filepath.Join(dir, name), urlSegs)
		}
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		child := filepath.Join(dir, name)
		switch {
		case skippedDir(name), strings.HasPrefix(name, "_"):
			continue
		case strings.HasPrefix(name, "@"):
			s.notes = append(s.notes, fmt.Sprintf("skipped parallel route slot %s: a slot is not a URL of its own", relSlash(s.root, child)))
		case strings.HasPrefix(name, "(."):
			s.notes = append(s.notes, fmt.Sprintf("skipped intercepting route %s: it shows the route it intercepts, and that route is inventoried at its own path", relSlash(s.root, child)))
		case len(name) > 2 && strings.HasPrefix(name, "(") && strings.HasSuffix(name, ")"):
			s.descend(child, urlSegs)
		default:
			s.descend(child, append(append([]string{}, urlSegs...), name))
		}
	}
	return nil
}

// descend visits a subdirectory. A failure to read one directory is a note and
// the rest of the app is still scanned, so one unreadable folder does not empty
// the inventory.
func (s *appScan) descend(dir string, urlSegs []string) {
	if err := s.visit(dir, urlSegs); err != nil {
		s.notes = append(s.notes, fmt.Sprintf("could not read %s: %v; its routes are not in the inventory", relSlash(s.root, dir), err))
	}
}

// addRouteFile records the HTTP methods a route handler file exports. A file
// that exports none is kept as one route answering every method, with a note,
// because the framework still routes to it.
func (s *appScan) addRouteFile(path string, urlSegs []string) {
	src := relSlash(s.root, path)
	data, err := os.ReadFile(path)
	if err != nil {
		s.notes = append(s.notes, fmt.Sprintf("could not read %s: %v; its route is not in the inventory", src, err))
		return
	}
	methods := routeExportMethods(string(data))
	if len(methods) == 0 {
		s.notes = append(s.notes, fmt.Sprintf("%s exports no HTTP method, so it is inventoried as answering every method (ANY)", src))
		methods = []string{MethodANY}
	}
	for _, m := range methods {
		s.routes = append(s.routes, Route{
			Kind:      KindAPI,
			Method:    m,
			Pattern:   urlPattern(urlSegs),
			Source:    src,
			Framework: NextApp{}.Name(),
		})
	}
}

// routeExportMethods returns the HTTP methods a route file exports, in the
// canonical order, with duplicates removed. It reads the text rather than
// parsing it, which is enough for the three shapes Next accepts: an exported
// function, an exported variable, and an export list such as
// export { handler as GET }. Comments are removed first, so a commented-out
// handler is not counted. A "//" inside a string literal on the same line as an
// export would hide that export; route files do not put one there in practice.
func routeExportMethods(src string) []string {
	src = reBlockComment.ReplaceAllString(src, " ")
	src = reLineComment.ReplaceAllString(src, "")
	found := map[string]bool{}
	for _, re := range []*regexp.Regexp{reExportFunc, reExportVar} {
		for _, m := range re.FindAllStringSubmatch(src, -1) {
			found[m[1]] = true
		}
	}
	for _, m := range reExportList.FindAllStringSubmatch(src, -1) {
		for _, item := range strings.Split(m[1], ",") {
			fields := strings.Fields(item)
			if len(fields) == 0 {
				continue
			}
			// "handler as GET" exports GET; a bare "GET" exports GET.
			name := fields[len(fields)-1]
			if isHTTPMethod(name) {
				found[name] = true
			}
		}
	}
	var out []string
	for _, name := range httpMethodNames {
		if found[name] {
			out = append(out, name)
		}
	}
	return out
}

// isHTTPMethod reports whether name is one of the verbs an App Router route
// exports.
func isHTTPMethod(name string) bool {
	for _, m := range httpMethodNames {
		if name == m {
			return true
		}
	}
	return false
}
