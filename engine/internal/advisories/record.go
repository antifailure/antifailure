package advisories

import (
	"encoding/json"
	"slices"
	"strings"
)

// record is the part of an OSV advisory this check reads.
type record struct {
	ID        string     `json:"id"`
	Aliases   []string   `json:"aliases"`
	Withdrawn string     `json:"withdrawn"`
	Summary   string     `json:"summary"`
	Affected  []affected `json:"affected"`
	Database  struct {
		Severity any `json:"severity"`
	} `json:"database_specific"`
}

type affected struct {
	Package struct {
		Ecosystem string `json:"ecosystem"`
		Name      string `json:"name"`
	} `json:"package"`
	Versions  []string        `json:"versions"`
	Ranges    []affectedRange `json:"ranges"`
	Ecosystem struct {
		// Custom is where the Go database puts a range written in versions the
		// module never published, beside an ordinary range that then says every
		// version is affected.
		Custom []affectedRange `json:"custom_ranges"`
	} `json:"ecosystem_specific"`
	Database struct {
		// LastKnown is where GitHub puts the upper end of a range that has no
		// fix. Without it the range reads as every later version.
		LastKnown string `json:"last_known_affected_version_range"`
	} `json:"database_specific"`
}

// UnmarshalJSON also completes the versions people wrote short. The advisories of
// npm say 13.0 and 2026.04.1, which are no exact versions, and npm reads them as
// 13.0.0 and 2026.4.1. As the last affected one, 1.3 is every 1.3.
func (a *affected) UnmarshalJSON(raw []byte) error {
	type plain affected
	if err := json.Unmarshal(raw, (*plain)(a)); err != nil || a.Package.Ecosystem != npm {
		return err
	}
	for _, r := range a.Ranges {
		for i, e := range r.Events {
			if e.Introduced != "0" {
				e.Introduced = complete(e.Introduced, "0")
			}
			e.Fixed, e.LastAffected = complete(e.Fixed, "0"), complete(e.LastAffected, highest)
			r.Events[i] = e
		}
	}
	if op, end, found := strings.Cut(a.Database.LastKnown, " "); found && op == "<=" {
		a.Database.LastKnown = op + " " + complete(end, highest)
	} else if found {
		a.Database.LastKnown = op + " " + complete(end, "0")
	}
	return nil
}

type affectedRange struct {
	Type   string  `json:"type"`
	Events []event `json:"events"`
}

type event struct {
	Introduced   string `json:"introduced"`
	Fixed        string `json:"fixed"`
	LastAffected string `json:"last_affected"`
}

// severity is the word the source gives, in lower case, or nothing.
func (r *record) severity() string {
	s, _ := r.Database.Severity.(string)
	return strings.ToLower(s)
}

// names is every name the advisory goes by.
func (r *record) names() []string { return append([]string{r.ID}, r.Aliases...) }

// covers reports whether the advisory is about this version, and the first
// version that fixes it when there is one.
func (r *record) covers(p pkg) (hit bool, fixed string) {
	v := parseVersion(p.ecosystem, p.version)
	for _, a := range r.Affected {
		if a.Package.Ecosystem != p.ecosystem || normalName(p.ecosystem, a.Package.Name) != p.name {
			continue
		}
		listed := slices.ContainsFunc(a.Versions, func(s string) bool {
			other := parseVersion(p.ecosystem, s)
			return s == p.version || (v.ok && other.ok && compare(v, other) == 0)
		})
		in, fix := false, ""
		if v.ok {
			in, fix = a.contains(p.ecosystem, v)
		}
		if listed || in {
			hit = true
			if fixed == "" {
				fixed = fix
			}
		}
	}
	return hit, fixed
}

func (a affected) contains(eco string, v version) (bool, string) {
	for _, r := range a.bounds(eco, v) {
		// Without a bound that cannot be read, the range would reach further than
		// it does. Nearly every such record lists its versions, and the list answers.
		if r.Type == "GIT" || !r.readable(eco) {
			continue
		}
		if in, fixed := r.contains(eco, v); in && (fixed != "" || !a.pastLastKnown(eco, v)) {
			return true, fixed
		}
	}
	return false, ""
}

// bounds picks the ranges to use. The Go database says "every version" when the
// real bounds are in versions the module never published as such, and writes
// those beside it. They cannot place a version that is only a date and a commit.
func (a affected) bounds(eco string, v version) []affectedRange {
	unreleased := strings.Trim(strings.Join(v.release, ""), "0") == ""
	if len(a.Ecosystem.Custom) == 0 || unreleased {
		return a.Ranges
	}
	for _, r := range a.Ranges {
		if len(r.Events) != 1 || r.Events[0].Introduced != "0" {
			return a.Ranges
		}
	}
	for _, r := range a.Ecosystem.Custom {
		if !r.readable(eco) {
			return a.Ranges
		}
	}
	return a.Ecosystem.Custom
}

// pastLastKnown reports whether v is above the end GitHub wrote beside a range
// that has no fix.
func (a affected) pastLastKnown(eco string, v version) bool {
	op, end, found := strings.Cut(a.Database.LastKnown, " ")
	limit := parseVersion(eco, end)
	if !found || !limit.ok {
		return false
	}
	c := compare(v, limit)
	return (op == "<=" && c > 0) || (op == "<" && c >= 0)
}

// readable reports whether every version in the range can be compared.
func (r affectedRange) readable(eco string) bool {
	if r.Type != "SEMVER" && r.Type != "ECOSYSTEM" {
		return false
	}
	introduced := false
	for _, e := range r.Events {
		if e.Introduced != "" && (e.Fixed != "" || e.LastAffected != "") || e.Fixed != "" && e.LastAffected != "" {
			return false
		}
		if e.Introduced != "" {
			introduced = true
		}
		if e.Introduced == "0" {
			continue
		}
		if !parseVersion(eco, e.at()).ok {
			return false
		}
	}
	return introduced
}

func (e event) at() string { return e.Introduced + e.Fixed + e.LastAffected }

// contains walks the events in version order. Each one switches the answer for
// the versions from there on.
func (r affectedRange) contains(eco string, v version) (in bool, fixed string) {
	type point struct {
		event
		v version
	}
	var points []point
	for _, e := range r.Events {
		// "0" is before every version there is, which 0.0.0 is not: a Go module
		// without a release has versions such as 0.0.0-20200220183623-bac4c82f6975.
		if e.Introduced == "0" {
			in = true
			continue
		}
		points = append(points, point{event: e, v: parseVersion(eco, e.at())})
	}
	slices.SortStableFunc(points, func(a, b point) int { return compare(a.v, b.v) })
	for _, p := range points {
		c := compare(v, p.v)
		switch {
		case p.Introduced != "" && c >= 0:
			in = true
		case p.Fixed != "" && c >= 0, p.LastAffected != "" && c > 0:
			in = false
		case p.Fixed != "" && in:
			return true, p.Fixed
		}
	}
	return in, ""
}

// singleRange permits an open ended upgrade recommendation only for
// one interval with a fix. Other records can reintroduce the problem.
func (r *record) singleRange() bool {
	if len(r.Affected) != 1 {
		return false
	}
	a := r.Affected[0]
	return len(a.Ranges) == 1 && len(a.Ranges[0].Events) == 2 && len(a.Ecosystem.Custom) == 0 && len(a.Versions) == 0
}
