package uiinspect

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
)

// Reach is where a change can be felt, which is where the inspection decides.
type Reach struct {
	// Pages are the pages the change is tied to by following imports.
	Pages []string
	// Everywhere is true when a file that reaches the application is tied to no
	// page. An endpoint or a migration names no page and can break any of them,
	// so then every place the inspection can stand in decides.
	Everywhere bool
	Note       string
}

// ReachOf ties the changed files to pages. files are the ones that can reach the
// changed, and aside is whether one is a document, a test or part of the pipeline.
// Those are left out when the application neither serves nor imports them. read is
// false when nobody could say what changed, which is a doubt, and a doubt is
// settled by looking everywhere.
func ReachOf(root string, files []string, aside func(string) bool, read bool, routes []coverage.Route) Reach {
	if !read {
		return Reach{Everywhere: true, Note: "Nothing says what changed, so every page that could be reached was checked."}
	}
	importers, truncated := importGraph(root)
	if truncated {
		// Before anything is left out by it: a file whose importer was never read
		// looks like one that nobody imports.
		pages, _ := ChangedRoutes(root, files, routes)
		return Reach{Pages: pages, Everywhere: true, Note: "Every page that could be reached was checked, because the repository has more source files than are read."}
	}
	files = slices.DeleteFunc(slices.Clone(files), func(f string) bool {
		return aside(f) && !served(f, routes) && !imported(importers, f, aside)
	})
	if len(files) == 0 {
		return Reach{Note: "The change cannot reach the application, so only the start page was checked in full."}
	}
	var r Reach
	r.Pages, r.Note = ChangedRoutes(root, files, routes)
	var untied []string
	for _, f := range files {
		if len(pagesFrom(importers, []string{f}, routes)) == 0 {
			untied = append(untied, f)
		}
	}
	if len(untied) > 0 {
		r.Everywhere = true
		r.Note = "Every page that could be reached was checked, because these changed and name no page: " +
			strings.Join(first(untied, 3), ", ") + "."
	}
	return r
}

// pagesFrom follows the imports backwards from files until they arrive at pages.
func pagesFrom(importers map[string][]string, files []string, routes []coverage.Route) map[string]bool {
	reached := map[string]bool{}
	queue := make([]string, 0, len(files))
	for _, c := range files {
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
	return found
}

// served reports a document that the application may show as a page: one the code
// declares as a route, or one kept where such pages are written. No import leads
// to a page that is read from a folder, so the folder is what there is to go by.
func served(f string, routes []coverage.Route) bool {
	f = path.Clean(filepath.ToSlash(f))
	for _, r := range routes {
		if r.Source == f {
			return true
		}
	}
	if ext := strings.ToLower(path.Ext(f)); ext != ".md" && ext != ".mdx" && ext != ".markdown" {
		return false
	}
	for _, dir := range strings.Split(path.Dir(f), "/") {
		switch strings.ToLower(dir) {
		case "content", "contents", "_posts", "posts", "blog", "articles", "pages", "app", "src", "public":
			return true
		}
	}
	return false
}

// imported reports a file that something other than a document or a test leads to.
func imported(importers map[string][]string, f string, aside func(string) bool) bool {
	seen := map[string]bool{}
	queue := []string{path.Clean(filepath.ToSlash(f))}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		for _, by := range importers[at] {
			if !aside(by) {
				return true
			}
			if !seen[by] {
				seen[by] = true
				queue = append(queue, by)
			}
		}
	}
	return false
}
