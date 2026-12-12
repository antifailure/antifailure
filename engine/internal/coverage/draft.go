// Package coverage builds a static inventory of the routes an application
// exposes: its pages, its API endpoints and its scheduled crons. A test run can
// then say how many of them it exercised, so "12 of 40 routes" is a statement
// about the application rather than about the requests that happened to be
// made.
//
// The inventory is read from the code and the manifest and never guessed. A
// framework this package does not recognise yields an empty inventory and a
// plain note saying so. A list of routes that might be wrong is worse than no
// list: it would let a run claim coverage of routes that do not exist, or hide
// routes that do.
package coverage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Draft is one workflow stub drafted for a group of untouched page routes. A
// stub is a starting point for a person, never a test: it has no expect list,
// it is tagged draft, and nothing runs it until a person has written one.
type Draft struct {
	Workflow schema.Workflow
	Group    string
	Routes   []string // patterns the stub covers
}

// DraftResult is the output of DraftWorkflows. Notes say what was not drafted
// and why, in words a person can act on. They are never a failure, and a
// project whose every page has been reached gets no drafts and no notes.
type DraftResult struct {
	Drafts  []Draft
	Notes   []string
	Skipped int // groups not drafted because of the limit
}

// middlewareLocations are the files ProtectedPrefixes reads, in order, relative
// to a directory. The same list is tried at the root and in each subdirectory
// of the root, which covers a monorepo's apps/web/middleware.ts. The first file
// that exists wins, so a project's own root file is always the one read.
var middlewareLocations = []string{
	"middleware.ts",
	"middleware.js",
	"middleware.mjs",
	filepath.Join("src", "middleware.ts"),
	filepath.Join("src", "middleware.js"),
	filepath.Join("src", "middleware.mjs"),
}

// catchAllNote is what ProtectedPrefixes says when a matcher covers nearly every
// path. A catch-all gives no static prefix, so the routes behind sign in cannot
// be told apart from the public ones by reading it, and the note says so rather
// than guessing a list.
const catchAllNote = "middleware matches almost every path, so which routes need sign in cannot be told from it"

var (
	matcherArrayRe  = regexp.MustCompile(`matcher\s*:\s*\[([^\]]+)\]`)
	matcherStringRe = regexp.MustCompile(`matcher\s*:\s*['"]([^'"]+)['"]`)
	quotedItemRe    = regexp.MustCompile(`['"]([^'"]+)['"]`)
	slugDashesRe    = regexp.MustCompile(`-+`)
)

// ProtectedPrefixes reads a Next.js middleware file (middleware.ts, .js, .mjs)
// from root, src/, or one level of monorepo nesting and extracts the static
// path prefixes from its matcher. "/dashboard/:path*", "/dashboard/(.*)" and
// "/dashboard" all become the prefix "/dashboard": the prefix stops at the
// first segment that starts with ':', '(' or '*'. A matcher with no static
// segment before its first dynamic one, and a negative lookahead catch-all
// ("/((...))"), name no prefix and set the catch-all note instead.
//
// Absence is not an error: with no middleware file, or one with no matcher,
// the prefixes are nil and the note is empty. Nothing is executed. The file is
// read as text and the matcher is found with regular expressions, so a file
// that builds its matcher in code yields no prefixes rather than a wrong one.
func ProtectedPrefixes(root string) (prefixes []string, note string) {
	content, found, unreadable := readMiddleware(root)
	if unreadable != "" {
		return nil, unreadable
	}
	if !found {
		return nil, ""
	}

	patterns := extractMatcherPatterns(content)
	if len(patterns) == 0 {
		return nil, ""
	}

	seen := make(map[string]bool)
	catchAll := false
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "/((") {
			catchAll = true
			continue
		}
		prefix := staticPrefixFromPattern(pattern)
		if prefix == "" {
			// A pattern that is dynamic from its first segment, such as
			// "/:path*", covers the whole site. A literal "/" covers only the
			// home page and is ignored.
			if strings.ContainsAny(pattern, ":(*") {
				catchAll = true
			}
			continue
		}
		if !seen[prefix] {
			seen[prefix] = true
			prefixes = append(prefixes, prefix)
		}
	}
	sort.Strings(prefixes)

	if catchAll {
		note = catchAllNote
	}
	return prefixes, note
}

