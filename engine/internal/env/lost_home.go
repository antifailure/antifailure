package env

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Whether a change took the page at "/" away.
//
// An API with nothing at "/" is healthy, and a site whose home page was just
// deleted answers the same. Where a framework keeps each page in a file, the
// files say which it is. Everywhere else the change itself is asked whether it
// takes away something that can be a home page, and a change that does not is
// never mentioned: a warning on every pull request of an API is a false alarm.

// lostHome reports whether the page at "/" was a file before the change and is
// not one now. gap says that the files before the change could not be read.
//
// They are written out and read only when the change deletes or moves a file and
// no page is at "/" now, which few changes do.
func (o *Orchestrator) lostHome(ctx context.Context, e extent, service string, routes []coverage.Route) (lost bool, gap string) {
	if !e.removed || hasHome(routes) {
		return false, ""
	}
	const unread = "The files from before the change could not be read, so a home page that it took away would not be noticed."
	from, ok := o.leftBase(ctx)
	if !ok {
		return false, unread
	}
	dir, clean, err := o.baselineTree(ctx, from)
	if err != nil {
		return false, unread
	}
	defer clean()
	if service == "" {
		service = o.opts.Manifest.OpenedService()
	}
	return hasHome(coverage.Enumerate(dir, o.opts.Manifest, coverage.DefaultDetectors()...).RoutesOf(service)), ""
}

// homesTaken is takesHome for each web service, because each has a "/" of its own.
// The first one goes without a name, as its report does.
func (o *Orchestrator) homesTaken(ctx context.Context) map[string]string {
	var webs []string
	for _, s := range o.opts.Manifest.Services {
		if s.Kind == schema.ServiceWeb {
			webs = append(webs, s.Name)
		}
	}
	if len(webs) < 2 {
		return map[string]string{"": o.takesHome(ctx, func(string) bool { return true })}
	}
	taken := map[string]string{}
	built := coverage.SourcesOf(o.opts.Root, o.opts.Manifest)
	for i, name := range webs {
		at := name
		if i == 0 {
			at = ""
		}
		// A file that nobody can place may be of any of them.
		taken[at] = o.takesHome(ctx, func(file string) bool {
			in, sure := built.Built(name, file)
			return in || !sure
		})
	}
	return taken
}

func hasHome(routes []coverage.Route) bool {
	return slices.ContainsFunc(routes, func(r coverage.Route) bool { return r.Kind == coverage.KindPage && r.Pattern == "/" })
}

// listsPages reports that the code of this project says which pages it has.
func listsPages(routes []coverage.Route) bool {
	return slices.ContainsFunc(routes, func(r coverage.Route) bool {
		return r.Kind == coverage.KindPage || r.Framework == coverage.NextApp{}.Name() || r.Framework == coverage.NextPages{}.Name()
	})
}

// leftBase is the commit where what is here left the base.
func (o *Orchestrator) leftBase(ctx context.Context) (string, bool) {
	base, err := change.ResolveBase(ctx, o.opts.Root, o.getenv)
	if err != nil {
		return "", false
	}
	from, err := o.askGit(ctx, "merge-base", base, "HEAD")
	return from, err == nil && from != ""
}

// removesFiles reports that a file is no longer where it was. It is true as well
// when that cannot be told, and then the files before the change are looked at.
func (o *Orchestrator) removesFiles(ctx context.Context) bool {
	from, ok := o.leftBase(ctx)
	if !ok {
		return true
	}
	gone, err := o.askGit(ctx, "diff", "--name-only", "--no-ext-diff", "--no-renames", "--diff-filter=D", "--relative", from)
	return err != nil || gone != ""
}

// changeUnread is the reason given when nobody could look.
const changeUnread = "the change could not be read"

