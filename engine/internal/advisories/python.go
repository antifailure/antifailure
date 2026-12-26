package advisories

import (
	"encoding/json"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/pip"
)

// requirement is a name, its extras, and the rest of what PEP 508 allows.
var requirement = regexp.MustCompile(`^([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?)[ \t]*(?:\[[^\]]*\])?[ \t]*(.*)$`)

var specifier = regexp.MustCompile(`^(===|==|~=|!=|<=|>=|<|>)[ \t]*([^\s*]+)(\.\*)?$`)

func parseRequirements(raw []byte) (contents, error) {
	body, err := pip.Text(string(raw))
	if err != nil {
		return contents{}, err
	}
	var out contents
	for _, line := range pip.Lines(body) {
		wants, options, err := pip.Split(line)
		if err != nil {
			return contents{}, err
		}
		out.require(wants)
		for _, o := range options {
			switch o.Name {
			case "--requirement", "--constraint":
				out.includes = append(out.includes, include{file: o.Value, constraint: o.Name == "--constraint"})
			case "--editable":
				out.address(o.Value)
			}
		}
	}
	return out, nil
}

// require sorts one requirement: an exact version, an address, or neither.
func (c *contents) require(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	wants, _, sometimes := strings.Cut(line, ";")
	m := requirement.FindStringSubmatch(strings.TrimSpace(wants))
	if m == nil {
		c.address(line)
		return
	}
	name, rest := m[1], strings.TrimSpace(m[2])
	switch {
	case strings.HasPrefix(rest, "@"):
		c.elsewhere(line)
		return
	case strings.HasPrefix(rest, "("):
		rest = strings.TrimSuffix(rest[1:], ")")
	}
	exact := ""
	for _, part := range strings.Split(rest, ",") {
		part = strings.TrimSpace(part)
		s := specifier.FindStringSubmatch(part)
		if s == nil && part != "" {
			c.address(line)
			return
		}
		if s != nil && strings.HasPrefix(s[1], "==") && s[3] == "" {
			exact = s[2]
		}
	}
	if exact == "" {
		c.loose = append(c.loose, loose{normalName(pypi, name), line})
		return
	}
	if !sometimes {
		// A marker can be one that is never true, and then nothing is pinned.
		if c.sure == nil {
			c.sure = map[string]bool{}
		}
		c.sure[normalName(pypi, name)] = true
	}
	c.add(pypi, name, exact)
}

var archive = regexp.MustCompile(`(?i)\.(whl|zip|egg|tgz|tbz|txz|tlz|tar(\.\w+)?)\b`)

// address is a requirement that is a place and not a name.
func (c *contents) address(at string) {
	if strings.Contains(at, ":") || strings.Contains(at, "$") || archive.MatchString(at) || !strings.ContainsAny(at, "./") {
		c.elsewhere(at)
		return
	}
	at, _, _ = strings.Cut(at, "[")
	c.folders = append(c.folders, at)
}

type table = map[string]any

// tables is every table of a value that is one table or a list of them.
func tables(v any) []table {
	switch v := v.(type) {
	case table:
		return []table{v}
	case []any:
		out := make([]table, 0, len(v))
		for _, x := range v {
			t, _ := x.(table)
			out = append(out, t)
		}
		return out
	}
	return nil
}

func text(t table, name string) string {
	s, _ := t[name].(string)
	return s
}

// pythonFormat is what one tool writes into its lockfile. The tools share the
// shape and not the fields: "editable" is a folder to uv, a note to pdm, and
// nothing at all to poetry.
type pythonFormat struct {
	// list is the name of the list of packages.
	list string
	// fields and source are the fields of a package and of its source table.
	fields, source string
	// place says where a package comes from.
	place func(p, source table) place
}

// place is where a package comes from. The registry is none of these.
type place struct {
	folder *string
	// foreign is git, a file or a download.
	foreign bool
}

func folder(at string) place { return place{folder: &at} }

