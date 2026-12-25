package cli

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/canaryleak"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A live Stripe secret key shape: the prefix the verify credential detector
// knows, followed by enough entropy for it to read as a credential rather than a
// word. Split so this test file does not itself carry a string a secret scanner
// matches, the same care canaryleak_test takes.
const runnerSecret = "sk" + "_live_" + "0123456789abcdefghijABCDEF"

// scanEvidence runs the real canary_leak family over the evidence a run
// captured, with a policy that makes a secret reportable, the way the collector
// hands it. It returns the finding rules so a test asserts the seam fired.
func scanEvidence(t *testing.T, run *report.Run) []report.Finding {
	t.Helper()
	fam := canaryleak.New()
	in := security.Input{
		Policy: report.Policy{Security: map[report.PolicyKey]report.Level{
			canaryleak.KeySecret: report.LevelFail,
			canaryleak.KeyPII:    report.LevelWarn,
		}},
		Golden: security.NewGoldenView(nil),
	}.WithRunArtifacts(security.RunArtifacts{Evidence: explorationEvidence(run.Exploration)})
	findings, err := fam.Probe(context.Background(), in)
	require.NoError(t, err)
	return findings
}

// TestExplorationEvidence_NilAndEmpty proves the boundary of the fold: nothing
// to fold is empty evidence, which the family reads as "not handed evidence"
// rather than "found none", so a run that explored nothing never reads as a
// clean secret scan by accident.
func TestExplorationEvidence_NilAndEmpty(t *testing.T) {
	require.Equal(t, security.Evidence{}, explorationEvidence(nil), "no exploration folds to empty")
	ev := explorationEvidence(&report.Exploration{})
	require.Empty(t, ev.DOM, "an exploration that captured nothing has no DOM")
	require.Empty(t, ev.Responses, "an exploration that captured nothing has no responses")
}

// TestExplorationEvidence_CanaryLeakFiresOnACapturedResponse is the end-to-end
// proof of the capture seam: a response body the runner recorded against the
// twin, carrying a secret by shape, is folded into the evidence canary_leak
// scans, and the family fires. This is the producer (runner evidence.responses)
// -> explorationEvidence -> consumer (canary_leak shape) path, dead before the
// runner emitted a body, since the stream it scans was always empty.
func TestExplorationEvidence_CanaryLeakFiresOnACapturedResponse(t *testing.T) {
	var x explore.Exploration
	// The shape the runner now emits: a same-origin response body with a secret
	// compiled into it, exactly as a client bundle leaks a build-time key.
	x.Evidence.Responses = []string{"window.__STRIPE_KEY='" + runnerSecret + "';"}
	run := &report.Run{Exploration: &report.Exploration{Results: []explore.Exploration{x}}}

	findings := scanEvidence(t, run)
	require.NotEmpty(t, findings, "the captured response fed canary_leak's shape detector and it fired")
	require.Equal(t, string(canaryleak.KeySecret), findings[0].Rule, "the leak is reported as a secret")
	require.Equal(t, report.LevelFail, findings[0].Level)
	// The value stays inside the engine: no field of the finding carries it.
	for _, f := range findings {
		require.NotContains(t, f.Detail+f.Title+f.Where+f.Fix, runnerSecret,
			"the captured secret never crosses into a finding")
	}
}

// TestExplorationEvidence_CanaryLeakFiresOnACapturedDOM proves the DOM stream is
// folded too: a private key rendered into a page the runner captured is caught.
func TestExplorationEvidence_CanaryLeakFiresOnACapturedDOM(t *testing.T) {
	var x explore.Exploration
	x.Evidence.DOM = []string{"-----BEGIN RSA PRIVATE KEY-----\nMIIfake\n-----END RSA PRIVATE KEY-----"}
	run := &report.Run{Exploration: &report.Exploration{Results: []explore.Exploration{x}}}

	findings := scanEvidence(t, run)
	require.NotEmpty(t, findings, "the captured DOM fed canary_leak's shape detector and it fired")
	require.Equal(t, string(canaryleak.KeySecret), findings[0].Rule)
}

// TestExplorationEvidence_OrdinaryCaptureIsClean is the liveness arm: the same
// wiring over a captured body and DOM with nothing sensitive produces no
// finding, so the seam can say no and is not a check an operator would turn off.
func TestExplorationEvidence_OrdinaryCaptureIsClean(t *testing.T) {
	var x explore.Exploration
	x.Evidence.Responses = []string{`{"status":"ok","count":3}`}
	x.Evidence.DOM = []string{"<html><body><h1>Orders</h1><p>Your order shipped.</p></body></html>"}
	run := &report.Run{Exploration: &report.Exploration{Results: []explore.Exploration{x}}}

	require.Empty(t, scanEvidence(t, run), "an ordinary captured page proves nothing")
}

