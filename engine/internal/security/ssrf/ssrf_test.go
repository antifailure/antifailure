package ssrf

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/security"
)

func policy(internal, callback report.Level) report.Policy {
	return report.Policy{Security: map[report.PolicyKey]report.Level{
		RuleInternalHost:  internal,
		RuleCallbackDrift: callback,
	}}
}

func TestIsInternalTarget(t *testing.T) {
	for _, h := range []string{
		"127.0.0.1", "169.254.169.254", "10.0.0.5", "192.168.1.1", "172.16.0.1",
		"100.64.0.1", "0.0.0.0", "::1", "fd00::1",
		"localhost", "db", "metadata.google.internal", "svc.cluster.local", "api.svc",
	} {
		require.Truef(t, isInternalTarget(h), "%s is internal", h)
	}
	for _, h := range []string{"example.com", "8.8.8.8", "api.stripe.com", "1.1.1.1"} {
		require.Falsef(t, isInternalTarget(h), "%s is external", h)
	}
}

// The decision log carries the host as the request named it. A fully
// qualified name keeps its trailing dot, and an IPv6 literal sent without a
// port keeps its brackets. Both "metadata.google.internal." and a bracketed
// address mapped onto the metadata range are internal targets, and the
// refusal of either is a finding.
func TestIsInternalTarget_ReadsThroughATrailingDotAndBrackets(t *testing.T) {
	for _, h := range []string{
		"localhost.", "LOCALHOST.", "metadata.google.internal.", "kubernetes.default.svc.",
		"svc.cluster.local.", "169.254.169.254.", "10.0.0.5.",
		"[::1]", "[::ffff:169.254.169.254]", "[::ffff:127.0.0.1]", "[fd00::10.0.0.5]",
	} {
		require.Truef(t, isInternalTarget(h), "%s is internal", h)
	}
	for _, h := range []string{"example.com.", "8.8.8.8.", "[2001:4860:4860::8888]", "[::ffff:8.8.8.8]"} {
		require.Falsef(t, isInternalTarget(h), "%s is external", h)
	}
	// One dot comes off and no more, as when the policy compares hosts, so a
	// name the firewall does not take for localhost is not taken for it here.
	for _, h := range []string{"localhost..", "metadata.google.internal.."} {
		require.Falsef(t, isInternalTarget(h), "%s is not the name with one dot removed", h)
	}
}

// A bracketed IPv6 literal has no dot in it, so before the brackets came off
// it was read as a single label name, which is internal by shape. A refused
// request to a public address was then reported as a forgery and failed the
// run, when it is only a host nothing declared.
func TestDetect_ABracketedPublicAddressIsNotAnInternalReach(t *testing.T) {
	decisions := []local.Decision{
		{Host: "[2001:4860:4860::8888]", Method: "GET", Path: "/", Allowed: false},
	}
	require.Empty(t, Detect(decisions, nil, policy(report.LevelFail, report.LevelFail)))
}

func TestDetect_RefusedInternalReachFiresHoweverTheHostIsSpelled(t *testing.T) {
	for _, c := range []struct{ host, names string }{
		{"metadata.google.internal.", "an internal name"},
		{"localhost.", "localhost"},
		{"[::ffff:169.254.169.254]", "the link local metadata range"},
		{"[::1]", "loopback"},
	} {
		findings := Detect([]local.Decision{
			{Host: c.host, Method: "GET", Path: "/computeMetadata/v1/", Allowed: false},
		}, nil, policy(report.LevelFail, report.LevelFail))
		require.Lenf(t, findings, 1, "the refused request to %s is a finding", c.host)
		require.Equal(t, string(RuleInternalHost), findings[0].Rule)
		require.Containsf(t, findings[0].Detail, c.names, "%s is named by its class", c.host)
	}

	// One destination in three spellings is one finding, not three.
	findings := Detect([]local.Decision{
		{Host: "localhost", Method: "GET", Path: "/a", Allowed: false},
		{Host: "localhost.", Method: "GET", Path: "/b", Allowed: false},
		{Host: "LocalHost.", Method: "GET", Path: "/c", Allowed: false},
	}, nil, policy(report.LevelFail, report.LevelFail))
	require.Len(t, findings, 1)
	require.Equal(t, 3, findings[0].Count)

	// A literal with and without its brackets is one address, and one finding.
	findings = Detect([]local.Decision{
		{Host: "::1", Method: "GET", Path: "/a", Allowed: false},
		{Host: "[::1]", Method: "GET", Path: "/b", Allowed: false},
	}, nil, policy(report.LevelFail, report.LevelFail))
	require.Len(t, findings, 1)
	require.Equal(t, 2, findings[0].Count)
	require.Contains(t, findings[0].Detail, "loopback")
}

func TestDetect_RefusedInternalReachFires(t *testing.T) {
	// The proof is the firewall's refusal of a request to the metadata endpoint.
	decisions := []local.Decision{
		{Host: "169.254.169.254", Method: "GET", Path: "/latest/meta-data", Allowed: false},
	}
	findings := Detect(decisions, nil, policy(report.LevelFail, report.LevelFail))
	require.Len(t, findings, 1)
	require.Equal(t, string(RuleInternalHost), findings[0].Rule)
	require.Equal(t, report.LevelFail, findings[0].Level)
	require.Equal(t, 1, findings[0].Count)
}

