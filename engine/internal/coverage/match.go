package coverage

import "strings"

// This file is the observed side: given a request a test run actually made, which
// inventory route did it land on? The answer is what lets a run say "N of M
// routes exercised", so it has to agree with how Next resolves a request, not
// with a looser idea of which patterns could match it.

// Matches reports whether this route answers a request with the given method to
// the concrete path. It says yes to every route that could take the request, and
// Match is the function that chooses between them.
func (r Route) Matches(method, concretePath string) bool {
	return r.matchesSegments(method, concreteSegments(concretePath))
}

// matchesSegments is Matches on a path already split into segments. Match splits
// the request once and asks every route, so the split is not repeated per route.
func (r Route) matchesSegments(method string, segs []string) bool {
	if r.Method != MethodANY && r.Method != method {
		return false
	}
	// A process cron's pattern is "cron:<name>", not a path. No request can reach
	// it, and without this guard a request for "/cron:<name>" would match it.
	if !strings.HasPrefix(r.Pattern, "/") {
		return false
	}
	return matchSegments(splitPattern(r.Pattern), segs)
}

// Match returns the index in routes of the one route a request to concretePath
// with method lands on, or nil when no route takes it.
//
// Several routes can take one request: /posts/new and /posts/[id] both take
// /posts/new. Next resolves that to the most specific route, and Match does the
// same. A static segment beats a dynamic one, a dynamic one beats a catch-all,
// and a catch-all beats an optional catch-all. The comparison goes segment by
// segment from the left, so the first place two routes differ decides it.
//
// Two routes that are equally specific are settled in this order: a route that
// names the method beats one that accepts every method, a route that is not a
// cron beats one that is (a platform cron calls the same path the handler
// serves, and the request is the handler's), and then the earlier index wins so
// the answer does not depend on map order.
func Match(routes []Route, method, concretePath string) []int {
	segs := concreteSegments(concretePath)
	best := -1
	var bestSpec []int
	for i, r := range routes {
		if !r.matchesSegments(method, segs) {
			continue
		}
		spec := patternSpec(r.Pattern)
		if best < 0 {
			best, bestSpec = i, spec
			continue
		}
		switch c := compareSpec(spec, bestSpec); {
		case c > 0:
			best, bestSpec = i, spec
		case c == 0 && preferredOver(r, routes[best]):
			best, bestSpec = i, spec
		}
	}
	if best < 0 {
		return nil
	}
	return []int{best}
}

// preferredOver reports whether a beats b when both match with equal
// specificity. See Match for the order.
func preferredOver(a, b Route) bool {
	if (a.Method != MethodANY) != (b.Method != MethodANY) {
		return a.Method != MethodANY
	}
	return a.Kind != KindCron && b.Kind == KindCron
}

// Segment kinds, in the order Next prefers them. A larger rank is more specific.
const (
	rankOptionalCatchAll = 0
	rankCatchAll         = 1
	rankDynamic          = 2
	rankStatic           = 3
	// rankAbsent is what a position beyond the end of a pattern counts as. A
	// route that stops here is more specific than one that continues into an
	// optional catch-all, so /shop is preferred to /shop/[[...slug]] for "/shop".
	rankAbsent = 4
)

// segmentRank is how specific one pattern segment is.
func segmentRank(seg string) int {
	switch segmentKindOf(seg) {
	case segOptionalCatchAll:
		return rankOptionalCatchAll
	case segCatchAll:
		return rankCatchAll
	case segDynamic:
		return rankDynamic
	default:
		return rankStatic
	}
}

// patternSpec is the per-segment rank of a pattern, which is what Match compares.
func patternSpec(pattern string) []int {
	segs := splitPattern(pattern)
	spec := make([]int, len(segs))
	for i, s := range segs {
		spec[i] = segmentRank(s)
	}
	return spec
}

// compareSpec compares two specificity vectors from the left. It returns a
// positive number when a is more specific, negative when b is, and zero when
// they are equal. Positions past the end of a vector count as rankAbsent.
func compareSpec(a, b []int) int {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		ra, rb := rankAbsent, rankAbsent
		if i < len(a) {
			ra = a[i]
		}
		if i < len(b) {
			rb = b[i]
		}
		if ra != rb {
			return ra - rb
		}
	}
	return 0
}

// segmentKind is what a pattern segment is.
type segmentKind int

const (
	segStatic segmentKind = iota
	segDynamic
	segCatchAll
	segOptionalCatchAll
)

// segmentKindOf classifies a pattern segment. The optional form is tested first,
// because [[...slug]] also begins with a bracket.
func segmentKindOf(seg string) segmentKind {
	switch {
	case strings.HasPrefix(seg, "[[...") && strings.HasSuffix(seg, "]]"):
		return segOptionalCatchAll
	case strings.HasPrefix(seg, "[...") && strings.HasSuffix(seg, "]"):
		return segCatchAll
	case len(seg) > 2 && strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]"):
		return segDynamic
	default:
		return segStatic
	}
}

// matchSegments reports whether a pattern, already split, takes the request's
// segments. It tries every way a catch-all can take a run of segments, which is
// what makes an optional catch-all match zero of them. The patterns involved are
// a handful of segments long, so the search is cheap.
func matchSegments(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	switch segmentKindOf(pat[0]) {
	case segStatic:
		return len(segs) > 0 && segs[0] == pat[0] && matchSegments(pat[1:], segs[1:])
	case segDynamic:
		return len(segs) > 0 && segs[0] != "" && matchSegments(pat[1:], segs[1:])
	case segCatchAll:
		for k := 1; k <= len(segs) && segs[k-1] != ""; k++ {
			if matchSegments(pat[1:], segs[k:]) {
				return true
			}
		}
		return false
	case segOptionalCatchAll:
		if matchSegments(pat[1:], segs) {
			return true
		}
		for k := 1; k <= len(segs) && segs[k-1] != ""; k++ {
			if matchSegments(pat[1:], segs[k:]) {
				return true
			}
		}
		return false
	}
	return false
}

// splitPattern is the segments of a pattern. The root pattern has none.
func splitPattern(pattern string) []string {
	p := strings.TrimPrefix(pattern, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

// concreteSegments is the segments of a request path. It strips the scheme and
// host, the query string and the fragment, and a trailing slash, so
// "https://example.com/posts/42/?tab=1" is the same request as "/posts/42". An
// empty segment in the middle, as in "/posts//42", is kept: no pattern segment
// accepts an empty string, so such a request matches nothing rather than
// matching by accident.
func concreteSegments(raw string) []string {
	p := raw
	if i := strings.Index(p, "://"); i >= 0 {
		rest := p[i+3:]
		if j := strings.IndexAny(rest, "/?#"); j >= 0 {
			p = rest[j:]
		} else {
			p = "/"
		}
	}
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.TrimRight(p, "/")
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}
