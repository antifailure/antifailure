package supply

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/antifailure/antifailure/engine/internal/pip"
)

// source is one place outside PyPI that a file takes packages from.
type source struct {
	// what says the kind in words that follow "takes" or stand alone.
	what string
	// name is the package, when the file names one.
	name string
	// host is where it is, when it is on the network.
	host string
	// ref tells two sources of one kind apart. It can hold a login, so it is
	// compared and never printed.
	ref string
}

const (
	fromVCS     = "a version control address"
	fromLink    = "a download link"
	fromOutside = "a folder or file outside the project"
	fromIndex   = "another package index"
	fromLinks   = "a page of links"
	noTLS       = "a host whose certificate is not checked"
	fromFile    = "a requirements file from the network"
)

// String is what a report says. The name and the host are the change author's
// text, so only the characters a name can have are kept.
func (s source) String() string {
	out := s.what
	if h := plain(s.host); h != "" {
		out += " on " + h
	}
	if n := plain(s.name); n != "" {
		out = n + " from " + out
	}
	return out
}

func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-", r)) {
			return r
		}
		return -1
	}, s)
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}

// The hosts of PyPI: its index, its old address, and where its files are.
var pypi = []string{"pypi.org", "pypi.python.org", "files.pythonhosted.org"}

func isPyPI(raw string) bool {
	// Tools disagree on where the host is in such an address, so it is never
	// taken for the package index.
	if strings.ContainsFunc(strings.TrimSpace(raw), func(c rune) bool { return c == '\\' || c <= ' ' || c == 0x7f }) {
		return false
	}
	u, err := url.Parse(stripLogin(raw))
	return err == nil && u.Scheme == "https" && u.Port() == "" && slices.Contains(pypi, strings.ToLower(u.Hostname()))
}

// Strip user information before parsing. A pip variable in a login can
// contain braces which the URL parser refuses. A backslash ends the host for
// pip, so an @ after it does not end a login.
func stripLogin(raw string) string {
	raw = strings.TrimSpace(raw)
	start := 2
	if i := strings.Index(raw, "://"); i >= 0 {
		start = i + 3
	} else if !strings.HasPrefix(raw, "//") {
		return raw
	}
	end := strings.IndexAny(raw[start:], `/\?#`)
	if end < 0 {
		end = len(raw) - start
	}
	if at := strings.LastIndexByte(raw[start:start+end], '@'); at >= 0 {
		return raw[:start] + raw[start+at+1:]
	}
	return raw
}

// hostOf is the host of an address, without a login. An address that does not
// parse has none, because what is left of it could be a part of a login.
func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if isSCP(raw) {
		// git@github.com:org/repo
		_, rest, _ := strings.Cut(raw, "@")
		host, _, _ := strings.Cut(rest, ":")
		return host
	}
	u, err := url.Parse(stripLogin(raw))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// withoutLogin is an address to compare by, so that a new token for the same
// index is not a new index.
func withoutLogin(raw string) string {
	u, err := url.Parse(stripLogin(raw))
	if err != nil {
		return stripLogin(raw)
	}
	u.User = nil
	// What follows # can be the commit or the hash, which is what is installed.
	// The name and the folder are not.
	var kept []string
	for _, part := range strings.Split(u.Fragment, "&") {
		if part != "" && !strings.HasPrefix(part, "egg=") && !strings.HasPrefix(part, "subdirectory=") {
			kept = append(kept, part)
		}
	}
	u.Fragment, u.RawFragment = "", ""
	return strings.TrimSuffix(u.String(), "/") + "#" + strings.Join(kept, "&")
}

func index(raw string) []source {
	if strings.TrimSpace(raw) == "" || isPyPI(raw) {
		return nil
	}
	return []source{{what: fromIndex, host: hostOf(raw), ref: withoutLogin(raw)}}
}

// insecure is a host, with or without a port, whose certificate is not checked.
func insecure(host string) source {
	raw := host
	if !strings.Contains(raw, "://") {
		raw = "//" + raw
	}
	return source{what: noTLS, host: hostOf(raw), ref: withoutLogin(raw)}
}

