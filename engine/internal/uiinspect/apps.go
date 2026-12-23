package uiinspect

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// App is a web service, and whether this inspection opens it.
type App struct {
	Service string
	Open    bool
	// Why is the reason, in words that can end a sentence about the service.
	Why string
}

// Why a web service is not opened. The report takes a run with one of these for a
// finished one, so a reason that is only a guess must not be added to them.
const (
	NotReached = "the change does not reach it"
	NoPage     = "no page of it was found in the code"
	// InNoImage is said when some of the changed files are in no image, and the rest
	// belong elsewhere.
	InNoImage = "every changed file belongs elsewhere or is in no image"
)

// Apps says which web services a change has to be looked at in. files are the paths
// of the whole change, and read is false when nobody could say what changed.
//
// One is left out only when every changed file is known to belong elsewhere and
// nothing in this one uses it. Any doubt opens it: an application opened for nothing
// costs minutes, and one left out by mistake is a broken page nobody saw. The first
// web service is opened when no other is, so an inspection always has a place to be.
//
// A web service with no page in the code is an API as far as anybody can tell. It is
// not opened, unless it is the first one, which always was.
func Apps(root string, m *schema.Manifest, inv coverage.Inventory, files []string, read bool) []App {
	opened := m.OpenedService()
	if opened == "" {
		return nil
	}
	paged := map[string]bool{}
	for _, r := range inv.Routes {
		if r.Kind == coverage.KindPage && r.Service != "" {
			paged[r.Service] = true
		}
	}
	var apps []App
	var pick []int
	for _, s := range m.Services {
		if s.Kind != schema.ServiceWeb {
			continue
		}
		if paged[s.Name] || s.Name == opened {
			pick = append(pick, len(apps))
			apps = append(apps, App{Service: s.Name})
		} else {
			apps = append(apps, App{Service: s.Name, Why: NoPage})
		}
	}
	if len(pick) == 1 {
		apps[pick[0]].Open = true
		return apps
	}
	c := changeIn{root: root, m: m, first: opened, built: coverage.SourcesOf(root, m), read: read && len(files) > 0}
	if c.read {
		c.importers, c.truncated = importGraph(root)
	}
	for name := range paged {
		c.shown = append(c.shown, name)
	}
	for _, i := range pick {
		apps[i].Why, apps[i].Open = c.reaches(apps[i].Service, files)
	}
	// One that calls another is reached by whatever reaches the other.
	for again := true; again; {
		again = false
		for _, i := range pick {
			for _, j := range pick {
				if !apps[i].Open && apps[j].Open && c.calls(apps[i].Service, apps[j].Service, nil) {
					apps[i].Open, apps[i].Why = true, "it uses "+apps[j].Service
					again = true
				}
			}
		}
	}
	any := false
	for _, i := range pick {
		any = any || apps[i].Open
	}
	for _, i := range pick {
		switch {
		case !any && apps[i].Service == opened:
			apps[i].Open, apps[i].Why = true, "the change reaches no application, and this is the first one"
		case !apps[i].Open:
			apps[i].Why = NotReached
			if c.outside {
				apps[i].Why = InNoImage
			}
		}
	}
	return apps
}

// changeIn is one change, and what is known about who uses a file.
type changeIn struct {
	root  string
	m     *schema.Manifest
	built coverage.Sources
	// shown are the services with pages of their own. A file of any other one is seen
	// on a page that nobody can name.
	shown           []string
	importers       map[string][]string
	read, truncated bool
	// first is the service that is opened for a file no image holds, as it always was.
	first string
	named []string
	// outside is set when there was such a file.
	outside bool
}