// readMiddleware returns the contents of the first middleware file found. The
// directories searched are root itself, each of its subdirectories, and the
// subdirectories of root/apps and root/packages, which is where a monorepo keeps
// the app that serves a site (apps/web/middleware.ts). Hidden directories and
// node_modules are never searched. The second result is false when none exists.
// A file that exists but cannot be read, or is over the source cap, ends the
// search and is named by the third result, so a refused file is never skipped
// for a lower-priority one.
func readMiddleware(root string) (content string, found bool, unreadable string) {
	dirs := []string{root}
	for _, child := range subdirs(root) {
		dirs = append(dirs, child)
		if base := filepath.Base(child); base == "apps" || base == "packages" {
			dirs = append(dirs, subdirs(child)...)
		}
	}
	for _, dir := range dirs {
		for _, rel := range middlewareLocations {
			p := filepath.Join(dir, rel)
			data, err := readProjectFile(root, p, maxSourceBytes)
			if err == nil {
				return string(data), true, ""
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return "", true, readFailed(root, p)
			}
		}
	}
	return "", false, ""
}

// subdirs lists the visible subdirectories of dir, in the order ReadDir gives,
// without node_modules.
func subdirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		out = append(out, filepath.Join(dir, name))
	}
	return out
}

// extractMatcherPatterns returns the string literals of every matcher in the
// source. It handles the array form, matcher: ['/a', '/b'], and the single
// string form, matcher: '/a'. Both quote styles are accepted.
func extractMatcherPatterns(content string) []string {
	var patterns []string
	for _, match := range matcherArrayRe.FindAllStringSubmatch(content, -1) {
		for _, item := range quotedItemRe.FindAllStringSubmatch(match[1], -1) {
			patterns = append(patterns, item[1])
		}
	}
	for _, match := range matcherStringRe.FindAllStringSubmatch(content, -1) {
		patterns = append(patterns, match[1])
	}
	return patterns
}

// staticPrefixFromPattern converts a matcher pattern to its static path prefix,
// or "" when no static segment comes before the first dynamic one.
//
//	/dashboard/:path*  -> /dashboard
//	/dashboard/(.*)    -> /dashboard
//	/dashboard         -> /dashboard
//	/:path*            -> ""
func staticPrefixFromPattern(pattern string) string {
	pattern = strings.TrimSpace(pattern)
	if !strings.HasPrefix(pattern, "/") {
		return ""
	}
	var segs []string
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "" {
			continue
		}
		if strings.HasPrefix(seg, ":") || strings.HasPrefix(seg, "(") || strings.HasPrefix(seg, "*") {
			break
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return ""
	}
	return "/" + strings.Join(segs, "/")
}

