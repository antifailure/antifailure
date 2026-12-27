package detect

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// FetchHostsAnalyzer finds the hosts the application reaches with a plain HTTP
// call, which is the way a provider with no SDK is reached.
//
// The dependency scan sees Resend only when the package is installed. An
// application that calls https://api.resend.com/emails with fetch has no
// package to find, and before this analyzer such a host got no rule at all,
// so a preview environment could mail a real address through it. Every host
// found here gets a rule: the catalog's when the host is one the catalog
// knows, and a block with the reason when it is not.
type FetchHostsAnalyzer struct{}

// Name identifies the analyzer.
func (*FetchHostsAnalyzer) Name() string { return "fetchhosts" }

// maxFetchHosts caps the rules this analyzer proposes. A repository that calls
// more than this many distinct hosts gets the first ones in sorted order, which
// keeps the draft reviewable and the output deterministic.
const maxFetchHosts = 40

// fetchCallRe matches the start of a plain request. The match ends after the
// opening parenthesis, so the argument follows it directly.
var fetchCallRe = regexp.MustCompile(`(?:\bfetch\s*\(|\baxios\.(?:get|post|put|patch|delete|request)\s*\(|\bgot\s*\(|\bky\s*\(|\bnew\s+URL\s*\(|\bhttps?\.request\s*\(|\brequests\.(?:get|post)\s*\(|\bhttpx\.(?:get|post)\s*\(|\bhttp\.(?:Get|Post|NewRequest)\s*\()`)

// fetchURLArgRe matches a literal URL as the first argument. A method name
// may come first, which is the shape http.NewRequest takes. The argument is
// read from the call's own line and the two after it, since a call often
// breaks before its URL.
var fetchURLArgRe = regexp.MustCompile("^\\s*(?:[\"'](?:GET|POST|PUT|PATCH|DELETE|HEAD)[\"']\\s*,\\s*)?[\"'`](https?://[^\"'`]*)[\"'`]")

// fetchAssignRe matches a URL stored in a variable or a config key whose name
// says what it is for: INDEXNOW_URL, baseURL, PAYMENTS_ENDPOINT. The URL is
// only a host the application calls when its name says so, which is why a
// bare https literal in other code is not read.
var fetchAssignRe = regexp.MustCompile("(?i)\\b\\w*(?:url|base|endpoint|host)\\s*(?::=|[:=])\\s*[\"'`](https?://[^\"'`]*)[\"'`]")

// Analyze reports each distinct host the application calls with a plain
// request, once, with the first file that calls it.
func (a *FetchHostsAnalyzer) Analyze(_ context.Context, r *Repo) ([]Finding, error) {
	first := map[string]Finding{}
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
		for _, host := range plainRequestHosts(body) {
			if _, seen := first[host]; seen {
				continue
			}
			first[host] = plainRequestFinding(host, p)
		}
	}

	hosts := make([]string, 0, len(first))
	for h := range first {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	if len(hosts) > maxFetchHosts {
		hosts = hosts[:maxFetchHosts]
	}
	out := make([]Finding, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, first[h])
	}
	return out, nil
}

// plainRequestHosts returns the literal hosts a file calls, in the order the
// file names them. A host with a template in it is not a host the detector can
// know, and is skipped rather than guessed.
func plainRequestHosts(body string) []string {
	lines := uncommentedLines(body)
	var out []string
	for i, line := range lines {
		for _, loc := range fetchCallRe.FindAllStringIndex(line, -1) {
			tail := line[loc[1]:]
			for j := i + 1; j <= i+2 && j < len(lines); j++ {
				tail += "\n" + lines[j]
			}
			m := fetchURLArgRe.FindStringSubmatch(tail)
			if m == nil {
				continue
			}
			if host, ok := hostOfLiteralURL(m[1]); ok {
				out = append(out, host)
			}
		}
		for _, m := range fetchAssignRe.FindAllStringSubmatch(line, -1) {
			if host, ok := hostOfLiteralURL(m[1]); ok {
				out = append(out, host)
			}
		}
	}
	return out
}

