package coverage

import (
	"fmt"
	"math"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/urlshape"
)

// This file is the report side: an inventory and what a run touched, combined
// into one honest statement about how many of the application's routes were
// exercised. Every number here is a claim about the routes the source declares,
// and every claim is qualified in the output. A report never says the routes
// were tested well, and it never says the list is complete, because a detector
// can only see the frameworks it knows.

// Visit is one thing a run did that touched a route. Source says where the touch
// came from: "workflow:<name>", "exploration:<goal>", "load" or "cron:<name>".
// Observed is true when the run actually reached the route: a page was visited,
// a request was recorded, a load request was sent, or a cron fired. Observed is
// false when the route was only declared, which is the case for a workflow's
// start_path. A declared route is a pointer at where a workflow begins, not a
// claim that the workflow got there.
type Visit struct {
	Source   string `json:"source,omitempty"`
	Method   string `json:"method"`
	Path     string `json:"path"`
	Observed bool   `json:"observed"`
}

// ProfileRoute is one line of production traffic: the requests a deployed
// application received for one method and path. The path may be concrete
// (/posts/123), brace style (/posts/{id}) or colon style (/posts/:id). Each
// dynamic segment is read as a wildcard so that the line lands on the route the
// production request would have reached.
type ProfileRoute struct {
	Method   string `json:"method"`
	Path     string `json:"path"`
	Requests int64  `json:"requests,omitempty"`
}

// Options tunes a report. Profile is optional. When it is empty, or when no
// line of it matches the inventory, the report ranks untouched routes by kind
// and pattern instead of by how much production traffic they carry. ProfileNote
// says why there is no profile, such as a profile that is stale or missing, and
// it is echoed into the report's notes so a reader sees the reason. MinRatio is
// the smallest acceptable Exercised/Total ratio, and zero means no minimum.
type Options struct {
	Profile     []ProfileRoute
	ProfileNote string
	MinRatio    float64
}

// Status is how a run touched one route.
type Status string

const (
	// StatusExercised means the run reached the route at least once. This is
	// the only status that means the route was actually run.
	StatusExercised Status = "exercised"
	// StatusTargeted means only a declared visit points at the route. A
	// workflow's start path is the usual case. The route may or may not be
	// reachable from there, so it is not counted as exercised.
	StatusTargeted Status = "targeted"
	// StatusUntouched means no visit, observed or declared, reached the route.
	StatusUntouched Status = "untouched"
)

// RouteStatus is one inventory route with what the run did to it. Route is
// embedded so the JSON form carries the route's fields at the top level.
type RouteStatus struct {
	Route
	// Status is how the run touched the route.
	Status Status `json:"status"`
	// By lists the distinct sources that touched the route. Sources that
	// observed it come first, each group sorted, and a source that both
	// declared and observed the route is listed once, in the observed group.
	By []string `json:"by,omitempty"`
	// Share is the fraction of production requests the matched profile routes
	// carry that land on this route. It is zero when there is no profile.
	Share float64 `json:"share,omitempty"`
	// Requests is the production request count that landed on this route.
	Requests int64 `json:"requests,omitempty"`
}

// KindTotals counts routes of one kind by how the run touched them.
type KindTotals struct {
	Kind      Kind `json:"kind"`
	Total     int  `json:"total"`
	Exercised int  `json:"exercised"`
	Targeted  int  `json:"targeted"`
	Untouched int  `json:"untouched"`
}

