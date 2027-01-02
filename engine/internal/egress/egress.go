// Package egress reads the sidecar's decision log and says what it means.
//
// It exists so that the command line and the MCP server answer questions about
// egress with one implementation rather than two. The command line asks "does
// this stop the merge"; the MCP server asks "was the environment actually
// contained". Those are different questions over the same log, and the shared
// part is the reading of the log itself.
package egress

import (
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// RuleSurprise is the manifest policy key for a host nothing declared.
const RuleSurprise = "egress_surprise"

// Summarise counts the decision log and names the hosts nothing declared.
//
// It also splits the sandbox calls into the ones whose credential was replaced
// on the way out and the ones whose was not. That split used to live only in
// Observe, which the MCP server calls and the command line does not, so `af
// ci` could report "4 allowed" over four requests that carried the
// application's own live credential and had no way to say so.
func Summarise(decisions []local.Decision) *report.Egress {
	out := &report.Egress{}
	surprises := map[string]bool{}
	// Hosts a sandbox rule let out without replacing the credential. Kept as
	// a set so one provider called forty times is named once.
	leaked := map[string]bool{}
	sockets := map[string]bool{}
	browser, local, madeUp := map[string]bool{}, map[string]bool{}, map[string]bool{}
	page, live, inside, unknown := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]int{}
	for _, d := range decisions {
		// The sidecar passes this answer on for a websocket and for nothing else.
		if d.Allowed && d.Status == http.StatusSwitchingProtocols {
			out.Sockets++
			sockets[d.Host] = true
		}
		if d.Browser && d.Via == "internal" {
			// A name only the services know is nowhere outside, so it is not counted
			// as something that was kept from leaving.
			inside[d.Host] = true
			continue
		}
		switch {
		case !d.Browser || d.Mode != "sandbox":
		case d.Credential == "yes" && !d.Allowed:
			live[d.Host] = true
		case d.Credential == "yes":
			page[d.Host] = true
			out.BrowserUnsubstituted++
		case d.Credential == "unknown":
			unknown[d.Host]++
		}
		if needsCredential(d) {
			out.Sandbox++
			if d.Substituted {
				out.Substituted++
			} else {
				// The containment failure that presents as a success. The
				// sidecar records Substituted only when a value existed for
				// the rule's credential name, so this counts the requests
				// that carried whatever the application sent.
				out.Unsubstituted++
				if d.Host != "" {
					leaked[d.Host] = true
				}
			}
		}
		mode := d.Mode
		if d.Browser && !d.Allowed && mode == "sandbox" {
			// Its credential was live, so it did not leave.
			mode = "block"
		}
		switch mode {
		case "allow", "sandbox":
			out.Allowed++
		case "capture":
			out.Captured++
		case "mock":
			out.Mocked++
		default:
			out.Refused++
			if d.Rule == "" && d.Host != "" && d.Browser {
				if OnThisMachine(d.Host) {
					local[d.Host] = true
				} else if reserved(d.Host) {
					madeUp[d.Host] = true
				} else {
					browser[d.Host] = true
				}
			} else if d.Rule == "" && reserved(d.Host) {
				madeUp[d.Host] = true
			} else if d.Rule == "" && d.Host != "" {
				// No rule matched at all, which means the manifest does not
				// mention this host. Usually a dependency somebody added
				// without noticing.
				surprises[d.Host] = true
			}
		}
	}
	for host := range surprises {
		out.Surprises = append(out.Surprises, host)
	}
	sort.Strings(out.Surprises)
	for host := range browser {
		// A service that asked for it too is the louder half, and says it once.
		if !surprises[host] {
			out.BrowserSurprises = append(out.BrowserSurprises, host)
		}
	}
	sort.Strings(out.BrowserSurprises)
	out.MadeUp = slices.Sorted(maps.Keys(madeUp))
	out.BrowserLocal = slices.Sorted(maps.Keys(local))
	out.BrowserCredentials = slices.Sorted(maps.Keys(page))
	out.BrowserLive = slices.Sorted(maps.Keys(live))
	out.BrowserInside = slices.Sorted(maps.Keys(inside))
	for _, host := range slices.Sorted(maps.Keys(unknown)) {
		out.BrowserUnknown = append(out.BrowserUnknown, fmt.Sprintf("%s (%s)", host, plural(unknown[host], "request", "requests")))
	}
	for host := range leaked {
		out.UnsubstitutedHosts = append(out.UnsubstitutedHosts, host)
	}
	sort.Strings(out.UnsubstitutedHosts)
	for host := range sockets {
		out.SocketHosts = append(out.SocketHosts, host)
	}
	sort.Strings(out.SocketHosts)
	return out
}

