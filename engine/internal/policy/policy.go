// Package policy decides what happens to every outbound request.
//
// It is one pure function. Given the effective rules and a request, it returns
// a decision and the chain of rules that produced it. Nothing here does any
// I/O, which is what lets the same code answer three different questions with
// one implementation: the sidecar asks it per request, af net explain asks it
// about a hypothetical, and the control plane asks it to render a policy page.
// Three implementations would diverge, and the one that diverged would be the
// one deciding real traffic.
//
// Two rules govern evaluation and both are chosen for the same reason, which
// is that a policy nobody can predict is a policy nobody trusts.
//
// Specificity decides, not order. An exact host beats a wildcard, a longer
// path beats a shorter one, and an explicit method beats any. Order deciding
// would mean that appending a rule could silently change what an existing one
// does, and reviewing a policy would require reading it top to bottom every
// time.
//
// The default is block. Not because blocking is usually right, but because the
// cost of the two mistakes is not symmetric: a wrongly blocked request shows
// up immediately as a readable decision naming the host, and a wrongly allowed
// one shows up as a real customer receiving an email from a preview
// environment.
package policy

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Request is what the proxy asks about.
type Request struct {
	// Host is the destination, without a port unless the request named one.
	Host string
	// Port is the destination port. Zero means the scheme's default.
	Port int
	// Method is the HTTP method, uppercase.
	Method string
	// Path is the request path as it was sent, beginning with a slash and still
	// percent encoded. Decoding it first would hide which slashes and semicolons
	// the service sees.
	Path string
	// TLS reports whether the connection is encrypted, which decides the
	// default port and appears in the decision for the audit trail.
	TLS bool
}

// String renders a request the way a decision log line does.
func (r Request) String() string {
	scheme := "http"
	if r.TLS {
		scheme = "https"
	}
	host := r.Host
	// The port is part of the identity unless it is the default one for the
	// scheme, where including it would make the same request read as two.
	if r.Port != 0 && (!r.TLS || r.Port != 443) && (r.TLS || r.Port != 80) {
		host = net.JoinHostPort(host, strconv.Itoa(r.Port))
	}
	method := r.Method
	if method == "" {
		method = "GET"
	}
	return fmt.Sprintf("%s %s://%s%s", method, scheme, host, r.Path)
}

// Decision is what to do with a request.
//
// It is deliberately cheap to produce: the fields are copied from the winning
// rule and nothing is formatted. The proxy makes one of these per outbound
// request, so anything allocated here is allocated on the hot path.
type Decision struct {
	// Mode is the action to take.
	Mode schema.Mode
	// RuleHost is the host pattern of the rule that decided. It is empty when
	// no rule matched and the default decided.
	//
	// The rule is reported by value rather than by pointer because a pointer
	// would alias the engine's own compiled rule, and a caller that wrote
	// through it would silently change what every later request decides.
	RuleHost string
	// RateLimit is the rule's limit, when it has one.
	RateLimit string
	// Credential names the variable holding the sandbox credential.
	Credential string
	// Fixtures is the mock fixture path.
	Fixtures string
	// WebhookPath is where a sandbox or mock delivers inbound callbacks.
	WebhookPath string
	// Emulator names the emulator that answers this request, for a rule in
	// emulate mode, and is empty for every other mode.
	//
	// It is the name and not an address. The sidecar looks the address up in
	// the routes the engine wrote for it, so a rule cannot name a place to
	// send traffic: it can only name something a registration already
	// declared, and the registration is what the engine checked the digest
	// and the hosts of.
	Emulator string
	// Record says the matched rule asks for a copy of each real response, so
	// that af net record can build a fixture pack from it. The sidecar acts on
	// it only for allow and sandbox, the two modes that make a real call.
	Record bool

	// why records what matched. It is a value rather than a sentence because
	// building the sentence allocates, and Evaluate runs on every outbound
	// request while the sentence is read only when something is printed.
	why       why
	host      string
	note      string
	namesHost bool
	// scoped records that a platform scope decided rather than a rule or the
	// default, and which way. scope points at the engine's own compiled scope,
	// which is never written after New returns, so nothing can alias it into a
	// different answer. overruled is the mode of the rule the scope set aside,
	// when RuleHost names one.
	scoped    scopeVerdict
	scope     *compiledScope
	overruled schema.Mode
	// unclear is set when the path can be read in ways that fall under different
	// rules, and the request is refused for that.
	unclear *unclearPath
}

// scopeVerdict is what a platform scope said about a host.
type scopeVerdict uint8

const (
	// scopeSilent is a host no scope has anything to say about, which is every
	// host of a manifest whose database provider is not a shared platform.
	scopeSilent scopeVerdict = iota
	// scopeOwn is one of the environment's own hosts.
	scopeOwn
	// scopeForeign is some other tenant's host under the platform's domain.
	scopeForeign
	// scopeShared is a host the platform serves every tenant from, such as a
	// connection pooler or the platform's own management API. The name says
	// nothing about whose project a request is for, so it cannot be anybody's
	// own.
	scopeShared
)

// ScopeDecided reports whether a platform scope decided this request, rather
// than a rule or the default.
//
// A caller that renders the chain of matching rules needs it: when a scope
// decided, the first rule in the chain did NOT, and marking it as the winner
// would print an allow beside a refusal. It is true as well for a path refused
// because its readings fall under different rules, where no one rule decided.
func (d Decision) ScopeDecided() bool { return d.scoped != scopeSilent || d.unclear != nil }

// Matched reports whether a rule decided, rather than the default.
func (d Decision) Matched() bool { return d.RuleHost != "" }

// NamesHost reports whether the rule that decided is about this service in
// particular, rather than about whatever happens to sit under a domain.
//
// It is true for an exact host, for an address, and for a pattern whose stars
// are all interior, such as email.*.amazonaws.com, because that pattern pins
// the service label and the label count and can only ever reach one service.
// It is false for a leading wildcard, for a match all, and for the default.
//
// The distinction is not cosmetic and it is not about ranking. There are
// answers Antifailure will give for a host somebody named and must not give
// for a host that merely ended in the right domain: the sidecar fabricates a
// provider's success shape for the first and refuses to fabricate one for the
// second. *.amazonaws.com under a mail rule is how an S3 PUT was answered 200
// with an empty body by a handler that believed it was holding an email.
func (d Decision) NamesHost() bool { return d.namesHost }

// Allowed reports whether the request reaches the real destination.
//
// Only two modes do. Capture and mock answer without leaving the environment,
// synth answers from a model, so a workflow that touched one is reported
// unverified rather than passed, and emulate answers from a container on the
// environment's own network, which has no route out at all.
func (d Decision) Allowed() bool {
	return d.Mode == schema.ModeAllow || d.Mode == schema.ModeSandbox
}

// Reason is one sentence explaining the decision, in the second person where
// it names something the user can change.
//
// It is a method rather than a field because formatting it costs an allocation
// and most decisions are never printed. A blocked request is printed, and a
// blocked request is exactly the one somebody needs a sentence for.
func (d Decision) Reason() string {
	if d.unclear != nil {
		return d.unclear.reason()
	}
	if d.scoped != scopeSilent {
		return d.scopeReason()
	}
	if d.RuleHost == "" {
		if d.Mode == schema.ModeBlock {
			return fmt.Sprintf(
				"No rule matches %s, and the default is block. Add an egress rule for it if the environment should reach it.",
				d.host)
		}
		return fmt.Sprintf("No rule matches %s, so the default of %s applies.", d.host, d.Mode)
	}
	base := fmt.Sprintf("The rule for %s decided %s because %s.", d.RuleHost, d.Mode, d.why.String())
	switch {
	case d.note != "":
		return base + " " + d.note
	case d.Mode == schema.ModeSynth:
		return base + " A workflow that touches a synthesized response reports unverified rather than passed."
	case d.Mode == schema.ModeEmulate && d.Emulator != "":
		return base + " The " + d.Emulator +
			" emulator answers it inside the environment, so the application needs no endpoint override."
	}
	return base
}