// Report is the coverage of one inventory by one run.
//
// Ratio is Exercised/Total. It is zero when Total is zero, and a zero ratio
// with Total zero means the inventory was empty, not that nothing was covered.
// BelowMinimum is true only when a minimum was set, the inventory is not empty
// and the ratio is strictly less than the minimum. A ratio equal to the minimum
// passes.
type Report struct {
	Total     int     `json:"total"`
	Exercised int     `json:"exercised"`
	Targeted  int     `json:"targeted"`
	Untouched int     `json:"untouched"`
	Ratio     float64 `json:"ratio"`
	// ByKind holds one entry for each of page, api and cron that has routes, in
	// that order.
	ByKind []KindTotals `json:"by_kind"`
	// Routes holds every inventory route. Untouched routes come first, then
	// targeted, then exercised. Within each group, when a profile is used, the
	// routes with the largest production Share come first. Otherwise, and for
	// ties, routes are ordered by kind, then pattern, then method.
	Routes []RouteStatus `json:"routes"`
	// UnmatchedObserved lists up to 20 distinct method and path strings that
	// were observed and matched no inventory route, sorted. Static assets are
	// not in this list and are not counted.
	UnmatchedObserved []string `json:"unmatched_observed,omitempty"`
	// UnmatchedObservedCount is the number of distinct unmatched method and
	// path strings, which may be larger than len(UnmatchedObserved).
	UnmatchedObservedCount int `json:"unmatched_observed_count"`
	// ProfileUsed is true when at least one profile line matched an inventory
	// route, so production traffic shaped the ordering.
	ProfileUsed bool `json:"profile_used,omitempty"`
	// ProfileUnmatched counts profile lines that matched no inventory route.
	ProfileUnmatched int `json:"profile_unmatched,omitempty"`
	// Detected names the detectors that found their framework. It is copied from
	// the inventory.
	Detected []string `json:"detected,omitempty"`
	// Notes are the inventory's notes, then the profile note, then any note the
	// report itself needs, such as an empty inventory or unmatched profile lines.
	Notes []string `json:"notes,omitempty"`
	// MinRatio is the minimum the caller asked for, copied from the options.
	MinRatio float64 `json:"min_ratio"`
	// BelowMinimum is true when MinRatio is set, the inventory is not empty and
	// Ratio is strictly below MinRatio.
	BelowMinimum bool `json:"below_minimum"`
}

// maxUnmatchedObserved caps how many unmatched observations are kept in the
// report. The count is kept in full, so a reader sees the size of the gap even
// when only a sample is listed.
const maxUnmatchedObserved = 20

