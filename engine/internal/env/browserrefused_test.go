package env

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func refusedBy(host, rule string) local.Decision {
	return local.Decision{Host: host, Mode: "block", Rule: rule, Browser: true, Via: "proxy"}
}

// ended is one workflow's result with what its page was refused.
func ended(verdict, cause string, refused ...RefusedRequest) *TestReport {
	r := WorkflowResult{Workflow: "w", Refused: refused}
	r.Outcome.Verdict, r.Outcome.Cause, r.Outcome.Detail = verdict, cause, "What the runner said."
	report := &TestReport{Results: []WorkflowResult{r}}
	switch verdict {
	case "fail":
		report.Failed = 1
	case "unverified":
		report.Unverified = 1
	case "blocked":
		report.Blocked = 1
	case "pass":
		report.Passed = 1
	}
	return report
}

func explained(report *TestReport, decisions ...local.Decision) WorkflowResult {
	o := &Orchestrator{readDecisions: func(context.Context, int) ([]local.Decision, error) {
		return append([]local.Decision{}, decisions...), nil
	}}
	o.explainRefusals(context.Background(), "", report)
	return report.Results[0]
}

func TestAHostNoRuleNamesThatThePageNeededIsAGapInTheSetup(t *testing.T) {
	for name, asked := range map[string]RefusedRequest{
		"a customer's own name":         {Host: "acme.shop.example.test", Port: 443, Kind: "document", Needed: "yes"},
		"the application's own scripts": {Host: "cdn.shop.example.test", Port: 443, Kind: "script", Needed: "yes"},
		"a payment form":                {Host: "js.stripe.com", Port: 443, Kind: "script", Needed: "yes"},
	} {
		t.Run(name, func(t *testing.T) {
			report := ended("fail", "expectation-not-met", asked)
			got := explained(report, refusedBy(asked.Host, ""))
			require.Equal(t, "blocked", got.Outcome.Verdict)
			require.Equal(t, "environment-incomplete", got.Outcome.Cause)
			require.Regexp(t, `^The setup has a gap: no egress rule mentions `+asked.Host, got.Outcome.Detail)
			require.Contains(t, got.Outcome.Detail, "- { host: "+asked.Host+", mode: allow }")
			require.Contains(t, got.Outcome.Detail, "for your services too")
			require.Contains(t, got.Outcome.Detail, "What the runner said.")
			require.Equal(t, [2]int{0, 1}, [2]int{report.Failed, report.Blocked}, "the counts move with it")
		})
	}
}

func TestAnErrorThatIsTheRefusalIsNotTheApplications(t *testing.T) {
	page := RefusedRequest{Host: "acme.shop.example.test", Port: 80, Kind: "document", Needed: "yes"}
	// Over plain http the refusal is a page that answers 403, and the runner reads that
	// as an error of the application's.
	first := ended("fail", "application-error", page)
	first.Results[0].Outcome.Reproduction = []string{"1. Open /", "Got: a failure of the application"}
	got := explained(first, refusedBy(page.Host, ""))
	require.Equal(t, "blocked", got.Outcome.Verdict)
	require.Equal(t, []string{"1. Open /"}, got.Outcome.Reproduction)
	require.NotContains(t, got.Outcome.Detail, "What the runner said.", "that is about the refusal and calls it the application's")
	page.Kind = "frame"
	require.Equal(t, "fail", explained(ended("fail", "application-error", page), refusedBy(page.Host, "")).Outcome.Verdict)

	// A form somebody else draws never came, so nobody could sign in.
	form := ended("fail", "application-error", RefusedRequest{Host: "js.example.test", Port: 443, Kind: "script", Needed: "yes"})
	form.Results[0].Steps = []string{"Sign in as owner: no form was found"}
	require.Equal(t, "blocked", explained(form, refusedBy("js.example.test", "")).Outcome.Verdict)
	form = ended("fail", "application-error", RefusedRequest{Host: "js.example.test", Port: 443, Kind: "script", Needed: "yes"})
	form.Results[0].Steps = []string{"Sign in as owner: signed in", "Open http://127.0.0.1/"}
	require.Equal(t, "fail", explained(form, refusedBy("js.example.test", "")).Outcome.Verdict)
}

func TestANameThatLeadsToAPrivateAddressIsNotAFaultOfTheChange(t *testing.T) {
	page := RefusedRequest{Host: "acme.club.example.test", Port: 80, Kind: "document", Needed: "yes"}
	d := local.Decision{Host: page.Host, Mode: "allow", Rule: "*.club.example.test", Allowed: true, Browser: true, Status: 502,
		Error: "acme.club.example.test: 10.0.0.4 is a private address outside this environment"}
	got := explained(ended("fail", "application-error", page), d)
	require.Equal(t, "blocked", got.Outcome.Verdict)
	require.Contains(t, got.Outcome.Detail, "- { host: 10.0.0.4, mode: allow }")
	d.Error = "connection refused"
	require.Equal(t, "fail", explained(ended("fail", "application-error", page), d).Outcome.Verdict)
}