// scopeReason explains a decision a platform scope made.
//
// It says three things a refusal on a shared platform has to say, because each
// was missing from the failure this exists for: that the host is somebody
// else's project and which kind, that a rule covering the whole platform does
// not open it, and the one thing that does.
func (d Decision) scopeReason() string {
	platform := d.scope.platform
	if d.scoped == scopeOwn {
		return fmt.Sprintf(
			"%s is this environment's own %s project, which an environment reaches without a rule.",
			d.host, platform)
	}

	var b strings.Builder
	switch {
	case d.scoped == scopeShared:
		fmt.Fprintf(&b,
			"%s is a %s host that every project shares, production's included, so its name "+
				"cannot say whose project a request is for and it is refused. An environment "+
				"reaches its own database through the address it was given and needs no rule "+
				"for this.", d.host, platform)
	case d.scope.origin[d.host]:
		fmt.Fprintf(&b,
			"%s is the %s project this environment was branched from, which is production and "+
				"not this environment's own, so it is refused.", d.host, platform)
	case len(d.scope.hosts) == 0:
		// Asked of a manifest rather than of a running environment. The
		// environment's own project is created with it, so which host that is
		// cannot be read from the file.
		fmt.Fprintf(&b,
			"%s is a %s project host, and an environment reaches only its own %s project, which "+
				"is created with the environment and allowed without a rule. From the manifest "+
				"alone this is some other project, so it is refused.", d.host, platform, platform)
	default:
		fmt.Fprintf(&b,
			"%s is another %s project, not this environment's own, which is %s, so it is refused.",
			d.host, platform, d.scope.hosts[0])
	}
	switch {
	case d.RuleHost != "" && d.scoped == scopeShared:
		fmt.Fprintf(&b,
			" The rule for %s would have decided %s, and a pattern does not open a host every "+
				"%s project is behind.", d.RuleHost, d.overruled, platform)
	case d.RuleHost != "":
		fmt.Fprintf(&b,
			" The rule for %s would have decided %s, and a rule that covers every %s project "+
				"does not open one of them.", d.RuleHost, d.overruled, platform)
	case d.overruled != "" && d.overruled != schema.ModeBlock && d.scoped == scopeShared:
		fmt.Fprintf(&b, " The default of %s does not open it either.", d.overruled)
	case d.overruled != "" && d.overruled != schema.ModeBlock:
		fmt.Fprintf(&b,
			" The default of %s does not open another %s project either.", d.overruled, platform)
	}
	fmt.Fprintf(&b,
		" Write a rule naming %s exactly if the environment is really meant to reach it.", d.host)
	return b.String()
}

// why records which parts of a rule matched a request.
//
// Every field is either a small value or a string that already exists inside
// the compiled rule, so filling one in costs nothing. String is what turns it
// into prose, and only a decision somebody reads ever calls it.
type why struct {
	host   hostMatch
	suffix string
	path   string
	method bool
}

type hostMatch uint8

const (
	hostAny hostMatch = iota
	hostExactly
	hostAddress
	hostSuffixed
	hostLabelled
)

func (w why) String() string {
	var b strings.Builder
	switch w.host {
	case hostAny:
		b.WriteString("it matches every host")
	case hostExactly:
		b.WriteString("the host matches exactly")
	case hostAddress:
		b.WriteString("the address matches")
	case hostSuffixed:
		b.WriteString("the host ends in ")
		b.WriteString(w.suffix)
	case hostLabelled:
		b.WriteString("one label fills each star in ")
		b.WriteString(w.suffix)
	}
	if w.method {
		b.WriteString(" and the method is listed")
	}
	if w.path != "" {
		b.WriteString(" and the path is under ")
		b.WriteString(w.path)
	}
	return b.String()
}

// Match is one rule that matched, with why it ranked where it did.
type Match struct {
	Rule schema.EgressRule
	// Index is the rule's position in the manifest, which breaks ties.
	Index int
	// Specificity is the computed rank; higher wins.
	Specificity int
	// Why explains what matched, for the explain output.
	Why string
}

// Engine evaluates requests against a compiled rule set.
//
// Compilation happens once, at environment start, so that per request work is
// a scan over a small sorted slice rather than a glob compile. Evaluate runs
// on every outbound call the application makes, so the cost here is the cost
// of the application's whole network life.
type Engine struct {
	rules     []compiled
	fallback  schema.Mode
	allowIPv6 bool
	// namesPaths is set when any rule names a path. Without one, how a path is
	// written cannot change a decision and is never looked at.
	namesPaths bool
	// scopes confine the environment to its own tenant of a shared platform.
	// Empty for every manifest whose database is not one, and then Evaluate
	// does exactly what it did before scopes existed.
	scopes []compiledScope
}

// Scope confines an environment to its own tenant of a platform that keeps
// every customer's project under one domain.
//
// It exists because of one failure. With a database on Supabase, each
// environment is its own Supabase project, and the manifest af init wrote
// allowed *.supabase.co. That rule reads as "Supabase" and means "every
// Supabase project there is", production's included, so an environment that
// was handed production's API address reached production and the policy said
// allow. A rule cannot express "only my own project", because the project does
// not exist until the environment does.
//
// A scope is therefore not a rule and is applied after the rules, so that
// nothing in a manifest can outrank it by accident: not a broader wildcard,
// not a rule for every host, not a default of allow. One thing does outrank
// it, and it is deliberate: a rule naming the other project's host exactly.
// Somebody who writes a project's own host into the manifest has said which
// project they mean, which is the consent a wildcard never carries.
//
// The JSON form is the sidecar's configuration. engine/pkg/provider declares
// HostScope with the same shape, and TestAHostScopeReachesTheSidecarIntact
// holds the two together.
type Scope struct {
	// Platform is the platform's name as a person writes it.
	Platform string `json:"platform"`
	// Hosts are the environment's own hosts. Empty means they are not known,
	// which is the case for a question asked of a manifest with no environment
	// running, and then every host under Suffixes is refused.
	Hosts []string `json:"hosts"`
	// Suffixes are the domains every tenant's host sits under, each with its
	// leading dot.
	Suffixes []string `json:"suffixes"`
	// Shared are domains whose hosts every tenant is served from: a
	// connection pooler, the platform's management API. No host under one is
	// ever the environment's own, because the same name carries production's
	// traffic, so each is refused unless a rule names it exactly. This is the
	// half the first scope missed: production's pooler is not under the
	// domain production's project is.
	Shared []string `json:"shared,omitempty"`
	// Origin are hosts known to belong to the project environments are
	// branched from. They are refused like any other tenant's and named for
	// what they are, because "production" is the word that makes somebody
	// stop.
	Origin []string `json:"origin,omitempty"`
}

// Describe is the scope as one paragraph, for a policy view. The sidecar never
// calls it.
//
// A policy view that lists only the rules is wrong for a manifest with a
// scope, in the direction that matters: it shows an allow for the platform's
// whole domain and says nothing about the refusal that outranks it.
func (s Scope) Describe() string {
	domains := make([]string, 0, len(s.Suffixes))
	for _, suffix := range s.Suffixes {
		domains = append(domains, "*"+suffix)
	}
	var b strings.Builder
	own := "which is created with the environment and needs no rule"
	if len(s.Hosts) > 0 {
		own = "which is " + s.Hosts[0]
	}
	fmt.Fprintf(&b,
		"An environment reaches its own %s project, %s, and no other host under %s. "+
			"No rule for a wider pattern and no default opens another project: only a rule "+
			"naming that project's host exactly does.",
		s.Platform, own, strings.Join(domains, " or "))
	if len(s.Shared) > 0 {
		shared := make([]string, 0, len(s.Shared))
		for _, suffix := range s.Shared {
			shared = append(shared, "*"+suffix)
		}
		fmt.Fprintf(&b,
			" A host under %s is shared by every project, so it is refused unless a rule "+
				"names it exactly.", strings.Join(shared, " or "))
	}
	if len(s.Origin) > 0 {
		fmt.Fprintf(&b,
			" %s is the project environments are branched from, which is production, and is "+
				"refused like any other.", s.Origin[0])
	}
	return b.String()
}

type compiledScope struct {
	platform string
	// hosts and origins keep the order they were given in, because the first
	// of each is the one a sentence names and it should be the project's
	// main address rather than whichever sorts first.
	hosts    []string
	origins  []string
	own      map[string]bool
	origin   map[string]bool
	suffixes []string
	shared   []string
}