// Compute combines an inventory, the visits a run made and an optional
// production profile into a Report. It never panics on empty input: no routes
// gives a report with Total zero and a note saying no ratio can be stated, and
// no visits gives a report where every route is untouched.
//
// Visits are matched with Match, so a visit may carry a scheme, host and query
// string. A visit with an empty method is treated as GET, because a page
// navigation is a GET. A visit that is observed and matches no route is counted
// in UnmatchedObserved, unless its path is a static asset such as /_next/ output,
// a script or a stylesheet, which is not an application route and is dropped
// before counting.
//
// Profile lines are matched after their dynamic segments are turned into
// literal "_" segments, which every dynamic route accepts. A route's Share is its
// requests divided by the requests of all matched profile lines, so the shares
// describe the traffic the inventory can see.
func Compute(inv Inventory, visits []Visit, opts Options) Report {
	routes := inv.Routes
	n := len(routes)
	// A run opens the address of one service, so a page of the same name in another
	// one was not opened by it. A scheduled job is started wherever it lives.
	match := func(method, path string) []int {
		var here []int
		for _, i := range Match(routes, method, path) {
			if s := routes[i].Service; s == "" || inv.Opened == "" || s == inv.Opened || routes[i].Kind == KindCron {
				here = append(here, i)
			}
		}
		return here
	}

	observed := make([]map[string]bool, n)
	declared := make([]map[string]bool, n)
	unmatched := map[string]bool{}
	for _, v := range visits {
		method := normMethod(v.Method)
		// A visit's address is reduced before anything else sees it, so a scheme,
		// a host, a query value or a minted segment never reaches the report.
		path := ReducePath(v.Path)
		if path == "" {
			continue
		}
		idx := match(method, path)
		if len(idx) == 0 {
			if v.Observed && !isStaticAsset(path) {
				unmatched[Sanitize(method+" "+displayPath(path))] = true
			}
			continue
		}
		if v.Observed {
			addSource(&observed[idx[0]], v.Source)
		} else {
			addSource(&declared[idx[0]], v.Source)
		}
	}

	requests := make([]int64, n)
	var profileTotal int64
	matchedLines := 0
	profileUnmatched := 0
	for _, p := range opts.Profile {
		idx := Match(routes, normMethod(p.Method), profileTemplate(p.Path))
		if len(idx) == 0 {
			profileUnmatched++
			continue
		}
		matchedLines++
		requests[idx[0]] += p.Requests
		profileTotal += p.Requests
	}
	profileUsed := matchedLines > 0

	statuses := make([]RouteStatus, n)
	for i, r := range routes {
		rs := RouteStatus{Route: r, Status: StatusUntouched, Requests: requests[i]}
		if profileTotal > 0 {
			rs.Share = float64(requests[i]) / float64(profileTotal)
		}
		switch {
		case len(observed[i]) > 0:
			rs.Status = StatusExercised
		case len(declared[i]) > 0:
			rs.Status = StatusTargeted
		}
		rs.By = sourcesFor(observed[i], declared[i])
		statuses[i] = rs
	}
	sort.SliceStable(statuses, func(a, b int) bool {
		x, y := statuses[a], statuses[b]
		if rx, ry := statusRank(x.Status), statusRank(y.Status); rx != ry {
			return rx < ry
		}
		if profileUsed && x.Share != y.Share {
			return x.Share > y.Share
		}
		if kx, ky := kindRank(x.Kind), kindRank(y.Kind); kx != ky {
			return kx < ky
		}
		if x.Pattern != y.Pattern {
			return x.Pattern < y.Pattern
		}
		if x.Method != y.Method {
			return x.Method < y.Method
		}
		return x.Source < y.Source
	})

	// by_kind is always a JSON array, even when no kind has routes.
	rep := Report{ByKind: []KindTotals{}}
	rep.Total = n
	for _, rs := range statuses {
		switch rs.Status {
		case StatusExercised:
			rep.Exercised++
		case StatusTargeted:
			rep.Targeted++
		default:
			rep.Untouched++
		}
	}
	if n > 0 {
		rep.Ratio = float64(rep.Exercised) / float64(n)
	}
	for _, k := range reportKinds {
		kt := KindTotals{Kind: k}
		for _, rs := range statuses {
			if rs.Kind != k {
				continue
			}
			kt.Total++
			switch rs.Status {
			case StatusExercised:
				kt.Exercised++
			case StatusTargeted:
				kt.Targeted++
			default:
				kt.Untouched++
			}
		}
		if kt.Total > 0 {
			rep.ByKind = append(rep.ByKind, kt)
		}
	}
	rep.Routes = statuses

	keys := make([]string, 0, len(unmatched))
	for k := range unmatched {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rep.UnmatchedObservedCount = len(keys)
	if len(keys) > maxUnmatchedObserved {
		keys = keys[:maxUnmatchedObserved]
	}
	if len(keys) > 0 {
		rep.UnmatchedObserved = keys
	}

	rep.ProfileUsed = profileUsed
	rep.ProfileUnmatched = profileUnmatched
	rep.Detected = append([]string(nil), inv.Detected...)

	notes := append([]string(nil), inv.Notes...)
	if opts.ProfileNote != "" {
		notes = append(notes, opts.ProfileNote)
	}
	if n == 0 {
		notes = append(notes, "the inventory is empty, so no coverage ratio can be stated")
	}
	if profileUnmatched > 0 {
		notes = append(notes, fmt.Sprintf("%d production route(s) matched no route in the inventory, so their requests are left out of the shares", profileUnmatched))
	}
	for i := range notes {
		notes[i] = Sanitize(notes[i])
	}
	rep.Notes = notes

	rep.MinRatio = opts.MinRatio
	rep.BelowMinimum = opts.MinRatio > 0 && n > 0 && rep.Ratio < opts.MinRatio
	return rep
}

// reportKinds is the order kinds appear in the report.
var reportKinds = []Kind{KindPage, KindAPI, KindCron}

// kindRank orders kinds the way the report shows them. An unknown kind sorts
// after every known one.
func kindRank(k Kind) int {
	for i, known := range reportKinds {
		if k == known {
			return i
		}
	}
	return len(reportKinds)
}

// statusRank orders routes for the report: untouched first, then targeted, then
// exercised, so the work still to do is at the top.
func statusRank(s Status) int {
	switch s {
	case StatusUntouched:
		return 0
	case StatusTargeted:
		return 1
	default:
		return 2
	}
}

// normMethod is the method of a visit or profile line. An empty method is GET.
func normMethod(m string) string {
	m = strings.ToUpper(strings.TrimSpace(m))
	if m == "" {
		return "GET"
	}
	return m
}

// addSource records one source in a set, creating the set on first use.
func addSource(set *map[string]bool, source string) {
	if *set == nil {
		*set = map[string]bool{}
	}
	(*set)[source] = true
}

// sourcesFor lists the distinct sources that touched a route, observed sources
// first. Each group is sorted, and a source that both observed and declared the
// route appears once, in the observed group.
func sourcesFor(observed, declared map[string]bool) []string {
	var out []string
	for s := range observed {
		out = append(out, s)
	}
	sort.Strings(out)
	var only []string
	for s := range declared {
		if !observed[s] {
			only = append(only, s)
		}
	}
	sort.Strings(only)
	return append(out, only...)
}

// ReducePath is the one form a request address takes once it enters a report:
// the shape urlshape keeps (path with minted segments as ":token", and query
// parameter names only, no values and no fragment), with the scheme and host
// removed. It returns "" for an address that cannot be read, and such an address
// records nothing.
func ReducePath(raw string) string {
	reduced := urlshape.Reduce(raw)
	if reduced == "" {
		return ""
	}
	u, err := url.Parse(reduced)
	if err != nil {
		return ""
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	return path
}

// displayPath is the request path with its query removed and no trailing slash,
// in the form an inventory pattern would use. It is what the report shows for
// an observation. The input is one ReducePath already made.
func displayPath(reduced string) string {
	p := reduced
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/"
	}
	return p
}

// profileTemplate turns a production path into a path Match can take. A segment
// written as {id} or :id is a dynamic value in production, so it becomes the
// literal segment "_". Every dynamic route accepts a non-empty segment, so the
// line lands on the route that production would have served. A static route
// with the same segment is not affected, because "_" is not a static name the
// application uses.
func profileTemplate(raw string) string {
	segs := concreteSegments(raw)
	for i, s := range segs {
		if (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) || strings.HasPrefix(s, ":") {
			segs[i] = "_"
		}
	}
	if len(segs) == 0 {
		return "/"
	}
	return "/" + strings.Join(segs, "/")
}

// isStaticAsset reports whether a path is a file the browser fetches alongside a
// page rather than an application route: framework build output under /_next/,
// the favicon, and scripts, stylesheets, source maps, images and fonts. These are
// filtered out of UnmatchedObserved, so a page's assets never read as a gap in
// the application's routes.
func isStaticAsset(raw string) bool {
	p := strings.ToLower(displayPath(raw))
	if strings.HasPrefix(p, "/_next/") || p == "/favicon.ico" {
		return true
	}
	switch ext := path.Ext(p); ext {
	case ".js", ".css", ".map", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico":
		return true
	default:
		return strings.HasPrefix(ext, ".woff")
	}
}

// summaryLine is the first line of the report: the exercised count, the total,
// the percentage, and how many routes only a declared start path points at.
func (r Report) summaryLine() string {
	line := fmt.Sprintf("%d of %d routes exercised", r.Exercised, r.Total)
	if r.Total > 0 {
		line += fmt.Sprintf(" (%d%%)", int(math.Round(r.Ratio*100)))
	}
	if r.Targeted > 0 {
		line += fmt.Sprintf(", %d only targeted by a workflow's start path", r.Targeted)
	}
	return line
}

// honestyLine ends every rendering. It is fixed on purpose: the report counts
// what was reached and says nothing more than that.
const honestyLine = "This counts routes the run reached out of the routes found in the source. It does not say the routes were tested well, and routes that no detector can see are not counted."

// plural is the count with the noun that goes with it, such as "1 route" or
// "3 routes".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// kindLabel is the heading a kind is shown under.
func kindLabel(k Kind) string {
	switch k {
	case KindPage:
		return "Pages"
	case KindAPI:
		return "API"
	case KindCron:
		return "Cron"
	default:
		return string(k)
	}
}

// routeLabel is a route as one reader-facing line, such as "GET /posts/[id]",
// with its production share when there is one.
func routeLabel(rs RouteStatus) string {
	s := rs.Method + " " + rs.Pattern
	if rs.Share > 0 {
		s += fmt.Sprintf(" (%.1f%% of production requests)", rs.Share*100)
	}
	return Sanitize(s)
}

// mdRouteLabel is routeLabel for a Markdown list item: the method and pattern
// are a code span, and the share stays plain text after it.
func mdRouteLabel(rs RouteStatus) string {
	s := mdCode(rs.Method + " " + rs.Pattern)
	if rs.Share > 0 {
		s += fmt.Sprintf(" (%.1f%% of production requests)", rs.Share*100)
	}
	return s
}

// mdCodeList shows each item as its own code span, joined with commas.
func mdCodeList(items []string) string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, mdCode(it))
	}
	return strings.Join(out, ", ")
}