func TestARefusedTrackerHidesNoBug(t *testing.T) {
	tracker := RefusedRequest{Host: "tracker.example.test", Port: 443, Kind: "script", Needed: "unknown"}
	got := explained(ended("fail", "expectation-not-met", tracker), refusedBy(tracker.Host, ""))
	require.Equal(t, "fail", got.Outcome.Verdict)
	require.Regexp(t, `^What the runner said\. The egress rules also refused tracker\.example\.test`, got.Outcome.Detail)
	require.Contains(t, got.Outcome.Detail, "Nothing on the page shows whether that mattered")

	// Nothing was held against the application here, so there is no bug to hide.
	got = explained(ended("unverified", "page-unreadable", tracker), refusedBy(tracker.Host, ""))
	require.Equal(t, "blocked", got.Outcome.Verdict)

	// The application's own error stands beside a page that did need the host.
	needed := RefusedRequest{Host: "js.example.test", Port: 443, Kind: "script", Needed: "yes"}
	got = explained(ended("fail", "application-error", needed), refusedBy(needed.Host, ""))
	require.Equal(t, "fail", got.Outcome.Verdict)
	require.Contains(t, got.Outcome.Detail, "The error is the application's own.")
}

func TestARefusalOnlyCountsWhenTheLogHasIt(t *testing.T) {
	needed := RefusedRequest{Host: "js.example.test", Port: 443, Kind: "script", Needed: "yes"}
	same := func(name string, decisions ...local.Decision) {
		t.Helper()
		got := explained(ended("fail", "expectation-not-met", needed), decisions...)
		require.Equal(t, "fail", got.Outcome.Verdict, name)
		require.Equal(t, "What the runner said.", got.Outcome.Detail, name)
	}
	same("blocked by name", refusedBy(needed.Host, "js.example.test"))
	same("a page that forged it")
	same("a service asked, and not the page", local.Decision{Host: needed.Host, Mode: "block"})
	same("another host", refusedBy("other.example.test", ""))
	require.Equal(t, "pass", explained(ended("pass", "succeeded", needed), refusedBy(needed.Host, "")).Outcome.Verdict)
}

func TestWhatNoRuleOpensGetsNoRuleToPaste(t *testing.T) {
	got := explained(ended("fail", "expectation-not-met", RefusedRequest{Host: "127.0.0.1", Port: 9000, Kind: "fetch", Needed: "yes"}), refusedBy("127.0.0.1:9000", ""))
	require.Equal(t, "fail", got.Outcome.Verdict)
	require.Contains(t, got.Outcome.Detail, "127.0.0.1:9000 on the machine the test runs on")
	inside := refusedBy("api", "")
	inside.Via = "internal"
	got = explained(ended("fail", "expectation-not-met", RefusedRequest{Host: "api", Port: 4000, Kind: "fetch", Needed: "yes"}), inside)
	require.Equal(t, "fail", got.Outcome.Verdict, "a page that asks for it is broken for a visitor too")
	require.Contains(t, got.Outcome.Detail, "a name only the services know")
	require.NotContains(t, got.Outcome.Detail, "mode: allow")
}

func TestAConnectionNobodyCarriedIsNotAMissingRule(t *testing.T) {
	report := ended("fail", "expectation-not-met", RefusedRequest{Host: "js.example.test", Port: 443, Kind: "script", Needed: "yes"})
	o := &Orchestrator{readDecisions: func(context.Context, int) ([]local.Decision, error) { return nil, errors.New("no log") }}
	o.browser.cannotCarry("pods/exec is forbidden")
	o.explainRefusals(context.Background(), "", report)
	got := report.Results[0].Outcome
	require.Equal(t, "blocked", got.Verdict)
	require.Contains(t, got.Detail, "could not reach anything outside the application: pods/exec is forbidden")
	require.NotContains(t, got.Detail, "mode: allow")
	require.Len(t, o.BrowserNotes(), 1)
	require.Contains(t, o.BrowserNotes()[0], "pods/exec is forbidden")
}

// On a cluster the log cannot be read, and the rules are asked instead.
func TestWithoutTheLogTheRulesAnswer(t *testing.T) {
	m := &schema.Manifest{
		Services: []schema.Service{{Name: "api"}},
		Egress:   &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{{Host: "ads.example.test", Mode: schema.ModeBlock}, {Host: "ok.example.test", Mode: schema.ModeAllow}}},
	}
	for host, want := range map[string]string{
		"js.example.test": "blocked", "ads.example.test": "fail", "ok.example.test": "fail", "api": "fail", "localhost": "fail",
	} {
		o := &Orchestrator{opts: Options{Manifest: m}, readDecisions: func(context.Context, int) ([]local.Decision, error) { return nil, errors.New("no log on a cluster") }}
		report := ended("fail", "expectation-not-met", RefusedRequest{Host: host, Port: 443, Kind: "script", Needed: "yes"})
		o.explainRefusals(context.Background(), "", report)
		require.Equal(t, want, report.Results[0].Outcome.Verdict, host)
	}
}

