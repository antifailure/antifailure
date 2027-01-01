package uiinspect

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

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
	// Unlisted is a service whose code looks as if it had pages, while none could be
	// listed. Its address says whether it has.
	Unlisted bool
}

// Why a web service is not opened. The report takes a run with one of these for a
// finished one, so a reason that is only a guess must not be added to them.
const (
	NotReached = "the change does not reach it"
	NoPage     = "no page of it was found in the code"
	// AnswersData is said of an Unlisted one that was opened.
	AnswersData = "no page of it could be listed, and its address answers with data"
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
// A web service with no page in the code, and nothing in its folder that could draw
// one, is an API. It is not opened, unless it is the first one, which always was. One
// that has a template or a component may be written with a framework whose pages cannot
// be listed, and counts as an application.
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
	webs := 0
	for _, s := range m.Services {
		if s.Kind == schema.ServiceWeb {
			webs++
		}
	}
	if webs == 1 {
		return []App{{Service: opened, Open: true}}
	}
	c := changeIn{root: root, m: m, first: opened, built: coverage.SourcesOf(root, m), read: read, graph: graphOf(root, neverSource)}
	var apps []App
	var pick []int
	for _, s := range m.Services {
		if s.Kind != schema.ServiceWeb {
			continue
		}
		unlisted := !paged[s.Name] && s.Name != opened && c.draws(s)
		if paged[s.Name] || s.Name == opened || unlisted {
			pick = append(pick, len(apps))
			apps = append(apps, App{Service: s.Name, Unlisted: unlisted})
		} else {
			apps = append(apps, App{Service: s.Name, Why: NoPage})
		}
	}
	if len(pick) == 1 {
		apps[pick[0]].Open = true
		return apps
	}
	c.read = c.read && len(files) > 0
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
				if !apps[i].Open && apps[j].Open && c.calls(apps[i].Service, apps[j].Service) {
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
	shown []string
	graph graph
	read  bool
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
	if c.graph.truncated {
		return "the repository has more source files than are read", true
	}
	for _, g := range c.graph.left {
		if c.touches(app, g) || !c.owned(g) {
			return coverage.Sanitize(g) + " was not read, and it may use what changed", true
		}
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
		for _, s := range c.m.Services {
			if s.Name == app || !c.calls(app, s.Name) {
				continue
			}
			if in, sure := c.built.Built(s.Name, f); in || !sure {
				return "it uses " + s.Name + ", and " + name + " may be part of that", true
			}
		}
		if by := uses(f); by != "" {
			return by, true
		}
		// A folder called docs can hold code. Only what is no code is left aside.
		aside := surface == change.SurfaceDocs && !hasSourceExt(f) || surface == change.SurfaceTest || surface == change.SurfacePipeline
		if c.owned(f) || aside {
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

// owned reports a file of an application whose pages are known.
func (c *changeIn) owned(f string) bool {
	return slices.ContainsFunc(c.shown, func(app string) bool {
		in, _ := c.built.Built(app, f)
		return in
	})
}

// touches reports a file that is part of an application, may be, or is used by it.
func (c *changeIn) touches(app, f string) bool {
	if in, sure := c.built.Built(app, f); in || !sure {
		return true
	}
	return slices.ContainsFunc(c.usersOf(f), func(g string) bool {
		in, _ := c.built.Built(app, g)
		return in
	})
}

// neverSource are the folders that no build writes from the project's own source by
// another name: what is in them came from somewhere else. A folder called build or
// coverage can hold source, so those are read.
var neverSource = map[string]bool{"node_modules": true, ".git": true, ".next": true, ".antifailure": true}

// drawn are the files that a page is made of, in frameworks whose pages cannot be
// listed.
var drawn = []string{".html", ".htm", ".tsx", ".jsx", ".vue", ".svelte", ".astro", ".erb", ".haml", ".slim", ".twig", ".jinja", ".jinja2", ".j2", ".ejs", ".hbs", ".pug", ".mustache", ".cshtml", ".razor", ".heex", ".templ", ".gohtml", ".tmpl", ".blade.php"}

// draws reports a service with a file in it that could draw a page, or with a part of
// it that was not read. A test and a document are no page, and neither is an email.
func (c *changeIn) draws(s schema.Service) bool {
	mine := func(f string) bool {
		for _, other := range c.m.Services {
			dir := folder(other)
			if other.Name != s.Name && dir != "." && len(dir) > len(folder(s)) && within(dir, f) {
				return false
			}
		}
		if dir := folder(s); dir != "." {
			return within(dir, f)
		}
		in, sure := c.built.Built(s.Name, f)
		return in || !sure
	}
	page := func(f string) bool {
		if !slices.ContainsFunc(drawn, func(e string) bool { return strings.HasSuffix(strings.ToLower(f), e) }) {
			return false
		}
		switch change.SurfaceOf(f, c.m) {
		case change.SurfaceDocs, change.SurfaceTest:
			return false
		}
		return !slices.ContainsFunc(strings.Split(strings.ToLower(f), "/"), func(part string) bool { return strings.Contains(part, "mail") })
	}
	if c.graph.truncated {
		return true
	}
	for f := range c.graph.text {
		if page(f) && mine(f) {
			return true
		}
	}
	return slices.ContainsFunc(c.graph.others, func(f string) bool { return page(f) && mine(f) }) ||
		slices.ContainsFunc(c.graph.left, mine)
}

func folder(s schema.Service) string {
	return path.Clean(strings.TrimPrefix(filepath.ToSlash(s.Path), "./"))
}

func within(dir, f string) bool { return f == dir || strings.HasPrefix(f, dir+"/") }

// shapesAll reports a file that decides how every application is built or run: the
// manifest, a file the manifest names, the .env beside it, .dockerignore, or a Dockerfile,
// whoever it is for. A submodule with such a file in it counts too, because git names it by
// its folder alone.
func (c *changeIn) shapesAll(f string) bool {
	base := strings.ToLower(path.Base(f))
	if base == ".dockerignore" || strings.Contains(base, "dockerfile") {
		return true
	}
	switch change.SurfaceOf(f, c.m) {
	case change.SurfaceManifest, change.SurfaceMasking:
		return true
	}
	return slices.ContainsFunc(c.namedByManifest(), func(named string) bool {
		return named == "." || within(named, f) || within(f, named)
	})
}

// notPaths are the keys of the manifest whose value is a name, or a word from a fixed
// list. A service of kind web says nothing about a folder called web.
var notPaths = []string{"name", "kind", "surface", "provider", "strategy", "mode", "level", "persona", "role"}

// namedByManifest is every text in the manifest, taken as a path. A name that happens
// to be a folder counts too, which opens more than it has to and never less. The name
// and the folder of a service are left out, because they say whose a file is, and so
// are the rules that only sort the files of a change. A pattern counts as the folder it
// begins in, and a command as every word in it that looks like a path. The Dockerfile of
// each service and the .env at the top count as named, whatever a Dockerfile is called.
//
// What a link leads to has another name in a change, so every name is followed, and all the
// names on the way count. A manifest that cannot be read this way names everything, and so
// does a link that cannot be followed inside the repository.
func (c *changeIn) namedByManifest() []string {
	if c.named != nil {
		return c.named
	}
	m := *c.m
	m.Change = nil
	m.Services = slices.Clone(c.m.Services)
	for i := range m.Services {
		s := &m.Services[i]
		s.Name, s.DependsOn, s.Path, s.Build = "", nil, "", nil
	}
	raw, err := json.Marshal(m)
	var all any
	if err != nil || json.Unmarshal(raw, &all) != nil {
		c.named = []string{"."}
		return c.named
	}
	c.named = []string{}
	add := func(p string) {
		if i := strings.IndexAny(p, "*?[{"); i >= 0 {
			p = path.Dir(p[:i] + "x")
		} else if p == "." || p == "./" {
			return
		}
		if p = path.Clean(strings.TrimPrefix(p, "./")); p != "/" && !strings.HasPrefix(p, "..") {
			c.named = append(c.named, p)
		}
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
			words := strings.FieldsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`"'=;&|`, r) })
			if slices.Contains(notPaths, key) || len(words) == 0 {
				return
			}
			if len(words) == 1 {
				add(words[0])
				return
			}
			for _, w := range words {
				if strings.ContainsAny(w, "/.") && strings.Trim(w, "/.*") != "" {
					add(w)
				}
			}
		}
	}
	walk("", all)
	// secrets.LocalChain fills the settings of every service from this file.
	c.named = append(c.named, ".env")
	for _, s := range c.m.Services {
		file := path.Join(folder(s), "Dockerfile")
		if s.Build != nil && s.Build.Dockerfile != "" {
			file = s.Build.Dockerfile
		}
		c.named = append(c.named, path.Clean(filepath.ToSlash(file)))
	}
	for _, link := range c.graph.links {
		if slices.ContainsFunc(c.named, func(named string) bool { return within(named, link) }) {
			c.named = append(c.named, link)
		}
	}
	for _, name := range slices.Clone(c.named) {
		passed, ok := follow(c.root, name)
		if !ok {
			c.named = []string{"."}
			break
		}
		c.named = append(c.named, passed...)
	}
	return c.named
}

