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
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Kind is what a route serves.
type Kind string

const (
	// KindPage is a page a browser navigates to. Its method is always GET.
	KindPage Kind = "page"
	// KindAPI is an HTTP handler: a route handler, a Pages Router API file, or
	// an operation in an OpenAPI document.
	KindAPI Kind = "api"
	// KindCron is a scheduled invocation the manifest declares. An HTTP cron
	// is a route the platform calls, and a process cron is a command with no
	// route at all.
	KindCron Kind = "cron"
)

// MethodANY is the method of a route that does not restrict the HTTP method.
// It is the honest answer for a file that receives every method, such as a
// Pages Router API file or an App Router route file exporting no handler.
const MethodANY = "ANY"

// methodEXEC is the method of a process cron. It is not an HTTP method and no
// request can reach the route, which is why its pattern is not a path.
const methodEXEC = "EXEC"

// Route is one entry in the inventory.
type Route struct {
	// Kind is what the route serves.
	Kind Kind
	// Method is the exported HTTP verb for a handler, GET for a page, ANY for
	// a file that accepts every method, and EXEC for a process cron. It is
	// never empty.
	Method string
	// Pattern is the canonical path, beginning with a slash and carrying no
	// trailing slash. Dynamic segments are kept as the framework writes them,
	// such as /posts/[id], /docs/[...slug] and /shop/[[...slug]], so one
	// matcher serves every source. A process cron uses "cron:<name>" instead
	// because it has no path.
	Pattern string
	// Source is where the route was found: a file path relative to the
	// project root with forward slashes, the OpenAPI document's path, or
	// "manifest:<service name>" for a cron.
	Source string
	// Framework is the name of the detector that found the route, or
	// "manifest" for a cron.
	Framework string
}

// Inventory is the result of enumerating one project.
type Inventory struct {
	// Routes are sorted by kind, then pattern, then method, and carry no
	// duplicates of the same kind, method and pattern.
	Routes []Route
	// Detected names the detectors that found their framework under the
	// project root. A detector that found nothing is not listed.
	Detected []string
	// Notes are plain sentences about what was skipped, what could not be
	// read, and whether any framework was found at all.
	Notes []string
}

// Detector finds the routes one framework declares.
//
// Detect returns the routes it found, the notes it wants a reader to have, and
// whether its framework is present at all. A framework that is present but
// yields no routes still reports found, so the inventory can say the framework
// was seen and contributed nothing. An error means the scan could not run to
// completion; the caller records it as a note and keeps everything else.
type Detector interface {
	Name() string
	Detect(root string) (routes []Route, notes []string, found bool, err error)
}

// noFrameworkNote is the note written when no detector found its framework. It
// says the list is empty because nothing was recognised, not because the
// application has no routes.
const noFrameworkNote = "no supported framework was detected under %s (looked for: %s), so the route inventory is empty; this is not a claim that the application has no routes."

// DefaultDetectors are the detectors every project is scanned with.
func DefaultDetectors() []Detector {
	return []Detector{NextApp{}, NextPages{}, OpenAPI{}}
}

// Enumerate runs each detector under root, then reads the manifest's crons when
// m is not nil. A detector error becomes a note and never drops the rest of the
// inventory, and a project where nothing was detected gets the empty-inventory
// note.
//
// The manifest is optional on purpose. A project may be scanned before its
// manifest exists, and a manifest's crons are a second source of routes that
// no framework file declares.
func Enumerate(root string, m *schema.Manifest, detectors ...Detector) Inventory {
	root = filepath.Clean(root)
	var inv Inventory
	names := make([]string, 0, len(detectors))
	for _, d := range detectors {
		names = append(names, d.Name())
		routes, notes, found, err := d.Detect(root)
		inv.Routes = append(inv.Routes, routes...)
		inv.Notes = append(inv.Notes, notes...)
		if found {
			inv.Detected = append(inv.Detected, d.Name())
		}
		if err != nil {
			inv.Notes = append(inv.Notes, fmt.Sprintf("%s could not scan %s: %v; its routes are not in the inventory", d.Name(), root, err))
		}
	}
	if m != nil {
		routes, notes := manifestRoutes(m)
		inv.Routes = append(inv.Routes, routes...)
		inv.Notes = append(inv.Notes, notes...)
	}
	if len(inv.Detected) == 0 {
		looked := strings.Join(names, ", ")
		if looked == "" {
			looked = "no detectors"
		}
		inv.Notes = append(inv.Notes, fmt.Sprintf(noFrameworkNote, root, looked))
	}
	inv.Routes = dedupeRoutes(sortRoutes(inv.Routes))
	return inv
}

// sortRoutes orders routes by kind, pattern, method and source. The source is
// the last key so that, after deduplication, the route kept for a duplicate is
// the same one on every run.
func sortRoutes(routes []Route) []Route {
	sort.SliceStable(routes, func(i, j int) bool {
		a, b := routes[i], routes[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Pattern != b.Pattern {
			return a.Pattern < b.Pattern
		}
		if a.Method != b.Method {
			return a.Method < b.Method
		}
		return a.Source < b.Source
	})
	return routes
}

// dedupeRoutes keeps the first of each route that shares a kind, method and
// pattern. Two detectors that both find GET /about in the same app, one from
// the file tree and one from an OpenAPI document, are one route to a test run.
func dedupeRoutes(sorted []Route) []Route {
	var out []Route
	for i, r := range sorted {
		if i > 0 {
			p := out[len(out)-1]
			if p.Kind == r.Kind && p.Method == r.Method && p.Pattern == r.Pattern {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

// canonicalPath makes a path the form every Pattern uses: a leading slash and
// no trailing slash, with the root kept as "/".
func canonicalPath(p string) string {
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for len(p) > 1 && strings.HasSuffix(p, "/") {
		p = strings.TrimSuffix(p, "/")
	}
	return p
}

// urlPattern joins the URL segments a file tree has accumulated into a Pattern.
func urlPattern(segs []string) string {
	if len(segs) == 0 {
		return "/"
	}
	return "/" + strings.Join(segs, "/")
}