// hostOfLiteralURL returns the host of a URL literal, lowercased, when the
// host is a plain name the detector can reason about. The host ends at the
// first slash, query, fragment, or port. A template or interpolation in the
// host makes it unknown, and that is returned as not ok.
func hostOfLiteralURL(raw string) (string, bool) {
	i := strings.Index(raw, "://")
	if i < 0 {
		return "", false
	}
	rest := raw[i+3:]
	if end := strings.IndexAny(rest, "/?#:"); end >= 0 {
		rest = rest[:end]
	}
	if rest == "" || strings.ContainsAny(rest, "${}()[] \t") {
		return "", false
	}
	host := strings.ToLower(rest)
	if !validHostName(host) || ignoredFetchHost(host) {
		return "", false
	}
	return host, true
}

// validHostName accepts a dotted name made of letters, digits, hyphens and the
// wildcard star. A bare name such as "api" has no zone to match a rule against,
// and anything else is not a hostname.
//
// A name with an empty label is the start of one, cut off where the code joins
// the rest on: "https://secretsmanager." + region. It was written into the
// draft as a host, which the manifest does not accept, so af init refused the
// file it had just made.
func validHostName(host string) bool {
	if !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
	}
	for _, c := range host {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '.', c == '*':
		default:
			return false
		}
	}
	return true
}

// ignoredFetchHost reports hosts that are never a remote provider: loopback
// for the application itself, reserved names that cannot resolve, and the
// schema and documentation hosts that appear in code as identifiers.
func ignoredFetchHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "0.0.0.0", "::1":
		return true
	}
	if strings.HasPrefix(host, "127.") {
		return true
	}
	for _, suffix := range []string{".test", ".invalid", ".example", ".localhost"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	for _, domain := range []string{
		"example.com", "example.org", "example.net",
		"w3.org", "json-schema.org", "schema.org", "schemas.microsoft.com",
		"schemas.xmlsoap.org", "purl.org", "schemastore.org",
	} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

// catalogEntryFor returns the catalog entry whose hosts include this host, if
// any. A catalog host covers itself and its subdomains, and a wildcard covers
// what its pattern says.
func catalogEntryFor(host string) (ThirdParty, bool) {
	for _, tp := range thirdParties {
		for _, pattern := range tp.Hosts {
			if hostPatternMatches(pattern, host) {
				return tp, true
			}
		}
	}
	return ThirdParty{}, false
}

// hostPatternMatches reports whether a catalog host pattern covers a host.
// A leading star covers any subdomain. A star inside the name stands for one
// label, which is how email.*.amazonaws.com is written.
func hostPatternMatches(pattern, host string) bool {
	if !strings.Contains(pattern, "*") {
		return host == pattern || strings.HasSuffix(host, "."+pattern)
	}
	if strings.HasPrefix(pattern, "*.") && strings.Count(pattern, "*") == 1 {
		return strings.HasSuffix(host, pattern[1:])
	}
	pl, hl := strings.Split(pattern, "."), strings.Split(host, ".")
	if len(pl) != len(hl) {
		return false
	}
	for i := range pl {
		if pl[i] != "*" && pl[i] != hl[i] {
			return false
		}
	}
	return true
}

// plainRequestFinding is the rule for one host a file calls. A host the catalog
// knows takes the catalog's mode and reason, with one exception: a catalog
// entry that allows the host is not applied to a host found in code. An allow
// on a literal host reaches exactly that host, and a literal production
// project in the code would then be reachable from a preview. Such a host is
// blocked and the reason says so.
func plainRequestFinding(host, file string) Finding {
	if tp, ok := catalogEntryFor(host); ok && tp.Mode != "allow" {
		extra := map[string]string{"why": tp.Why, "provider": tp.Name}
		if tp.Credential != "" {
			extra["credential"] = tp.Credential
		}
		return Finding{
			Kind: KindThirdParty, Subject: host, Value: tp.Mode,
			Confidence: Medium, Evidence: file,
			Detail: fmt.Sprintf("%s calls %s with a plain request.", file, host),
			Extra:  extra,
		}
	}
	why := fmt.Sprintf("Called with a plain request from %s. Nothing is known about it, so it is blocked until you decide.", file)
	return Finding{
		Kind: KindThirdParty, Subject: host, Value: "block",
		Confidence: Medium, Evidence: file,
		Detail: fmt.Sprintf("%s calls %s with a plain request.", file, host),
		Extra:  map[string]string{"why": why, "provider": host},
	}
}