// reaches is the first reason a change could be seen in an application.
//
// Whoever opens a pull request chooses the names of its files, and a reason is printed
// and reported. So every name in one goes through Sanitize first.
func (c *changeIn) reaches(app string, files []string) (why string, yes bool) {
	if !c.read {
		return "nobody could say what changed", true
	}
	if c.truncated {
		return "the repository has more source files than are read", true
	}
	uses := c.references(app)
	for _, f := range files {
		f = path.Clean(filepath.ToSlash(f))
		name := coverage.Sanitize(f)
		if c.shapesAll(f) {
			return name + " says how the applications are built or run", true
		}
		in, sure := c.built.Built(app, f)
		if in {
			return name + " is part of it", true
		}
		if !sure {
			return "its Dockerfile does not say whether " + name + " is part of it", true
		}
		surface := change.SurfaceOf(f, c.m)
		if surface == change.SurfaceSchema {
			return name + " changes the database", true
		}
		for _, g := range c.usersOf(f) {
			if in, _ := c.built.Built(app, g); in {
				return coverage.Sanitize(g) + " uses " + name, true
			}
		}
		if by := uses(f); by != "" {
			return by, true
		}
		elsewhere := slices.ContainsFunc(c.shown, func(other string) bool {
			in, _ := c.built.Built(other, f)
			return in
		})
		aside := surface == change.SurfaceDocs || surface == change.SurfaceTest || surface == change.SurfacePipeline
		if elsewhere || aside {
			continue
		}
		if !c.built.InNoImage(f) {
			return "nothing says which application " + name + " belongs to", true
		}
		c.outside = true
		if app == c.first {
			return "no image holds " + name + ", and this is the first one", true
		}
	}
	return "", false
}

// shapesAll reports a file that decides how every application is built or run: the
// manifest, a file the manifest names, .dockerignore, or a Dockerfile, whoever it is
// for.
func (c *changeIn) shapesAll(f string) bool {
	base := strings.ToLower(path.Base(f))
	if base == ".dockerignore" || strings.Contains(base, "dockerfile") {
		return true
	}
	switch change.SurfaceOf(f, c.m) {
	case change.SurfaceManifest, change.SurfaceMasking:
		return true
	}
	for _, named := range c.namedByManifest() {
		if f == named || strings.HasPrefix(f, named+"/") {
			return true
		}
	}
	return false
}

// notPaths are the keys of the manifest whose value is a name, or a word from a fixed
// list. A service of kind web says nothing about a folder called web.
var notPaths = []string{"name", "kind", "surface", "provider", "strategy", "mode", "level", "persona", "role"}

// namedByManifest is every text in the manifest, taken as a path. A name that happens
// to be a folder counts too, which opens more than it has to and never less. The name
// and the folder of a service are left out, because they say whose a file is.
func (c *changeIn) namedByManifest() []string {
	if c.named != nil {
		return c.named
	}
	m := *c.m
	m.Services = slices.Clone(c.m.Services)
	for i := range m.Services {
		s := &m.Services[i]
		s.Name, s.DependsOn, s.Path, s.Build = "", nil, "", nil
	}
	c.named = []string{}
	raw, err := json.Marshal(m)
	var all any
	if err != nil || json.Unmarshal(raw, &all) != nil {
		return c.named
	}
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, in := range v {
				walk(k, in)
			}
		case []any:
			for _, in := range v {
				walk(key, in)
			}
		case string:
			if slices.Contains(notPaths, key) {
				return
			}
			if p := path.Clean(strings.TrimPrefix(v, "./")); p != "." && p != "/" && !strings.HasPrefix(p, "..") {
				c.named = append(c.named, p)
			}
		}
	}
	walk("", all)
	return c.named
}

// usersOf are the files that import f, directly or through others.
func (c *changeIn) usersOf(f string) []string {
	seen := map[string]bool{f: true}
	var out []string
	for queue := []string{f}; len(queue) > 0; queue = queue[1:] {
		for _, g := range c.importers[queue[0]] {
			if !seen[g] {
				seen[g] = true
				out, queue = append(out, g), append(queue, g)
			}
		}
	}
	return out
}

