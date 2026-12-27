package uiinspect

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
)

// maxScopeFiles and maxScopeBytes bound the reading, so a repository with a
// generated tree in it cannot hold a check up.
const (
	maxScopeFiles = 20000
	maxScopeBytes = 1 << 20
)

var (
	importOf   = regexp.MustCompile(`(?:\bfrom\s*|\bimport\s*\(?\s*|\brequire\s*\(\s*)["']([^"'\n]+)["']`)
	sourceExts = []string{".tsx", ".ts", ".jsx", ".js", ".mjs", ".vue", ".svelte", ".css", ".scss", ".module.css"}
	skipDirs   = map[string]bool{"node_modules": true, ".git": true, ".next": true, "dist": true, "build": true, "out": true, "coverage": true, ".antifailure": true, "vendor": true}
)

// ChangedRoutes is every page a change can reach through the code.
//
// A change to a button is a change to every page that shows it, and the page
// files themselves are untouched by it. So the imports are followed backwards
// from each changed file until they arrive at a page. A layout reaches every
// page under its directory, which is how the framework applies it.
//
// note says what could not be followed. A file this reads nothing from, such
// as a server written in another language, changes no page it can name, and the
// caller is told so rather than given an empty list that looks like an answer.
func ChangedRoutes(root string, changed []string, routes []coverage.Route) (hit []string, note string) {
	importers, truncated := importGraph(root)
	reached := map[string]bool{}
	queue := make([]string, 0, len(changed))
	for _, c := range changed {
		queue = append(queue, path.Clean(filepath.ToSlash(c)))
	}
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		if reached[f] {
			continue
		}
		reached[f] = true
		queue = append(queue, importers[f]...)
	}
	found := map[string]bool{}
	for _, r := range routes {
		if r.Kind != coverage.KindPage {
			continue
		}
		if reached[r.Source] {
			found[r.Pattern] = true
			continue
		}
		for f := range reached {
			base := strings.TrimSuffix(path.Base(f), path.Ext(f))
			if base != "layout" && base != "template" && base != "_app" && base != "_layout" {
				continue
			}
			dir := path.Dir(f)
			if dir == "." || strings.HasPrefix(r.Source, dir+"/") {
				found[r.Pattern] = true
				break
			}
		}
	}
	for p := range found {
		hit = append(hit, p)
	}
	sort.Strings(hit)
	switch {
	case len(changed) == 0:
		note = "Nothing says what changed, so the inspection begins at the start page."
	case len(hit) == 0:
		note = "No page could be tied to the changed files by following imports, so the inspection begins at the start page."
	}
	if truncated {
		note = strings.TrimSpace(note + " The repository has more source files than are read, so some pages the change reaches may be missing.")
	}
	return hit, note
}

// importGraph maps each source file to the files that import it.
func importGraph(root string) (importers map[string][]string, truncated bool) {
	g := graphOf(root, skipDirs)
	return g.importers, g.truncated
}

// graph is who imports what in a project, and what it does not know.
type graph struct {
	importers map[string][]string
	// unfound are the files that import a path which is no source file: a picture, a
	// file that is gone, or one that was left out.
	unfound map[string][]string
	// text is what was read of each source file.
	text map[string]string
	// others are the files that are not source files.
	others []string
	// links are the symbolic links, and whatever else is no file and no folder.
	links []string
	// left are the source files, and the folders, that were not read. Whatever they
	// import is missing here.
	left      []string
	truncated bool
}

func graphOf(root string, skip map[string]bool) graph {
	g := graph{importers: map[string][]string{}, unfound: map[string][]string{}, text: map[string]string{}}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		rel, rerr := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if err != nil || rerr != nil {
			g.left = append(g.left, rel)
			return nil
		}
		if d.IsDir() {
			if skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		source := hasSourceExt(p)
		if !d.Type().IsRegular() {
			g.links = append(g.links, rel)
			// A walk does not go through a link, so a folder behind one is not read.
			if info, serr := os.Stat(p); source || serr == nil && info.IsDir() {
				g.left = append(g.left, rel)
			}
			return nil
		}
		if !source {
			g.others = append(g.others, rel)
			return nil
		}
		if len(g.text) >= maxScopeFiles {
			g.truncated = true
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxScopeBytes {
			g.left = append(g.left, rel)
			return nil
		}
		body, err := os.ReadFile(p) //nolint:gosec // The path came from walking the project's own tree.
		if err != nil {
			g.left = append(g.left, rel)
			return nil
		}
		g.text[rel] = string(body)
		return nil
	})
	for file, body := range g.text {
		for _, m := range importOf.FindAllStringSubmatch(body, -1) {
			if to := resolve(g.text, file, m[1]); to != "" {
				g.importers[to] = append(g.importers[to], file)
				continue
			}
			for _, to := range candidates(file, m[1]) {
				g.unfound[to] = append(g.unfound[to], file)
			}
		}
	}
	for k := range g.importers {
		sort.Strings(g.importers[k])
	}
	return g
}

func hasSourceExt(p string) bool {
	for _, e := range sourceExts {
		if strings.HasSuffix(p, e) {
			return true
		}
	}
	return false
}

// resolve finds the file an import names: relative to the importer, or by the
// "@/" and "~/" shorthand, which is tried at every directory above it because
// a monorepo has one root per package.
func resolve(files map[string]string, from, spec string) string {
	for _, b := range candidates(from, spec) {
		if _, ok := files[b]; ok {
			return b
		}
		// TypeScript is imported under the name it compiles to.
		stem := strings.TrimSuffix(strings.TrimSuffix(b, ".js"), ".jsx")
		for _, e := range sourceExts {
			for _, c := range []string{b + e, stem + e, b + "/index" + e} {
				if _, ok := files[c]; ok {
					return c
				}
			}
		}
	}
	return ""
}

// candidates are the paths an import can mean, before anything is added to them.
func candidates(from, spec string) (bases []string) {
	switch {
	case strings.HasPrefix(spec, "."):
		bases = []string{path.Join(path.Dir(from), spec)}
	case strings.HasPrefix(spec, "@/"), strings.HasPrefix(spec, "~/"):
		for dir := path.Dir(from); ; dir = path.Dir(dir) {
			bases = append(bases, path.Join(dir, spec[2:]), path.Join(dir, "src", spec[2:]))
			if dir == "." || dir == "/" {
				break
			}
		}
	}
	return bases
}