// needsCredential is whether a decision is a sandbox call whose credential had to be
// replaced. Every one of a service's is. The test browser is given none, so its call
// counts only when the page carried one of its own, and it left.
func needsCredential(d local.Decision) bool {
	return d.Mode == "sandbox" && (!d.Browser || d.Credential == "yes" && d.Allowed)
}

// reservedNames belong to nobody, by RFC 2606 and RFC 6761. Test data uses them, and
// so does what the inspection types into a page.
var reservedNames = []string{".test", ".example", ".invalid", ".localhost", ".example.com", ".example.net", ".example.org"}

// reserved is whether a host has such a name, compared in whole labels.
func reserved(host string) bool {
	return slices.ContainsFunc(reservedNames, func(name string) bool {
		key := hostKey(host)
		return strings.HasSuffix(key, name) || strings.Count(name, ".") > 1 && key == name[1:]
	})
}

// OnThisMachine is whether the sidecar named a place on the browser's own machine,
// which no rule opens.
func OnThisMachine(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		return false
	}
	ip := net.ParseIP(name)
	return name == "localhost" || strings.HasSuffix(name, ".localhost") || ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// usualCause is what a host nobody declared mostly is, when nothing else is known.
const usualCause = "It is usually a dependency somebody added without noticing."

// SeenBefore writes into e which of its hosts the target branch asked for too.
// What is or can be the address of a cloud's own credentials is never one of them.
func SeenBefore(e *report.Egress, before []string) {
	if e == nil {
		return
	}
	e.SurprisesBefore = nil
	for _, h := range e.Surprises {
		if slices.Contains(before, h) && isName(hostKey(h)) {
			e.SurprisesBefore = append(e.SurprisesBefore, h)
		}
	}
}

// Finding ranks a surprise against the project's policy.
//
// A host only the browser asked for never fails a run by itself. A font or an
// analytics script is refused like anything else, and the page works without it. A
// workflow that did need the host fails on its own, and names it.
func Finding(e *report.Egress, p report.Policy) *report.Finding {
	if e == nil || p.EgressSurprise == report.LevelIgnore {
		return nil
	}
	if len(e.Surprises) == 0 {
		return browserFinding(e.BrowserSurprises)
	}
	also := ""
	if len(e.BrowserSurprises) > 0 {
		also = " A page also asked the test browser for " + strings.Join(e.BrowserSurprises, ", ") + ", which was refused too."
	}
	hosts, level, usually := e.Surprises, p.EgressSurprise, " "+usualCause
	if e.Unchanged {
		level, usually = report.LevelWarn, " Nothing differs from the target branch, so it was there before."
	} else if fresh := slices.DeleteFunc(slices.Clone(e.Surprises), func(h string) bool { return slices.Contains(e.SurprisesBefore, h) }); len(fresh) == 0 {
		// It was refused before this change too, so this change did not add it.
		level, usually = report.LevelWarn, " The target branch asks for the same, so it was there before this change."
	} else if len(fresh) < len(hosts) {
		usually += " Only what is new is listed. The target branch asks for these as well: " + strings.Join(e.SurprisesBefore, ", ") + "."
		hosts = fresh
	}
	return &report.Finding{
		Rule: RuleSurprise, Level: level,
		Count: len(hosts), Where: strings.Join(hosts, ", "),
		Title: fmt.Sprintf("The app copy tried to reach %s that antifailure.yaml does not mention.",
			plural(len(hosts), "host", "hosts")),
		Detail: "The request was refused, so nothing left the app copy." + usually + also,
		Fix: "Add an egress rule for it with the mode you intend, or leave it blocked and " +
			"set policy.egress_surprise to warn.",
	}
}

