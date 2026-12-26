package coverage

import (
	"encoding/json"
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
	// theirs are the contents of others, in the same order.
	theirs []imageContents
}

// SourcesOf reads it. With one web service there is nothing to tell apart, and its
// Dockerfile is not read.
func SourcesOf(root string, m *schema.Manifest) Sources {
	var b Sources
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
		for _, svc := range b.others {
			b.theirs = append(b.theirs, contentsOf(root, svc))
		}
	}
	return b
}

// ReadInFull reports a service whose Dockerfile says all that its image holds.
func (b Sources) ReadInFull(service string) bool {
	for i, svc := range b.services {
		if svc.Name == service {
			return b.contents[i].read
		}
	}
	return false
}

// Built reports whether a file is part of a service. sure is false when neither its
// folder nor its Dockerfile can say so, and for a service that is not known.
func (b Sources) Built(service, file string) (in, sure bool) {
	ask := func(svc schema.Service, c imageContents) (bool, bool) {
		if inFolder(svc, file) {
			return true, true
		}
		got := c.has(file)
		return got == yes, got != maybe
	}
	for i, svc := range b.services {
		if svc.Name == service {
			return ask(svc, b.contents[i])
		}
	}
	for i, svc := range b.others {
		if svc.Name == service && i < len(b.theirs) {
			return ask(svc, b.theirs[i])
		}
	}
	return false, false
}

// inFolder reports a file in the folder of a service, or a submodule with that folder in
// it. A service at the top has no folder of its own.
func inFolder(svc schema.Service, file string) bool {
	dir := cleanDir(svc.Path)
	return dir != "." && (holds(dir, file) || holds(file, dir))
}

