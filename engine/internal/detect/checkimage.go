package detect

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/check"
)

// The images a drafted check runs in when the project does not say which
// version it wants. They are the full images and not the slim ones, because a
// package without a ready made build needs a compiler to install.
const (
	defaultNodeMajor   = "24"
	defaultPythonMinor = "3.13"
)

var (
	nodeFromRe      = regexp.MustCompile(`(?im)^FROM\s+(?:--\S+\s+)*(?:docker\.io/)?(?:library/)?node:(\d+)`)
	pythonFromRe    = regexp.MustCompile(`(?im)^FROM\s+(?:--\S+\s+)*(?:docker\.io/)?(?:library/)?python:(3\.\d+)`)
	leadingMajorRe  = regexp.MustCompile(`^\s*v?(\d+)`)
	nodeTerm        = regexp.MustCompile(`^(>=|<=|>|<|=|\^|~)?v?([0-9]+)(\.(?:[xX*]|[0-9]+(?:\.[0-9]+)?))?$`)
	pythonVersionRe = regexp.MustCompile(`(?m)^\s*(3\.\d+)`)

	// pytestPinRe matches a requirement for pytest or for a plugin of it, which
	// brings pytest. lockedPytestRe matches pytest in a lockfile.
	pytestPinRe    = regexp.MustCompile(`(?im)^\s*pytest\b`)
	lockedPytestRe = regexp.MustCompile(`(?m)^name = "pytest"|"pytest": \{`)
)

// upwards calls look for dir and every directory above it, up to the root, and
// stops when look says so.
func upwards(dir string, look func(dir string) bool) {
	for d := dir; !look(d) && d != ""; {
		d = dirOf(d)
	}
}

// versionIn is the first version one of the files names, looking upwards.
func versionIn(r *Repo, dir string, files []string, res []*regexp.Regexp) string {
	version := ""
	upwards(dir, func(d string) bool {
		for i, name := range files {
			body, ok := r.ReadString(joinDir(d, name))
			if !ok {
				continue
			}
			if m := res[i].FindStringSubmatch(body); m != nil {
				version = m[1]
				return true
			}
		}
		return false
	})
	return version
}

// nodeImage is the image a Node project's scripts can run in.
func nodeImage(r *Repo, dir string, pkg packageJSON) string {
	major := versionIn(r, dir, []string{"Dockerfile", ".nvmrc", ".node-version"},
		[]*regexp.Regexp{nodeFromRe, leadingMajorRe, leadingMajorRe})
	engine := strings.TrimSpace(pkg.Engines["node"])
	if engine == "" {
		if major == "" {
			major = defaultNodeMajor
		}
		return "node:" + major
	}
	// Prefer a compatible project pin, then an explicit lower bound,
	// then the default. Never treat an upper bound as a requested tag.
	preferred := ""
	if m := nodeTerm.FindStringSubmatch(strings.Fields(engine)[0]); m != nil && m[1] == ">=" {
		preferred = m[2]
	}
	for _, tag := range []string{major, preferred, defaultNodeMajor, "22", "20", "26"} {
		switch tag {
		case "20", "22", "24", "26":
			if acceptsNode(engine, tag) {
				return "node:" + tag
			}
		}
	}
	return ""
}

// A floating tag can move within a major. Reject unsupported terms and
// narrower pins instead of guessing which patch the registry will serve.
func acceptsNode(engine, tag string) bool {
	n, _ := strconv.Atoi(tag)
	for _, branch := range strings.Split(engine, "||") {
		terms := strings.Fields(branch)
		ok := len(terms) != 0
		for _, term := range terms {
			if term == "*" {
				continue
			}
			m := nodeTerm.FindStringSubmatch(term)
			if m == nil {
				ok = false
				break
			}
			bound, err := strconv.Atoi(m[2])
			if err != nil {
				return false
			}
			minor := strings.TrimPrefix(m[3], ".")
			whole := minor == "" || minor == "x" || minor == "X" || minor == "*"
			switch m[1] {
			case "<":
				ok = n < bound
			case "<=":
				ok = n < bound || n == bound && whole
			case ">":
				ok = n > bound
			case ">=", "^":
				// Conservative lower bounds for the floating tags. For
				// newer requirements prefer another allowed major.
				floor := map[int]int{20: 19, 22: 12, 24: 0, 26: 0}
				minorNumber, patch, _ := strings.Cut(minor, ".")
				v, err := strconv.Atoi(minorNumber)
				fits := whole || err == nil && (v < floor[n] || v == floor[n] && (patch == "" || patch == "0"))
				ok = n == bound && fits || m[1] == ">=" && n > bound
			default:
				ok = n == bound && whole
			}
			if !ok {
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// pythonImage is the image a project's pytest can run in, or empty when no
// lockfile or requirements file names pytest. It looks where the check runner
// does: the nearest directory that has either kind of file. A lockfile too
// large to read is trusted.
func pythonImage(r *Repo, dir string) string {
	named := false
	upwards(dir, func(d string) bool {
		for _, name := range check.PythonLockfiles {
			if r.Exists(joinDir(d, name)) {
				body, ok := r.ReadString(joinDir(d, name))
				named = !ok || lockedPytestRe.MatchString(body)
				return true
			}
		}
		found := false
		for _, name := range check.PythonRequirements {
			if body, ok := r.ReadString(joinDir(d, name)); ok {
				found = true
				named = named || pytestPinRe.MatchString(body)
			}
		}
		return found
	})
	if !named {
		return ""
	}
	minor := versionIn(r, dir, []string{".python-version", "Dockerfile"}, []*regexp.Regexp{pythonVersionRe, pythonFromRe})
	if minor == "" {
		minor = defaultPythonMinor
	}
	return "python:" + minor
}