// The owner may read their own planted name once the same run has shown that
// nobody else can. Anything missing from that look leaves the finding.
func TestCanaryLeak_TheOwnerIsExcusedWhenEverybodyElseIsRefused(t *testing.T) {
	const planted = "only-the-owner-may-list-this"
	m := &schema.Manifest{
		Personas: []schema.Persona{{Name: "owner"}, {Name: "viewer"}, {Name: "visitor", Login: schema.LoginNone}},
		Security: &schema.Security{Access: &schema.SecurityAccess{Objects: []schema.AccessObject{
			{Route: "/t", ID: "1", ObjectClass: "the engine tokens", Canary: planted, Owner: schema.AccessOwner{Persona: "owner"}},
			{Route: "/m", ID: "2", ObjectClass: "a member of another company", Canary: "elsewhere", Owner: schema.AccessOwner{Tenant: "other"}},
		}}},
	}
	goal := func(persona, text string) explore.Exploration {
		x := explore.Exploration{Name: "goal-of-" + persona, Persona: persona, Visited: []string{"/"}}
		x.Outcome.Verdict = report.VerdictPass
		x.Evidence.DOM, x.Evidence.Responses = []string{"page " + text}, []string{"body " + text}
		return x
	}
	type run struct {
		goals  []explore.Exploration
		probed []explore.Observation
	}
	both := []string{"read as owner", "read as owner"}
	// at is what one account got for the owner's object.
	at := func(r *run, who string) *explore.Observation {
		for i := range r.probed {
			if o := &r.probed[i]; o.ActorUser == who && o.Route == "/t" {
				return o
			}
		}
		return nil
	}
	for name, tc := range map[string]struct {
		change func(*run)
		want   []string
	}{
		"everybody else is refused":    {func(*run) {}, nil},
		"the owner got a 201":          {func(r *run) { at(r, "owner").Status = 201 }, nil},
		"somebody got a 401 or a 404":  {func(r *run) { at(r, "viewer").Status, at(r, "").Status = 404, 401 }, nil},
		"the other object is broken":   {func(r *run) { r.probed[1].Status = 500 }, nil},
		"an account is missing":        {func(r *run) { r.probed = r.probed[:6] }, both},
		"nobody was not tried":         {func(r *run) { r.probed = r.probed[2:] }, both},
		"the owner was not tried":      {func(r *run) { at(r, "owner").Route = "/elsewhere" }, both},
		"a 500":                        {func(r *run) { at(r, "viewer").Status = 500 }, both},
		"a 429":                        {func(r *run) { at(r, "viewer").Status = 429 }, both},
		"a redirect":                   {func(r *run) { at(r, "viewer").Status = 302 }, both},
		"no answer":                    {func(r *run) { at(r, "viewer").Status = 0 }, both},
		"a 200 without the value":      {func(r *run) { at(r, "viewer").Status = 200 }, both},
		"a refusal that holds it":      {func(r *run) { at(r, "viewer").VictimContentPresent = true }, both},
		"the owner is refused":         {func(r *run) { at(r, "owner").Status = 403 }, both},
		"the owner got something else": {func(r *run) { at(r, "owner").VictimContentPresent = false }, both},
		"the probe never ran":          {func(r *run) { r.probed = nil }, both},
		"no goal ran signed out":       {func(r *run) { r.goals = r.goals[:1] }, both},
		"the stranger was stopped":     {func(r *run) { r.goals[1].Outcome.Verdict = "blocked" }, both},
		"the stranger saw no page":     {func(r *run) { r.goals[1].Evidence.DOM = nil }, both},
		"the stranger went nowhere":    {func(r *run) { r.goals[1].Visited = nil }, both},
		"the stranger sees it too":     {func(r *run) { r.goals[1] = goal("visitor", planted) }, []string{"read as visitor", "read as visitor"}},
		"another company's data":       {func(r *run) { r.goals[0] = goal("owner", "elsewhere") }, both},
	} {
		t.Run(name, func(t *testing.T) {
			r := run{goals: []explore.Exploration{goal("owner", planted), goal("visitor", "nothing")}}
			for _, who := range []string{"", "owner", "viewer", "visitor"} {
				for _, obj := range m.Security.Access.Objects {
					o := explore.Observation{Route: obj.Route, ObjectClass: obj.ObjectClass, OwnerUser: obj.Owner.Persona,
						ActorUser: who, Anonymous: who == "", Status: 403}
					if who != "" && who == obj.Owner.Persona {
						o.Status, o.VictimContentPresent = 200, true
					}
					r.probed = append(r.probed, o)
				}
			}
			tc.change(&r)
			reg := security.NewRegistry()
			reg.Register(canaryleak.New())
			got := securityFindings(context.Background(), testEnv(), &fakeReader{profile: codeProfile()}, reg, report.Configure(nil), &report.Run{
				Exploration: &report.Exploration{Results: r.goals},
				AccessProbe: &report.Exploration{Results: []explore.Exploration{{Observations: r.probed}}},
			}, m, nil, "", "", 0)
			require.Len(t, got, len(tc.want))
			for i, who := range tc.want {
				require.Contains(t, got[i].Where, who)
			}
		})
	}
}

// Two objects that an observation cannot tell apart both need their answers.
func TestCanaryLeak_ObjectsThatLookAlikeAreJudgedTogether(t *testing.T) {
	one := schema.AccessObject{Route: "/t", ID: "1", ObjectClass: "tokens", Canary: "A", Owner: schema.AccessOwner{Persona: "owner"}}
	two := one
	two.ID, two.Canary = "2", "B"
	m := &schema.Manifest{
		Personas: []schema.Persona{{Name: "owner"}},
		Security: &schema.Security{Access: &schema.SecurityAccess{Objects: []schema.AccessObject{one, two}}},
	}
	got := explore.Observation{Route: "/t", ObjectClass: "tokens", OwnerUser: "owner", ActorUser: "owner", Status: 200, VictimContentPresent: true}
	no := explore.Observation{Route: "/t", ObjectClass: "tokens", OwnerUser: "owner", Anonymous: true, Status: 401}
	probe := func(o ...explore.Observation) *report.Exploration {
		return &report.Exploration{Results: []explore.Exploration{{Observations: o}}}
	}
	require.True(t, onlyTheOwnerGets(one, probe(got, got, no, no), m))
	require.False(t, onlyTheOwnerGets(one, probe(got, got, no), m))
	require.False(t, onlyTheOwnerGets(two, probe(got, no, no), m))
}