// takesHome is why this change could have taken the page at "/" away, with the
// file that says so, and empty when it could not have. What is not committed
// counts, because the application is built from the files as they lie here. mine
// are the files the application is built from.
func (o *Orchestrator) takesHome(ctx context.Context, mine func(file string) bool) string {
	from, ok := o.leftBase(ctx)
	if !ok {
		return changeUnread
	}
	diff := []string{"-c", "core.quotepath=false", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--find-renames", "--relative"}
	lines, err := o.askGit(ctx, append(slices.Clone(diff), "--unified=0", "--src-prefix=a/", "--dst-prefix=b/", from)...)
	if err != nil {
		return changeUnread
	}
	if lostRoute(lines, "", mine) != "" {
		// It may have moved to a file that git has not been told of yet.
		fresh, err := o.newCode(ctx, mine)
		if err != nil {
			return changeUnread
		}
		if file := lostRoute(lines, fresh, mine); file != "" {
			return "this change takes away a route for it in " + file
		}
	}
	names, err := o.askGit(ctx, append(slices.Clone(diff), "--name-status", "-z", from)...)
	if err != nil {
		return changeUnread
	}
	return lostTemplate(names, mine)
}

// newCode is the text of the files that git does not know yet, which are in no diff.
func (o *Orchestrator) newCode(ctx context.Context, mine func(file string) bool) (string, error) {
	names, err := o.askGit(ctx, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return "", err
	}
	var all strings.Builder
	for _, name := range strings.Split(names, "\x00") {
		at := filepath.Join(o.opts.Root, filepath.FromSlash(name))
		is, err := os.Lstat(at)
		if name == "" || !holdsCode(name) || !mine(name) || err != nil || !is.Mode().IsRegular() || is.Size() > 1<<20 {
			continue
		}
		text, err := os.ReadFile(at)
		if err != nil {
			return "", err
		}
		all.Write(text)
		all.WriteByte('\n')
	}
	return all.String(), nil
}

func holdsCode(file string) bool {
	s := change.SurfaceOf(file, nil)
	return s == change.SurfaceCode || s == change.SurfaceAuth
}

// templates are the files a server fills in to make a page.
var templates = []string{
	".html", ".htm", ".erb", ".haml", ".slim", ".jinja", ".jinja2", ".j2",
	".twig", ".ejs", ".hbs", ".pug", ".liquid", ".php", // .blade.php is a .php
}

// lostTemplate reads git's list of names. A deleted or moved template says more
// than an edited one, so it is the one that is named.
func lostTemplate(names string, mine func(file string) bool) string {
	edited := ""
	parts := strings.Split(names, "\x00")
	for i := 0; i+1 < len(parts); {
		status, file := parts[i], parts[i+1]
		i += 2
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			i++ // the new name
		}
		if !slices.Contains(templates, strings.ToLower(filepath.Ext(file))) || change.SurfaceOf(file, nil) == change.SurfaceTest || !mine(file) {
			continue
		}
		switch status[:min(1, len(status))] {
		case "D":
			return "this change deletes " + file
		case "R":
			return "this change moves " + file
		case "M", "T":
			if edited == "" {
				edited = "this change edits " + file
			}
		}
	}
	return edited
}

// rootRoutes are the ways a line of code gives the root address to something.
var rootRoutes = []*regexp.Regexp{
	// Django: path("", ...), re_path(r"^$", ...), url(r'^/$', ...).
	regexp.MustCompile(`\b(?:re_)?path\(\s*r?["']\^?/?\$?["']`),
	regexp.MustCompile(`\burl\(\s*r?["']\^/?\$["']`),
	// Rails: root to: "home#index", root "home#index".
	regexp.MustCompile(`^\s*root(?:\s+|\s*\(\s*)(?:to:|:to\b|["'])`),
	// @app.route("/"), app.get('/'), mux.HandleFunc("GET /{$}"), @GetMapping("/"), [HttpGet("/")].
	regexp.MustCompile("(?i)\\b(?:map|http|add_|add|create)?_?(?:url_rule|file_?route|api_?route|route|request|get|all|any|view|page|use|match|handle_?func|handle|handler)(?:mapping)?\\(\\s*(?:(?:value|path|pattern|rule)\\s*=\\s*)?[rfu]?[\"'`](?:(?:GET|HEAD|ANY)\\s+)?/(?:\\{\\$\\}|\\$)?[\"'`]"),
	// Sinatra and Phoenix: get "/" do, live "/", HomeLive.
	regexp.MustCompile(`^\s*(?:get|match|live|forward|resources)\s+["']/["']`),
	// Routers in the browser: <Route path="/">, { path: '' }, <Route index>, index("home.tsx").
	// The path of a cookie is written the same way, so a second word of a route is asked for.
	regexp.MustCompile("<\\w*Route\\b[^>]*\\bpath=\\{?[\"'`]/[\"'`]"),
	regexp.MustCompile("\\bpath\\s*:\\s*[\"'`]/?[\"'`]\\s*,\\s*(?:name|component|Component|element|lazy|loader|loadComponent|loadChildren|children|redirectTo|pathMatch)\\b"),
	regexp.MustCompile(`<Route\s+(?:[^>]*\s)?index\b`),
	regexp.MustCompile(`\bindex\s*:\s*true\s*,\s*(?:element|component|Component|lazy|loader)\b`),
	regexp.MustCompile(`^\s*index\(\s*["']`),
}

