package coverage

import (
	"strings"

	"github.com/antifailure/antifailure/engine/internal/urlshape"
)

// This file is the observed side: given a request a test run actually made, which
// inventory route did it land on? The answer is what lets a run say "N of M
// routes exercised", so it has to agree with how Next resolves a request, not
// with a looser idea of which patterns could match it.

// Matches reports whether this route answers a request with the given method to
// the concrete path. It says yes to every route that could take the request, and
// Match is the function that chooses between them.
func (r Route) Matches(method, concretePath string) bool {
	segs, ok := requestSegments(concretePath)
	return ok && r.matchesSegments(method, segs)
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
	pat := splitPattern(r.Pattern)
	// Next takes a catch-all only as the final segment of a route. A catch-all in
	// any other place matches nothing, rather than guessing where it would end.
	for i, seg := range pat {
		if k := segmentKindOf(seg); (k == segCatchAll || k == segOptionalCatchAll) && i != len(pat)-1 {
			return false
		}
	}
	return matchSegments(pat, segs)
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
	segs, ok := requestSegments(concretePath)
	if !ok {
		return nil
	}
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
// segments. A catch-all takes a run of one or more segments, and an optional
// catch-all takes a run of zero or more, which is what the search tries. The
// answer for each (pattern index, segment index) pair is computed once and
// remembered, so a pattern with several catch-alls costs a few hundred steps
// rather than one step per way the segments could be split.
func matchSegments(pat, segs []string) bool {
	m := &segMatcher{pat: pat, segs: segs, memo: make([]int8, (len(pat)+1)*(len(segs)+1))}
	return m.match(0, 0)
}

// segMatcher holds the memo for matchSegments. memo is indexed by pattern index
// times the segment count plus one, and holds 0 for not yet computed, 1 for a
// match and 2 for no match.
type segMatcher struct {
	pat  []string
	segs []string
	memo []int8
}

// match reports whether pat[i:] takes segs[j:].
func (m *segMatcher) match(i, j int) bool {
	if i == len(m.pat) {
		return j == len(m.segs)
	}
	key := i*(len(m.segs)+1) + j
	switch m.memo[key] {
	case 1:
		return true
	case 2:
		return false
	}
	ok := m.step(i, j)
	if ok {
		m.memo[key] = 1
	} else {
		m.memo[key] = 2
	}
	return ok
}

// step is one state of match, without the memo.
func (m *segMatcher) step(i, j int) bool {
	seg := m.pat[i]
	switch segmentKindOf(seg) {
	case segStatic:
		// A :token segment never matches a static name. It stands for a value an
		// application minted, which no fixed route names.
		return j < len(m.segs) && m.segs[j] == seg && m.segs[j] != urlshape.TokenSegment && m.match(i+1, j+1)
	case segDynamic:
		return j < len(m.segs) && m.segs[j] != "" && m.match(i+1, j+1)
	case segCatchAll:
		return m.run(i, j, 1)
	case segOptionalCatchAll:
		return m.match(i+1, j) || m.run(i, j, 1)
	}
	return false
}

// run tries a catch-all at pattern index i taking the segments from j on, for
// every length from min upward that is made of non-empty segments.
func (m *segMatcher) run(i, j, min int) bool {
	for k := j + min; k <= len(m.segs) && m.segs[k-1] != ""; k++ {
		if m.match(i+1, k) {
			return true
		}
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

// Limits on a request the matcher will read. A longer path matches no route,
// and it is still reported as observed, so an oversized request never costs more
// than these bounds in time or memory.
const (
	maxRequestSegments = 64
	maxRequestBytes    = 2048
)

// concreteSegments is the segments of a request path. It strips the scheme and
// host, the query string and the fragment, and a trailing slash, so
// "https://example.com/posts/42/?tab=1" is the same request as "/posts/42". An
// empty segment in the middle, as in "/posts//42", is kept: no pattern segment
// accepts an empty string, so such a request matches nothing rather than
// matching by accident.
func concreteSegments(raw string) []string {
	segs, _ := requestSegments(raw)
	return segs
}

// requestSegments is concreteSegments with the limits applied. The second result
// is false when the path is over a limit, and then no route takes the request.
//
// The query and the fragment are cut first, so a question mark or a hash inside
// them can never be read as the start of a host. What is left is a path when it
// begins with a single slash. A value that begins with two slashes is
// protocol-relative: its first segment is a host, which is dropped. A value
// that carries a scheme and "://" is absolute, and its host is dropped the same
// way. Anything else is taken as a path as written.
func requestSegments(raw string) ([]string, bool) {
	p := raw
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	switch {
	case strings.HasPrefix(p, "//"):
		p = hostlessPath(p[2:])
	case !strings.HasPrefix(p, "/"):
		if i := strings.Index(p, "://"); i > 0 && validScheme(p[:i]) {
			p = hostlessPath(p[i+3:])
		}
	}
	p = strings.TrimRight(p, "/")
	p = strings.TrimPrefix(p, "/")
	if len(p) > maxRequestBytes {
		return nil, false
	}
	if p == "" {
		return nil, true
	}
	segs := strings.Split(p, "/")
	if len(segs) > maxRequestSegments {
		return nil, false
	}
	return segs, true
}

// hostlessPath is what follows the host in "host/rest". The host ends at the
// first slash, and a host with no path after it is the root.
func hostlessPath(afterSlashes string) string {
	if j := strings.IndexByte(afterSlashes, '/'); j >= 0 {
		return afterSlashes[j:]
	}
	return "/"
}

// validScheme reports whether s is a URI scheme: a letter, then letters, digits,
// plus, dot or dash.
func validScheme(s string) bool {
	for i, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case i > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.'):
		default:
			return false
		}
	}
	return s != ""
}
