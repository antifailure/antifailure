package egress_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

func TestObserve_CountsAnUnsubstitutedSandboxCall(t *testing.T) {
	t.Parallel()
	// The case the whole package exists for. Two calls to the same provider
	// under the same sandbox rule: one had its credential replaced, one did
	// not, because the rule's credential was never configured. In every other
	// column they are identical, so without this count the second is
	// indistinguishable from a working sandbox call and the application's own
	// credential reached the provider unnoticed.
	c := egress.Observe([]local.Decision{
		{Host: "api.stripe.com", Mode: "sandbox", Rule: "api.stripe.com",
			Allowed: true, Substituted: true},
		{Host: "api.stripe.com", Mode: "sandbox", Rule: "api.stripe.com",
			Allowed: true, Substituted: false},
	})

	require.Equal(t, 2, c.Sandbox)
	require.Equal(t, 1, c.Substituted)
	require.Equal(t, 1, c.SandboxUnsubstituted)

	require.Len(t, c.Hosts, 1)
	require.Equal(t, 1, c.Hosts[0].Unsubstituted)
	require.Equal(t, 1, c.Hosts[0].Substituted)
}

func TestCredentialFinding_IsAlwaysAFailureAndNamesTheHosts(t *testing.T) {
	t.Parallel()
	c := egress.Observe([]local.Decision{
		{Host: "api.stripe.com", Mode: "sandbox", Rule: "api.stripe.com", Allowed: true},
		{Host: "api.twilio.com", Mode: "sandbox", Rule: "api.twilio.com", Allowed: true},
	})

	f := egress.CredentialFinding(c)
	require.NotNil(t, f)
	// No manifest key and no configurable level. Nobody wants a live
	// credential sent to a provider from an environment running unreviewed
	// code, so there is nothing here to turn down.
	require.Equal(t, report.LevelFail, f.Level)
	require.Equal(t, egress.RuleUnsubstituted, f.Rule)
	require.Equal(t, 2, f.Count)
	require.Contains(t, f.Where, "api.stripe.com")
	require.Contains(t, f.Where, "api.twilio.com")
}

func TestCredentialFinding_IsNilWhenEverySandboxCallWasSubstituted(t *testing.T) {
	t.Parallel()
	c := egress.Observe([]local.Decision{
		{Host: "api.stripe.com", Mode: "sandbox", Rule: "api.stripe.com",
			Allowed: true, Substituted: true},
	})
	require.Nil(t, egress.CredentialFinding(c))
}

func TestObserve_RanksTheWorstHostFirst(t *testing.T) {
	t.Parallel()
	c := egress.Observe([]local.Decision{
		// Lots of ordinary traffic to a declared host.
		{Host: "api.declared.com", Mode: "allow", Rule: "api.declared.com", Allowed: true},
		{Host: "api.declared.com", Mode: "allow", Rule: "api.declared.com", Allowed: true},
		{Host: "api.declared.com", Mode: "allow", Rule: "api.declared.com", Allowed: true},
		// One host nothing declared.
		{Host: "surprise.corp", Mode: "block"},
		// One leaked credential, which outranks everything.
		{Host: "api.stripe.com", Mode: "sandbox", Rule: "api.stripe.com", Allowed: true},
	})

	require.Equal(t, "api.stripe.com", c.Hosts[0].Host,
		"a host that carried an unreplaced credential is read first")
	require.Equal(t, "surprise.corp", c.Hosts[1].Host,
		"then one nothing in the manifest declared")
	require.Equal(t, "api.declared.com", c.Hosts[2].Host)
}

func TestObserve_CountsHostOnlyAndRateLimiting(t *testing.T) {
	t.Parallel()
	c := egress.Observe([]local.Decision{
		{Host: "a.corp", Mode: "allow", Rule: "a.corp", Allowed: true,
			HostOnly: true, WaitedMs: 500, Limit: "10 a second"},
		{Host: "a.corp", Mode: "allow", Rule: "a.corp", Allowed: true, WaitedMs: 250},
	})

	require.Equal(t, 1, c.HostOnly,
		"a decision made without seeing the path could only half apply a rule")
	require.Equal(t, 2, c.RateLimited)
	require.Equal(t, int64(750), c.WaitedMs,
		"a request the policy held is not a slow application")
}

