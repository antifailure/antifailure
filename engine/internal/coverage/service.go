package coverage

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A repository can hold more than one web application, and each has its own
// /pricing. Routes were read from the whole repository and compared with the one
// address a run opens, so a change to one application's page sent the inspection
// to a page of the same name in the other, and its pages were counted as pages
// this run had missed.
//
// So each route gets the service that serves it. It is worked out from what the
// manifest already says: the service's folder, and otherwise what its Dockerfile
// copies into the image, less what .dockerignore keeps out. There is no setting
// for it.

// Sources is what each web service of a project is built from.
type Sources struct {
	services []schema.Service
	contents []imageContents
	// others are the services that serve no page, such as a worker.
	others []schema.Service
	root   string
}

// SourcesOf reads it. With one web service there is nothing to tell apart, and its
// Dockerfile is not read.
func SourcesOf(root string, m *schema.Manifest) Sources {
	b := Sources{root: root}
	for _, svc := range m.Services {
		if svc.Kind == schema.ServiceWeb {
			b.services = append(b.services, svc)
		} else if !svc.IsHTTPCron() {
			b.others = append(b.others, svc)
		}
	}
	b.contents = make([]imageContents, len(b.services))
	if len(b.services) > 1 {
		for i, svc := range b.services {
			b.contents[i] = contentsOf(root, svc)
		}
	}
	return b
}

// Built reports whether a file is part of a web service. sure is false when neither
// its folder nor its Dockerfile can say so.
func (b Sources) Built(service, file string) (in, sure bool) {
	for i, svc := range b.services {
		if svc.Name != service {
			continue
		}
		if dir := cleanDir(svc.Path); dir != "." && holds(dir, file) {
			return true, true
		}
		got := b.contents[i].has(file)
		return got == yes, got != maybe
	}
	return false, false
}

// InNoImage reports a file that no service of the project is built from. It is known
// only when each of them has a Dockerfile that was read in full. A ready image cannot
// be looked into, and without a Dockerfile a build can take in the whole repository.
func (b Sources) InNoImage(file string) bool {
	check := func(svc schema.Service, c imageContents) bool {
		if dir := cleanDir(svc.Path); dir != "." && holds(dir, file) {
			return false
		}
		return c.read && c.has(file) == no
	}
	for i, svc := range b.services {
		if !check(svc, b.contents[i]) {
			return false
		}
	}
	for _, svc := range b.others {
		if !check(svc, contentsOf(b.root, svc)) {
			return false
		}
	}
	return true
}

// assignServices names the web service of each route. With one web service there is
// nothing to tell apart, and every route is that one's, wherever its file lies. With
// more, a route that nothing ties to exactly one of them keeps no name and counts
// for all, and the note says which folders those are in. No route is ever left out.
func assignServices(root string, m *schema.Manifest, routes []Route) (assigned []Route, notes []string) {
	if m == nil {
		return routes, nil
	}
	built := SourcesOf(root, m)
	sites := built.services
	open := map[string]bool{}
	total := 0
	for _, r := range routes {
		name, fromManifest := strings.CutPrefix(r.Source, manifestSourcePrefix)
		switch {
		case fromManifest:
			r.Service = name
		case len(sites) == 1:
			r.Service = sites[0].Name
		case len(sites) > 1:
			r.Service = built.serviceOf(r.Source)
			if r.Service == "" {
				dir, _, _ := strings.Cut(r.Source, "/")
				open[dir+"/"] = true
				total++
			}
		}
		assigned = append(assigned, r)
	}
	if total > 0 {
		dirs := make([]string, 0, len(open))
		for d := range open {
			dirs = append(dirs, d)
		}
		sort.Strings(dirs)
		notes = append(notes, fmt.Sprintf(
			"Nothing in antifailure.yaml or a Dockerfile says which web service serves the %s in %s, so they count for every one",
			countOf(total, "route"), strings.Join(dirs, " and ")))
	}
	return assigned, notes
}

