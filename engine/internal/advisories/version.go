package advisories

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
)

// version is a version in a form that can be compared with another, whatever ecosystem
// they come from. ok is false when the text is not a version, and nothing may
// be concluded from comparing one of those.
type version struct {
	ok bool
	// epoch comes from Python and is zero everywhere else.
	epoch   int
	release []string
	// phase orders what comes before a release, the release, and after it.
	phase []part
	local []part
}

// part is one piece of a version after the release numbers. rank decides first,
// then the number, then the text.
type part struct {
	rank   int
	number string
	text   string
}

func parseVersion(eco, s string) version {
	if eco == pypi {
		return parsePython(s)
	}
	// IsValid also accepts Go's shorthand v1 and v1.2. Neither is an
	// exact release in a lockfile or an advisory.
	full := "v" + strings.TrimPrefix(strings.TrimSpace(s), "v")
	core, _, _ := strings.Cut(full, "-")
	core, _, _ = strings.Cut(core, "+")
	if strings.Count(core, ".") != 2 || !semver.IsValid(full) {
		return version{}
	}
	return parseSemver(full)
}

// highest stands for every number a version can have in a place that was left out.
const highest = "999999999"

// complete gives a version of one or two numbers its missing ones, and takes off
// the zeros before a number. Any other text stays as it is.
func complete(s, missing string) string {
	numbers := strings.Split(s, ".")
	if len(numbers) > 3 {
		return s
	}
	for i, n := range numbers {
		if !isNumber(n) {
			return s
		}
		if numbers[i] = strings.TrimLeft(n, "0"); numbers[i] == "" {
			numbers[i] = "0"
		}
	}
	for len(numbers) < 3 {
		numbers = append(numbers, missing)
	}
	return strings.Join(numbers, ".")
}

// parseSemver reads the versions npm and Go use.
func parseSemver(s string) version {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	s, _, _ = strings.Cut(s, "+")
	core, pre, isPre := strings.Cut(s, "-")
	v := version{ok: true}
	for _, n := range strings.Split(core, ".") {
		if !isNumber(n) {
			return version{}
		}
		v.release = append(v.release, n)
	}
	if len(v.release) > 3 {
		return version{}
	}
	if !isPre {
		v.phase = []part{{rank: rankRelease}}
		return v
	}
	for _, id := range strings.Split(pre, ".") {
		switch {
		case id == "":
			return version{}
		case isNumber(id):
			v.phase = append(v.phase, part{rank: rankPre, number: id})
		default:
			// Text comes after a number, so it gets the next rank.
			v.phase = append(v.phase, part{rank: rankPre + 1, text: id})
		}
	}
	return v
}

// The order of what can follow the release numbers. A version that ends sooner
// is compared as if it had rankEnd there.
const (
	rankDev = iota
	rankEnd
	rankPre
	rankText
	rankRelease
	rankPost
)

// pythonVersion is the form PEP 440 allows, with the spellings it says to accept.
var pythonVersion = regexp.MustCompile(`^v?(?:(\d+)!)?(\d+(?:\.\d+)*)` +
	`(?:[-_.]?(alpha|a|beta|b|preview|pre|c|rc)[-_.]?(\d*))?` +
	`(?:-(\d+)|[-_.]?(post|rev|r)[-_.]?(\d*))?` +
	`(?:[-_.]?(dev)[-_.]?(\d*))?` +
	`(?:\+([a-z0-9]+(?:[-_.][a-z0-9]+)*))?$`)

func parsePython(s string) version {
	m := pythonVersion.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return version{}
	}
	v := version{ok: true, release: strings.Split(m[2], ".")}
	if m[1] != "" {
		epoch, err := strconv.Atoi(m[1])
		if err != nil {
			return version{}
		}
		v.epoch = epoch
	}
	pre, post, dev := m[3], m[5] != "" || m[6] != "", m[8] != ""
	switch {
	case pre != "":
		// The first letter orders them: a, b, then c and rc and pre, which are
		// three spellings of a release candidate.
		letter := pre[:1]
		if letter != "a" && letter != "b" {
			letter = "c"
		}
		v.phase = append(v.phase, part{rank: rankText, text: letter, number: m[4]})
	case dev && !post:
		// 1.0.dev1 comes before 1.0a1.
		v.phase = append(v.phase, part{rank: rankDev})
	default:
		v.phase = append(v.phase, part{rank: rankRelease})
	}
	if post {
		v.phase = append(v.phase, part{rank: rankPost, number: m[5] + m[7]})
	} else {
		v.phase = append(v.phase, part{rank: rankEnd})
	}
	if dev {
		v.phase = append(v.phase, part{rank: rankDev, number: m[9]})
	} else {
		v.phase = append(v.phase, part{rank: rankPost})
	}
	for _, id := range strings.FieldsFunc(m[10], func(r rune) bool { return strings.ContainsRune("-_.", r) }) {
		if isNumber(id) {
			v.local = append(v.local, part{rank: rankPost, number: id})
		} else {
			v.local = append(v.local, part{rank: rankText, text: id})
		}
	}
	return v
}

func isNumber(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// compare orders two versions of one ecosystem, both of which are ok.
func compare(a, b version) int {
	if a.epoch != b.epoch {
		return sign(a.epoch - b.epoch)
	}
	for i := range max(len(a.release), len(b.release)) {
		if c := compareNumbers(at(a.release, i), at(b.release, i)); c != 0 {
			return c
		}
	}
	if c := compareParts(a.phase, b.phase); c != 0 {
		return c
	}
	return compareParts(a.local, b.local)
}

func compareParts(a, b []part) int {
	for i := range max(len(a), len(b)) {
		x, y := part{rank: rankEnd}, part{rank: rankEnd}
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x.rank != y.rank {
			return sign(x.rank - y.rank)
		}
		if c := strings.Compare(x.text, y.text); c != 0 {
			return c
		}
		if c := compareNumbers(x.number, y.number); c != 0 {
			return c
		}
	}
	return 0
}

// compareNumbers compares digits of any length, because a date and a commit
// time written together do not have to fit an integer.
func compareNumbers(a, b string) int {
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	if len(a) != len(b) {
		return sign(len(a) - len(b))
	}
	return strings.Compare(a, b)
}

func at(s []string, i int) string {
	if i < len(s) {
		return s[i]
	}
	return ""
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}