var pythonFormats = map[string]pythonFormat{
	"poetry": {
		list: "package",
		fields: `name version description category optional python-versions groups files markers dependencies extras
			source develop`,
		source: `type url reference resolved_reference subdirectory`,
		place: func(_, source table) place {
			switch text(source, "type") {
			case "legacy":
				return place{}
			case "directory":
				return folder(text(source, "url"))
			}
			return place{foreign: source != nil}
		},
	},
	"uv": {
		list: "package",
		fields: `name version source resolution-markers dependencies optional-dependencies dev-dependencies metadata
			sdist wheels`,
		source: `registry git url path directory editable virtual subdirectory`,
		place: func(_, source table) place {
			for _, kind := range []string{"editable", "virtual", "directory"} {
				if at, found := source[kind].(string); found {
					return folder(at)
				}
			}
			return place{foreign: text(source, "registry") == ""}
		},
	},
	"pdm": {
		list: "package",
		fields: `name version requires_python summary groups marker markers dependencies extras files git ref revision
			subdirectory url path editable`,
		place: func(p, _ table) place {
			if at := text(p, "path"); at != "" && !archive.MatchString(at) {
				return folder(at)
			}
			return place{foreign: text(p, "git")+text(p, "url")+text(p, "path") != ""}
		},
	},
	"pylock": {
		list: "packages",
		fields: `name version marker requires-python dependencies vcs directory archive index sdist wheels
			attestation-identities tool`,
		place: func(p, _ table) place {
			if at, found := p["directory"].(table); found {
				return folder(text(at, "path"))
			}
			_, vcs := p["vcs"]
			_, archive := p["archive"]
			return place{foreign: vcs || archive}
		},
	},
}

// parse reads the lockfiles of poetry, uv and pdm, and the one all of them can
// write, pylock.toml.
func (f pythonFormat) parse(raw []byte) (contents, error) {
	lock, err := pip.TOML(raw)
	if err != nil {
		return contents{}, tooMuch(err.Error())
	}
	if _, found := lock[f.list].([]any); !found {
		return contents{}, errors.New("it lists no packages")
	}
	var out contents
	for _, list := range []string{"package", "packages"} {
		packages := tables(lock[list])
		if list != f.list && lock[list] != nil {
			out.doubt("a second list of packages")
		}
		for _, p := range packages {
			f.read(&out, p)
		}
	}
	return out, nil
}

func (f pythonFormat) read(c *contents, p table) {
	name, version := text(p, "name"), text(p, "version")
	source, isTable := p["source"].(table)
	// Addresses are of files that are downloaded, so a package that has some, or
	// checksums of some, is no folder.
	files := false
	odd := alien(p, f.fields) || alien(source, f.source) || (p["source"] != nil && !isTable)
	at := origin{}
	for _, kind := range []string{"sdist", "wheels", "files"} {
		found := tables(p[kind])
		odd = odd || (p[kind] != nil && found == nil && !isEmpty(p[kind]))
		for _, one := range found {
			files = true
			o := pythonOrigin(text(one, "url"), name, version)
			if o.name != "" && !o.is(pypi, name, version) {
				// Every address is looked up, and not only the last.
				c.add(pypi, o.name, o.version)
			}
			if o.unknown || (o.name != "" && !o.is(pypi, name, version)) {
				at = o
			}
		}
	}
	kinds := 0
	for _, kind := range []string{"registry", "git", "url", "path", "directory", "editable", "virtual"} {
		if _, found := source[kind]; found && strings.Contains(f.source, "registry") {
			kinds++
		}
	}
	for _, kind := range []string{"git", "path", "vcs", "archive", "directory"} {
		if _, found := p[kind]; found {
			kinds++
		}
	}
	where := f.place(p, source)
	odd = odd || kinds > 1
	if where.folder != nil && (files || p["index"] != nil) {
		odd = true
	}
	if p["index"] != nil && where.foreign {
		odd = true
	}
	if odd {
		c.doubt(name)
	}
	switch {
	case where.folder != nil && !odd:
		c.folders = append(c.folders, *where.folder)
	case where.foreign && !odd:
		c.elsewhere(name, version, places(p, f.fields), places(source, f.source))
	default:
		c.add(pypi, name, version)
		if at.unknown {
			c.elsewhere(name, version, at.raw)
		} else if at.name != "" {
			c.mismatched = append(c.mismatched, name)
		}
	}
}