// DraftWorkflows drafts one workflow stub for each group of page routes that no
// run has reached, and returns them with the notes a person needs.
//
// Only pages with StatusUntouched are considered. Routes are grouped by their
// first static path segment (routeGroup), and the groups are taken largest
// first, then by name, so a limit keeps the biggest gaps. A group is skipped,
// with a note, in these cases, and never produces a stub:
//   - it has only dynamic routes, such as /posts/[id], because a stub needs a
//     page it can open without an example id;
//   - an existing workflow has the stub's name, which is never overwritten;
//   - an existing workflow already starts at the group's start path, which is
//     reported as covered by that workflow.
//
// The start path of a stub is the shortest static route of its group. A stub
// is given the persona only when its start path is under a protected prefix
// (see ProtectedPrefixes) and personaName is not empty. A limit <= 0 means no
// limit; groups past the limit are counted in Skipped.
//
// The existing workflows are read and never changed. Output is deterministic:
// the same inputs give the same drafts, in the same order, every time.
func DraftWorkflows(routes []RouteStatus, existing []schema.Workflow, protectedPrefixes []string, personaName string, limit int) DraftResult {
	var untouchedPages []RouteStatus
	for _, rs := range routes {
		if rs.Kind == KindPage && rs.Status == StatusUntouched {
			untouchedPages = append(untouchedPages, rs)
		}
	}

	groups := make(map[string][]RouteStatus)
	for _, rs := range untouchedPages {
		name := routeGroup(rs.Pattern)
		groups[name] = append(groups[name], rs)
	}
	type groupInfo struct {
		name   string
		routes []RouteStatus
	}
	var groupList []groupInfo
	for name, rs := range groups {
		groupList = append(groupList, groupInfo{name: name, routes: rs})
	}
	sort.Slice(groupList, func(i, j int) bool {
		if len(groupList[i].routes) != len(groupList[j].routes) {
			return len(groupList[i].routes) > len(groupList[j].routes)
		}
		return groupList[i].name < groupList[j].name
	})

	existingNames := make(map[string]bool)
	draftedNames := make(map[string]bool)
	coveredPaths := make(map[string]string) // normalized start path -> workflow name
	for _, w := range existing {
		existingNames[w.Name] = true
		if sp := normalizeStartPath(w.StartPath); sp != "" {
			if _, ok := coveredPaths[sp]; !ok {
				coveredPaths[sp] = w.Name
			}
		}
	}

	var drafts []Draft
	var notes []string
	skipped := 0

	for _, g := range groupList {
		patterns := routePatterns(g.routes)

		startPath := shortestStaticRoute(g.routes)
		if startPath == "" {
			notes = append(notes, "page group "+g.name+" has only dynamic routes, which need an example id to open. Add a workflow for it by hand: "+strings.Join(patterns, ", "))
			continue
		}

		base := slugify("cover-" + g.name)
		if g.name == "dynamic" {
			base = "cover-dynamic-pages"
		}
		if existingNames[base] {
			// A person's workflow already has the name. It is never overwritten,
			// and the stub is not given a suffix to sit beside it.
			notes = append(notes, "page group "+g.name+" not drafted: a workflow named "+base+" already exists")
			continue
		}

		normStart := normalizeStartPath(startPath)
		if covering, ok := coveredPaths[normStart]; ok {
			notes = append(notes, "page group "+g.name+" already covered by workflow "+covering)
			continue
		}

		if limit > 0 && len(drafts) >= limit {
			skipped++
			continue
		}

		// Two groups can slug to the same name ("foo_bar" and "foo-bar"), so the
		// second one gets a numbered name. Names that exist are never reused.
		stubName := base
		for suffix := 2; existingNames[stubName] || draftedNames[stubName]; suffix++ {
			stubName = base + "-" + strconv.Itoa(suffix)
		}

		persona := ""
		if personaName != "" && isProtected(startPath, protectedPrefixes) {
			persona = personaName
		}

		wf := schema.Workflow{
			Name:        stubName,
			Description: stubDescription(startPath, staticOthers(patterns, startPath)),
			Persona:     persona,
			StartPath:   startPath,
			Tags:        []string{"draft", "coverage"},
			Expect:      nil, // left for the person who reviews the stub
		}
		drafts = append(drafts, Draft{Workflow: wf, Group: g.name, Routes: patterns})

		draftedNames[stubName] = true
		coveredPaths[normStart] = stubName
	}

	if skipped > 0 {
		notes = append(notes, strconv.Itoa(skipped)+" more page groups have no workflow yet and were not drafted because of the limit")
	}

	return DraftResult{Drafts: drafts, Notes: notes, Skipped: skipped}
}

// stubDescriptionPatterns is how many other pages a stub description names
// before it says how many more there are.
const stubDescriptionPatterns = 6

// stubDescription is the text a stub carries. It opens with the DRAFT marker so
// nobody can mistake the stub for a tested workflow, names the start path and
// the other static pages of its group, and leaves the rest to the person.
func stubDescription(startPath string, others []string) string {
	const marker = "DRAFT for review, not a tested workflow. "
	const tail = " Check that each loads without an error and shows what a visitor would expect. Edit this text to say what a person should be able to do here, and fill in expect before relying on it."
	if len(others) == 0 {
		return marker + "Open " + startPath + ". Check that it loads without an error and shows what a visitor would expect. Edit this text to say what a person should be able to do here, and fill in expect before relying on it."
	}
	listed := others
	if len(listed) > stubDescriptionPatterns {
		listed = append(append([]string{}, others[:stubDescriptionPatterns]...),
			"and "+strconv.Itoa(len(others)-stubDescriptionPatterns)+" more")
	}
	return marker + "Open " + startPath + ", then visit the other pages in this group (" + strings.Join(listed, ", ") + ")." + tail
}