func TestSummarise_NamesOnlyUndeclaredHostsAsSurprises(t *testing.T) {
	t.Parallel()
	// A blocked host that a rule DID match is a policy working as written,
	// not a surprise. Only a refusal with no matching rule means the manifest
	// never mentioned the destination.
	e := egress.Summarise([]local.Decision{
		{Host: "declared-but-blocked.corp", Mode: "block", Rule: "declared-but-blocked.corp"},
		{Host: "nobody-declared.corp", Mode: "block"},
	})

	require.Equal(t, 2, e.Refused)
	require.Equal(t, []string{"nobody-declared.corp"}, e.Surprises)
}

func TestFinding_RespectsTheProjectPolicy(t *testing.T) {
	t.Parallel()
	e := egress.Summarise([]local.Decision{{Host: "nobody.corp", Mode: "block"}})

	require.Nil(t, egress.Finding(e, report.Policy{EgressSurprise: report.LevelIgnore}),
		"a project that set this to ignore gets no finding")

	warn := egress.Finding(e, report.Policy{EgressSurprise: report.LevelWarn})
	require.NotNil(t, warn)
	require.Equal(t, report.LevelWarn, warn.Level,
		"the level comes from the manifest, never from the caller")
}

func TestObserve_HandlesAnEmptyLog(t *testing.T) {
	t.Parallel()
	c := egress.Observe(nil)
	require.Equal(t, 0, c.Total)
	require.Empty(t, c.Hosts)
	require.Nil(t, egress.CredentialFinding(c))
}

// A connection nothing looked inside is counted and its host is named.
//
// The field this asserts on exists because two before it did not. waited_ms
// and synthesized were both written by the sidecar for months into a struct
// with no field for them, so json.Unmarshal dropped them and every consumer
// downstream saw a rate limited call and a model's invention as ordinary
// allowed requests. A stream flag written by the sidecar and read by nobody
// would be the third, and the thing it would hide is larger: how much of an
// environment's traffic was never inspected at all.
//
// Counted separately from host_only, which every stream decision also sets,
// because the two are different admissions. A host_only HTTPS request was
// decided without its path and could have been read if a rule had asked. A
// stream connection could never have been read, in any configuration.
func TestObserve_NamesTheHostsNothingLookedInside(t *testing.T) {
	t.Parallel()
	c := egress.Observe([]local.Decision{
		{Host: "af.servicebus.windows.net", Mode: "allow", Rule: "af.servicebus.windows.net",
			Allowed: true, HostOnly: true, Stream: true},
		{Host: "af.servicebus.windows.net", Mode: "allow", Rule: "af.servicebus.windows.net",
			Allowed: true, HostOnly: true, Stream: true},
		{Host: "api.stripe.com", Mode: "allow", Rule: "api.stripe.com",
			Allowed: true, HostOnly: true},
	})

	require.Equal(t, 2, c.Stream,
		"two connections were decided without anything inside them being read")
	require.Equal(t, 3, c.HostOnly,
		"every stream decision is host only as well, and the HTTPS one is too")
	require.Equal(t, []string{"af.servicebus.windows.net"}, c.StreamHosts,
		"the broker connected to twice is named once, and the HTTPS host is not named at all")
}

func TestSummarise_NamesTheWebsocketsNobodyLookedInside(t *testing.T) {
	t.Parallel()
	e := egress.Summarise([]local.Decision{
		{Host: "b.corp", Mode: "allow", Allowed: true, Status: 101},
		{Host: "a.corp", Mode: "allow", Allowed: true, Status: 101},
		{Host: "a.corp", Mode: "allow", Allowed: true, Status: 101},
		{Host: "c.corp", Mode: "allow", Allowed: true, Status: 200},
		{Host: "d.corp", Mode: "block", Status: 101},
	})
	require.Equal(t, 3, e.Sockets)
	require.Equal(t, []string{"a.corp", "b.corp"}, e.SocketHosts)
	md := report.Run{Egress: e}.Markdown()
	require.Contains(t, md, "3 websockets were opened to a.corp, b.corp. What was sent inside was not looked at.")
	require.NotContains(t, report.Run{Egress: egress.Summarise(nil)}.Markdown(), "websocket")
}

