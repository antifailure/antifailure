package detect

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// WebhookRouteAnalyzer reads the route a provider posts its webhooks to from
// the code that checks the provider's signature.
//
// The catalog guesses a path such as /api/webhooks/stripe for every Stripe
// application. Applications serve it wherever their author put it, and the
// one place that cannot be guessed is the handler that verifies the signature:
// it is the code that receives the event. A route read from there replaces
// the guess, and the guess stays for an application whose verifier this
// analyzer cannot find.
type WebhookRouteAnalyzer struct{}

// Name identifies the analyzer.
func (*WebhookRouteAnalyzer) Name() string { return "webhookroute" }

// webhookVerifiers maps a catalog provider to the text its verifier contains,
// lowercased. A file counts only when that text appears in code and not in a
// comment, because a comment that mentions a header describes a route without
// serving it.
//
// Only providers the catalog gives a WebhookPath are looked up. For any other
// provider a detected route would change nothing, and the entries GitHub and
// Resend would need are absent from the catalog.
var webhookVerifiers = map[string][]string{
	"Stripe": {"stripe-signature", "webhooks.constructevent(", "constructeventasync("},
}

// Analyze reports every route whose file verifies a provider's signature.
func (a *WebhookRouteAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	var out []Finding
	scanned := 0
	for _, p := range r.Files() {
		if scanned >= maxSourceFiles {
			break
		}
		if !hasAnySuffix(p, sourceExtensions) || isExamplePath(p) || isTestPath(p) || !isAppSourcePath(p) {
			continue
		}
		body, ok := r.ReadString(p)
		if !ok {
			continue
		}
		scanned++
		lines := uncommentedLines(body)
		for _, provider := range webhookProviders() {
			if !verifiesSignature(lines, webhookVerifiers[provider]) {
				continue
			}
			for _, route := range webhookRoutesIn(p, lines, provider) {
				out = append(out, Finding{
					Kind: KindWebhookRoute, Subject: provider, Value: route,
					Confidence: High, Evidence: p,
					Detail: fmt.Sprintf("%s verifies a %s signature, so it is the handler %s posts to at %s.",
						p, provider, provider, route),
					Extra: map[string]string{"provider": provider},
				})
			}
		}
	}
	return out, nil
}

// webhookProviders lists the catalog providers that have both a webhook path
// to replace and a verifier to look for, in catalog order.
func webhookProviders() []string {
	var out []string
	for _, tp := range thirdParties {
		if tp.WebhookPath == "" {
			continue
		}
		if _, ok := webhookVerifiers[tp.Name]; ok {
			out = append(out, tp.Name)
		}
	}
	return out
}

