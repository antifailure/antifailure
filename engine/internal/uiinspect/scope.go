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
	files := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !hasSourceExt(p) || !d.Type().IsRegular() {
			return nil
		}
		if len(files) >= maxScopeFiles {
			truncated = true
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxScopeBytes {
			return nil
		}
		body, err := os.ReadFile(p) //nolint:gosec // The path came from walking the project's own tree.
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		files[filepath.ToSlash(rel)] = string(body)
		return nil
	})
	importers = map[string][]string{}
	for file, body := range files {
		for _, m := range importOf.FindAllStringSubmatch(body, -1) {
			if to := resolve(files, file, m[1]); to != "" {
				importers[to] = append(importers[to], file)
			}
		}
	}
	for k := range importers {
		sort.Strings(importers[k])
	}
	return importers, truncated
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
	var bases []string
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
	default:
		return ""
	}
	for _, b := range bases {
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