// The browser's requests are counted with everything else, and judged on their own.
func TestTheBrowsersHostsAreCountedAndOnlyWarn(t *testing.T) {
	policy := report.Policy{EgressSurprise: report.LevelFail}
	decisions := []local.Decision{
		{Host: "login.shop.corp", Mode: "allow", Rule: "login.shop.corp", Allowed: true, Browser: true},
		{Host: "fonts.shop.corp", Mode: "block", Browser: true},
		{Host: "ads.shop.corp", Mode: "block", Rule: "ads.shop.corp", Browser: true},
		{Host: "pay.shop.corp", Mode: "sandbox", Rule: "pay.shop.corp", Allowed: true, Browser: true, Credential: "no"},
	}
	e := egress.Summarise(decisions)
	require.Equal(t, 2, e.Allowed)
	require.Equal(t, 2, e.Refused)
	require.Empty(t, e.Surprises)
	require.Equal(t, []string{"fonts.shop.corp"}, e.BrowserSurprises)
	require.Zero(t, e.Unsubstituted, "the page carried none")
	require.Zero(t, egress.Observe(decisions).SandboxUnsubstituted)

	f := egress.Finding(e, policy)
	require.NotNil(t, f)
	require.Equal(t, report.LevelWarn, f.Level)
	require.Contains(t, f.Fix, "under Outbound")
	require.Nil(t, egress.Finding(e, report.Policy{EgressSurprise: report.LevelIgnore}))
	run := report.Run{Egress: e, Findings: []report.Finding{*f}}
	require.Contains(t, run.Markdown(), "Outbound: 2 allowed, 2 refused")
	require.Contains(t, run.Markdown(), "```yaml\n    - host: fonts.shop.corp\n      mode: allow\n```")

	require.NotContains(t, run.Markdown(), "This change is not always its cause")
	run.Findings = append(run.Findings, report.Finding{Rule: "x", Level: report.LevelWarn, Title: "another"})
	require.Contains(t, run.Markdown(), "This change is not always its cause")

	// A service that asks for the same host is the failure it always was.
	e = egress.Summarise(append(decisions, local.Decision{Host: "fonts.shop.corp", Mode: "block"}))
	require.Equal(t, []string{"fonts.shop.corp"}, e.Surprises)
	require.Empty(t, e.BrowserSurprises)
	require.Equal(t, report.LevelFail, egress.Finding(e, policy).Level)

	// Beside another host of a service's, it is still named.
	e = egress.Summarise(append(decisions[:4:4], local.Decision{Host: "api.shop.corp", Mode: "block"}))
	require.Contains(t, egress.Finding(e, policy).Detail, "asked the test browser for fonts.shop.corp")
}

// A page may carry the application's own key, which nobody replaces.
func TestWhatAPageCarriedToASandboxIsSaid(t *testing.T) {
	call := func(host, credential string, allowed bool) local.Decision {
		return local.Decision{Host: host, Mode: "sandbox", Rule: host, Browser: true, Credential: credential, Allowed: allowed}
	}
	decisions := []local.Decision{
		call("yes.shop.corp", "yes", true), call("no.shop.corp", "no", true),
		call("live.shop.corp", "yes", false), call("unread.shop.corp", "unknown", true),
		// The tunnel the requests came in, which is not a request.
		call("yes.shop.corp", "", true),
		{Host: "yes.shop.corp", Mode: "sandbox", Rule: "yes.shop.corp", Allowed: true, Substituted: true},
	}
	e := egress.Summarise(decisions)
	require.Equal(t, 2, e.Sandbox)
	require.Equal(t, 1, e.Substituted)
	require.Equal(t, 1, e.Unsubstituted)
	require.Equal(t, 1, e.BrowserUnsubstituted)
	require.Equal(t, []string{"yes.shop.corp"}, e.UnsubstitutedHosts)
	require.Equal(t, []string{"yes.shop.corp"}, e.BrowserCredentials)
	require.Equal(t, []string{"live.shop.corp"}, e.BrowserLive)
	require.Equal(t, []string{"unread.shop.corp (1 request)"}, e.BrowserUnknown)
	require.Equal(t, 1, e.Refused, "the live one did not leave")
	body := report.Run{Egress: e}.Markdown()
	require.Contains(t, body, "1 of those came from a page in the test browser, to yes.shop.corp")
	require.Contains(t, body, "tried to send a live credential to live.shop.corp, and was refused")
	require.Contains(t, body, "Could not tell whether a page sent a credential of its own to unread.shop.corp (1 request)")
	require.NotContains(t, body, "no.shop.corp")

	c := egress.Observe(decisions)
	require.Equal(t, 1, c.SandboxUnsubstituted)
	require.Equal(t, 1, c.BrowserUnsubstituted)
	require.Equal(t, 1, c.BrowserUnknown)
	require.Contains(t, egress.CredentialFinding(c).Detail, "1 of them came from a page in the test browser")
	require.Equal(t, "yes.shop.corp", egress.CredentialFinding(c).Where)
	require.Nil(t, egress.CredentialFinding(egress.Observe(decisions[1:2])))
}