// platforms are the database providers whose every branch is a project on a
// domain shared with every other customer.
//
// It is here, in the one package the sidecar, af net explain and the MCP
// server all share, so that a manifest can be asked about a host with no
// environment running and no provider credential in reach, and so that the
// provider itself has one place to read its own domains from. The provider
// cannot own this table: the sidecar image is compiled from a fixed list of
// files and no provider is on it.
var platforms = map[schema.DBProvider]struct {
	name     string
	suffixes []string
	shared   []string
	// hosts are the hosts one project answers on, given its reference.
	hosts func(ref string) []string
}{
	schema.DBSupabase: {
		name:     "Supabase",
		suffixes: []string{".supabase.co", ".supabase.in"},
		// Everything under supabase.com is the platform's own and none of it
		// is one project's: the connection poolers at
		// <region>.pooler.supabase.com, where the project is chosen by the
		// user name inside the connection, and api.supabase.com, where a
		// token reaches every project its owner can see.
		shared: []string{".supabase.com"},
		hosts: func(ref string) []string {
			return []string{
				// The REST API, Auth, Storage, Realtime and Edge Functions.
				ref + ".supabase.co",
				// The database's direct address.
				"db." + ref + ".supabase.co",
				// Storage's own address, which large uploads and the S3
				// protocol use, and the older address of Edge Functions.
				ref + ".storage.supabase.co",
				ref + ".functions.supabase.co",
			}
		},
	},
}

// PlatformScope is the scope for one project of a database provider's
// platform: own lists the references of the environment's own projects and
// origin the reference of the project it was branched from. The second result
// is false for a provider that is not a shared platform, which is all but one
// of them.
func PlatformScope(p schema.DBProvider, own []string, origin string) (Scope, bool) {
	platform, ok := platforms[p]
	if !ok {
		return Scope{}, false
	}
	sc := Scope{
		Platform: platform.name,
		Suffixes: append([]string(nil), platform.suffixes...),
		Shared:   append([]string(nil), platform.shared...),
	}
	for _, ref := range own {
		if ref = strings.ToLower(strings.TrimSpace(ref)); ref != "" {
			sc.Hosts = append(sc.Hosts, platform.hosts(ref)...)
		}
	}
	if origin = strings.ToLower(strings.TrimSpace(origin)); origin != "" {
		sc.Origin = platform.hosts(origin)
	}
	return sc, true
}

// ManifestScopes are the scopes a manifest implies before any environment
// exists: the platform's domains, and production's hosts when the manifest
// names the project. The environment's own hosts are not in it, because the
// environment's project is created with the environment.
func ManifestScopes(m *schema.Manifest) []Scope {
	if m == nil || m.Database == nil {
		return nil
	}
	sc, ok := PlatformScope(m.Database.Provider, nil, m.Database.Project)
	if !ok {
		return nil
	}
	return []Scope{sc}
}

// NewForManifest compiles a manifest's egress section together with the scopes
// its database provider implies.
//
// Every surface that answers a question about a manifest uses this rather than
// New: af net explain, af net policy, the MCP egress tool and the change
// analysis. New alone answers from the rules, and for a database on a shared
// platform the rules are not the whole policy, so a surface built on it would
// print allow for a request the sidecar refuses.
func NewForManifest(m *schema.Manifest) (*Engine, error) {
	if m == nil {
		return New(nil)
	}
	return NewScoped(m.Egress, ManifestScopes(m))
}

type compiled struct {
	rule  schema.EgressRule
	index int
	// hostExact is set when the rule names a host with no wildcard.
	hostExact string
	// hostSuffix is set for a wildcard rule, and is the part after the star,
	// including the leading dot.
	hostSuffix string
	// hostLabels is set for a pattern carrying a star that is not the sole
	// leading one, split into labels, where "*" stands for exactly one label.
	// hostAnyPrefix records that the pattern also began with "*.", which
	// covers one or more labels rather than one. hostPattern is the whole
	// normalized pattern, which is what the decision quotes back.
	hostLabels    []string
	hostAnyPrefix bool
	hostPattern   string
	// matchAll is set for the rule that matches every host.
	matchAll bool
	// ip is set when the rule names an address rather than a name.
	ip net.IP
	// port restricts the rule to one port. Zero means any.
	port int
	// paths are the path prefixes, longest first.
	paths []string
	// written maps a decoded alias to the path whose rank it carries.
	written map[string]string
	// respelled are the other readings of a rule's own path, for a rule that
	// names an unusual one such as a storage key with a doubled slash. They are
	// compared only with other readings of a request, so an ordinary request
	// never matches a path nobody wrote.
	respelled []respelledPath
	// lowered are paths and respelled in lower case, for noticing a request that
	// only letter case keeps from this rule.
	lowered []respelledPath
	// A rule sorted by its longest path can lose on a shorter one.
	// Only these later rules can win, including ties on manifest order.
	rivals []int
	// methods are the uppercase methods, or empty for any.
	methods map[string]bool
	// specificity ranks the rule before any request arrives.
	specificity int
	// namesHost records that this pattern can only ever reach one service,
	// which is what Decision.NamesHost reports. Computed here rather than from
	// the why, because a leading star and an interior star produce the same
	// why and mean opposite things about consent.
	namesHost bool
}

// New compiles an egress section into an engine.
//
// A rule that cannot be compiled is refused rather than skipped. Skipping
// would produce an engine that silently enforces less than the manifest says,
// which is the worst possible failure for a security control: it looks like it
// is working.
func New(e *schema.Egress) (*Engine, error) {
	return NewScoped(e, nil)
}

// NewScoped compiles an egress section together with the platform scopes that
// confine the environment to its own tenant. The sidecar is built with the
// scopes the database provider supplied for this environment.
//
// A scope that cannot be compiled is refused for the reason a rule is: an
// engine that dropped it would enforce less than it was asked to and look the
// same.
func NewScoped(e *schema.Egress, scopes []Scope) (*Engine, error) {
	compiledScopes, err := compileScopes(scopes)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return &Engine{fallback: schema.ModeBlock, scopes: compiledScopes}, nil
	}
	fallback := e.Default
	if fallback == "" {
		fallback = schema.ModeBlock
	}
	eng := &Engine{fallback: fallback, allowIPv6: e.AllowIPv6, scopes: compiledScopes}

	for i, r := range e.Rules {
		c, err := compile(r, i)
		if err != nil {
			return nil, fmt.Errorf("policy: rule %d for %q: %w", i, ruleHostForMessage(r.Host), err)
		}
		eng.rules = append(eng.rules, c)
		eng.namesPaths = eng.namesPaths || len(c.paths) > 0
	}
	// Sorted once so that evaluation is a scan rather than a sort. Ties break
	// on the manifest index, so the earlier rule wins and the outcome does not
	// depend on the sort being stable.
	sort.SliceStable(eng.rules, func(a, b int) bool {
		if eng.rules[a].specificity != eng.rules[b].specificity {
			return eng.rules[a].specificity > eng.rules[b].specificity
		}
		return eng.rules[a].index < eng.rules[b].index
	})
	for i := range eng.rules {
		c := &eng.rules[i]
		if len(c.paths) < 2 {
			continue
		}
		lowest := c.rankAt(c.paths[len(c.paths)-1])
		for j := i + 1; j < len(eng.rules); j++ {
			later := &eng.rules[j]
			if later.specificity < lowest {
				break
			}
			if later.specificity > lowest || later.index < c.index {
				c.rivals = append(c.rivals, j)
			}
		}
	}
	return eng, nil
}