// staticOthers returns the static patterns other than startPath, in order. The
// dynamic ones are left out of the list a person is asked to visit, because
// they cannot be opened without an example id.
func staticOthers(patterns []string, startPath string) []string {
	var out []string
	for _, p := range patterns {
		if p != startPath && !hasDynamicSegment(p) {
			out = append(out, p)
		}
	}
	return out
}

// routeGroup returns the group name for a route pattern: its first static path
// segment, "home" for "/", and "dynamic" when the first segment is dynamic.
func routeGroup(pattern string) string {
	pattern = strings.TrimSpace(pattern)
	if pattern == "/" || pattern == "" {
		return "home"
	}
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "" {
			continue
		}
		if isDynamicSegment(seg) {
			return "dynamic"
		}
		return seg
	}
	return "home"
}

// isDynamicSegment reports whether one path segment is a parameter or a
// catch-all: [id], :id, (group) or *.
func isDynamicSegment(seg string) bool {
	return strings.HasPrefix(seg, "[") || strings.HasPrefix(seg, ":") ||
		strings.HasPrefix(seg, "(") || strings.HasPrefix(seg, "*")
}

// hasDynamicSegment reports whether a pattern has any dynamic segment.
func hasDynamicSegment(pattern string) bool {
	for _, seg := range strings.Split(pattern, "/") {
		if seg != "" && isDynamicSegment(seg) {
			return true
		}
	}
	return false
}

// shortestStaticRoute returns the shortest route with no dynamic segment, ties
// broken alphabetically, or "" when every route is dynamic.
func shortestStaticRoute(routes []RouteStatus) string {
	var static []string
	for _, rs := range routes {
		if !hasDynamicSegment(rs.Pattern) {
			static = append(static, rs.Pattern)
		}
	}
	if len(static) == 0 {
		return ""
	}
	sort.Slice(static, func(i, j int) bool {
		if len(static[i]) != len(static[j]) {
			return len(static[i]) < len(static[j])
		}
		return static[i] < static[j]
	})
	return static[0]
}

// routePatterns returns the patterns of the routes, sorted.
func routePatterns(routes []RouteStatus) []string {
	patterns := make([]string, 0, len(routes))
	for _, rs := range routes {
		patterns = append(patterns, rs.Pattern)
	}
	sort.Strings(patterns)
	return patterns
}

// normalizeStartPath is the form two start paths are compared in: no query
// string, and no trailing slash except on the root.
func normalizeStartPath(path string) string {
	path = strings.TrimSpace(path)
	if i := strings.Index(path, "?"); i >= 0 {
		path = path[:i]
	}
	for len(path) > 1 && strings.HasSuffix(path, "/") {
		path = strings.TrimSuffix(path, "/")
	}
	return path
}

// isProtected reports whether a path is a protected prefix or under one. The
// match is on whole segments, so the prefix /dashboard covers /dashboard/x and
// not /dashboards.
func isProtected(path string, prefixes []string) bool {
	path = normalizeStartPath(path)
	for _, prefix := range prefixes {
		prefix = normalizeStartPath(prefix)
		if prefix == "" || prefix == "/" {
			continue
		}
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// slugify turns a string into a workflow name: lowercase, with only a-z, 0-9 and
// single dashes. Spaces, underscores and slashes become dashes. An empty result
// is "cover".
func slugify(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-':
			b.WriteRune(r)
		case r == ' ' || r == '_' || r == '/':
			b.WriteRune('-')
		}
	}
	result := strings.Trim(slugDashesRe.ReplaceAllString(b.String(), "-"), "-")
	if result == "" {
		result = "cover"
	}
	return result
}
