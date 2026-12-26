package advisories

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/pip"
)

// npmOrigin reads the package out of the address of its archive. A registry
// writes name/-/file-1.0.0.tgz, and GitHub writes download/@scope/name/1.0.0/id.
func npmOrigin(address string) origin {
	if address == "" {
		return origin{}
	}
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return origin{unknown: true, raw: address}
	}
	if before, file, found := cutLast(u.Path, "/-/"); found {
		parts := strings.Split(before, "/")
		name := parts[len(parts)-1]
		if len(parts) > 1 && strings.HasPrefix(parts[len(parts)-2], "@") {
			name = parts[len(parts)-2] + "/" + name
		}
		stem, archive := strings.CutSuffix(path.Base(file), ".tgz")
		version, named := strings.CutPrefix(stem, path.Base(name)+"-")
		if archive && named && name != "" {
			return origin{name: name, version: version}
		}
	}
	if _, rest, found := cutLast(u.Path, "/download/@"); found {
		if parts := strings.Split(rest, "/"); len(parts) == 4 {
			return origin{name: "@" + parts[0] + "/" + parts[1], version: parts[2]}
		}
	}
	return origin{unknown: true, raw: address}
}

// object is a JSON object whose keys are matched exactly. Decoding into a struct
// ignores case and merges a key that comes twice, and npm does neither, so a
// lockfile could show this check one version and install another.
type object map[string]json.RawMessage

// has reports whether a key is there with a value.
func (o object) has(name string) bool { return len(o[name]) > 0 && string(o[name]) != "null" }

func (o object) text(name string) (s string, err error) {
	if raw, found := o[name]; found {
		err = json.Unmarshal(raw, &s)
	}
	return s, err
}

func (o object) objects(name string) (map[string]object, error) {
	// In two steps, because of two equal keys only the last has to make sense.
	var values object
	if raw, found := o[name]; found {
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
	}
	all := make(map[string]object, len(values))
	for k, raw := range values {
		var one object
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, err
		}
		all[k] = one
	}
	return all, nil
}