func compileScopes(scopes []Scope) ([]compiledScope, error) {
	var out []compiledScope
	for i, sc := range scopes {
		c := compiledScope{
			platform: strings.TrimSpace(sc.Platform),
			own:      map[string]bool{},
			origin:   map[string]bool{},
		}
		if c.platform == "" {
			return nil, fmt.Errorf("policy: host scope %d names no platform", i)
		}
		for _, list := range []struct {
			from []string
			into *[]string
		}{{sc.Suffixes, &c.suffixes}, {sc.Shared, &c.shared}} {
			for _, suffix := range list.from {
				suffix = strings.ToLower(strings.TrimSpace(suffix))
				// A suffix is a domain with its leading dot. Without the dot
				// it would also cover notsupabase.co, and with nothing after
				// the dot it would cover every host there is.
				if len(suffix) < 2 || suffix[0] != '.' || strings.ContainsAny(suffix, "*/:@ ") {
					return nil, fmt.Errorf(
						"policy: host scope %d for %s: %q is not a domain with a leading dot",
						i, c.platform, suffix)
				}
				*list.into = append(*list.into, suffix)
			}
		}
		if len(c.suffixes) == 0 {
			return nil, fmt.Errorf("policy: host scope %d for %s names no domain", i, c.platform)
		}
		for _, host := range sc.Hosts {
			host = normalizeHost(host)
			if host == "" {
				continue
			}
			if !c.own[host] {
				c.own[host] = true
				c.hosts = append(c.hosts, host)
			}
		}
		for _, host := range sc.Origin {
			// A host that is the environment's own is not also production's.
			// It cannot happen for a branch, and if it ever did, own has to
			// win: refusing an environment its own database is an outage.
			if host = normalizeHost(host); host != "" && !c.own[host] && !c.origin[host] {
				c.origin[host] = true
				c.origins = append(c.origins, host)
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// splitRuleHost normalizes a rule's host pattern exactly as the matcher does.
// It is the single source of truth for the steps the sidecar's compile() performs:
// lowercase, trim space, reject empty, reject '@', split host:port with port validation,
// refuse "*.", trim one trailing dot.
// The matcher's compile() must call this and keep no duplicate of these steps.
func splitRuleHost(raw string) (host string, port int, err error) {
	host = strings.ToLower(strings.TrimSpace(raw))
	if host == "" {
		return "", 0, errEmptyHost
	}
	// A rule names a host, never a login. Refused before the port is split,
	// because net.SplitHostPort cuts at the last colon and would read
	// deploy:<password>@registry.example.com as a host and a port, and the
	// port refusal below would then quote the password back.
	if strings.Contains(host, "@") {
		return "", 0, errUserInformation
	}
	if h, portText, err := net.SplitHostPort(host); err == nil {
		n, convErr := strconv.Atoi(portText)
		if convErr != nil || n <= 0 || n > 65535 {
			return "", 0, fmt.Errorf("the port %q is not valid", portText)
		}
		host, port = h, n
	}
	// Before the trailing dot is trimmed, because "*." would otherwise become
	// "*" and a malformed rule would silently mean match everything. A rule
	// that widens itself on a typo is the worst kind of security bug.
	if host == "*." {
		return "", 0, fmt.Errorf("a wildcard needs a domain after it")
	}
	host = strings.TrimSuffix(host, ".")
	return host, port, nil
}

// normalizeHost is the form a request's host is compared in.
func normalizeHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

// scopeFor says what the scopes make of a host.
//
// It runs on every request of an environment that has a scope and allocates
// nothing. The own hosts are looked up before the suffixes, so an own host
// outside every listed domain is still the environment's own.
func (e *Engine) scopeFor(host string) (*compiledScope, scopeVerdict) {
	for i := range e.scopes {
		sc := &e.scopes[i]
		if sc.own[host] {
			return sc, scopeOwn
		}
	}
	for i := range e.scopes {
		sc := &e.scopes[i]
		for _, suffix := range sc.suffixes {
			if len(host) > len(suffix) && strings.HasSuffix(host, suffix) {
				return sc, scopeForeign
			}
		}
		for _, suffix := range sc.shared {
			if len(host) > len(suffix) && strings.HasSuffix(host, suffix) {
				return sc, scopeShared
			}
		}
	}
	return nil, scopeSilent
}

// Confined reports whether a host is one a scope has a say about: the
// environment's own, another tenant's, or one every tenant shares.
//
// The sidecar asks before it opens a tunnel it will not read inside. For such
// a host the name on the tunnel is the whole of what was decided, so the name
// the client then asks the far end for has to be the same one.
func (e *Engine) Confined(host string) bool {
	if len(e.scopes) == 0 {
		return false
	}
	_, verdict := e.scopeFor(normalizeHost(host))
	return verdict != scopeSilent
}

// Scopes returns the platform scopes this engine applies, for a policy view.
func (e *Engine) Scopes() []Scope {
	out := make([]Scope, 0, len(e.scopes))
	for _, sc := range e.scopes {
		out = append(out, Scope{
			Platform: sc.platform,
			Hosts:    append([]string(nil), sc.hosts...),
			Suffixes: append([]string(nil), sc.suffixes...),
			Shared:   append([]string(nil), sc.shared...),
			Origin:   append([]string(nil), sc.origins...),
		})
	}
	return out
}

// Confines reports whether a rule's host pattern is the wildcard for a domain
// a scope confines the environment within, such as *.supabase.co.
//
// A policy view uses it to withhold the caution it prints under a wildcard
// that lets requests out: under a scope that rule reaches the environment's
// own project and nothing else, and printing that it reaches every host under
// the domain would be the view contradicting the engine.
func (e *Engine) Confines(ruleHost string) bool {
	host := strings.ToLower(strings.TrimSpace(ruleHost))
	if !strings.HasPrefix(host, "*.") {
		return false
	}
	for i := range e.scopes {
		for _, suffix := range e.scopes[i].suffixes {
			if host[1:] == suffix {
				return true
			}
		}
		for _, suffix := range e.scopes[i].shared {
			if host[1:] == suffix {
				return true
			}
		}
	}
	return false
}

// PlatformHostReach reports whether an egress rule's host pattern lies under a
// domain of a platform in the platforms table, which is the question a
// manifest check asks before it lets a wildcard through.
//
// platform is the provider's name ("supabase") when the pattern is under one
// of its suffixes, which are the domains one project answers on, or under one
// of its shared domains, which every project and the platform itself use. A
// pattern under a shared domain, such as *.supabase.com, reaches the
// platform's own API and poolers, so it counts as reachable too.
//
// wildcard is true when the compiled rule is not an exact host or an address:
// matchAll, a hostSuffix, or hostLabels (a star in ANY label).
//
// ok is false for a host that is not under any such domain, or when the
// pattern is one the matcher refuses outright (compile error). The sidecar
// refuses such a rule outright, so the validator must agree.
func PlatformHostReach(host string) (platform string, wildcard bool, ok bool) {
	// First, try to compile the rule the way the matcher does. If it fails,
	// the sidecar refuses the rule outright, so we report ok=false.
	c, err := compile(schema.EgressRule{Host: host}, 0)
	if err != nil {
		return "", false, false
	}

	// Determine if this pattern is a wildcard (not an exact host or address).
	wildcard = c.matchAll || c.hostSuffix != "" || c.hostLabels != nil

	// Normalize the host for the static suffix check against platform domains.
	normalized, _, _ := splitRuleHost(host)

	// Static check: does the normalized pattern fall under any platform suffix or shared domain?
	for p, entry := range platforms {
		for _, suffix := range entry.suffixes {
			if len(normalized) > len(suffix) && strings.HasSuffix(normalized, suffix) {
				return string(p), wildcard, true
			}
		}
		for _, suffix := range entry.shared {
			if len(normalized) > len(suffix) && strings.HasSuffix(normalized, suffix) {
				return string(p), wildcard, true
			}
		}
	}

	// The static check didn't catch it (e.g., *.co, *.*.co, *.supabase.*, *).
	// Probe the real matcher with synthetic hosts under each platform domain.
	// If the matcher allows any, the pattern reaches that platform.
	probes := []string{
		"aaaaaaaaaaaaaaaaaaaa",
		"bbbbbbbbbbbbbbbbbbbb",
		"x.aaaaaaaaaaaaaaaaaaaa",
	}
	for p, entry := range platforms {
		domains := append(append([]string(nil), entry.suffixes...), entry.shared...)
		for _, domain := range domains {
			for _, probe := range probes {
				probeHost := probe + domain
				if c.matchesHost(probeHost, c.port) {
					return string(p), wildcard, true
				}
			}
		}
	}

	return "", wildcard, false
}

// PlatformProjectHost reports whether an exact host is one project's own
// address on a platform: under one of the domains a project answers on, such
// as abcdefghijklmnopqrst.supabase.co. A host under a platform's shared domain,
// such as a connection pooler, is not one project's, so it is not reported.
// A wildcard is never a project host.
func PlatformProjectHost(host string) (platform string, ok bool) {
	// Compile the rule the way the matcher does. If it fails, it's not a valid project host.
	c, err := compile(schema.EgressRule{Host: host}, 0)
	if err != nil {
		return "", false
	}

	// Any star anywhere means it's not an exact host.
	if c.hostExact == "" {
		return "", false
	}

	// Normalize the host for the static suffix check against platform suffixes only (not shared).
	normalized, _, _ := splitRuleHost(host)

	for p, entry := range platforms {
		for _, suffix := range entry.suffixes {
			if len(normalized) > len(suffix) && strings.HasSuffix(normalized, suffix) {
				return string(p), true
			}
		}
	}
	return "", false
}

// ruleHostForMessage is a rule's host with any user information replaced, for
// an error. It is here rather than a call to engine/pkg/secret because this
// file is compiled into the sidecar image from a fixed list of this
// repository's files, and that package is not on it.
func ruleHostForMessage(host string) string {
	if at := strings.LastIndex(host, "@"); at >= 0 {
		return "***" + host[at:]
	}
	return host
}

func compile(r schema.EgressRule, index int) (compiled, error) {
	c := compiled{rule: r, index: index}

	host, port, err := splitRuleHost(r.Host)
	if err != nil {
		return c, err
	}
	c.port = port

	switch {
	case host == "*":
		c.matchAll = true
	case strings.HasPrefix(host, "*.") && !strings.Contains(host[2:], "*"):
		suffix := host[1:] // keep the leading dot
		c.hostSuffix = suffix
	case strings.Contains(host, "*"):
		labels, anyPrefix, err := compileStarLabels(host)
		if err != nil {
			return c, err
		}
		c.hostLabels, c.hostAnyPrefix, c.hostPattern = labels, anyPrefix, host
	default:
		if ip := net.ParseIP(host); ip != nil {
			c.ip = ip
		} else {
			c.hostExact = host
		}
	}

	for _, p := range r.Paths {
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		c.paths = append(c.paths, p)
	}
	// Longest first, so the most specific path in a rule decides the match and
	// reports the right specificity.
	sort.Slice(c.paths, func(a, b int) bool { return len(c.paths[a]) > len(c.paths[b]) })
	for _, p := range c.paths {
		if ordinaryPath(p) {
			continue
		}
		// A rule may name its path encoded. The service decodes it, so an ordinary
		// request for the decoded path is the one the rule means.
		if decoded := decodePath(p); decoded != p {
			if c.written == nil {
				c.written = make(map[string]string)
			}
			if _, found := c.written[decoded]; !found {
				c.written[decoded] = p
			}
			c.paths = append(c.paths, decoded)
		}
		readings, _ := pathReadings(p)
		for _, reading := range readings {
			c.respelled = append(c.respelled, respelledPath{reading: reading, rule: p, odd: true})
		}
	}
	// Again, because a decoded form is shorter than the path it stands for.
	sort.SliceStable(c.paths, func(a, b int) bool { return len(c.paths[a]) > len(c.paths[b]) })
	for _, p := range c.paths {
		c.lowered = append(c.lowered, respelledPath{reading: lowerASCII(p), rule: p})
	}
	for _, p := range c.respelled {
		c.lowered = append(c.lowered, respelledPath{reading: lowerASCII(p.reading), rule: p.rule, odd: true})
	}

	if len(r.Methods) > 0 {
		c.methods = make(map[string]bool, len(r.Methods))
		for _, m := range r.Methods {
			c.methods[strings.ToUpper(strings.TrimSpace(m))] = true
		}
	}

	c.namesHost = c.hostExact != "" || c.ip != nil || (c.hostLabels != nil && !c.hostAnyPrefix)
	c.specificity = specificityOf(c)
	return c, nil
}

// errStarPlacement is the one sentence a misplaced star gets, in the engine
// and in the validator alike, so that a manifest refused by one is refused in
// the same words by the other.
var errStarPlacement = fmt.Errorf(
	"a star stands for one whole label, as *.example.com or email.*.example.com")

// errEmptyHost keeps the empty rule and the misplaced star apart, because the
// two are different mistakes and one message for both sends the reader to the
// wrong place.
var errEmptyHost = fmt.Errorf("the host is empty")

// errUserInformation is the refusal for a host with a user or a password in
// front of it. It does not quote the host, which is the point.
var errUserInformation = fmt.Errorf("the host carries user information, and a rule names a host rather than a login")

// errStarsOnly refuses a pattern made only of stars, which matches every host
// while reading as though it named one.
var errStarsOnly = fmt.Errorf(
	"a pattern of stars alone matches every host. Only * may do that, and only in block mode")

// compileStarLabels reads a pattern whose star is not the sole leading one,
// such as email.*.amazonaws.com or *.s3.*.amazonaws.com, into a vector of
// labels in which a star stands for exactly one label.
//
// AWS is why this shape exists. Every regional service is
// <service>.<region>.amazonaws.com and every virtual hosted bucket is
// <bucket>.s3.<region>.amazonaws.com, so the only leading wildcard that
// reaches S3 is *.amazonaws.com, which also reaches SES, SQS, STS and every
// other service in the account. A catalog choosing between thirty regions per
// service and one wildcard that swallows the whole cloud chooses the wildcard,
// and that entry is what this pattern exists to replace.
//
// A star is a whole label and never part of one, and it never covers a dot.
// That is what keeps this from being a glob: matching splits the host on dots
// once and compares label to label, so there is no backtracking, no nesting,
// and no pattern whose cost depends on the input. web-*.example.com is refused
// rather than read as a prefix match nobody wrote.
//
// A LEADING star keeps the meaning it has always had, which is one or more
// labels rather than exactly one. Changing that would silently narrow every
// *.example.com rule already written.
func compileStarLabels(host string) (labels []string, anyPrefix bool, err error) {
	if strings.HasPrefix(host, "*.") {
		anyPrefix, host = true, host[2:]
	}
	if host == "" {
		return nil, false, errStarPlacement
	}
	literal := false
	for _, label := range strings.Split(host, ".") {
		if label == "" {
			return nil, false, errStarPlacement
		}
		if label != "*" && strings.Contains(label, "*") {
			return nil, false, errStarPlacement
		}
		if label != "*" {
			literal = true
		}
		labels = append(labels, label)
	}
	// A pattern of nothing but stars names no host at all. *.* reads as a
	// narrowing of *.example.com and is in fact every host with two or more
	// labels, which is the whole internet, and it would walk straight past the
	// rule that only * may match everything and only in block mode.
	if !literal {
		return nil, false, errStarsOnly
	}
	return labels, anyPrefix, nil
}

// matchStarLabels reports whether a host satisfies a compiled label vector.
func matchStarLabels(labels []string, anyPrefix bool, host string) bool {
	parts := strings.Split(host, ".")
	if anyPrefix {
		// The leading star covers at least one label, so *.s3.*.amazonaws.com
		// does not match s3.us-east-1.amazonaws.com itself. An apex and its
		// subdomains are frequently operated differently.
		if len(parts) <= len(labels) {
			return false
		}
		parts = parts[len(parts)-len(labels):]
	} else if len(parts) != len(labels) {
		return false
	}
	for i, want := range labels {
		if parts[i] == "" {
			return false
		}
		if want != "*" && want != parts[i] {
			return false
		}
	}
	return true
}

// perPathChar is what one more byte of a path adds to a rule's rank.
const perPathChar = 1 << 2

// specificityOf gives the highest rank a rule can reach.
//
// The weights are chosen so that no combination of weaker signals can outrank
// a stronger one: an exact host always beats a wildcard however many paths the
// wildcard names. That is what makes the ranking explainable in one sentence,
// which is the only kind of ranking anyone reasons about correctly.
func specificityOf(c compiled) int {
	const (
		exactHost    = 1 << 20
		ipHost       = 1 << 20 // an address is as specific as an exact name
		wildcardHost = 1 << 12
		labelledHost = 1 << 16
		anyHost      = 0
		hasMethod    = 1 << 10
		hasPort      = 1 << 11
	)
	score := anyHost
	switch {
	case c.hostExact != "":
		// No length term. Two exact hosts can never both match one request, so
		// ranking them against each other decides nothing and only makes the
		// printed order look arbitrary. They tie, and the manifest order
		// breaks the tie, so a policy prints in the order it was written.
		score += exactHost
	case c.ip != nil:
		score += ipHost
	case c.hostSuffix != "":
		// A longer suffix is more specific: *.api.example.com beats
		// *.example.com.
		score += wildcardHost + len(c.hostSuffix)
	case c.hostLabels != nil && c.hostAnyPrefix:
		// Still a suffix rule, so it is ranked as one and by the same measure:
		// the text after the leading star. *.s3.*.amazonaws.com pins more of
		// that text than *.amazonaws.com does and outranks it accordingly.
		score += wildcardHost + len(c.hostPattern) - 1
	case c.hostLabels != nil:
		// A pattern with no leading star pins the label count as well as both
		// ends, so it says strictly more than any suffix: email.*.amazonaws.com
		// beats *.amazonaws.com on every host they both match. It still loses
		// to an exact host, and the weights are far enough apart that no length
		// term can close either gap.
		score += labelledHost + len(c.hostPattern)
	}
	if len(c.paths) > 0 {
		score += perPathChar * len(c.paths[0])
	}
	if c.methods != nil {
		score += hasMethod
	}
	if c.port != 0 {
		score += hasPort
	}
	return score
}

// normalize brings a request to the form the compiled rules are in.
func normalize(req Request) (host string, port int, method, path string) {
	host = strings.ToLower(strings.TrimSpace(req.Host))
	// A trailing dot is the fully qualified form of a name and means the same
	// thing. Not normalizing it is a way to walk straight past a rule.
	host = strings.TrimSuffix(host, ".")
	port = req.Port
	if port == 0 {
		port = 80
		if req.TLS {
			port = 443
		}
	}
	method = strings.ToUpper(req.Method)
	if method == "" {
		method = "GET"
	}
	path = req.Path
	if path == "" {
		path = "/"
	}
	return host, port, method, path
}

// Evaluate returns the decision for a request.
//
// This is the hot path. The rules are sorted by specificity at compile time,
// so after the first match only its precomputed rivals need a look.
// The reason is a method and Explain builds the full chain of matches.
//
// A path that can be read in more than one way is decided for each of them. That
// is the only case that allocates.
func (e *Engine) Evaluate(req Request) (d Decision) {
	host, port, method, path := normalize(req)
	if e.namesPaths && !ordinaryPath(path) && e.namesPathsOf(host, port) {
		return e.evaluateReadings(host, port, method, path)
	}
	e.evaluate(&d, host, port, method, path, false)
	return d
}

// namesPathsOf reports whether a rule that fits this host and port names a path. How a
// path is written says nothing about any other host.
func (e *Engine) namesPathsOf(host string, port int) bool {
	for i := range e.rules {
		if c := &e.rules[i]; len(c.paths) > 0 && c.matchesHost(host, port) {
			return true
		}
	}
	return false
}

// evaluateReadings decides a path that services read in different ways.
//
// When every reading leads to the same rule, that rule decides, which is the case
// for a storage key with a doubled slash. When they do not, nothing here can know
// which one the service will take, so the request is refused. Choosing one, even
// the strictest, would leave a choice for somebody to steer.
//
// The first reading only decodes, and is decided as an ordinary path is. A rule for
// /bucket//key is found by it for that key, and does not open /bucket/key, which nobody
// wrote. The other readings are compared with the readings of a rule's own path too.
func (e *Engine) evaluateReadings(host string, port int, method, path string) Decision {
	readings, complete := pathReadings(path)
	var first, other Decision
	rule := e.evaluate(&first, host, port, method, readings[0], false)
	differ, open := false, first.Mode != schema.ModeBlock
	// The first reading that only letter case keeps from a stricter rule, if any is.
	near := first
	for _, reading := range readings[1:] {
		var d Decision
		r := e.evaluate(&d, host, port, method, reading, true)
		open = open || d.Mode != schema.ModeBlock
		if near.unclear == nil && d.unclear != nil {
			near = d
		}
		if r != rule && !differ {
			differ, other = true, d
		}
	}
	if !open || (!differ && complete) {
		if near.unclear != nil {
			near.unclear.sent = path
		}
		return near
	}
	u := &unclearPath{sent: path, plain: plainPath(path)}
	refused := Decision{Mode: schema.ModeBlock, RuleHost: first.RuleHost, host: host, unclear: u}
	if differ {
		u.one, u.other = first.ruleName(), other.ruleName()
		if refused.RuleHost == "" {
			refused.RuleHost = other.RuleHost
		}
	}
	return refused
}

// unclearPath is what a refusal of an ambiguous path has to say.
type unclearPath struct {
	sent, plain string
	// one and other name two rules the readings fall under. Both are empty when
	// there were too many readings to look at.
	one, other string
	// nearRule is set when only letter case keeps the path from a stricter rule,
	// with that rule's path and mode.
	nearRule, nearPath string
	nearMode           schema.Mode
}

// reach orders the modes by how much of a request leaves the environment, so less is
// stricter.
func reach(m schema.Mode) int {
	switch m {
	case schema.ModeAllow:
		return 4
	case schema.ModeSandbox:
		return 3
	case schema.ModeSynth:
		return 2
	case schema.ModeCapture, schema.ModeMock, schema.ModeEmulate:
		return 1
	}
	return 0
}

func (u *unclearPath) reason() string {
	if u.nearRule != "" {
		return "The path " + QuotePath(u.sent) + " differs only in letter case from " + QuotePath(u.nearPath) +
			", which the rule for " + u.nearRule + " sets to " + string(u.nearMode) +
			". It is refused, because many services do not tell the two apart. " +
			"If they are different paths there, name this one in a rule of its own."
	}
	why := "has more readings than can be checked"
	if u.one != "" {
		why = "can be read in more than one way, and the readings fall under different rules: " +
			u.one + " and " + u.other
	}
	return "The path " + QuotePath(u.sent) + " " + why +
		". It is refused, because the service may read it another way than the rules do. " +
		"Send it in its plain form, such as " + QuotePath(u.plain) + "."
}

// ruleName names what decided, for a sentence that names two of them.
func (d Decision) ruleName() string {
	mode := " (" + string(d.Mode) + ")"
	switch {
	case d.RuleHost == "":
		return "the default" + mode
	case d.why.path != "":
		return "the rule for " + d.RuleHost + " with the path " + d.why.path + mode
	}
	return "the rule for " + d.RuleHost + mode
}

// evaluate decides one reading of a path into d, and returns which rule decided, or
// -1 when none did. It fills d in place because a Decision is
// large and one more copy of it shows in the benchmark.
func (e *Engine) evaluate(d *Decision, host string, port int, method, path string, respelled bool) int {

	// Nothing here runs for an engine with no scope, which is every
	// environment whose database is not on a shared platform.
	var scope *compiledScope
	verdict := scopeSilent
	if len(e.scopes) > 0 {
		scope, verdict = e.scopeFor(host)
	}

	var near nearRule
	for i := range e.rules {
		c := &e.rules[i]
		why, ok := c.matches(host, port, method, path, respelled)
		if !ok {
			// Set only by a rule that failed on its path alone.
			if why.path != "" {
				near.consider(c, why.path, verdict)
			}
			continue
		}
		for _, j := range c.rivals {
			later := &e.rules[j]
			w, ok := later.matches(host, port, method, path, respelled)
			if !ok {
				if w.path != "" {
					near.consider(later, w.path, verdict)
				}
				continue
			}
			rank, best := later.matchRank(w.path), c.matchRank(why.path)
			if rank > best || (rank == best && later.index < c.index) {
				i, c, why = j, later, w
			}
		}
		if verdict == scopeOwn && c.hostExact == "" {
			// The scope allows it and not this rule, whatever path it names.
			if near.refuses(d, schema.ModeAllow, "", host, path) {
				return i
			}
		} else if near.refuses(d, c.rule.Mode, why.path, host, path) {
			return i
		}
		// A scope gives way to exactly one kind of rule: one that names this
		// host and no other. The rules are sorted most specific first and an
		// exact host outranks every pattern, so if the first rule that matches
		// is not exact, no exact rule matches at all. Everything else, a
		// wildcard of any width or the rule for every host, covers this host
		// only by covering every tenant of the platform, and that is not
		// somebody choosing this one.
		if verdict != scopeSilent && c.hostExact == "" {
			if verdict == scopeOwn {
				*d = Decision{Mode: schema.ModeAllow, host: host, scoped: scopeOwn, scope: scope}
				return i
			}
			*d = Decision{
				Mode: schema.ModeBlock, RuleHost: c.rule.Host, host: host,
				scoped: verdict, scope: scope, overruled: c.rule.Mode,
			}
			return i
		}
		*d = Decision{
			Mode:        c.rule.Mode,
			RuleHost:    c.rule.Host,
			RateLimit:   c.rule.RateLimit,
			Credential:  c.rule.Credential,
			Fixtures:    c.rule.Fixtures,
			WebhookPath: c.rule.WebhookPath,
			Emulator:    c.rule.Emulator,
			Record:      c.rule.Record,
			why:         why,
			host:        host,
			note:        c.rule.Note,
			namesHost:   c.namesHost,
		}
		return i
	}
	mode := e.fallback
	switch verdict {
	case scopeOwn:
		mode = schema.ModeAllow
	case scopeForeign, scopeShared:
		mode = schema.ModeBlock
	}
	if near.refuses(d, mode, "", host, path) {
		return -1
	}
	switch verdict {
	case scopeOwn:
		// No rule is needed for the environment's own project, and a manifest
		// with no egress section at all still reaches it.
		*d = Decision{Mode: schema.ModeAllow, host: host, scoped: scopeOwn, scope: scope}
		return -1
	case scopeForeign, scopeShared:
		// The default does not open another tenant's project either. A
		// default of allow is the widest wildcard there is.
		*d = Decision{
			Mode: schema.ModeBlock, host: host,
			scoped: verdict, scope: scope, overruled: e.fallback,
		}
		return -1
	}
	*d = Decision{Mode: e.fallback, host: host}
	return -1
}

// A decoded spelling is another way to match the same written path.
// It must not lower the rank of a rule that names just that path.
func (c *compiled) matchRank(path string) int {
	if written := c.written[path]; written != "" {
		path = written
	}
	return c.rankAt(path)
}

// rankAt is what a rule ranks at for a request that falls under one of its paths, which
// for a rule with several is less than its specificity.
func (c *compiled) rankAt(path string) int {
	if len(c.paths) == 0 {
		return c.specificity
	}
	return c.specificity - perPathChar*(len(c.paths[0])-len(path))
}

// nearRule is the highest ranked rule that only letter case keeps from a request, and
// the strictest of several.
type nearRule struct {
	rule *compiled
	path string
	rank int
}

func (n *nearRule) consider(c *compiled, path string, verdict scopeVerdict) {
	// On a shared platform only a rule that names the host has a say about it.
	if verdict != scopeSilent && c.hostExact == "" {
		return
	}
	rank := c.rankAt(path)
	if n.rule == nil || rank > n.rank || (rank == n.rank && reach(c.rule.Mode) < reach(n.rule.rule.Mode)) {
		n.rule, n.path, n.rank = c, path, rank
	}
}

// refuses fills d and reports true when a service that ignores letter case would put the
// request under a stricter rule than the one about to decide it, given by its mode and the
// path that matched. A path at least as long as the near one names the request itself, so
// that one is not refused.
func (n *nearRule) refuses(d *Decision, mode schema.Mode, matched, host, path string) bool {
	if n.rule == nil || len(matched) >= len(n.path) || reach(n.rule.rule.Mode) >= reach(mode) {
		return false
	}
	*d = Decision{Mode: schema.ModeBlock, RuleHost: n.rule.rule.Host, host: host, unclear: &unclearPath{
		sent: path, nearRule: n.rule.rule.Host, nearPath: n.path, nearMode: n.rule.rule.Mode}}
	return true
}

// Explain returns the decision together with every rule that matched, most
// specific first.
//
// It is what af net explain prints and what the policy page renders. A
// surprising decision is diagnosable when you can see the rules that lost, and
// mysterious when you can only see the one that won.
func (e *Engine) Explain(req Request) (Decision, []Match) {
	host, port, method, path := normalize(req)
	d := e.Evaluate(req)
	paths, unusual := []string{path}, e.namesPaths && !ordinaryPath(path) && e.namesPathsOf(host, port)
	if unusual {
		paths, _ = pathReadings(path)
	}

	var chain []Match
	for i := range e.rules {
		c := &e.rules[i]
		for i, reading := range paths {
			if why, ok := c.matches(host, port, method, reading, unusual && i > 0); ok {
				chain = append(chain, Match{
					Rule: c.rule, Index: c.index, Specificity: c.matchRank(why.path), Why: why.String(),
				})
				break
			}
		}
	}
	sort.Slice(chain, func(i, j int) bool {
		if chain[i].Specificity != chain[j].Specificity {
			return chain[i].Specificity > chain[j].Specificity
		}
		return chain[i].Index < chain[j].Index
	})
	return d, chain
}

func (c *compiled) matches(host string, port int, method, path string, respelled bool) (why, bool) {
	var w why
	if c.port != 0 && c.port != port {
		return w, false
	}
	switch {
	case c.matchAll:
		w.host = hostAny
	case c.hostExact != "":
		if c.hostExact != host {
			return w, false
		}
		w.host = hostExactly
	case c.ip != nil:
		ip := net.ParseIP(host)
		// An address rule matches only an address. A name that resolves to the
		// address is a different request, and treating them alike is how a
		// rule ends up covering traffic nobody intended.
		if ip == nil || !ip.Equal(c.ip) {
			return w, false
		}
		w.host = hostAddress
	case c.hostSuffix != "":
		if !strings.HasSuffix(host, c.hostSuffix) {
			return w, false
		}
		// The wildcard must cover at least one label, so *.example.com does
		// not match example.com itself. That distinction matters: an apex and
		// its subdomains are frequently operated differently.
		if len(host) <= len(c.hostSuffix) {
			return w, false
		}
		w.host, w.suffix = hostSuffixed, c.hostSuffix
	case c.hostLabels != nil:
		if !matchStarLabels(c.hostLabels, c.hostAnyPrefix, host) {
			return w, false
		}
		w.host, w.suffix = hostLabelled, c.hostPattern
	default:
		return w, false
	}

	if c.methods != nil {
		if !c.methods[method] {
			return w, false
		}
		w.method = true
	}

	if len(c.paths) > 0 {
		matched := ""
		for _, p := range c.paths {
			if pathMatches(path, p) {
				matched = p
				break
			}
		}
		if matched == "" && respelled {
			for _, p := range c.respelled {
				if pathMatches(path, p.reading) {
					matched = p.rule
					break
				}
			}
		}
		if matched == "" {
			// Named although it did not match, so that the caller knows which path
			// differs in letter case alone.
			w.path = c.nearPath(path, respelled)
			return w, false
		}
		w.path = matched
	}
	return w, true
}

// nearPath returns the path of this rule that a request is under when letter case is
// ignored, or nothing.
func (c *compiled) nearPath(path string, respelled bool) string {
	path = lowerASCII(path)
	for _, p := range c.lowered {
		if (respelled || !p.odd) && pathMatches(path, p.reading) {
			return p.rule
		}
	}
	return ""
}

// lowerASCII lowers the letters every service agrees on, and allocates nothing for a
// path that has no capitals.
func lowerASCII(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			b := []byte(s)
			for ; i < len(b); i++ {
				if b[i] >= 'A' && b[i] <= 'Z' {
					b[i] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

// pathMatches reports whether a request path is under a prefix.
//
// The boundary check is what stops /admin from matching /administrator, which
// is the classic way a path rule turns out to cover far more than its author
// meant.
func pathMatches(path, prefix string) bool {
	if prefix == "/" {
		return true
	}
	prefix = strings.TrimSuffix(prefix, "/")
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	return len(path) == len(prefix) || path[len(prefix)] == '/'
}

// respelledPath is one reading of a path a rule names, and the path as written.
type respelledPath struct {
	reading, rule string
	// odd marks a reading of an unusual path, which is compared only with the
	// readings of a request.
	odd bool
}

// ordinaryPath reports whether every server reads a path the same way: no doubled
// slash, no dot segment, and none of the characters some servers decode, cut at
// or take for a slash.
func ordinaryPath(path string) bool {
	for i := 0; i < len(path); i++ {
		if !unusual[path[i]] {
			continue
		}
		// A slash is unusual only after another, and a dot only when the segment it
		// begins is a dot segment.
		switch path[i] {
		case '/':
			if i == 0 || path[i-1] != '/' {
				continue
			}
		case '.':
			if i == 0 || path[i-1] != '/' {
				continue
			}
			if segment, _, _ := strings.Cut(path[i:], "/"); segment != "." && segment != ".." {
				continue
			}
		}
		return false
	}
	return true
}

// unusual marks the characters ordinaryPath has to look at.
var unusual = [256]bool{'%': true, ';': true, '\\': true, '/': true, '.': true, '?': true, '#': true}

// maxPathDecodes is how many times over a path may be percent encoded and still be
// read, and maxPathReadings how many readings are looked at. A path beyond either is
// not one a client sends, and is refused rather than read in part.
const (
	maxPathDecodes  = 3
	maxPathReadings = 128
)

// pathReadings are the ways a service might read a path, beginning with the one that
// only decodes it, and whether that is all of them.
//
// Services differ in what they undo and in which order: they decode, some of them
// twice because a proxy stands in front; they cut a segment at a semicolon; they take
// a backslash for a slash; they end the path at a question mark or hash they decoded;
// they take what follows two leading slashes for a host; they resolve dot segments
// before or after merging slashes.
// So each round applies all of these in every order, decodes once, and starts again.
// The order matters, because a slash that is still encoded does not end a segment.
//
// It is for deciding only. A request is forwarded as it came, because a doubled slash
// in a storage key is part of the key.
func pathReadings(sent string) ([]string, bool) {
	out := []string{decodePath(sent)}
	level := rewritePaths([]string{sent})
	for range maxPathDecodes {
		var decoded []string
		for _, p := range level {
			decoded = appendNew(decoded, decodePath(p))
		}
		if len(level) >= maxPathReadings {
			return out, false
		}
		level = rewritePaths(decoded)
		for _, p := range level {
			out = appendNew(out, p)
		}
		if len(out) >= maxPathReadings {
			return out, false
		}
	}
	for _, p := range level {
		if decodePath(p) != p {
			return out, false
		}
	}
	return out, true
}

// rewritePaths adds everything that can be made of the paths without decoding.
func rewritePaths(paths []string) []string {
	out := append([]string(nil), paths...)
	for i := 0; i < len(out) && len(out) < maxPathReadings; i++ {
		p := out[i]
		if strings.Contains(p, ";") {
			out = appendNew(out, cutParameters(p))
		}
		if strings.Contains(p, "\\") {
			out = appendNew(out, strings.ReplaceAll(p, "\\", "/"))
		}
		if strings.Contains(p, "//") {
			out = appendNew(out, mergeSlashes(p))
		}
		if i := strings.IndexAny(p, "?#"); i >= 0 {
			out = appendNew(out, p[:i])
		}
		if strings.HasPrefix(p, "//") {
			out = appendNew(out, dropAuthority(p))
		}
		out = appendNew(out, resolvePath(p))
	}
	return out
}

// mergeSlashes makes one slash of several and leaves dot segments alone, as a router
// that matches by prefix does.
func mergeSlashes(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if path[i] != '/' || i == 0 || path[i-1] != '/' {
			b.WriteByte(path[i])
		}
	}
	return b.String()
}

func appendNew(list []string, p string) []string {
	for _, have := range list {
		if have == p {
			return list
		}
	}
	return append(list, p)
}

// plainPath is the spelling a refusal suggests: everything unusual undone.
func plainPath(path string) string {
	for range maxPathDecodes {
		path = decodePath(cutParameters(path))
	}
	path, _, _ = strings.Cut(path, "?")
	path, _, _ = strings.Cut(path, "#")
	return resolvePath(mergeSlashes(cutParameters(strings.ReplaceAll(path, "\\", "/"))))
}

// QuotePath prints a path in a sentence. What a request may put there is limited to
// the characters a path has, and to a length somebody reads.
func QuotePath(path string) string {
	const longest = 200
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if b.Len() >= longest {
			b.WriteString("...")
			break
		}
		c := path[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.IndexByte("/%-._~!$&'()*+,;=:@", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// dropAuthority reads a path that begins with two slashes as an address that begins
// with a host, as JavaScript's new URL(path, base) does.
func dropAuthority(path string) string {
	path = strings.TrimLeft(path, "/")
	i := strings.IndexByte(path, '/')
	if i < 0 {
		return "/"
	}
	return path[i:]
}

// resolvePath resolves dot segments as RFC 3986 has it: ".." removes an empty segment
// too, and the empty ones that are left stay, so "/.//host/v1" becomes "//host/v1" and is
// read once more. Applied after mergeSlashes it does what path.Clean and most servers do.
func resolvePath(path string) string {
	var kept []string
	for _, segment := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		switch segment {
		case ".":
		case "..":
			if len(kept) > 0 {
				kept = kept[:len(kept)-1]
			}
		default:
			kept = append(kept, segment)
		}
	}
	return "/" + strings.Join(kept, "/")
}

// cutParameters drops what follows a semicolon in each segment.
func cutParameters(path string) string {
	if !strings.Contains(path, ";") {
		return path
	}
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		segments[i], _, _ = strings.Cut(segment, ";")
	}
	return strings.Join(segments, "/")
}

// decodePath undoes one round of percent encoding. An escape that is not one is
// left as it is, because a server that refuses the request does no harm and one
// that carries on reads the rest.
func decodePath(path string) string {
	if !strings.Contains(path, "%") {
		return path
	}
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if path[i] == '%' && i+2 < len(path) {
			if n, err := strconv.ParseUint(path[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 2
				continue
			}
		}
		b.WriteByte(path[i])
	}
	return b.String()
}

// AllowsIPv6 reports whether the environment may open IPv6 connections.
//
// Off by default, because an IPv6 path that bypasses the proxy is the most
// common way an egress control is silently defeated: the application resolves
// a AAAA record, connects directly, and every rule in the manifest is simply
// not consulted.
func (e *Engine) AllowsIPv6() bool { return e.allowIPv6 }

// Default returns the fallback mode.
func (e *Engine) Default() schema.Mode { return e.fallback }

// Rules returns the compiled rules in evaluation order, which is what a policy
// view renders so that a reader sees them in the order that decides.
func (e *Engine) Rules() []schema.EgressRule {
	out := make([]schema.EgressRule, 0, len(e.rules))
	for _, c := range e.rules {
		out = append(out, c.rule)
	}
	return out
}

// Hosts returns every host the policy names, sorted.
func (e *Engine) Hosts() []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range e.rules {
		if !seen[c.rule.Host] {
			seen[c.rule.Host] = true
			out = append(out, c.rule.Host)
		}
	}
	sort.Strings(out)
	return out
}

// InspectsHost reports whether decisions for a host need to see inside TLS.
//
// A host reached over HTTPS arrives as a tunnel, and a tunnel shows only the
// name. That is enough when the answer is the same for every request to that
// host, and not enough otherwise: a rule that names paths or methods cannot be
// applied without the path, and capture, mock, sandbox, and synth all have to
// read or replace the request itself.
//
// This is asked before the connection is decided rather than after, because
// terminating TLS is a choice that has to be made at the handshake. Getting it
// wrong in the safe direction costs a tunnel that could have been inspected;
// getting it wrong the other way silently applies a host rule where a path
// rule was written.
func (e *Engine) InspectsHost(host string, port int) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if port == 0 {
		port = 443
	}
	if inspectMode(e.fallback) {
		return true
	}
	for i := range e.rules {
		c := &e.rules[i]
		if !c.matchesHost(host, port) {
			continue
		}
		if len(c.paths) > 0 || c.methods != nil || inspectMode(c.rule.Mode) {
			return true
		}
	}
	return false
}

// inspectMode reports whether a mode can be served without reading the
// request. Only block and allow can: one refuses everything to the host and
// the other forwards everything to it.
//
// Emulate is here for a reason worth stating, because getting it wrong in the
// safe direction is invisible. An emulate rule that was tunnelled would open a
// connection to the real s3.amazonaws.com and hand it to the application
// encrypted end to end, which is the exact opposite of what the rule asked
// for: the request would leave the environment. The certificate this decides
// to issue is what lets the sidecar answer for the provider's own hostname
// with the emulator behind it, and it is the whole of the no endpoint override
// claim.
func inspectMode(m schema.Mode) bool {
	switch m {
	case schema.ModeCapture, schema.ModeMock, schema.ModeEmulate,
		schema.ModeSandbox, schema.ModeSynth:
		return true
	}
	return false
}

// matchesHost reports whether a rule could apply to a host, ignoring the path
// and the method.
func (c *compiled) matchesHost(host string, port int) bool {
	if c.port != 0 && c.port != port {
		return false
	}
	switch {
	case c.matchAll:
		return true
	case c.hostExact != "":
		return c.hostExact == host
	case c.ip != nil:
		ip := net.ParseIP(host)
		return ip != nil && ip.Equal(c.ip)
	case c.hostSuffix != "":
		return strings.HasSuffix(host, c.hostSuffix) && len(host) > len(c.hostSuffix)
	case c.hostLabels != nil:
		return matchStarLabels(c.hostLabels, c.hostAnyPrefix, host)
	}
	return false
}

// InspectsAnyHost reports whether this policy needs TLS terminated for
// anything at all, which is what decides whether a certificate is issued.
//
// It reads the compiled rules rather than asking InspectsHost about a host
// built from each pattern, and that is the whole point of it existing. The
// caller used to strip a leading "*." off the rule's host and ask about the
// remainder, which answers correctly for an exact host and for *.example.com
// and silently wrongly for anything else: email.*.amazonaws.com does not match
// itself, so a policy whose only capture rule had a star in the middle would
// have been told no certificate was needed, and the mode would have quietly
// degraded to a host rule on a tunnel nobody could read inside.
func (e *Engine) InspectsAnyHost() bool {
	if inspectMode(e.fallback) {
		return true
	}
	for i := range e.rules {
		c := &e.rules[i]
		// Non-443 HTTPS CONNECT tunnels are inspected whenever InspectsHost
		// returns true, so a sandbox, capture, mock, emulate, synth, or
		// path/method-scoped rule on a custom port still needs a CA. A plain
		// allow/block rule on a non-HTTP port like Redis has no paths, methods,
		// or inspect mode, so it still does not trigger CA generation.
		if len(c.paths) > 0 || c.methods != nil || inspectMode(c.rule.Mode) {
			return true
		}
	}
	return false
}
