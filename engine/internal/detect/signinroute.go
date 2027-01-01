package detect

import (
	"path"
	"sort"
	"strings"
)

// SignInRoute returns the web route of the application's sign in page, or ""
// when it cannot tell.
//
// (a) If evidence is a page file (not under an api directory):
//   - Next.js app router file under app/ or src/app/ named page.(tsx|jsx|ts|js):
//     route = directories after app/, with route groups "(name)" removed;
//     any dynamic segment "[x]" makes the answer "" for that candidate.
//   - Next.js pages router under pages/ or src/pages/: path without extension
//     and without a trailing "/index", not under pages/api.
//   - SvelteKit src/routes/**/+page.svelte likewise.
//
// (b) Otherwise probe every page file of those three shapes in the repo (use
// r.WithExtension for .tsx .jsx .ts .js .svelte and filter by file name),
// compute each route, keep those whose LAST segment is one of login, signin,
// sign-in, sign_in, log-in, and choose the shortest, then alphabetical.
//
// (c) Return "" when nothing qualifies.
//
// Paths in node_modules and any path containing "/test" or ".test." are ignored.
func SignInRoute(r *Repo, evidence string) string {
	if evidence != "" {
		if route := routeFromEvidence(r, evidence); route != "" {
			return route
		}
	}
	return probeAllPageFiles(r)
}

// routeFromEvidence computes the route from a specific evidence file if it is
// a page file (not under an api directory). Returns "" if the route's last
// segment is not a recognized sign-in segment.
func routeFromEvidence(r *Repo, evidence string) string {
	if strings.Contains(evidence, "node_modules/") ||
		strings.Contains(evidence, "/test") ||
		strings.Contains(evidence, ".test.") {
		return ""
	}
	// Not a page file if under an api directory
	if strings.Contains(evidence, "/api/") {
		return ""
	}
	route := pageRoute(evidence)
	if isSignInSegment(lastSegment(route)) {
		return route
	}
	return ""
}

// Only a file router tells us which pages exist without running the app.
func startPage(r *Repo, dir string) string {
	if r == nil || r.Truncated() {
		return "/"
	}
	var best string
	for _, file := range r.Files() {
		if dir != "" && dir != "." {
			var ok bool
			file, ok = strings.CutPrefix(file, dir+"/")
			if !ok {
				continue
			}
		}
		switch path.Ext(file) {
		case ".tsx", ".jsx", ".ts", ".js", ".svelte":
		default:
			continue
		}
		if isTestPath(file) || strings.Contains(file, "/_") {
			continue
		}
		route := pageRoute(file)
		local := strings.TrimPrefix(file, "src/")
		if route == "/" || strings.HasPrefix(local, "app/[[...") || strings.HasPrefix(local, "pages/[[...") {
			return "/"
		}
		if route == "" || route == "/404" || route == "/500" || len(route) > 512 ||
			strings.ContainsAny(route, "[]?#\\@") || !showable(route) {
			continue
		}
		if best == "" || len(route) < len(best) || len(route) == len(best) && route < best {
			best = route
		}
	}
	if best == "" {
		return "/"
	}
	return best
}

func pageRoute(evidence string) string {
	var route string
	// Next.js app router
	if strings.HasPrefix(evidence, "app/") || strings.HasPrefix(evidence, "src/app/") {
		route = routeFromNextAppRouter(evidence)
	}
	// Next.js pages router
	if (strings.HasPrefix(evidence, "pages/") || strings.HasPrefix(evidence, "src/pages/")) && !strings.Contains(evidence, "/api/") {
		route = routeFromNextPagesRouter(evidence)
	}
	// SvelteKit
	if strings.HasPrefix(evidence, "src/routes/") && strings.HasSuffix(evidence, "+page.svelte") {
		route = routeFromSvelteKit(evidence)
	}
	return route
}