func TestAnotherPlaceOnThisMachineIsNotOfferedARule(t *testing.T) {
	e := egress.Summarise([]local.Decision{{Host: "127.0.0.1:2375", Mode: "block", Browser: true}, {Host: "[::1]:9000", Mode: "block", Browser: true}})
	require.Equal(t, []string{"127.0.0.1:2375", "[::1]:9000"}, e.BrowserLocal)
	require.Empty(t, e.BrowserSurprises)
	require.Nil(t, egress.Finding(e, report.Policy{EgressSurprise: report.LevelFail}))
	body := report.Run{Egress: e}.Markdown()
	require.Contains(t, body, "A page asked for 127.0.0.1:2375")
	require.NotContains(t, body, "- host: 127.0.0.1")
}

// A name only the services know is nowhere outside, so nothing was kept from leaving.
func TestANameInsideIsACaseOfItsOwn(t *testing.T) {
	e := egress.Summarise([]local.Decision{{Host: "api", Mode: "block", Via: "internal", Browser: true}})
	require.Equal(t, []string{"api"}, e.BrowserInside)
	require.Zero(t, e.Refused)
	require.Empty(t, e.BrowserSurprises)
	body := report.Run{Egress: e}.Markdown()
	require.Contains(t, body, "A page asked for api, a name only the services know")
	require.NotContains(t, body, "- host: api")
}

func TestTheReportClaimsNothingItDidNotWatch(t *testing.T) {
	body := report.Run{Egress: &report.Egress{BrowserUnwatched: []string{"The runner is older."}}}.Markdown()
	require.Contains(t, body, "These counts are not all that left. The runner is older.")
}

func TestARuleToPasteSaysWhoElseItLetsOut(t *testing.T) {
	body := report.Run{Egress: &report.Egress{BrowserSurprises: []string{"a.shop.corp"}}}.Markdown()
	require.Contains(t, body, "opens the host for your services too, so look twice at a host that this change added")
}

// The block is pasted, so it is not escaped, so it takes nothing but names.
func TestARuleToPasteIsOnlyEverAName(t *testing.T) {
	body := report.Run{Egress: &report.Egress{BrowserSurprises: []string{"a.shop.corp", "```\n<b>x"}}}.Markdown()
	require.Contains(t, body, "- host: a.shop.corp")
	require.NotContains(t, body, "<b>x")
}

// A test types such names, and so does the inspection, which the base branch does not
// get. Nobody can own one, so none is a dependency.
func TestAMadeUpNameIsListedAndIsNoSurprise(t *testing.T) {
	policy := report.Policy{EgressSurprise: report.LevelFail}
	for _, browser := range []bool{false, true} {
		for _, host := range []string{"example.test", "feeds.example.test", "A.Example:443", "x.invalid.", "a.localhost.",
			"example.com", "www.example.com:80", "example.net", "b.example.org"} {
			e := egress.Summarise([]local.Decision{{Host: host, Mode: "block", Browser: browser}})
			require.Nil(t, egress.Finding(e, policy), host)
			require.Equal(t, []string{host}, e.MadeUp)
			require.Equal(t, 1, e.Refused, "it is refused all the same")
			require.Contains(t, report.Run{Egress: e}.Markdown(), "Refused made-up hosts: ")
		}
		for _, host := range []string{"notexample.com", "example.com.evil.io", "example.test.io", "mytest", "test", "example.co", "contest"} {
			e := egress.Summarise([]local.Decision{{Host: host, Mode: "block", Browser: browser}})
			require.NotNil(t, egress.Finding(e, policy), host)
			require.Empty(t, e.MadeUp, host)
		}
	}
}