var upward = regexp.MustCompile(`(?:\.\./)+[\w@./-]*\*?`)

// locks are the lists of versions beside a package.json. They are long, and they name
// nothing that package.json does not.
var locks = []string{"package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb"}

// references answers with the reason when a file at the top of an application's folder
// names a changed file's folder or package. An import of another package is written by
// its name, which importGraph cannot follow, and the path to it stands in package.json,
// tsconfig.json or a file like them. One that cannot be read may name anything.
func (c *changeIn) references(app string) func(f string) string {
	none := func(string) string { return "" }
	dir := "."
	for _, s := range c.m.Services {
		if s.Name == app {
			dir = path.Clean(strings.TrimPrefix(filepath.ToSlash(s.Path), "./"))
		}
	}
	if dir == "." {
		// Its Dockerfile was read, or it was opened for a doubt before this.
		return none
	}
	entries, err := os.ReadDir(filepath.Join(c.root, filepath.FromSlash(dir)))
	if err != nil {
		return func(string) string { return "its folder could not be read" }
	}
	type top struct{ name, body string }
	var tops []top
	for _, e := range entries {
		if e.IsDir() || slices.Contains(locks, e.Name()) {
			continue
		}
		name := path.Join(dir, e.Name())
		body, err := coverage.ReadInside(c.root, name)
		if err != nil {
			if info, serr := os.Stat(filepath.Join(c.root, filepath.FromSlash(name))); serr == nil && info.IsDir() {
				continue
			}
			return func(string) string { return coverage.Sanitize(name) + " could not be read" }
		}
		tops = append(tops, top{name, string(body)})
	}
	return func(f string) string {
		pkg, ok := c.packageOf(f)
		if !ok {
			return "the package of " + coverage.Sanitize(f) + " could not be read"
		}
		for _, t := range tops {
			says := coverage.Sanitize(t.name) + " names the folder or the package of " + coverage.Sanitize(f)
			if pkg != "" && strings.Contains(t.body, `"`+pkg+`"`) {
				return says
			}
			for _, ref := range upward.FindAllString(t.body, -1) {
				to := path.Join(dir, strings.TrimSuffix(ref, "*"))
				// The folder above says where the repository is, and names nothing in
				// it unless it ends in a pattern.
				above := to == "." || strings.HasPrefix(dir+"/", to+"/")
				if above && !strings.HasSuffix(ref, "*") {
					continue
				}
				if to == "." || f == to || strings.HasPrefix(f, to+"/") {
					return says
				}
			}
		}
		return ""
	}
}

// packageOf is the name of the package a file is in, and empty for the one at the top
// of the repository, which everything is in. ok is false when a package.json on the way
// is there and could not be read.
func (c *changeIn) packageOf(f string) (name string, ok bool) {
	for dir := path.Dir(f); dir != "." && dir != "/" && !strings.HasPrefix(dir, ".."); dir = path.Dir(dir) {
		body, err := coverage.ReadInside(c.root, path.Join(dir, "package.json"))
		if os.IsNotExist(err) {
			continue
		}
		var pkg struct {
			Name string `json:"name"`
		}
		if err != nil || json.Unmarshal(body, &pkg) != nil {
			return "", false
		}
		return pkg.Name, true
	}
	return "", true
}

// calls reports whether one service uses another while it runs, by depends_on or by
// an address in its settings.
func (c *changeIn) calls(from, to string, seen []string) bool {
	if slices.Contains(seen, from) {
		return false
	}
	for _, s := range c.m.Services {
		if s.Name != from {
			continue
		}
		for _, e := range s.Env {
			if _, rest, ok := strings.Cut(e.Value, "://"+to); ok && (rest == "" || strings.ContainsAny(rest[:1], ":/?")) {
				return true
			}
		}
		for _, d := range s.DependsOn {
			if d == to || c.calls(d, to, append(seen, from)) {
				return true
			}
		}
	}
	return false
}