func isEmpty(v any) bool {
	list, ok := v.([]any)
	return ok && len(list) == 0
}

// places is what an entry says about where it is from, and nothing else of it.
// Only text is read: a value can be a table in a table without an end.
func places(t table, fields string) string {
	var out []string
	for _, k := range strings.Fields(fields) {
		out = append(out, text(t, k))
		if inner, ok := t[k].(table); ok {
			for _, k := range []string{"url", "path", "commit-id", "requested-revision", "subdirectory"} {
				out = append(out, text(inner, k))
			}
		}
	}
	return strings.Join(out, " ")
}

// pythonOrigin reads the package out of the address of a wheel or an archive. An
// archive is name-version, where both may hold a dash, so the cut that fits what
// is expected is tried first.
func pythonOrigin(address, name, version string) origin {
	if address == "" {
		return origin{}
	}
	u, err := url.Parse(address)
	if err != nil {
		return origin{unknown: true, raw: address}
	}
	file := path.Base(u.Path)
	if len(file) > 300 {
		return origin{unknown: true, raw: address}
	}
	if stem, wheel := strings.CutSuffix(file, ".whl"); wheel {
		if parts := strings.Split(stem, "-"); len(parts) >= 5 {
			return origin{name: parts[0], version: parts[1]}
		}
		return origin{unknown: true, raw: address}
	}
	for _, end := range []string{".tar.gz", ".zip", ".tar.bz2", ".tgz", ".tar.xz"} {
		stem, archive := strings.CutSuffix(file, end)
		if !archive {
			continue
		}
		last := origin{unknown: true, raw: address}
		for i := range stem {
			if stem[i] != '-' {
				continue
			}
			o := origin{name: stem[:i], version: stem[i+1:]}
			if o.is(pypi, name, version) {
				return o
			}
			if parseVersion(pypi, o.version).ok {
				last = o
			}
		}
		return last
	}
	return origin{unknown: true, raw: address}
}

const pipenvFields = `version hashes index markers extras git hg svn bzr ref file path editable subdirectory
	os_name os_version sys_platform platform_machine platform_python_implementation platform_release platform_system
	platform_version python_version python_full_version implementation_name implementation_version`

func parsePipfile(raw []byte) (contents, error) {
	var lock object
	if err := json.Unmarshal(raw, &lock); err != nil {
		return contents{}, err
	}
	if !lock.has("_meta") {
		return contents{}, errors.New("it is not a Pipfile lockfile")
	}
	var out contents
	for group := range lock {
		if group == "_meta" {
			continue
		}
		packages, err := lock.objects(group)
		if err != nil {
			return contents{}, err
		}
		for name, p := range packages {
			version, err := p.text("version")
			if err != nil {
				return contents{}, err
			}
			if alien(p, pipenvFields) {
				out.doubt(name)
			}
			places := 0
			for _, kind := range []string{"git", "hg", "svn", "bzr", "file", "path"} {
				if p.has(kind) {
					places++
				}
			}
			switch at, _ := p.text("path"); {
			case places == 0 && strings.HasPrefix(strings.TrimSpace(version), "=="):
				out.require(name + version)
			case places == 1 && version == "" && at != "":
				out.address(at)
			default:
				where, _ := p.texts("git", "hg", "svn", "bzr", "file", "path", "ref")
				out.elsewhere(name, version, strings.Join(where, " "))
				if version != "" || places > 1 {
					// It says a version and also a place that decides without it.
					out.doubt(name)
					out.require(name + version)
				}
			}
		}
	}
	return out, nil
}