func countOf(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// manifestSourcePrefix opens the source of a route that the manifest itself
// declares, and the service's name follows it.
const manifestSourcePrefix = "manifest:"

// serviceOf names the web service that serves a source file, and nothing when it may
// be more than one of them, or none.
func (b Sources) serviceOf(source string) string {
	// The service's own folder says it most plainly, and the deepest one wins: an
	// application at the top of a repository does not own the one in apps/site.
	name, deepest := "", 0
	for _, svc := range b.services {
		if dir := cleanDir(svc.Path); dir != "." && holds(dir, source) && len(dir) > deepest {
			name, deepest = svc.Name, len(dir)
		}
	}
	if name != "" {
		return name
	}
	for i, svc := range b.services {
		switch b.contents[i].has(source) {
		case maybe:
			return ""
		case yes:
			if name != "" {
				return ""
			}
			name = svc.Name
		case no:
		}
	}
	return name
}

func cleanDir(p string) string { return path.Clean(strings.TrimPrefix(filepath.ToSlash(p), "./")) }

// holds reports whether file is dir or below it. Both are clean slash paths.
func holds(dir, file string) bool {
	return dir == "." || file == dir || strings.HasPrefix(file, dir+"/")
}

type answer int

const (
	no answer = iota
	yes
	maybe
)

// imageContents is what a service's image is built from.
type imageContents struct {
	// unknown means that this cannot be worked out, and every question is answered
	// with maybe.
	unknown bool
	// read means that a Dockerfile was read in full.
	read    bool
	context string
	copied  []string
	ignore  *build.Ignore
}

func (c imageContents) has(source string) answer {
	if c.unknown {
		return maybe
	}
	if !holds(c.context, source) {
		return no
	}
	rel := source
	if c.context != "." {
		rel = strings.TrimPrefix(source, c.context+"/")
	}
	if out, _ := c.ignore.Excluded(rel, false); out {
		return no
	}
	for _, p := range c.copied {
		if holds(p, rel) {
			return yes
		}
		if strings.ContainsAny(p, "*?[") {
			for at := rel; at != "."; at = path.Dir(at) {
				if ok, err := path.Match(p, at); err != nil || ok {
					return yes
				}
			}
		}
	}
	return no
}

// contentsOf reads what the service's Dockerfile copies. A ready image holds nothing
// of this repository, and a service with a folder and no Dockerfile is built from that
// folder. A service at the top of the repository has every folder for its own, so
// what its Dockerfile leaves out is not proof that a page is somebody else's.
func contentsOf(root string, svc schema.Service) imageContents {
	unknown := imageContents{unknown: true}
	file := path.Join(cleanDir(svc.Path), "Dockerfile")
	context := "."
	if b := svc.Build; b != nil {
		if b.Strategy == schema.BuildImage {
			return imageContents{}
		}
		if b.Dockerfile != "" {
			file = cleanDir(b.Dockerfile)
		}
		if b.Context != "" {
			context = cleanDir(b.Context)
		}
	}
	if cleanDir(svc.Path) == "." && svc.Path != "" {
		return unknown
	}
	body, err := ReadInside(root, file)
	if err != nil {
		if os.IsNotExist(err) && svc.Path != "" && (svc.Build == nil || svc.Build.Dockerfile == "") {
			return imageContents{}
		}
		return unknown
	}
	copied, ok := copiedPaths(string(body))
	if !ok {
		return unknown
	}
	for _, p := range copied {
		// A path that is not in the checkout is made by a build outside the image,
		// and what it was made from is not in the Dockerfile.
		found, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(context), filepath.FromSlash(p)))
		if err != nil || len(found) == 0 || isBuildOutput(p) {
			return unknown
		}
	}
	// The builder reads .dockerignore from the context, the same as Docker.
	ignored, err := ReadInside(root, path.Join(context, ".dockerignore"))
	if err != nil && !os.IsNotExist(err) {
		return unknown
	}
	ig, err := build.ParseIgnore(strings.NewReader(string(ignored)))
	if err != nil {
		return unknown
	}
	return imageContents{read: true, context: context, copied: copied, ignore: ig}
}