// browserFinding is a page asking for hosts no rule mentions.
func browserFinding(hosts []string) *report.Finding {
	if len(hosts) == 0 {
		return nil
	}
	return &report.Finding{
		Rule: RuleSurprise, Level: report.LevelWarn, Setup: true,
		Count: len(hosts), Where: strings.Join(hosts, ", "),
		Title: fmt.Sprintf("A page asked the test browser for %s that antifailure.yaml does not mention.",
			plural(len(hosts), "host", "hosts")),
		Detail: "The browser follows the same rules for outside calls as the services, so the request was refused.",
		Fix: "The rules to paste into antifailure.yaml are under Outbound in this report. Use mode: allow for a host a " +
			"task needs, and mode: block for the others, so that they are not reported again. A rule with mode: allow " +
			"opens the host for your services too, so look twice at a host that this change added.",
	}
}

// Containment is what the log says about whether the environment was really
// contained, as opposed to merely configured to be.
//
// The counts here are the ones nothing else surfaces. A summary that says four
// requests reached the payment provider is not an answer to "was this safe";
// the answer is whether the credential on those four requests was the sandbox
// one or the application's own, and until this type existed there was no way
// to ask.
type Containment struct {
	// Total is every decision read.
	Total int
	// Allowed, Refused, Captured and Mocked mirror the summary.
	Allowed, Refused, Captured, Mocked int
	// Sandbox is how many requests a sandbox rule decided.
	Sandbox int
	// Substituted is how many had their credential replaced on the way out.
	Substituted int
	// SandboxUnsubstituted is the number a sandbox rule let out WITHOUT
	// replacing the credential, which means the application's own credential
	// went to the provider.
	//
	// This is the number the whole type exists for. The sidecar substitutes
	// only when a value was configured for the rule's credential name, so a
	// sandbox rule whose credential never arrived forwards whatever the
	// application sent and looks, in every other column, exactly like a
	// working sandbox call. It is a containment failure that presents as a
	// success.
	SandboxUnsubstituted int
	// BrowserUnsubstituted is how many of those a page sent, with a credential the
	// application had handed it.
	BrowserUnsubstituted int
	// BrowserUnknown is how many calls of a page's a sandbox rule let out through a
	// connection nobody read, so whether they carried a credential is not known.
	BrowserUnknown int
	// HostOnly is how many decisions were made without seeing the path or
	// method, which is every HTTPS request until the environment certificate
	// lands. A rule naming paths could only half apply to one of these.
	HostOnly int
	// Stream is how many connections were not HTTP at all, and StreamHosts
	// names them.
	//
	// A separate count from HostOnly, which it is always a subset of, because
	// the two answer different questions. A host_only HTTPS request was
	// decided without the path and the sidecar could have read inside it if a
	// rule had asked. A stream connection could not be read at all, in any
	// configuration, and the modes that record or replace what travels
	// through it are refused rather than applied. "We looked at the host" and
	// "we could never look at anything else" are not the same admission.
	Stream      int
	StreamHosts []string
	// RateLimited and WaitedMs are how many requests the policy held and for
	// how long in total.
	RateLimited int
	WaitedMs    int64
	// Hosts is what was reached, worst first.
	Hosts []Host
}

// Host is one destination and what happened to the requests aimed at it.
type Host struct {
	Host string
	// Modes are the decision modes seen for this host, sorted.
	Modes []string
	// Requests is how many decisions named it.
	Requests int
	Allowed  int
	Refused  int
	// Substituted and Unsubstituted split the sandbox calls.
	Substituted   int
	Unsubstituted int
	// Declared says whether any rule in the manifest matched.
	Declared bool
}