// InNoImage reports a file that no service of the project is built from. It is known
// only when each of them has a Dockerfile that was read in full. A ready image cannot
// be looked into, and without a Dockerfile a build can take in the whole repository.
func (b Sources) InNoImage(file string) bool {
	check := func(svc schema.Service, c imageContents) bool {
		if inFolder(svc, file) {
			return false
		}
		return c.read && c.has(file) == no
	}
	for i, svc := range b.services {
		if !check(svc, b.contents[i]) {
			return false
		}
	}
	for i, svc := range b.others {
		if !check(svc, b.theirs[i]) {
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
	root    string
	context string
	copied  []string
	ignore  *build.Ignore
}

func (c imageContents) has(source string) answer {
	if c.unknown {
		return maybe
	}
	// git names a submodule by its folder alone, so what is built can lie below it.
	if c.read && holds(source, c.context) {
		return yes
	}
	if !holds(c.context, source) {
		return no
	}
	rel := c.inContext(source)
	if c.leavesOut(source) && (c.isFile(source) || !c.ignore.MayHoldAnException(rel)) {
		return no
	}
	for _, p := range c.copied {
		if meets(p, rel) {
			return yes
		}
	}
	return no
}

// meets reports whether a path that is copied, which can be a pattern, is the file, a
// folder above it, or something below it. A pattern that cannot be read may be any of them.
func meets(copied, file string) bool {
	if copied == "." {
		return true
	}
	of, at := strings.Split(copied, "/"), strings.Split(file, "/")
	for i := range min(len(of), len(at)) {
		if ok, err := path.Match(of[i], at[i]); err == nil && !ok && of[i] != at[i] {
			return false
		}
	}
	return true
}

// isFile reports a file that is there. Anything else can be a submodule.
func (c imageContents) isFile(source string) bool {
	info, err := os.Lstat(filepath.Join(c.root, filepath.FromSlash(source)))
	return err == nil && !info.IsDir()
}

func (c imageContents) inContext(file string) string {
	if c.context == "." {
		return file
	}
	return strings.TrimPrefix(file, c.context+"/")
}

// leavesOut reports a file that .dockerignore keeps from the build.
func (c imageContents) leavesOut(file string) bool {
	out, _ := c.ignore.Excluded(c.inContext(file), false)
	return out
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
		if b.Strategy == schema.BuildImage || b.Strategy == schema.BuildBuildpack {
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
	// What lies behind a link has another name in the change.
	if linked(root, cleanDir(svc.Path)) {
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
		for _, at := range found {
			rel, err := filepath.Rel(root, at)
			if err != nil || linked(root, filepath.ToSlash(rel)) {
				return unknown
			}
		}
	}
	// The build of every service goes by the .dockerignore at the top (readIgnore in
	// env/env.go), whatever its context is. The context is sent as an archive, and of one
	// of those BuildKit reads no .dockerignore. So one further down leaves nothing out.
	ignored, err := ReadInside(root, ".dockerignore")
	if err != nil && !os.IsNotExist(err) {
		return unknown
	}
	ig, err := build.ParseIgnore(strings.NewReader(string(ignored)))
	if err != nil {
		return unknown
	}
	c := imageContents{read: true, root: root, context: context, copied: copied, ignore: ig}
	// A Dockerfile that the context does not hold is not the one that is built. The
	// builder writes one of its own, and that can take in the whole repository.
	if !holds(context, file) || c.leavesOut(file) {
		return unknown
	}
	return c
}

// linked reports whether a path of the project goes through a symbolic link, leaves
// the project, or cannot be followed. A path that is not there goes through none, as
// long as the folders above it do not.
func linked(root, rel string) bool {
	if !fs.ValidPath(rel) {
		return true
	}
	at := root
	for _, part := range strings.Split(rel, "/") {
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		if os.IsNotExist(err) {
			return false
		}
		if err != nil || info.Mode()&fs.ModeSymlink != 0 {
			return true
		}
	}
	return false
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
	continued  = regexp.MustCompile(`\\[ \t]*\r?\n`)
	directive  = regexp.MustCompile(`(?i)^#\s*(syntax|escape)\s*=\s*(\S+)`)
	dockersOwn = regexp.MustCompile(`^(?:docker\.io/)?docker/dockerfile(?:-upstream)?(?:[:@]|$)`)
	mountFlag  = regexp.MustCompile(`(?i)--mount=(\S+)`)
	archive    = regexp.MustCompile(`(?i)\.(?:tar|tgz|tbz2?|txz|tzst|zip|7z)(?:\.\w+)?$`)
)

// copiedPaths is every path that a Dockerfile copies from its context. ok is false
// when what it copies cannot be told from its paths: a variable, a here document, an
// address, an archive, a pattern over several folders, a mount of the context, or a
// syntax that is not Docker's own. What it cannot read must never come out as a file
// that is not copied.
func copiedPaths(dockerfile string) (paths []string, ok bool) {
	var kept []string
	for _, line := range strings.Split(strings.TrimPrefix(dockerfile, "\ufeff"), "\n") {
		if d := directive.FindStringSubmatch(line); d != nil {
			// Another escape character continues lines in another way.
			if strings.EqualFold(d[1], "escape") && d[2] != `\` || strings.EqualFold(d[1], "syntax") && !dockersOwn.MatchString(d[2]) {
				return nil, false
			}
		}
		// Docker takes comments and empty lines out before it joins lines, so one in
		// the middle of an instruction does not end it, and a backslash that ends a
		// comment joins nothing.
		if text := strings.TrimSpace(line); text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		kept = append(kept, line)
	}
	for _, line := range strings.Split(continued.ReplaceAllString(strings.Join(kept, "\n"), " "), "\n") {
		words := strings.Fields(line)
		if len(words) > 0 && strings.EqualFold(words[0], "ONBUILD") {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		word := strings.ToUpper(words[0])
		if word == "FROM" && strings.Contains(strings.ToLower(line), "onbuild") {
			// Such an image copies the context by itself.
			return nil, false
		}
		for _, m := range mountFlag.FindAllStringSubmatch(line, -1) {
			if !mountsNoContext(m[1]) {
				return nil, false
			}
		}
		if word != "COPY" && word != "ADD" {
			continue
		}
		words = words[1:]
		stage := false
		for len(words) > 0 && strings.HasPrefix(words[0], "--") {
			flag := strings.ToLower(words[0])
			stage = stage || strings.HasPrefix(flag, "--from=")
			if strings.HasPrefix(flag, "--exclude") {
				return nil, false
			}
			words = words[1:]
		}
		if stage {
			continue
		}
		if len(words) > 0 && strings.HasPrefix(words[0], "[") {
			if json.Unmarshal([]byte(line[strings.Index(line, "["):]), &words) != nil {
				return nil, false
			}
		}
		if len(words) < 2 {
			return nil, false
		}
		for _, p := range words[:len(words)-1] {
			if strings.ContainsAny(p, "$\\\"'") || strings.Contains(p, "<<") || strings.Contains(p, "://") || strings.Contains(p, "**") || archive.MatchString(p) {
				return nil, false
			}
			p = path.Clean(strings.TrimPrefix(p, "/"))
			if p == ".." || strings.HasPrefix(p, "../") {
				return nil, false
			}
			paths = append(paths, p)
		}
	}
	return paths, true
}

// mountsNoContext reads one --mount flag by itself. A mount with no type is a bind
// mount, and a bind mount with no from= of its own is of the build context.
func mountsNoContext(flag string) bool {
	kind, from := "bind", ""
	for _, part := range strings.Split(strings.Trim(flag, `"'`), ",") {
		key, value, _ := strings.Cut(part, "=")
		switch strings.ToLower(key) {
		case "type":
			kind = strings.ToLower(value)
		case "from":
			from = value
		}
	}
	switch kind {
	case "cache", "secret", "ssh", "tmpfs":
		return true
	case "bind":
		return from != ""
	}
	return false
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