func links(raw, dir string) []source {
	if strings.Contains(raw, "://") && !strings.HasPrefix(strings.ToLower(raw), "file:") {
		if isPyPI(raw) {
			return nil
		}
		return []source{{what: fromLinks, host: hostOf(raw), ref: withoutLogin(raw)}}
	}
	return local("", raw, dir)
}

// local is a path, which is a finding only when it leaves the project.
func local(name, p, dir string) []source {
	p = strings.TrimSpace(p)
	if len(p) >= 5 && strings.EqualFold(p[:5], "file:") {
		p = p[5:]
		if rest, ok := strings.CutPrefix(p, "//"); ok {
			// file://host/path and file:///path are both absolute.
			p = "/" + strings.TrimLeft(rest, "/")
		}
	}
	p = strings.ReplaceAll(p, `\`, "/")
	joined := path.Join(dir, p)
	if path.IsAbs(p) || strings.HasPrefix(p, "~") || strings.Contains(p, "$") || windowsDrive.MatchString(p) ||
		joined == ".." || strings.HasPrefix(joined, "../") {
		return []source{{what: fromOutside, name: name, ref: joined}}
	}
	return nil
}

var (
	windowsDrive = regexp.MustCompile(`^[A-Za-z]:`)
	vcsScheme    = regexp.MustCompile(`(?i)^(git|hg|svn|bzr)\+`)
	anyScheme    = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*:`)
	scpAddress   = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:`)
	// directRe is "name[extra] @ address", which is how PEP 508 names a source.
	directRe  = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)\s*(?:\[[^\]]*\])?\s*@\s*(.+)$`)
	archiveRe = regexp.MustCompile(`(?i)\.(whl|zip|tar|tgz|tbz|txz|tlz|egg|tar\.(gz|bz2|xz|lzma|Z))(#.*)?$`)
	eggRe     = regexp.MustCompile(`(?:^|&)egg=([A-Za-z0-9._-]+)`)
	// A marker after a name needs no space before it. After an address it does.
	markerRe     = regexp.MustCompile(`\s;.*$`)
	nameMarkerRe = regexp.MustCompile(`^([^:/@]*?)\s*;.*$`)
)

// isSCP reports git@host:path, which is git over ssh. name@https://host is not.
func isSCP(raw string) bool { return scpAddress.MatchString(raw) && !strings.Contains(raw, "://") }

// address classifies what stands where a source stands.
func address(name, raw, dir string) []source {
	raw = strings.TrimSpace(raw)
	if name == "" {
		_, fragment, _ := strings.Cut(raw, "#")
		if m := eggRe.FindStringSubmatch(fragment); m != nil {
			name = m[1]
		}
	}
	low := strings.ToLower(raw)
	switch {
	case vcsScheme.MatchString(raw), strings.HasPrefix(low, "git:"), strings.HasPrefix(low, "ssh:"), isSCP(raw):
		return []source{{what: fromVCS, name: name, host: hostOf(raw), ref: withoutLogin(raw)}}
	case strings.HasPrefix(low, "file:"), windowsDrive.MatchString(raw) && !strings.Contains(raw, "://"):
		return local(name, raw, dir)
	case anyScheme.MatchString(raw):
		if isPyPI(raw) {
			// A file on PyPI itself, by its address.
			return nil
		}
		return []source{{what: fromLink, name: name, host: hostOf(raw), ref: withoutLogin(raw)}}
	}
	return local(name, raw, dir)
}