// follow is every name that a path of the project has on the way to the file itself, when
// it goes through links. It has none more when there is no link. ok is false for a link
// that leaves the project, goes in a circle or cannot be read.
func follow(root, name string) (passed []string, ok bool) {
	if !fs.ValidPath(name) {
		// An address, or a path of the container, is no file of the project.
		return nil, true
	}
	at, todo := ".", strings.Split(name, "/")
	for links := 0; len(todo) > 0; {
		next := path.Join(at, todo[0])
		todo = todo[1:]
		if !fs.ValidPath(next) {
			return nil, false
		}
		full := filepath.Join(root, filepath.FromSlash(next))
		info, err := os.Lstat(full)
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			// One that is not there can still be named by the change that removed it.
			at = next
			continue
		}
		to, err := os.Readlink(full)
		// Windows does not call /x absolute, because it names no disk.
		to = filepath.ToSlash(to)
		if links++; err != nil || links > 40 || path.IsAbs(to) || filepath.VolumeName(to) != "" {
			return nil, false
		}
		todo = append(strings.Split(to, "/"), todo...)
		passed = append(passed, path.Join(append([]string{at}, todo...)...))
	}
	return passed, true
}

// usersOf are the files that import f, directly or through others. f can be a picture,
// or a file that is gone, which is imported by its path all the same, with or without
// what stands after the last dot.
func (c *changeIn) usersOf(f string) []string {
	seen := map[string]bool{f: true}
	var out []string
	for queue := []string{f}; len(queue) > 0; queue = queue[1:] {
		at := queue[0]
		stem := strings.TrimSuffix(at, path.Ext(at))
		users := slices.Concat(c.graph.importers[at], c.graph.unfound[at], c.graph.unfound[stem], c.graph.unfound[stem+".js"], c.graph.unfound[stem+".jsx"])
		if path.Base(stem) == "index" {
			users = append(users, c.graph.unfound[path.Dir(at)]...)
		}
		for _, g := range users {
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

// references answers with the reason when a file of an application names a changed
// file's folder or package in another way than an import. An import of another package
// is written by its name, and the path to it stands in package.json, tsconfig.json or a
// file like them, which lie at the top of the application's folder. A path built while
// the application runs, or the address of a picture, can stand in any source file. One
// at the top that cannot be read may name anything.
//
// A Dockerfile that was read in full leaves no room for this: what an image does not
// hold cannot be used in it.
func (c *changeIn) references(app string) func(f string) string {
	none := func(string) string { return "" }
	dir := "."
	for _, s := range c.m.Services {
		if s.Name == app {
			dir = folder(s)
		}
	}
	if dir == "." || c.built.ReadInFull(app) {
		// Its Dockerfile was read, or it was opened for a doubt before this.
		return none
	}
	entries, err := os.ReadDir(filepath.Join(c.root, filepath.FromSlash(dir)))
	if err != nil {
		return func(string) string { return "its folder could not be read" }
	}
	texts := map[string]string{}
	for f, body := range c.graph.text {
		if within(dir, f) {
			texts[f] = body
		}
	}
	for _, e := range entries {
		name := path.Join(dir, e.Name())
		if _, read := texts[name]; read || e.IsDir() || slices.Contains(locks, e.Name()) {
			continue
		}
		body, err := coverage.ReadInside(c.root, name)
		if err != nil {
			return func(string) string { return coverage.Sanitize(name) + " could not be read" }
		}
		texts[name] = string(body)
	}
	names := make([]string, 0, len(texts))
	for name := range texts {
		names = append(names, name)
	}
	slices.Sort(names)
	return func(f string) string {
		pkg, ok := c.packageOf(f)
		if !ok {
			return "the package of " + coverage.Sanitize(f) + " could not be read"
		}
		for _, name := range names {
			if c.names(name, texts[name], f, pkg, dir) {
				return coverage.Sanitize(name) + " names the folder or the package of " + coverage.Sanitize(f)
			}
		}
		return ""
	}
}

// names reports whether a file of the application in dir names a changed file: by its
// package, by a path that leads up and out of the application, or by the folder of its
// own application, counted from the top of the repository.
func (c *changeIn) names(at, text, f, pkg, dir string) bool {
	if pkg != "" && (strings.Contains(text, `"`+pkg+`"`) || strings.Contains(text, `'`+pkg+`'`)) {
		return true
	}
	for _, s := range c.m.Services {
		if its := folder(s); its != "." && within(its, f) && !within(its, dir) &&
			(strings.Contains(text, `"`+its+`/`) || strings.Contains(text, `'`+its+`/`) || strings.Contains(text, "`"+its+`/`)) {
			return true
		}
	}
	for _, ref := range upward.FindAllString(text, -1) {
		to := path.Join(path.Dir(at), strings.TrimSuffix(ref, "*"))
		if within(dir, to) {
			continue
		}
		// The folder above says where the repository is, and names nothing in it unless
		// it ends in a pattern.
		above := to == "." || strings.HasPrefix(dir+"/", to+"/")
		if above && !strings.HasSuffix(ref, "*") {
			continue
		}
		if to == "." || within(to, f) {
			return true
		}
	}
	return false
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

// calls reports whether one service uses another while it runs, directly or through a
// third: by depends_on, or by its name in a setting or a build argument.
func (c *changeIn) calls(from, to string) bool {
	seen := map[string]bool{from: true}
	for queue := []string{from}; len(queue) > 0; queue = queue[1:] {
		for _, s := range c.m.Services {
			if s.Name != queue[0] {
				continue
			}
			for _, other := range c.m.Services {
				if !seen[other.Name] && mentions(s, other.Name) {
					if other.Name == to {
						return true
					}
					seen[other.Name] = true
					queue = append(queue, other.Name)
				}
			}
		}
	}
	return false
}

func mentions(s schema.Service, name string) bool {
	if slices.Contains(s.DependsOn, name) {
		return true
	}
	says := func(value string) bool {
		return slices.Contains(strings.FieldsFunc(value, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_'
		}), name)
	}
	for _, e := range s.Env {
		if says(e.Value) {
			return true
		}
	}
	if s.Build != nil {
		for _, v := range s.Build.Args {
			if says(v) {
				return true
			}
		}
	}
	return false
}