// verifiesSignature reports whether the code (comments already removed) holds
// one of the verifier's markers. Matching is case insensitive, because header
// names are, and the markers are stored lowercased.
func verifiesSignature(lines []string, markers []string) bool {
	text := strings.ToLower(strings.Join(lines, "\n"))
	for _, m := range markers {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

// webhookRoutesIn returns the routes a verifying file serves, sorted and
// without repeats. A file can serve one route from its location and any number
// from explicit registrations.
func webhookRoutesIn(file string, lines []string, provider string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(route string) {
		if route != "" && !seen[route] {
			seen[route] = true
			out = append(out, route)
		}
	}
	add(frameworkRouteOf(file))
	for _, route := range registeredPostRoutes(lines, provider) {
		add(route)
	}
	sort.Strings(out)
	return out
}

// frameworkRouteOf is the route a Next.js file serves by its location: an app
// router route.ts or a pages router file under pages/api. Anything else is
// not served by its path, and returns "".
//
// Both shapes reuse the sign in route reader, because the rules for route
// groups, dynamic segments and index files are the same. The app router reader
// only accepts page files, so the route file is named as its page for the
// call; the pages reader refuses the api directory, so the api prefix is
// removed for the call and put back after.
func frameworkRouteOf(file string) string {
	if isAppRouterFile(file) {
		return routeFromNextAppRouter(path.Join(path.Dir(file), "page"+path.Ext(file)))
	}
	for _, root := range []string{"pages/", "src/pages/"} {
		if !strings.HasPrefix(file, root+"api/") {
			continue
		}
		rest := strings.TrimPrefix(file, root+"api/")
		sub := routeFromNextPagesRouter("pages/" + rest)
		if sub == "" {
			return ""
		}
		if sub == "/" {
			return "/api"
		}
		return "/api" + sub
	}
	return ""
}

// isAppRouterFile reports whether a file is an app router route handler. The
// extensions are the ones the page reader accepts, so a route file in any
// other language is not read as one.
func isAppRouterFile(file string) bool {
	if !strings.HasPrefix(file, "app/") && !strings.HasPrefix(file, "src/app/") {
		return false
	}
	switch path.Base(file) {
	case "route.ts", "route.tsx", "route.js", "route.jsx":
		return true
	}
	return false
}

// postRouteRe matches the literal path of a POST registration in Express,
// Fastify and their relatives: app.post("/x"), router.post('/x').
var postRouteRe = regexp.MustCompile("\\.post\\(\\s*[\"'`](/[^\"'`\\s]*)[\"'`]")

// registeredPostRoutes returns the POST paths a verifying file registers that
// name the provider or a webhook. Any other POST route in the same file is
// the application's own API, and is not the one the provider calls.
func registeredPostRoutes(lines []string, provider string) []string {
	needle := strings.ToLower(provider)
	var out []string
	for _, line := range lines {
		for _, m := range postRouteRe.FindAllStringSubmatch(line, -1) {
			lower := strings.ToLower(m[1])
			if strings.Contains(lower, "webhook") || strings.Contains(lower, needle) {
				out = append(out, m[1])
			}
		}
	}
	return out
}

// uncommentedLines splits a file into lines and blanks every line that is a
// comment, so that detection reads what the code does and not what it says.
// The line count is kept, so a later analyzer can still index by line.
func uncommentedLines(body string) []string {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		if isCommentLine(line) {
			lines[i] = ""
		}
	}
	return lines
}

// isCommentLine reports whether a line begins with a comment marker. It is a
// line test rather than a parser: it cannot see a comment that follows code on
// the same line, and it is the conservative direction, since a missed comment
// is a route that is read when it should not be, and that is caught by the
// verifier and the route shape both.
func isCommentLine(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#") ||
		strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*")
}

// isTestPath reports whether a file is a test, which describes behaviour the
// application is not running. A test that posts a fake event with a fake
// signature must not become a route the application serves.
func isTestPath(p string) bool {
	base := path.Base(p)
	return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") ||
		strings.HasSuffix(base, "_test.go") || strings.HasPrefix(base, "test_")
}

// webhookChoice is the route the merge writes for one provider, with the other
// files that verify the same provider so the choice can be checked.
type webhookChoice struct {
	path   string
	file   string
	others []string
}

// chosenWebhookRoutes picks one route per provider. When more than one file
// verifies a provider, the shortest route wins, then the alphabetically first
// one, so that two runs over the same tree choose the same handler. The other
// files are kept so the note can name them. One provider gets one route, which
// is what keeps the manifest from registering two forwarders for one webhook.
func chosenWebhookRoutes(findings []Finding) map[string]webhookChoice {
	type candidate struct{ route, file string }
	byProvider := map[string][]candidate{}
	for _, f := range OfKind(findings, KindWebhookRoute) {
		byProvider[f.Subject] = append(byProvider[f.Subject], candidate{f.Value, f.Evidence})
	}
	out := map[string]webhookChoice{}
	for provider, cs := range byProvider {
		sort.Slice(cs, func(i, j int) bool {
			if len(cs[i].route) != len(cs[j].route) {
				return len(cs[i].route) < len(cs[j].route)
			}
			if cs[i].route != cs[j].route {
				return cs[i].route < cs[j].route
			}
			return cs[i].file < cs[j].file
		})
		c := webhookChoice{path: cs[0].route, file: cs[0].file}
		for _, other := range cs[1:] {
			if other.file != c.file {
				c.others = appendUnique(c.others, other.file)
			}
		}
		out[provider] = c
	}
	return out
}

// note is the sentence written onto the rule, so that a reader can see where
// the route came from and which other files also verify it.
func (c webhookChoice) note() string {
	s := fmt.Sprintf(" The webhook route was read from %s.", c.file)
	if len(c.others) > 0 {
		s += fmt.Sprintf(" Other files also verify this signature: %s. Check that %s is the handler that receives the events.",
			strings.Join(c.others, ", "), c.file)
	}
	return s
}