func TestWithoutTheLogAnOpenPolicyIsNotAGap(t *testing.T) {
	o := &Orchestrator{opts: Options{Manifest: &schema.Manifest{Egress: &schema.Egress{Default: schema.ModeAllow}}}, readDecisions: func(context.Context, int) ([]local.Decision, error) { return nil, errors.New("no log on a cluster") }}
	report := ended("fail", "expectation-not-met", RefusedRequest{Host: "js.example.test", Port: 443, Kind: "script", Needed: "yes"})
	o.explainRefusals(context.Background(), "", report)
	require.Equal(t, "fail", report.Results[0].Outcome.Verdict)
}

func TestALongListOfHostsIsCutAndCounted(t *testing.T) {
	var refused []RefusedRequest
	var decisions []local.Decision
	for _, h := range []string{"a.test", "b.test", "c.test", "d.test", "e.test", "f.test", "g.test"} {
		refused = append(refused, RefusedRequest{Host: h, Port: 443, Kind: "script", Needed: "yes"})
		decisions = append(decisions, refusedBy(h, ""))
	}
	got := explained(ended("fail", "expectation-not-met", refused...), decisions...)
	require.Contains(t, got.Outcome.Detail, "e.test and 2 more")
	require.NotContains(t, got.Outcome.Detail, "f.test")
}

func TestAnExplorationSaysWhatWasInTheWay(t *testing.T) {
	o := &Orchestrator{readDecisions: func(context.Context, int) ([]local.Decision, error) {
		return []local.Decision{refusedBy("login.example.test", "")}, nil
	}}
	o.browser.answered("", true, []byte(`{"gate":{"used":true,"refused":{
		"explore-look":[{"host":"login.example.test","port":443,"kind":"document","needed":"yes"}],
		"access-owner":[{"host":"login.example.test","port":443,"kind":"document","needed":"yes"}]}}}`))
	report := &explore.Report{Explorations: []explore.Exploration{{Name: "look"}, {Name: "access-probe"}, {Name: "other"}}}
	report.Explorations[0].Outcome.Verdict = "pass"
	report.Explorations[1].Outcome.Verdict, report.Explorations[1].Outcome.Cause = "blocked", "environment-incomplete"
	report.Explorations[2].Outcome.Verdict = "pass"
	o.explainExplored(context.Background(), report)
	require.Regexp(t, "^The setup has a gap", report.Explorations[0].Outcome.Detail)
	require.Equal(t, "pass", report.Explorations[0].Outcome.Verdict)
	require.Regexp(t, "^The setup has a gap", report.Explorations[1].Outcome.Detail)
	require.Empty(t, report.Explorations[2].Outcome.Detail)
}

func TestARunnerThatSaysNothingAboutTheGateIsReported(t *testing.T) {
	unwatched := func(surface string, gated bool, out string) []string {
		o := &Orchestrator{}
		o.browser.answered(surface, gated, []byte(out))
		return o.BrowserUnwatched()
	}
	require.Contains(t, unwatched("", true, `{"results":[]}`)[0], "Run af runner install")
	require.Empty(t, unwatched("", true, `{"results":[],"gate":{"used":true}}`))
	require.Empty(t, unwatched("terminal", false, `{}`))
	require.Contains(t, unwatched("ios", false, `{}`)[0], "phone")
	require.Contains(t, unwatched("desktop", false, `{}`)[0], "desktop application")
}

func TestTheRunSpeaksForEveryEnvironmentItDrove(t *testing.T) {
	run, twin := &Orchestrator{}, &Orchestrator{}
	run.browser.cannotCarry("no exec")
	twin.browser.cannotCarry("no exec")
	twin.browser.answered("", true, []byte(`{}`))
	run.browser.adopt(&twin.browser)
	require.Len(t, run.BrowserNotes(), 1, "said once")
	require.Len(t, run.BrowserUnwatched(), 1)
}

func TestThePreviousReleasesPagesAreNamed(t *testing.T) {
	o := &Orchestrator{}
	o.namePreviousRelease([]local.Decision{{Host: "api.example.test", Mode: "block"}})
	require.Empty(t, o.BrowserNotes(), "no page of it asked for anything")
	o.namePreviousRelease([]local.Decision{refusedBy("fonts.example.test", ""), {Host: "a.test", Mode: "allow", Rule: "a.test", Allowed: true, Browser: true}})
	require.Contains(t, o.BrowserNotes()[0], "1 requests to other hosts that were allowed, 1 that were refused")
	require.Contains(t, o.BrowserNotes()[0], "fonts.example.test")
}

func TestOnlyAHostIsReadAsOne(t *testing.T) {
	good := RefusedRequest{Host: "a-b.example.test", Port: 443, Kind: "script", Needed: "yes"}
	require.Equal(t, []RefusedRequest{good}, readRefused([]RefusedRequest{
		{Host: "x, mode: allow }", Kind: "script", Needed: "yes"}, {Host: "a.test", Kind: "a b", Needed: "yes"}, {Host: "a.test", Kind: "script", Needed: "very"}, good,
	}))
}