// remark is a line that is a comment, and so routes nothing. #[get("/")] and
// #[Route("/")] are attributes and not comments.
var remark = regexp.MustCompile(`^\s*(?://|/?\*|#(?:[^\[]|$)|<!--)`)

func namesRoot(line string) bool {
	return !remark.MatchString(line) && slices.ContainsFunc(rootRoutes, func(r *regexp.Regexp) bool { return r.MatchString(line) })
}

// lostRoute is the file a diff takes a route for "/" out of. A line that is put
// back the same, there or in another file, was moved and is not lost. fresh is
// the text of the files that are too new to be in the diff.
//
// Only the lines that code loses are tried against the ways to write a route. The
// lines that come in are compared with what was lost, because a change can add
// millions of them, such as tables of figures.
func lostRoute(diff, fresh string, mine func(file string) bool) string {
	type gone struct{ file, line string }
	var lost []gone
	code := func(file string) bool { return holdsCode(file) && mine(file) }
	eachLine(diff, code, func(file, line string) {
		if text := strings.TrimSpace(line); namesRoot(text) {
			lost = append(lost, gone{file, text})
		}
	}, nil)
	if len(lost) == 0 {
		return ""
	}
	back := map[string]int{}
	for _, g := range lost {
		back[g.line] = 0
	}
	count := func(line string) {
		text := strings.TrimSpace(line)
		if n, wanted := back[text]; wanted {
			back[text] = n + 1
		}
	}
	for l := range strings.SplitSeq(fresh, "\n") {
		count(l)
	}
	eachLine(diff, mine, nil, func(_, line string) { count(line) })
	for _, g := range lost {
		if back[g.line] > 0 {
			back[g.line]--
			continue
		}
		return g.file
	}
	return ""
}

// eachLine hands on the lines that a diff takes out of the files that are mine, and
// the ones that it adds to them. Either may be nil.
func eachLine(diff string, mine func(file string) bool, out, in func(file, line string)) {
	from, to, had, has := "", "", false, false
	// its is the file of a line that begins with --- or +++, and whether it is mine.
	// Git names no file there when the change adds or deletes one.
	its := func(l, side string) (name string, ok bool) {
		n := strings.TrimSuffix(l[4:], "\t")
		if was, err := strconv.Unquote(n); err == nil {
			n = was
		}
		if n == "/dev/null" {
			return "", false
		}
		n = strings.TrimPrefix(n, side)
		return n, mine(n)
	}
	// How much of a hunk is still to come. Without it a removed line that begins
	// with two hyphens would read as the name of a file.
	minus, plus := 0, 0
	for l := range strings.SplitSeq(diff, "\n") {
		switch {
		case minus > 0 && strings.HasPrefix(l, "-"):
			minus--
			if had && out != nil {
				out(from, l[1:])
			}
		case plus > 0 && strings.HasPrefix(l, "+"):
			plus--
			if has && in != nil {
				in(to, l[1:])
			}
		case strings.HasPrefix(l, "@@ "):
			minus, plus = hunk(l)
		case strings.HasPrefix(l, "--- "):
			from, had = its(l, "a/")
		case strings.HasPrefix(l, "+++ "):
			to, has = its(l, "b/")
		}
	}
}

var hunkHead = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@`)

// hunk is how many lines a hunk takes away and adds. A count left out is one.
func hunk(head string) (minus, plus int) {
	m := hunkHead.FindStringSubmatch(head)
	if m == nil {
		return 0, 0
	}
	count := func(s string) int {
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
		return 1
	}
	return count(m[1]), count(m[2])
}
