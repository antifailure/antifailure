package advisories

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
)

// pkg is one package at one version, by the name its registry knows it by.
type pkg struct{ ecosystem, name, version string }

func (p pkg) key() key { return key{p.ecosystem, p.name} }

// contents is what a lockfile says. Everything in a lockfile ends in one of
// these, or the file is refused: a package that is dropped without a word is one
// nobody looked at in a report that reads as if somebody had.
type contents struct {
	packages []pkg
	// loose are packages named without an exact version.
	loose []string
	// foreign is how many come from git, a file or a download. Which code that
	// is, no advisory says.
	foreign int
	// mismatched are packages whose address is of another package or version
	// than the entry says. The address is what gets installed.
	mismatched []string
	// unclear are entries that say two things, or carry a field their format does
	// not have. Which of the two a tool believes is its own affair, and changes
	// between versions, so every name and version is looked up and the file does
	// not count as read in full.
	unclear []string
	// partial is why the file does not list everything that gets installed.
	partial string
	// folders are packages that are a folder. One inside the repository is the
	// project's own code.
	folders []string
	// includes is the other files a requirements file names.
	includes []include
}

type include struct {
	file string
	// constraint is a file that limits versions and installs nothing itself.
	constraint bool
}

func (c *contents) add(eco, name, version string) {
	if strings.TrimSpace(name) == "" {
		c.unclear = append(c.unclear, "an entry without a name")
	}
	c.packages = append(c.packages, pkg{eco, normalName(eco, name), strings.TrimSpace(version)})
}

// addFrom adds a package that says where it is downloaded from.
func (c *contents) addFrom(eco, name, version string, at origin) {
	c.add(eco, name, version)
	switch {
	case at.unknown:
		c.foreign++
	case at.name != "" && !at.is(eco, name, version):
		// What is installed is what the address says, so that is looked up too.
		c.add(eco, at.name, at.version)
		c.mismatched = append(c.mismatched, name)
	}
}

// doubt records an entry that contradicts itself.
func (c *contents) doubt(name string) {
	if !slices.Contains(c.unclear, name) {
		c.unclear = append(c.unclear, name)
	}
}

// telling are the fields that say what a package is or where it comes from, in
// any of the formats.
var telling = strings.Fields(`name version source resolution resolved registry index url tarball sdist wheels files file
	path directory editable virtual link type git hg svn bzr vcs repo archive packages package id`)

// alien reports whether an entry has a telling field that its format does not
// have, or has it in another case. Any other new field is let through: the tools
// add one now and then, and it cannot hide a package here, because an entry is
// looked up by its name and version unless its own format says it is elsewhere.
func alien[V any](entry map[string]V, fields string) bool {
	known := strings.Fields(fields)
	for k := range entry {
		if !slices.Contains(known, k) && slices.Contains(telling, strings.ToLower(k)) {
			return true
		}
	}
	return false
}

// origin is the package an address is of.
type origin struct {
	name, version string
	// unknown is an address that does not say.
	unknown bool
}

func (o origin) is(eco, name, version string) bool {
	if normalName(eco, o.name) != normalName(eco, name) {
		return false
	}
	a, b := parseVersion(eco, o.version), parseVersion(eco, version)
	return o.version == version || (a.ok && b.ok && compare(a, b) == 0)
}

type parser func([]byte) (contents, error)

// parserFor returns how to read a file, or nil when it is not a lockfile.
func parserFor(file string) parser {
	base := path.Base(file)
	switch base {
	case "package-lock.json", "npm-shrinkwrap.json":
		return parsePackageLock
	case "pnpm-lock.yaml":
		return parsePnpm
	case "yarn.lock":
		return parseYarn
	case "go.mod":
		return parseGoMod
	case "poetry.lock", "uv.lock", "pdm.lock":
		return pythonFormats[strings.TrimSuffix(base, ".lock")].parse
	case "Pipfile.lock":
		return parsePipfile
	}
	switch {
	case strings.HasPrefix(base, "pylock.") && strings.HasSuffix(base, ".toml"):
		return pythonFormats["pylock"].parse
	case strings.HasSuffix(base, ".txt") &&
		(strings.Contains(base, "requirements") || path.Base(path.Dir(file)) == "requirements"):
		return parseRequirements
	}
	return nil
}

// unsupported are the lockfiles this check knows and cannot read, so that the
// report says so instead of staying silent about them.
var unsupported = map[string]bool{
	"bun.lock": true, "bun.lockb": true, "Cargo.lock": true, "Gemfile.lock": true,
	"composer.lock": true, "gradle.lockfile": true, "packages.lock.json": true,
	"mix.lock": true, "pubspec.lock": true, "Package.resolved": true,
}

// aside reports whether a path is in a folder that holds other people's code or
// the input of a test, neither of which is installed from its lockfile.
func aside(file string) bool {
	for _, dir := range strings.Split(path.Dir(file), "/") {
		switch dir {
		case "node_modules", "vendor", "testdata", "fixtures", "__fixtures__":
			return true
		}
	}
	return false
}

var separators = regexp.MustCompile(`[-_.]+`)

// normalName is the one spelling of a name. Only Python treats several as equal.
func normalName(eco, name string) string {
	name = strings.TrimSpace(name)
	if eco == pypi {
		return strings.ToLower(separators.ReplaceAllString(name, "-"))
	}
	return name
}

func cutLast(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}

// parseGoMod reads go.mod and not go.sum, which also lists versions that were
// looked at and not used. A version raised by a go.work file is not seen.
func parseGoMod(raw []byte) (contents, error) {
	file, err := modfile.Parse("go.mod", raw, nil)
	if err != nil {
		return contents{}, err
	}
	if file.Module == nil {
		return contents{}, errors.New("it names no module")
	}
	var out contents
	if len(file.Require) > 0 && (file.Go == nil || compare(parseSemver(file.Go.Version), parseSemver("1.17")) < 0) {
		out.partial = "it is written for a Go version before 1.17, which does not list the modules that other modules need"
	}
	for _, r := range file.Require {
		used := r.Mod
		for _, to := range file.Replace {
			if to.Old.Path == r.Mod.Path && (to.Old.Version == "" && used == r.Mod || to.Old.Version == r.Mod.Version) {
				used = to.New
			}
		}
		if used.Version == "" {
			out.folders = append(out.folders, used.Path)
			continue
		}
		out.add(golang, used.Path, used.Version)
	}
	return out, nil
}