// Observe reads the log into a containment report.
func Observe(decisions []local.Decision) Containment {
	c := Containment{Total: len(decisions)}
	byHost := map[string]*Host{}
	modes := map[string]map[string]bool{}
	// A set, so one broker connected to forty times is named once. The
	// question the list answers is which hosts nothing looked inside, and
	// that is about hosts rather than about connections.
	streamed := map[string]bool{}

	for _, d := range decisions {
		switch d.Mode {
		case "allow", "sandbox":
			c.Allowed++
		case "capture":
			c.Captured++
		case "mock":
			c.Mocked++
		default:
			c.Refused++
		}
		if d.Stream {
			c.Stream++
			if d.Host != "" {
				streamed[d.Host] = true
			}
		}
		if d.HostOnly {
			c.HostOnly++
		}
		if d.Substituted {
			c.Substituted++
		}
		if d.WaitedMs > 0 {
			c.RateLimited++
			c.WaitedMs += d.WaitedMs
		}
		if d.Browser && d.Mode == "sandbox" && d.Credential == "unknown" {
			c.BrowserUnknown++
		}
		if needsCredential(d) {
			c.Sandbox++
			if d.Browser {
				c.BrowserUnsubstituted++
			}
			if !d.Substituted {
				c.SandboxUnsubstituted++
			}
		}
		if d.Host == "" {
			continue
		}

		h, seen := byHost[d.Host]
		if !seen {
			h = &Host{Host: d.Host}
			byHost[d.Host] = h
			modes[d.Host] = map[string]bool{}
		}
		h.Requests++
		if d.Rule != "" {
			h.Declared = true
		}
		if d.Allowed {
			h.Allowed++
		} else {
			h.Refused++
		}
		if needsCredential(d) {
			if d.Substituted {
				h.Substituted++
			} else {
				h.Unsubstituted++
			}
		}
		if d.Mode != "" {
			modes[d.Host][d.Mode] = true
		}
	}

	for host := range streamed {
		c.StreamHosts = append(c.StreamHosts, host)
	}
	sort.Strings(c.StreamHosts)

	for host, h := range byHost {
		for m := range modes[host] {
			h.Modes = append(h.Modes, m)
		}
		sort.Strings(h.Modes)
		c.Hosts = append(c.Hosts, *h)
	}
	// Worst first: a host that leaked an unsubstituted credential, then one
	// nothing declared, then by traffic. Somebody who reads one row should
	// read the row that matters.
	sort.SliceStable(c.Hosts, func(i, j int) bool {
		a, b := c.Hosts[i], c.Hosts[j]
		if (a.Unsubstituted > 0) != (b.Unsubstituted > 0) {
			return a.Unsubstituted > 0
		}
		if a.Declared != b.Declared {
			return !a.Declared
		}
		if a.Requests != b.Requests {
			return a.Requests > b.Requests
		}
		return a.Host < b.Host
	})
	return c
}

// RuleUnsubstituted is the finding for a sandbox call that carried the
// application's own credential.
//
// It has no manifest policy key of its own and is always a failure. That is
// deliberate: every other finding in this system is ranked by the project's
// policy because reasonable projects disagree about how much a slow query or a
// rewritten migration matters. Nobody wants their application's live
// credential sent to a provider from an environment running unreviewed code,
// so there is no level to configure and no way to turn it down.
const RuleUnsubstituted = "egress_unsubstituted_credential"

// CredentialFinding reports sandbox calls that were never substituted.
//
// Nil when there are none, so a caller can append it unconditionally.
func CredentialFinding(c Containment) *report.Finding {
	if c.SandboxUnsubstituted == 0 {
		return nil
	}
	var hosts []string
	for _, h := range c.Hosts {
		if h.Unsubstituted > 0 {
			hosts = append(hosts, h.Host)
		}
	}
	sort.Strings(hosts)
	return &report.Finding{
		Rule: RuleUnsubstituted, Level: report.LevelFail,
		Count: c.SandboxUnsubstituted, Where: strings.Join(hosts, ", "),
		Title: fmt.Sprintf(
			"%s left the app copy under a sandbox rule without the credential being replaced.",
			plural(c.SandboxUnsubstituted, "request", "requests")),
		Detail: "A sandbox rule swaps in a sandbox credential on the way out. The " +
			"swap only happens when a value was configured for the rule's " +
			"credential name, so these requests carried whatever the application sent, " +
			"which may be a live credential." + fromPages(c.BrowserUnsubstituted),
		Fix: "Set the sandbox credential the rule names, then run this again. Until then " +
			"treat the calls to these hosts as having used the application's own credential.",
	}
}

// fromPages says how many of the calls came from the test browser, because the cure is
// a different one: the key is in the front end, where every visitor can read it.
func fromPages(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(" %s from a page in the test browser, so the application hands that credential to its front end, "+
		"where every visitor can read it.", plural(n, "of them came", "of them came"))
}

// plural picks the noun. Small enough that sharing it would cost more than it
// saves, and it is the only formatting this package does.
func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}