func TestDetect_AllowedInternalIsTheTwinTalkingToItself(t *testing.T) {
	// An ALLOWED internal decision is the environment reaching its own service,
	// not an SSRF. Only a refused internal reach is a finding.
	decisions := []local.Decision{
		{Host: "10.0.0.5", Method: "GET", Path: "/health", Allowed: true},
	}
	require.Empty(t, Detect(decisions, nil, policy(report.LevelFail, report.LevelFail)))
}

func TestDetect_RefusedExternalIsNotSSRF(t *testing.T) {
	// A refused EXTERNAL host is egress_surprise territory, not an internal reach.
	decisions := []local.Decision{
		{Host: "evil.example.com", Method: "GET", Path: "/", Allowed: false},
	}
	require.Empty(t, Detect(decisions, nil, policy(report.LevelFail, report.LevelFail)))
}

func TestDetect_CallbackReachingInternalIsDrift(t *testing.T) {
	decisions := []local.Decision{
		{Host: "127.0.0.1", Method: "POST", Path: "/webhooks/deliver", Allowed: false},
	}
	findings := Detect(decisions, nil, policy(report.LevelFail, report.LevelFail))
	require.Len(t, findings, 1)
	require.Equal(t, string(RuleCallbackDrift), findings[0].Rule)
}

func TestDetect_GroupsManyReachesToOneHost(t *testing.T) {
	decisions := []local.Decision{
		{Host: "169.254.169.254", Method: "GET", Path: "/a", Allowed: false},
		{Host: "169.254.169.254", Method: "GET", Path: "/b", Allowed: false},
		{Host: "169.254.169.254", Method: "GET", Path: "/c", Allowed: false},
	}
	findings := Detect(decisions, nil, policy(report.LevelFail, report.LevelFail))
	require.Len(t, findings, 1, "many reaches to one internal host are one finding")
	require.Equal(t, 3, findings[0].Count)
}

func TestDetect_IgnoreLevelDropsTheFinding(t *testing.T) {
	decisions := []local.Decision{
		{Host: "169.254.169.254", Method: "GET", Path: "/latest", Allowed: false},
	}
	require.Empty(t, Detect(decisions, nil, policy(report.LevelIgnore, report.LevelIgnore)))
}

func TestDetect_NamesTheChangedEndpointAndNeverTheRawAddress(t *testing.T) {
	decisions := []local.Decision{
		{Host: "10.0.0.5", Method: "GET", Path: "/fetch", Allowed: false},
	}
	targets := []change.Target{{Kind: change.TargetEndpoint, Ref: "app/api/import/route.ts"}}
	findings := Detect(decisions, targets, policy(report.LevelFail, report.LevelFail))
	require.Len(t, findings, 1)
	require.Equal(t, "app/api/import/route.ts", findings[0].Where)
	require.NotContains(t, findings[0].Detail, "10.0.0.5", "the raw internal address must not reach a finding")
	require.Contains(t, findings[0].Detail, "private range")
}

func TestProbe_ReadsInputAndReturnsFindings(t *testing.T) {
	in := security.Input{Policy: policy(report.LevelFail, report.LevelFail)}.
		WithRunArtifacts(security.RunArtifacts{Decisions: []local.Decision{
			{Host: "169.254.169.254", Method: "GET", Path: "/", Allowed: false},
		}})
	findings, err := New().Probe(context.Background(), in)
	require.NoError(t, err)
	require.Len(t, findings, 1)
	require.Equal(t, string(RuleInternalHost), findings[0].Rule)
}

func TestProbe_UnreadDecisionsAreBlockedNeverAPass(t *testing.T) {
	// An Input with no decision log attached returns nil from Decisions, which a
	// reader treats as not measured and fails closed on.
	findings, err := New().Probe(context.Background(), security.Input{Policy: policy(report.LevelFail, report.LevelFail)})
	require.Error(t, err, "an unread decision log is a blocked probe, not an empty pass")
	require.Nil(t, findings)
}

func TestKeys_DeclaredExitMatchesExitFor(t *testing.T) {
	for _, k := range keys() {
		require.Equalf(t, security.ExitFor(k.Key), k.Exit,
			"the declared exit for %s must equal security.ExitFor", k.Key)
	}
	require.Equal(t, report.ExitVerification, security.ExitFor(RuleInternalHost))
	require.Equal(t, report.ExitVerification, security.ExitFor(RuleCallbackDrift))
}

func TestFamily_ShapeIsRegisterable(t *testing.T) {
	f := New()
	require.Equal(t, "ssrf", f.Name())
	require.NotEmpty(t, f.Surfaces())
	require.Empty(t, f.Licensed())
	reg := security.NewRegistry()
	require.NotPanics(t, func() { reg.Register(f) })
}

func TestDetect_APagesOwnRequestIsNotTheServersReach(t *testing.T) {
	require.Empty(t, Detect([]local.Decision{{Host: "169.254.169.254", Mode: "block", Browser: true}}, nil, policy(report.LevelFail, report.LevelFail)))
	require.NotEmpty(t, Detect([]local.Decision{{Host: "169.254.169.254", Mode: "block"}}, nil, policy(report.LevelFail, report.LevelFail)))
}
