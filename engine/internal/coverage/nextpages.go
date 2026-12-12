package coverage

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// NextPages finds the routes of a Next.js Pages Router project.
//
// The pages directory is looked for at pages/ and src/pages/, and it is scanned
// only when it belongs to a Next project (see isNextProject). Every file with a
// page extension is a route, named by its path: pages/posts/[id].tsx is
// /posts/[id], and an index file is its directory's path, so pages/index.tsx
// is / and pages/posts/index.tsx is /posts.
//
// Files under pages/api are API routes that receive every method, so they are
// inventoried as ANY. A few top-level files are part of the framework rather
// than URLs of the application: _app, _document, _error, 404 and 500. Each is
// reported in a note and left out of the routes. Test and spec files and
// declaration files are not pages and are skipped without a note.
type NextPages struct{}

// Name is the detector's name in inventories and notes.
func (NextPages) Name() string { return "next-pages" }

// pagesExts are the extensions a Pages Router page may have.
var pagesExts = map[string]bool{".tsx": true, ".ts": true, ".jsx": true, ".js": true, ".mdx": true}

// pagesSpecial are the top-level files Next uses for the application shell and
// its error pages. They are present and they are not inventoried as routes.
var pagesSpecial = map[string]bool{"_app": true, "_document": true, "_error": true, "404": true, "500": true}

// Detect scans pages/ and src/pages/ for every project that uses Next. Symlinks
// that resolve outside the project are not followed and are counted in one note.
func (NextPages) Detect(root string) ([]Route, []string, bool, error) {
	var routes []Route
	var notes []string
	found := false
	outside := 0
	firstOutside := ""
	for _, dir := range []string{filepath.Join(root, "pages"), filepath.Join(root, "src", "pages")} {
		if !isDir(dir) {
			continue
		}
		if !insideRoot(root, dir) {
			notes = append(notes, fmt.Sprintf("skipped %s: it resolves outside the project", relSlash(root, dir)))
			continue
		}
		ok, gateNotes := isNextProject(root, dir)
		notes = append(notes, gateNotes...)
		if !ok {
			notes = append(notes, fmt.Sprintf("skipped %s: it is not part of a Next project (no next dependency in the nearest package.json and no next.config beside it)", relSlash(root, dir)))
			continue
		}
		found = true
		scan := &pagesScan{root: root, base: dir}
		if err := scan.walk(); err != nil {
			notes = append(notes, fmt.Sprintf("%s could not be read; its routes are not in the inventory", relSlash(root, dir)))
		}
		routes = append(routes, scan.routes...)
		notes = append(notes, scan.notes...)
		outside += scan.outside
		if firstOutside == "" {
			firstOutside = scan.firstOutside
		}
	}
	if outside > 0 {
		notes = append(notes, fmt.Sprintf("skipped %d symlink(s) under the pages directories that resolve outside the project (for example %s); their routes are not in the inventory", outside, firstOutside))
	}
	return routes, notes, found, nil
}

// pagesScan walks one pages directory.
type pagesScan struct {
	root         string
	base         string
	routes       []Route
	notes        []string
	outside      int
	firstOutside string
}

// walk records each page file under the pages directory as a route, named by its
// path. It uses filepath.WalkDir, which does not follow symlinks, and a link is
// resolved before it is counted. A subdirectory that cannot be read is a note,
// and the rest of the tree is still scanned.
func (s *pagesScan) walk() error {
	return filepath.WalkDir(s.base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == s.base {
				return err
			}
			s.notes = append(s.notes, fmt.Sprintf("%s could not be read; its routes are not in the inventory", relSlash(s.root, p)))
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if p == s.base {
			return nil
		}
		name := d.Name()
		if isSymlink(d) && !insideRoot(s.root, p) {
			if s.outside == 0 {
				s.firstOutside = relSlash(s.root, p)
			}
			s.outside++
			return nil
		}
		if d.IsDir() {
			if skippedDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		if !pagesExts[ext] || isTestOrDeclaration(stem) {
			return nil
		}
		src := relSlash(s.root, p)
		dir := filepath.Dir(p)
		if dir == s.base && pagesSpecial[stem] {
			s.notes = append(s.notes, fmt.Sprintf("%s is present but is not a route: Next uses it for the application shell or an error page", src))
			return nil
		}
		segs := s.urlSegs(dir)
		if stem != "index" {
			segs = append(segs, stem)
		}
		route := Route{Kind: KindPage, Method: "GET", Pattern: urlPattern(segs), Source: src, Framework: NextPages{}.Name()}
		if len(segs) > 0 && segs[0] == "api" {
			route.Kind = KindAPI
			route.Method = MethodANY
		}
		s.routes = append(s.routes, route)
		return nil
	})
}

// urlSegs is the URL segments of the directory dir, below the pages directory.
func (s *pagesScan) urlSegs(dir string) []string {
	rel, err := filepath.Rel(s.base, dir)
	if err != nil || rel == "." {
		return nil
	}
	return strings.Split(filepath.ToSlash(rel), "/")
}

// isTestOrDeclaration reports whether a file's stem marks it as something other
// than a page: a test, a spec, or a TypeScript declaration file.
func isTestOrDeclaration(stem string) bool {
	return strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") || strings.HasSuffix(stem, ".d")
}