// ReadInside reads a file of the project. A name that leaves the project, a link that
// leads out of it and a file over the limit are refused. Whoever opens a pull request
// chooses all three. A link to nothing is refused too, because it is not the same as
// having no such file.
func ReadInside(root, rel string) ([]byte, error) {
	if !fs.ValidPath(rel) {
		return nil, errOutsideRoot
	}
	file := filepath.Join(root, filepath.FromSlash(rel))
	body, err := readProjectFile(root, file, maxSourceBytes)
	if os.IsNotExist(err) {
		if _, lerr := os.Lstat(file); lerr == nil {
			return nil, errNotRegular
		}
	}
	return body, err
}

// isBuildOutput reports a folder that a build writes. It can be in the checkout from
// an earlier build, and it still says nothing about the source it came from.
func isBuildOutput(p string) bool {
	for _, part := range strings.Split(p, "/") {
		switch part {
		case "dist", "build", "out", "target", "bin", ".next", ".output", "node_modules":
			return true
		}
	}
	return false
}

var (
	continued = regexp.MustCompile(`\\[ \t]*\r?\n(?:[ \t]*#[^\n]*\n)*`)
	copyLine  = regexp.MustCompile(`(?i)^\s*(?:ONBUILD\s+)?(COPY|ADD)\s+(.+?)\s*$`)
)

// copiedPaths is every path that a Dockerfile copies from its context. ok is false
// when what a line copies cannot be told from its paths. A variable, a here document
// or an address comes out as a path that is not in the checkout, and the caller
// refuses that.
func copiedPaths(dockerfile string) (paths []string, ok bool) {
	for _, line := range strings.Split(continued.ReplaceAllString(dockerfile, " "), "\n") {
		// A mount can bring the whole context into a step without a COPY.
		if strings.Contains(line, "--mount=") && strings.Contains(line, "type=bind") && !strings.Contains(line, "from=") {
			return nil, false
		}
		m := copyLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		args := strings.TrimSpace(m[2])
		stage := false
		for strings.HasPrefix(args, "--") {
			flag, rest, _ := strings.Cut(args, " ")
			stage = stage || strings.HasPrefix(strings.ToLower(flag), "--from=")
			if strings.HasPrefix(strings.ToLower(flag), "--exclude") {
				return nil, false
			}
			args = strings.TrimSpace(rest)
		}
		if stage {
			continue
		}
		fields := strings.Fields(args)
		if strings.HasPrefix(args, "[") {
			fields = strings.FieldsFunc(strings.Trim(args, "[]"), func(r rune) bool { return r == ',' || r == '"' || r == ' ' })
		}
		if len(fields) < 2 {
			return nil, false
		}
		for _, p := range fields[:len(fields)-1] {
			if strings.EqualFold(m[1], "ADD") && (strings.Contains(p, ".tar") || strings.HasSuffix(p, ".tgz")) {
				return nil, false
			}
			p = path.Clean(strings.TrimPrefix(p, "/"))
			if p == "" || p == ".." || strings.HasPrefix(p, "../") {
				return nil, false
			}
			paths = append(paths, p)
		}
	}
	return paths, true
}

// counted are the routes a run can reach, and a note for each web service it does not
// open. Those would lower the share however good the tests are, and a project would
// fail its minimum for pages that no run of it could open. A scheduled job counts
// wherever it lives, because it is started there.
func (inv Inventory) counted() (routes []Route, notes []string) {
	others := map[string]int{}
	for _, r := range inv.Routes {
		if r.Service == "" || r.Service == inv.Opened || r.Kind == KindCron {
			routes = append(routes, r)
		} else {
			others[r.Service]++
		}
	}
	names := make([]string, 0, len(others))
	for name := range others {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		verb := "are"
		if others[name] == 1 {
			verb = "is"
		}
		notes = append(notes, fmt.Sprintf("The %s of %s %s not counted, because the workflows open %s",
			countOf(others[name], "route"), name, verb, inv.Opened))
	}
	return routes, notes
}

// RoutesOf are the routes that can be at the address of a service: its own, and those
// whose service is not known.
func (inv Inventory) RoutesOf(service string) []Route {
	if service == "" {
		return inv.Routes
	}
	out := make([]Route, 0, len(inv.Routes))
	for _, r := range inv.Routes {
		if r.Service == "" || r.Service == service {
			out = append(out, r)
		}
	}
	return out
}