// routeFromNextAppRouter extracts the route from a Next.js app router page file.
func routeFromNextAppRouter(p string) string {
	// Remove "app/" or "src/app/" prefix
	var rest string
	if strings.HasPrefix(p, "src/app/") {
		rest = strings.TrimPrefix(p, "src/app/")
	} else {
		rest = strings.TrimPrefix(p, "app/")
	}
	// Must end with page.(tsx|jsx|ts|js)
	switch path.Base(rest) {
	case "page.tsx", "page.jsx", "page.ts", "page.js":
	default:
		return ""
	}
	// Remove the page.tsx/js/etc suffix
	dir := path.Dir(rest)
	if dir == "." {
		dir = ""
	}
	// Split by "/" and process each segment
	segments := strings.Split(dir, "/")
	var routeSegments []string
	for _, seg := range segments {
		if seg == "" {
			continue
		}
		// Route group: (name) -> skip
		if strings.HasPrefix(seg, "(") && strings.HasSuffix(seg, ")") {
			continue
		}
		// Dynamic segment: [x] -> invalid candidate
		if strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]") {
			return ""
		}
		routeSegments = append(routeSegments, seg)
	}
	if len(routeSegments) == 0 {
		return "/"
	}
	return "/" + strings.Join(routeSegments, "/")
}

// routeFromNextPagesRouter extracts the route from a Next.js pages router file.
func routeFromNextPagesRouter(p string) string {
	// Remove "pages/" or "src/pages/" prefix
	var rest string
	if strings.HasPrefix(p, "src/pages/") {
		rest = strings.TrimPrefix(p, "src/pages/")
	} else {
		rest = strings.TrimPrefix(p, "pages/")
	}
	// Not under pages/api
	if strings.HasPrefix(rest, "api/") {
		return ""
	}
	// Remove extension
	rest = strings.TrimSuffix(rest, ".tsx")
	rest = strings.TrimSuffix(rest, ".jsx")
	rest = strings.TrimSuffix(rest, ".ts")
	rest = strings.TrimSuffix(rest, ".js")
	// Remove trailing /index
	if rest == "index" {
		return "/"
	}
	rest = strings.TrimSuffix(rest, "/index")
	// Dynamic segment check
	segments := strings.Split(rest, "/")
	for _, seg := range segments {
		if strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]") {
			return ""
		}
	}
	return "/" + rest
}

// routeFromSvelteKit extracts the route from a SvelteKit +page.svelte file.
func routeFromSvelteKit(p string) string {
	// Remove "src/routes/" prefix
	rest := strings.TrimPrefix(p, "src/routes/")
	// Must end with +page.svelte
	if !strings.HasSuffix(rest, "+page.svelte") {
		return ""
	}
	// Remove the +page.svelte suffix
	dir := strings.TrimSuffix(rest, "+page.svelte")
	dir = strings.TrimSuffix(dir, "/")
	if dir == "" {
		return "/"
	}
	// Split by "/" and process each segment
	segments := strings.Split(dir, "/")
	var routeSegments []string
	for _, seg := range segments {
		if seg == "" {
			continue
		}
		// Route group: (name) -> skip
		if strings.HasPrefix(seg, "(") && strings.HasSuffix(seg, ")") {
			continue
		}
		// Dynamic segment: [x] -> invalid candidate
		if strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]") {
			return ""
		}
		routeSegments = append(routeSegments, seg)
	}
	if len(routeSegments) == 0 {
		return "/"
	}
	return "/" + strings.Join(routeSegments, "/")
}

// probeAllPageFiles scans all page files in the repo and returns the best
// matching sign-in route.
func probeAllPageFiles(r *Repo) string {
	candidates := map[string]bool{}
	extensions := []string{".tsx", ".jsx", ".ts", ".js", ".svelte"}

	for _, ext := range extensions {
		for _, p := range r.WithExtension(ext) {
			if strings.Contains(p, "node_modules/") ||
				strings.Contains(p, "/test") ||
				strings.Contains(p, ".test.") {
				continue
			}
			route := pageRoute(p)
			if route == "" {
				continue
			}
			// Check if last segment matches sign-in keywords
			lastSeg := lastSegment(route)
			if isSignInSegment(lastSeg) {
				candidates[route] = true
			}
		}
	}

	if len(candidates) == 0 {
		return ""
	}

	// Choose shortest, then alphabetical
	var routes []string
	for route := range candidates {
		routes = append(routes, route)
	}
	sort.Slice(routes, func(i, j int) bool {
		if len(routes[i]) != len(routes[j]) {
			return len(routes[i]) < len(routes[j])
		}
		return routes[i] < routes[j]
	})
	return routes[0]
}

func lastSegment(route string) string {
	route = strings.Trim(route, "/")
	if route == "" {
		return ""
	}
	parts := strings.Split(route, "/")
	return parts[len(parts)-1]
}

var signInSegments = map[string]bool{
	"login":   true,
	"signin":  true,
	"sign-in": true,
	"sign_in": true,
	"log-in":  true,
}

func isSignInSegment(seg string) bool {
	return signInSegments[seg]
}