func (o object) texts(names ...string) ([]string, error) {
	out := make([]string, len(names))
	for i, name := range names {
		s, err := o.text(name)
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}

// npmFields are the fields npm writes for a package: its own, and the ones it
// copies out of the package.
const npmFields = `name version resolved integrity link dev optional devOptional peer inBundle bundled extraneous
	hasInstallScript hasShrinkwrap bin license licenses engines os cpu libc funding deprecated workspaces from requires
	dependencies devDependencies optionalDependencies peerDependencies peerDependenciesMeta acceptDependencies
	bundleDependencies bundledDependencies`

func parsePackageLock(raw []byte) (contents, error) {
	var lock object
	if err := json.Unmarshal(raw, &lock); err != nil {
		return contents{}, err
	}
	if !lock.has("packages") && !lock.has("dependencies") {
		return contents{}, errors.New("it lists no packages")
	}
	// A lockfile of version 2 says everything twice. npm 6 reads one half and the
	// newer ones the other, so both are looked up.
	var out, old contents
	if err := old.addOld(lock, 0); err != nil {
		return contents{}, err
	}
	if !lock.has("packages") {
		return old, nil
	}
	packages, err := lock.objects("packages")
	if err != nil {
		return contents{}, err
	}
	for at, p := range packages {
		_, name, installed := cutLast(at, "node_modules/")
		if !installed {
			continue
		}
		f, err := p.texts("name", "version", "resolved")
		if err != nil {
			return contents{}, err
		}
		if alien(p, npmFields) {
			out.doubt(name)
		}
		if p.has("link") && string(p["link"]) != "false" {
			if string(p["link"]) == "true" && f[0] == "" && f[1] == "" && !p.has("integrity") && !strings.Contains(f[2], ":") {
				out.folders = append(out.folders, f[2])
				continue
			}
			// A link is a folder and has none of these.
			out.doubt(name)
			out.add(npm, name, f[1])
		}
		if f[0] != "" {
			name = f[0]
		}
		out.addFrom(npm, name, f[1], npmOrigin(f[2]))
	}
	out.packages = append(out.packages, old.packages...)
	out.outside = append(out.outside, old.outside...)
	out.unclear = union(out.unclear, old.unclear)
	if old.limit != "" {
		out.limit = old.limit
	}
	out.mismatched = union(out.mismatched, old.mismatched)
	out.foreign = union(out.foreign, old.foreign)
	return out, nil
}

// addOld reads the form npm wrote before version 7, a package inside the one
// that needs it.
func (c *contents) addOld(in object, depth int) error {
	if depth > maxNested {
		return tooMuch(fmt.Sprintf("it is nested more than %d deep", maxNested))
	}
	deps, err := in.objects("dependencies")
	if err != nil {
		return err
	}
	for name, d := range deps {
		f, err := d.texts("version", "resolved")
		if err != nil {
			return err
		}
		version := f[0]
		if alien(d, npmFields) {
			c.doubt(name)
		}
		if alias, isAlias := strings.CutPrefix(version, "npm:"); isAlias {
			name, version, _ = cutLast(alias, "@")
		}
		switch folder, isFile := strings.CutPrefix(version, "file:"); {
		case isFile && !strings.HasSuffix(folder, ".tgz") && !strings.HasSuffix(folder, ".tar.gz"):
			c.folders = append(c.folders, folder)
		case strings.Contains(version, ":"):
			c.elsewhere(name, version)
		default:
			c.addFrom(npm, name, version, npmOrigin(f[1]))
		}
		if err := c.addOld(d, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// documents decodes every document of a YAML file, because pnpm writes more than
// one into its lockfile.
func documents[T any](raw []byte) ([]T, error) {
	var out []T
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var node yaml.Node
		err := dec.Decode(&node)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		// The decoder compares every key of a table with all the others.
		if search(&node) > pip.MaxSearch {
			return nil, tooMuch("a table in it has too many keys")
		}
		var doc T
		if err := node.Decode(&doc); err != nil {
			return nil, err
		}
		out = append(out, doc)
	}
}

// search is how many comparisons finding a repeated key takes. An alias is not
// followed: the decoder bounds those itself.
func search(n *yaml.Node) int {
	total := 0
	if n.Kind == yaml.MappingNode {
		total = len(n.Content) / 2 * len(n.Content) / 4
	}
	for _, c := range n.Content {
		total += search(c)
	}
	return total
}

// maxNested is how deep npm's old lockfile puts packages into each other. Each
// level is read once more for every level above it.
const maxNested = 30

// pnpmPackage reads the three spellings pnpm has used: name@1.0.0,
// /name@1.0.0(peer) and /name/1.0.0_peer. A package from git or a file has no
// number there and does not match.
var pnpmPackage = regexp.MustCompile(`^/?((?:@[^/@]+/)?[^/@]+)[@/](\d[^_(/:]*)`)

func parsePnpm(raw []byte) (contents, error) {
	docs, err := documents[struct {
		Version   any                  `yaml:"lockfileVersion"`
		Packages  map[string]pnpmEntry `yaml:"packages"`
		Snapshots map[string]yaml.Node `yaml:"snapshots"`
		Importers map[string]importer  `yaml:"importers"`
		importer  `yaml:",inline"`
	}](raw)
	if err != nil {
		return contents{}, err
	}
	if len(docs) == 0 {
		return contents{}, errors.New("it is empty")
	}
	var out contents
	recognised := false
	for _, lock := range docs {
		recognised = recognised || lock.Importers != nil || lock.Packages != nil || lock.needsAny()
		if lock.Version == nil {
			return contents{}, errors.New("it is not a pnpm lockfile")
		}
		needs := lock.needsAny()
		for _, i := range lock.Importers {
			needs = needs || i.needsAny()
		}
		if needs && len(lock.Packages) == 0 {
			return contents{}, errors.New("it needs packages and lists none")
		}
		// Peer snapshots describe uses of a resolution, not extra downloads.
		resolved := map[string]bool{}
		for id, p := range lock.Packages {
			out.addPnpm(id, p)
			if m := pnpmPackage.FindStringSubmatch(id); m != nil {
				resolved[m[1]+"@"+m[2]] = true
			}
		}
		for id := range lock.Snapshots {
			if m := pnpmPackage.FindStringSubmatch(id); m != nil && !resolved[m[1]+"@"+m[2]] {
				out.add(npm, m[1], m[2])
			}
		}
	}
	if !recognised {
		return contents{}, errors.New("it lists nothing")
	}
	return out, nil
}

type pnpmEntry struct {
	Name       string         `yaml:"name"`
	Version    string         `yaml:"version"`
	Resolution map[string]any `yaml:"resolution"`
	Rest       map[string]any `yaml:",inline"`
}

const (
	pnpmFields = `id engines cpu os libc hasBin deprecated dev optional requiresBuild prepare patched dependencies
	optionalDependencies transitivePeerDependencies peerDependencies peerDependenciesMeta bundledDependencies bundleDependencies`
	pnpmResolution = `integrity tarball type directory repo commit path registry gitHosted`
)

func (c *contents) addPnpm(id string, p pnpmEntry) {
	from := func(name string) string {
		s, _ := p.Resolution[name].(string)
		return s
	}
	name, version := id, ""
	m := pnpmPackage.FindStringSubmatch(id)
	if m != nil {
		name, version = m[1], m[2]
	}
	if alien(p.Rest, pnpmFields) || alien(p.Resolution, pnpmResolution) {
		c.doubt(name)
	}
	// pnpm installs under the entry's own name and version when it has them.
	if p.Name != "" || p.Version != "" {
		own := origin{name: p.Name, version: p.Version}
		if own.name == "" {
			own.name = name
		}
		if own.version == "" {
			own.version = version
		}
		if m != nil && !own.is(npm, name, version) {
			c.doubt(name)
			c.add(npm, own.name, own.version)
		}
	}
	folder := from("type") == "directory" || from("directory") != ""
	if folder {
		if m == nil && from("type") == "directory" && from("directory") != "" && len(p.Resolution) == 2 {
			c.folders = append(c.folders, from("directory"))
			return
		}
		c.doubt(name)
		if p.Name != "" && m == nil {
			c.add(npm, p.Name, p.Version)
		}
	}
	switch {
	case m == nil:
		c.elsewhere(id, from("commit"), from("tarball"))
	case from("type") != "" || from("repo") != "" || from("commit") != "":
		if !folder {
			c.doubt(name)
		}
		c.add(npm, name, version)
	default:
		c.addFrom(npm, name, version, npmOrigin(from("tarball")))
	}
}

// importer is what one project of a pnpm workspace asks for.
type importer struct {
	Dependencies map[string]yaml.Node `yaml:"dependencies"`
	Dev          map[string]yaml.Node `yaml:"devDependencies"`
	Optional     map[string]yaml.Node `yaml:"optionalDependencies"`
}

// needsAny reports whether it asks for anything that is not a folder.
func (i importer) needsAny() bool {
	for _, group := range []map[string]yaml.Node{i.Dependencies, i.Dev, i.Optional} {
		for _, n := range group {
			version := n.Value
			for k := 0; k+1 < len(n.Content); k += 2 {
				if n.Content[k].Value == "version" {
					version = n.Content[k+1].Value
				}
			}
			if !strings.HasPrefix(version, "link:") {
				return true
			}
		}
	}
	return false
}

func parseYarn(raw []byte) (contents, error) {
	text := strings.TrimPrefix(string(raw), "\ufeff")
	if !strings.Contains(text, "yarn lockfile v1") {
		return parseYarnBerry([]byte(text))
	}
	var out contents
	var names []string
	var version, resolved string
	open := false
	// doubt looks up what an entry said before it said something else.
	doubt := func(version string) {
		for _, name := range names {
			out.doubt(name)
			if version != "" {
				out.add(npm, name, version)
			}
			address, _, _ := strings.Cut(resolved, "#")
			if o := npmOrigin(address); o.name != "" {
				out.add(npm, o.name, o.version)
			}
		}
	}
	flush := func() error {
		if !open {
			return nil
		}
		if version == "" {
			return errors.New("an entry has no version")
		}
		for _, name := range names {
			// The fragment can be the revision of a Git dependency.
			at := npmOrigin(resolved)
			if strings.HasPrefix(resolved, "git") || strings.Contains(resolved, ".git#") {
				at = origin{unknown: true, raw: resolved}
			}
			out.addFrom(npm, name, version, at)
		}
		names, version, resolved, open = nil, "", "", false
		return nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(line); t == "" || t[0] == '#' {
			continue
		}
		words, indent, err := yarnWords(line)
		if err != nil {
			return contents{}, err
		}
		switch {
		case indent == 0:
			if err := flush(); err != nil {
				return contents{}, err
			}
			if words[len(words)-1] != ":" {
				return contents{}, errors.New("an entry is not one yarn writes")
			}
			open = true
			for _, spec := range words[:len(words)-1] {
				if spec == "," {
					continue
				}
				name := yarnName(spec)
				if name == "" {
					return contents{}, errors.New("an entry names no package")
				}
				names = append(names, name)
			}
			names = union(names, nil)
		case indent == 2 && len(words) == 2 && words[1] == ":":
			// The packages this one asks for, which have entries of their own.
		case indent == 2 && len(words) >= 2:
			// key value, or key: value.
			value := words[len(words)-1]
			if len(words) > 3 || (len(words) == 3 && words[1] != ":") {
				return contents{}, errors.New("a line is not one yarn writes")
			}
			switch words[0] {
			case "version":
				if version != "" && version != value {
					doubt(version)
				}
				version = value
			case "resolved":
				if resolved != "" && resolved != value {
					doubt(version)
				}
				resolved = value
			case "integrity", "uid", "registry":
			default:
				doubt(version)
			}
		case indent < 4:
			return contents{}, errors.New("a line is not one yarn writes")
		}
	}
	return out, flush()
}

// yarnWords splits a line of a yarn lockfile. Commas and colons are words of
// their own, except inside a word, and a quoted word is written as in JSON.
func yarnWords(line string) (words []string, indent int, err error) {
	for indent < len(line) && line[indent] == ' ' {
		indent++
	}
	rest := line[indent:]
	for rest != "" {
		switch c := rest[0]; {
		case c == ' ':
			rest = rest[1:]
		case c == '#':
			rest = ""
		case c == ',' || c == ':':
			words = append(words, rest[:1])
			rest = rest[1:]
		case c == '"':
			end := 1
			for end < len(rest) && (rest[end] != '"' || rest[end-1] == '\\') {
				end++
			}
			if end == len(rest) {
				return nil, 0, errors.New("a quote is left open")
			}
			var word string
			if err := json.Unmarshal([]byte(rest[:end+1]), &word); err != nil {
				return nil, 0, err
			}
			words = append(words, word)
			rest = rest[end+1:]
		case c < ' ':
			return nil, 0, errors.New("a line holds a character yarn does not write")
		default:
			end := strings.IndexAny(rest, ", ")
			if end < 0 {
				end = len(rest)
			}
			word := rest[:end]
			rest = rest[end:]
			if bare, ends := strings.CutSuffix(word, ":"); ends {
				words = append(words, bare, ":")
			} else {
				words = append(words, word)
			}
		}
	}
	if len(words) == 0 {
		return nil, 0, errors.New("a line holds no words")
	}
	return words, indent, nil
}

// yarnName is the package that name@range is about. The range can name another
// one, which is then what is installed.
func yarnName(spec string) string {
	i := strings.Index(spec[min(1, len(spec)):], "@")
	if i < 0 {
		return ""
	}
	if alias, isAlias := strings.CutPrefix(spec[i+2:], "npm:"); isAlias && strings.Contains(alias[min(1, len(alias)):], "@") {
		return yarnName(alias)
	}
	return spec[:i+1]
}

func parseYarnBerry(raw []byte) (contents, error) {
	docs, err := documents[map[string]struct {
		Version    string         `yaml:"version"`
		Resolution string         `yaml:"resolution"`
		Rest       map[string]any `yaml:",inline"`
	}](raw)
	if err != nil {
		return contents{}, err
	}
	if len(docs) != 1 || docs[0]["__metadata"].Version == "" {
		return contents{}, errors.New("it is not a yarn lockfile")
	}
	var out contents
	for id, p := range docs[0] {
		if id == "__metadata" {
			continue
		}
		before := len(out.packages)
		out.addLocator(p.Resolution, 0)
		name := yarnName(p.Resolution)
		if alien(p.Rest, `dependencies peerDependencies dependenciesMeta peerDependenciesMeta optionalDependencies bin
			checksum conditions languageName linkType`) {
			out.doubt(name)
		}
		// The version is said twice for a package that comes from the registry.
		if len(out.packages) > before && !(origin{name: name, version: p.Version}).is(npm, name, out.packages[before].version) {
			out.doubt(name)
			out.add(npm, name, p.Version)
		}
	}
	return out, nil
}

// addLocator reads name@protocol:place, which is how yarn names what it
// installed. A patched package is named by the one it was made from.
func (c *contents) addLocator(locator string, depth int) {
	i := strings.Index(locator[min(1, len(locator)):], "@")
	if i < 0 {
		c.elsewhere(locator)
		return
	}
	name, place := locator[:i+1], locator[i+2:]
	protocol, rest, _ := strings.Cut(place, ":")
	switch protocol {
	case "npm":
		version, params, _ := strings.Cut(rest, "::")
		q, err := url.ParseQuery(params)
		if err != nil {
			c.elsewhere(locator)
			return
		}
		c.addFrom(npm, name, version, npmOrigin(q.Get("__archiveUrl")))
	case "workspace", "portal", "link":
		rest, _, _ = strings.Cut(rest, "::")
		c.folders = append(c.folders, rest)
	case "patch":
		from, _, _ := strings.Cut(rest, "#")
		from, err := url.QueryUnescape(from)
		if err != nil || depth > 3 {
			c.elsewhere(locator)
			return
		}
		c.addLocator(from, depth+1)
	default:
		c.elsewhere(locator)
	}
}