// routesWith returns the routes that have the given status, in report order.
func (r Report) routesWith(s Status) []RouteStatus {
	var out []RouteStatus
	for _, rs := range r.Routes {
		if rs.Status == s {
			out = append(out, rs)
		}
	}
	return out
}

// routesOfKind filters a list of routes to one kind.
func routesOfKind(list []RouteStatus, k Kind) []RouteStatus {
	var out []RouteStatus
	for _, rs := range list {
		if rs.Kind == k {
			out = append(out, rs)
		}
	}
	return out
}

// capped returns how many of n items a cap of max shows, and how many are left
// over. A cap of zero or less shows everything.
func capped(n, max int) (shown, more int) {
	if max <= 0 || n <= max {
		return n, 0
	}
	return max, n - max
}

// Markdown renders the report for a pull request comment. maxPerKind caps each
// kind's list of untouched routes and of covered routes. A value of zero or less
// shows every route. It returns the empty string only when the inventory is
// empty and there are no notes, because then there is nothing to say.
func (r Report) Markdown(maxPerKind int) string {
	if r.Total == 0 && len(r.Notes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Route coverage\n\n")
	b.WriteString(r.summaryLine() + "\n")

	if len(r.ByKind) > 0 {
		b.WriteString("\n| Kind | Routes | Exercised | Targeted | Untouched |\n")
		b.WriteString("| --- | --- | --- | --- | --- |\n")
		for _, k := range r.ByKind {
			fmt.Fprintf(&b, "| %s | %d | %d | %d | %d |\n", mdText(kindLabel(k.Kind)), k.Total, k.Exercised, k.Targeted, k.Untouched)
		}
	}

	untouched := r.routesWith(StatusUntouched)
	if len(untouched) > 0 {
		b.WriteString("\n### Not exercised\n")
		for _, k := range reportKinds {
			list := routesOfKind(untouched, k)
			if len(list) == 0 {
				continue
			}
			fmt.Fprintf(&b, "\n**%s**\n\n", mdText(kindLabel(k)))
			shown, more := capped(len(list), maxPerKind)
			for _, rs := range list[:shown] {
				b.WriteString("- " + mdRouteLabel(rs) + "\n")
			}
			if more > 0 {
				fmt.Fprintf(&b, "- and %d more\n", more)
			}
		}
	}

	exercised := r.routesWith(StatusExercised)
	if len(exercised) > 0 {
		b.WriteString("\n### Covered by\n")
		for _, k := range reportKinds {
			list := routesOfKind(exercised, k)
			if len(list) == 0 {
				continue
			}
			fmt.Fprintf(&b, "\n**%s**\n\n", mdText(kindLabel(k)))
			shown, more := capped(len(list), maxPerKind)
			for _, rs := range list[:shown] {
				b.WriteString("- " + mdCode(rs.Method+" "+rs.Pattern) + ": " + mdCodeList(rs.By) + "\n")
			}
			if more > 0 {
				fmt.Fprintf(&b, "- and %d more\n", more)
			}
		}
	}

	if r.UnmatchedObservedCount > 0 {
		b.WriteString("\n### Observed but not in the inventory\n\n")
		fmt.Fprintf(&b, "%d distinct request(s) reached a path no route in the source takes:\n\n", r.UnmatchedObservedCount)
		for _, u := range r.UnmatchedObserved {
			b.WriteString("- " + mdCode(u) + "\n")
		}
		if more := r.UnmatchedObservedCount - len(r.UnmatchedObserved); more > 0 {
			fmt.Fprintf(&b, "- and %d more\n", more)
		}
	}

	if len(r.Notes) > 0 {
		b.WriteString("\n### Notes\n\n")
		for _, n := range r.Notes {
			b.WriteString("- " + mdText(n) + "\n")
		}
	}

	b.WriteString("\n" + honestyLine + "\n")
	return b.String()
}

// Text renders the same facts as Markdown for a terminal: plain indented lines
// with no markdown syntax. maxPerKind caps the same lists, and zero or less
// shows everything. It returns the empty string under the same condition as
// Markdown.
func (r Report) Text(maxPerKind int) string {
	if r.Total == 0 && len(r.Notes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Route coverage\n")
	b.WriteString("  " + r.summaryLine() + "\n")

	for _, k := range r.ByKind {
		fmt.Fprintf(&b, "  %s: %s, %d exercised, %d targeted, %d untouched\n", kindLabel(k.Kind), plural(k.Total, "route", "routes"), k.Exercised, k.Targeted, k.Untouched)
	}

	untouched := r.routesWith(StatusUntouched)
	if len(untouched) > 0 {
		b.WriteString("\n  Not exercised:\n")
		for _, k := range reportKinds {
			list := routesOfKind(untouched, k)
			if len(list) == 0 {
				continue
			}
			b.WriteString("    " + kindLabel(k) + "\n")
			shown, more := capped(len(list), maxPerKind)
			for _, rs := range list[:shown] {
				b.WriteString("      " + routeLabel(rs) + "\n")
			}
			if more > 0 {
				fmt.Fprintf(&b, "      and %d more\n", more)
			}
		}
	}

	exercised := r.routesWith(StatusExercised)
	if len(exercised) > 0 {
		b.WriteString("\n  Covered by:\n")
		for _, k := range reportKinds {
			list := routesOfKind(exercised, k)
			if len(list) == 0 {
				continue
			}
			b.WriteString("    " + kindLabel(k) + "\n")
			shown, more := capped(len(list), maxPerKind)
			for _, rs := range list[:shown] {
				b.WriteString("      " + Sanitize(rs.Method+" "+rs.Pattern+": "+strings.Join(rs.By, ", ")) + "\n")
			}
			if more > 0 {
				fmt.Fprintf(&b, "      and %d more\n", more)
			}
		}
	}

	if r.UnmatchedObservedCount > 0 {
		fmt.Fprintf(&b, "\n  Observed but not in the inventory (%d distinct):\n", r.UnmatchedObservedCount)
		for _, u := range r.UnmatchedObserved {
			b.WriteString("    " + Sanitize(u) + "\n")
		}
		if more := r.UnmatchedObservedCount - len(r.UnmatchedObserved); more > 0 {
			fmt.Fprintf(&b, "    and %d more\n", more)
		}
	}

	if len(r.Notes) > 0 {
		b.WriteString("\n  Notes:\n")
		for _, n := range r.Notes {
			b.WriteString("    - " + Sanitize(n) + "\n")
		}
	}

	b.WriteString("\n" + honestyLine + "\n")
	return b.String()
}