// plainRe is a name, with extras and versions: a package from the index.
var plainRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?\s*(?:\[[^\]]*\])?\s*(?:\(?\s*(?:===|==|~=|!=|<=|>=|<|>)[A-Za-z0-9.*+!_,<>=~\s-]*\)?)?$`)

var errUnknownForm = errors.New("a line names a package in a way that this check does not know")

// requirement classifies one requirement as pip and pyproject.toml write it. A
// name with or without a version comes from the index and is no source. A text
// that fits no known form is an error: pip may still install it.
func requirement(raw, dir string) ([]source, error) {
	raw = strings.TrimSpace(nameMarkerRe.ReplaceAllString(markerRe.ReplaceAllString(" "+raw, ""), "$1"))
	switch {
	case raw == "", archiveRe.MatchString(raw) && !strings.ContainsAny(raw, `@:/\ `):
		// An archive beside the file, or nothing at all.
		return nil, nil
	case plainRe.MatchString(raw):
		return nil, nil
	case isSCP(raw):
		return address("", raw, dir), nil
	}
	if !strings.Contains(strings.SplitN(raw, "@", 2)[0], ":") {
		if m := directRe.FindStringSubmatch(raw); m != nil {
			if strings.ContainsAny(m[2], " \t") {
				return nil, errUnknownForm
			}
			return address(m[1], m[2], dir), nil
		}
	}
	isPath := strings.HasPrefix(raw, ".") || strings.HasPrefix(raw, "~") || strings.ContainsAny(raw, `/\`) || archiveRe.MatchString(raw)
	if strings.ContainsAny(raw, " \t") || strings.Contains(raw, "$") && !anyScheme.MatchString(raw) || !anyScheme.MatchString(raw) && (!isPath || strings.Contains(raw, "://")) {
		return nil, errUnknownForm
	}
	return address("", raw, dir), nil
}

// maxIncludeDepth is how far one requirements file is followed into the next.
const maxIncludeDepth = 10

// readRequirements reads a requirements or constraints file as pip does, and
// every file of the project it pulls in with -r and -c.
func readRequirements(file, body string, open opener) ([]source, error) {
	r := requirementsReader{open: open, seen: map[string]bool{}}
	r.read(file, body, 0)
	return r.found, r.problems.err()
}

type requirementsReader struct {
	open     opener
	seen     map[string]bool
	found    []source
	problems problems
}

func (r *requirementsReader) problem(file, why string) {
	r.problems.note(file, why)
}

func (r *requirementsReader) read(file, body string, depth int) {
	// True while on the current path, false once fully visited.
	r.seen[file] = true
	defer func() { r.seen[file] = false }()
	text, err := pip.Text(body)
	if err != nil {
		r.problem(file, err.Error())
		return
	}
	dir := path.Dir(file)
	take := func(raw string) {
		found, err := requirement(raw, dir)
		if err != nil {
			r.problem(file, err.Error())
		}
		r.found = append(r.found, found...)
	}
	var lastBad string
	for line := range pip.EachLine(text) {
		if line == lastBad {
			r.problem(file, errUnknownForm.Error())
			continue
		}
		before := r.problems.total
		req, opts, err := pip.Split(line)
		if err != nil {
			r.problem(file, "a line could not be read: "+err.Error())
			continue
		}
		take(req)
		if len(opts) == 0 && r.problems.total > before {
			lastBad = line
		}
		for _, o := range opts {
			switch o.Name {
			case "--index-url", "--pypi-url", "--extra-index-url":
				r.found = append(r.found, index(o.Value)...)
			case "--find-links":
				r.found = append(r.found, links(o.Value, dir)...)
			case "--trusted-host":
				r.found = append(r.found, insecure(o.Value))
			case "--editable":
				take(o.Value)
			case "--requirement", "--constraint":
				r.include(file, o.Value, depth)
			}
		}
	}
}

func (r *requirementsReader) include(from, name string, depth int) {
	if strings.Contains(name, "://") && !strings.HasPrefix(strings.ToLower(name), "file:") {
		r.found = append(r.found, source{what: fromFile, host: hostOf(name), ref: withoutLogin(name)})
		r.problem(from, "it pulls in a file from the network that was not read")
		return
	}
	target := path.Join(path.Dir(from), strings.ReplaceAll(name, `\`, "/"))
	if len(local("", name, path.Dir(from))) > 0 || strings.HasPrefix(strings.ToLower(name), "file:") {
		r.problem(from, "it pulls in a file from outside the project")
		return
	}
	if active, visited := r.seen[target]; visited {
		if active {
			r.problem(from, "the files it pulls in form a loop")
		}
		return
	}
	if depth == maxIncludeDepth {
		r.problem(from, fmt.Sprintf("files pull in files more than %d deep", maxIncludeDepth))
		return
	}
	if len(r.seen) >= 256 {
		r.problem(from, "the check stopped after 256 files")
		return
	}
	r.seen[target] = false
	body, found, err := r.open(target)
	switch {
	case err != nil:
		r.problem(target, err.Error())
	case !found:
		r.problem(from, "it pulls in a file that is not in the project")
	default:
		r.read(target, body, depth+1)
	}
}

type table = map[string]any

func unreadEntry(file string) error {
	return fmt.Errorf("%s: a dependency entry could not be read", file)
}

// Address fields are strings. In a Pipfile editable can also be a flag
// beside a path or a repository, while uv.lock uses it as the path itself.
func validLocation(t table, uvLock bool) bool {
	for _, field := range []string{"git", "hg", "svn", "bzr", "url", "file", "path", "directory", "editable", "registry", "virtual", "rev", "ref", "tag", "branch", "commit", "resolved_reference"} {
		value, present := t[field]
		if !present {
			continue
		}
		if _, flag := value.(bool); flag && (field == "editable" || field == "virtual") && !uvLock {
			continue
		}
		if text, ok := value.(string); !ok || strings.TrimSpace(text) == "" {
			return false
		}
	}
	return true
}

func validLocations(value any, allowVersion bool) bool {
	if text, ok := value.(string); ok {
		return allowVersion && strings.TrimSpace(text) != ""
	}
	entries := tables(value)
	if items, ok := value.([]any); ok {
		if len(items) == 0 {
			return !allowVersion
		}
		if len(items) != len(entries) {
			return false
		}
	}
	for _, entry := range entries {
		if !validLocation(entry, false) {
			return false
		}
	}
	return len(entries) > 0
}

// A malformed package must not hide the packages beside it. Keep the tables
// that can be read and say when the list or a source has the wrong shape.
func lockPackages(file string, doc table) ([]table, error) {
	items, ok := doc["package"].([]any)
	packages := tables(doc["package"])
	shape := &fields{file: file}
	if !ok || len(items) != len(packages) {
		for range max(1, len(items)-len(packages)) {
			shape.bad()
		}
	}
	for _, p := range packages {
		if src, exists := p["source"]; exists {
			if loc, ok := src.(table); !ok || len(loc) == 0 || !validLocation(loc, strings.EqualFold(path.Base(file), "uv.lock")) {
				shape.bad()
			}
		}
	}
	return packages, shape.issues.err()
}

func tomlTable(file, body string) (table, error) {
	t, err := pip.TOML([]byte(body))
	if err != nil {
		return nil, fmt.Errorf("%s: %w, so it was not checked", file, err)
	}
	return t, nil
}

// A missing optional field is fine. A present value of the wrong type
// leaves a gap, while valid siblings are still checked.
type fields struct {
	file   string
	issues problems
}

func (f *fields) bad() { f.issues.note(f.file, "a dependency entry could not be read") }

func (f *fields) sub(t table, keys ...string) table {
	for _, key := range keys {
		value, present := t[key]
		if !present {
			return nil
		}
		var ok bool
		t, ok = value.(table)
		if !ok {
			f.bad()
			return nil
		}
	}
	return t
}

func values[T any](f *fields, v any) []T {
	if v == nil {
		return nil
	}
	if one, ok := v.(T); ok {
		return []T{one}
	}
	items, ok := v.([]any)
	if !ok {
		f.bad()
		return nil
	}
	var out []T
	for _, item := range items {
		if x, ok := item.(T); ok {
			out = append(out, x)
		} else {
			f.bad()
		}
	}
	return out
}

func (f *fields) list(t table, key string) []table {
	v, present := t[key]
	if !present {
		return nil
	}
	if _, ok := v.([]any); !ok {
		f.bad()
		return nil
	}
	return values[table](f, v)
}

// tables is every table of a value that is one table or a list of them.
func tables(v any) []table {
	switch v := v.(type) {
	case table:
		return []table{v}
	case []any:
		var out []table
		for _, x := range v {
			if t, ok := x.(table); ok {
				out = append(out, t)
			}
		}
		return out
	}
	return nil
}

// located reads the tables that poetry, uv and pipenv write a source as.
func located(name string, v any, dir string) []source {
	var out []source
	for _, t := range tables(v) {
		for _, k := range []string{"git", "hg", "svn", "bzr"} {
			if s, ok := t[k].(string); ok {
				out = append(out, source{what: fromVCS, name: name, host: hostOf(s), ref: withoutLogin(s) + "@" +
					fmt.Sprint(t["rev"], t["ref"], t["tag"], t["branch"], t["commit"])})
			}
		}
		for _, k := range []string{"url", "file", "path", "directory", "editable", "virtual"} {
			if s, ok := t[k].(string); ok {
				out = append(out, address(name, s, dir)...)
			}
		}
	}
	return out
}

var (
	bareVersion = regexp.MustCompile(`^[0-9][A-Za-z0-9.+!*]*$`)
	hatchEnv    = regexp.MustCompile(`^tool\.hatch\.envs\.[^.]+$`)
)

// Look for package lists left after readPyproject took the ones it knows.
// Build hooks and other tools can put these lists several tables deep.
func (f *fields) unreadDeps(prefix string, t table) {
	for key, value := range t {
		name := prefix + "." + plain(key)
		// These hold commands, names to leave out and a Python version.
		if name == "tool.pdm.scripts" || key == "scripts" && hatchEnv.MatchString(prefix) || name == "tool.uv.exclude-dependencies" || name == "tool.uv.dependency-groups" {
			continue
		}
		switch {
		case key == "dependencies", strings.HasSuffix(key, "-dependencies"), key == "dependency-groups",
			key == "requires", key == "requires-dist", key == "constraints",
			// Hatch overrides can set just an environment variable. Look inside them.
			key == "overrides" && !strings.HasPrefix(prefix, "tool.hatch."),
			name == "tool.pdm.plugins", name == "tool.uv.dependency-metadata":
			f.issues.note(f.file, name+" was not checked")
			continue
		}
		for _, child := range tables(value) {
			f.unreadDeps(name, child)
		}
	}
}

func readPyproject(file, body string, open opener) ([]source, error) {
	doc, err := tomlTable(file, body)
	if err != nil {
		return nil, err
	}
	dir := path.Dir(file)
	var out []source
	fields := &fields{file: file}
	sub := fields.sub
	texts := func(v any) []string { return values[string](fields, v) }
	issues := &fields.issues
	// The remaining keys tell us which lists we could not check.
	take := func(t table, key string) any {
		v := t[key]
		delete(t, key)
		return v
	}
	takeTable := func(t table, key string) table {
		v := sub(t, key)
		delete(t, key)
		return v
	}
	lists := []any{sub(doc, "project")["dependencies"], sub(doc, "build-system")["requires"]}
	uv := sub(doc, "tool", "uv")
	pdm := sub(doc, "tool", "pdm")
	hatch := sub(doc, "tool", "hatch")
	for _, k := range []string{"dev-dependencies", "constraint-dependencies", "override-dependencies", "build-constraint-dependencies"} {
		lists = append(lists, take(uv, k))
	}
	for _, group := range []table{sub(doc, "project", "optional-dependencies"), sub(doc, "dependency-groups"), takeTable(pdm, "dev-dependencies")} {
		for _, v := range group {
			lists = append(lists, v)
		}
	}
	for name, v := range takeTable(hatch, "envs") {
		env, ok := v.(table)
		if !ok {
			fields.bad()
			continue
		}
		lists = append(lists, take(env, "dependencies"), take(env, "extra-dependencies"))
		fields.unreadDeps("tool.hatch.envs."+plain(name), env)
	}
	for _, l := range lists {
		if l == nil {
			continue
		}
		items, ok := l.([]any)
		if !ok {
			issues.note(file, "a dependency entry could not be read")
		}
		for _, item := range items {
			req, ok := item.(string)
			if !ok {
				// A dependency group can include another group by name.
				group, _ := item.(table)
				if _, ok := group["include-group"].(string); !ok {
					issues.note(file, "a dependency entry could not be read")
				}
				continue
			}
			found, err := requirement(req, dir)
			if err != nil {
				issues.note(file, err.Error())
			}
			out = append(out, found...)
		}
	}

	poetry := sub(doc, "tool", "poetry")
	overrides := takeTable(sub(pdm, "resolution"), "overrides")
	named := []table{sub(poetry, "dependencies"), sub(poetry, "dev-dependencies"), sub(poetry, "requires-plugins"), takeTable(uv, "sources"), overrides}
	for _, v := range sub(poetry, "build-constraints") {
		deps, ok := v.(table)
		if !ok {
			fields.bad()
			continue
		}
		named = append(named, deps)
	}
	// A PDM override can give the address itself in place of a version.
	for name, v := range overrides {
		raw, ok := v.(string)
		raw = strings.TrimSpace(raw)
		if !ok || bareVersion.MatchString(raw) {
			continue
		}
		if anyScheme.MatchString(raw) {
			raw = " @ " + raw
		}
		found, err := requirement(name+raw, dir)
		if err != nil {
			issues.note(file, err.Error())
		}
		out = append(out, found...)
	}
	fields.unreadDeps("tool.pdm", pdm)
	fields.unreadDeps("tool.uv", uv)
	fields.unreadDeps("tool.hatch", hatch)
	for _, v := range sub(poetry, "group") {
		group, ok := v.(table)
		if !ok {
			fields.bad()
			continue
		}
		named = append(named, sub(group, "dependencies"))
	}
	for _, deps := range named {
		for name, v := range deps {
			if !validLocations(v, true) {
				issues.note(file, "a dependency entry could not be read")
			}
			out = append(out, located(name, v, dir)...)
		}
	}

	for _, v := range []any{uv["index"], poetry["source"], pdm["source"]} {
		if v != nil && !validLocations(v, false) {
			issues.note(file, "a dependency entry could not be read")
		}
		for _, t := range tables(v) {
			for _, u := range texts(t["url"]) {
				out = append(out, index(u)...)
			}
			if t["verify_ssl"] == false {
				out = append(out, source{what: noTLS, host: hostOf(fmt.Sprint(t["url"])), ref: withoutLogin(fmt.Sprint(t["url"]))})
			}
		}
	}
	for _, t := range []table{uv, sub(uv, "pip")} {
		for _, u := range append(texts(t["index-url"]), texts(t["extra-index-url"])...) {
			out = append(out, index(u)...)
		}
		for _, l := range texts(t["find-links"]) {
			out = append(out, links(l, dir)...)
		}
		for _, h := range texts(t["allow-insecure-host"]) {
			out = append(out, insecure(h))
		}
	}

	// setuptools can take the list from requirements files.
	r := requirementsReader{open: open, seen: map[string]bool{}}
	dynamic := sub(doc, "tool", "setuptools", "dynamic")
	files := []table{sub(dynamic, "dependencies")}
	for _, v := range sub(dynamic, "optional-dependencies") {
		t, ok := v.(table)
		if !ok {
			fields.bad()
			continue
		}
		files = append(files, t)
	}
	for _, t := range files {
		for _, name := range texts(t["file"]) {
			r.include(file, name, 0)
		}
	}
	issues.add(r.problems.err())
	return append(out, r.found...), issues.err()
}

func readUvLock(file, body string, _ opener) ([]source, error) {
	doc, err := tomlTable(file, body)
	if err != nil {
		return nil, err
	}
	dir := path.Dir(file)
	var out []source
	packages, err := lockPackages(file, doc)
	shape := &fields{file: file}
	shape.issues.add(err)
	for _, p := range packages {
		name, _ := p["name"].(string)
		from, _ := p["source"].(table)
		out = append(out, located(name, from, dir)...)
		registry, _ := from["registry"].(string)
		if strings.Contains(registry, "://") {
			out = append(out, index(registry)...)
		} else {
			out = append(out, local(name, registry, dir)...)
		}
		// The files have to be downloaded from the registry that is named, or from
		// PyPI. Another host is a source of its own.
		artifacts := shape.list(p, "wheels")
		if sd := shape.sub(p, "sdist"); sd != nil {
			artifacts = append(artifacts, sd)
		}
		for _, f := range artifacts {
			if !validLocation(f, true) {
				shape.bad()
			}
			// A bad field beside it does not hide an address that can be read.
			if u, ok := f["url"].(string); ok {
				if at, ok := from["url"].(string); ok && at == u {
					continue
				}
				host := hostOf(u)
				// Two addresses without a readable host are not the same host.
				if !isPyPI(u) && (host == "" || isPyPI(registry) || !strings.EqualFold(host, hostOf(registry))) {
					out = append(out, source{what: fromLink, name: name, host: hostOf(u), ref: withoutLogin(u)})
				}
			}
		}
	}
	return out, shape.issues.err()
}

func readPoetryLock(file, body string, _ opener) ([]source, error) {
	doc, err := tomlTable(file, body)
	if err != nil {
		return nil, err
	}
	var out []source
	packages, err := lockPackages(file, doc)
	shape := &fields{file: file}
	shape.issues.add(err)
	for _, p := range packages {
		name, _ := p["name"].(string)
		from, _ := p["source"].(table)
		at, _ := from["url"].(string)
		if from != nil {
			if typ, ok := from["type"].(string); !ok || typ == "" || at == "" {
				shape.bad()
				continue
			}
		}
		switch from["type"] {
		case nil:
		case "git", "hg", "svn":
			out = append(out, source{what: fromVCS, name: name, host: hostOf(at), ref: withoutLogin(at) + "@" + fmt.Sprint(from["resolved_reference"])})
		case "legacy":
			out = append(out, index(at)...)
		default:
			out = append(out, address(name, at, path.Dir(file))...)
		}
	}
	return out, shape.issues.err()
}

// pipenvTables are the tables of a Pipfile that hold no packages.
var pipenvTables = []string{"source", "requires", "scripts", "pipenv", "_meta"}

func readPipenv(doc table, file string, locked bool) ([]source, error) {
	dir := path.Dir(file)
	shape := &fields{file: file}
	var sources []table
	if locked {
		sources = shape.list(shape.sub(doc, "_meta"), "sources")
	} else {
		sources = shape.list(doc, "source")
	}
	var out []source
	for _, t := range sources {
		if !validLocation(t, false) {
			shape.bad()
		}
		at, _ := t["url"].(string)
		out = append(out, index(at)...)
		if t["verify_ssl"] == false {
			out = append(out, source{what: noTLS, host: hostOf(at), ref: withoutLogin(at)})
		}
	}
	for category, v := range doc {
		if slices.Contains(pipenvTables, category) {
			continue
		}
		packages, ok := v.(table)
		if !ok {
			if !locked {
				shape.bad()
			}
			continue
		}
		for name, p := range packages {
			if locked {
				entry, ok := p.(table)
				if !ok || !validLocation(entry, false) {
					shape.bad()
				}
			} else if !validLocations(p, true) {
				shape.bad()
			}
			out = append(out, located(name, p, dir)...)
		}
	}
	return out, shape.issues.err()
}

func readPipfile(file, body string, _ opener) ([]source, error) {
	doc, err := tomlTable(file, body)
	if err != nil {
		return nil, err
	}
	return readPipenv(doc, file, false)
}

func readPipfileLock(file, body string, _ opener) ([]source, error) {
	var doc table
	if err := json.Unmarshal([]byte(body), &doc); err != nil || !utf8.ValidString(body) {
		return nil, fmt.Errorf("%s: it is not valid JSON", file)
	}
	var problem error
	if doc == nil {
		problem = unreadEntry(file)
	}
	for _, section := range doc {
		if _, ok := section.(table); !ok {
			problem = unreadEntry(file)
		}
	}
	out, err := readPipenv(doc, file, true)
	var issues problems
	issues.add(problem)
	issues.add(err)
	return out, issues.err()
}
