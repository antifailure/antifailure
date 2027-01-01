package egress_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

func refusedAt(hosts ...string) []local.Decision {
	out := []local.Decision{}
	for _, h := range hosts {
		out = append(out, local.Decision{Host: h, Mode: "block"})
	}
	return out
}

func judged(t *testing.T, all []local.Decision, b *egress.Beside) []report.Finding {
	t.Helper()
	if b != nil {
		b.All = all
	}
	return egress.Findings(egress.Summarise(all), report.Policy{EgressSurprise: report.LevelFail}, b)
}

func TestFindings_AHostTheBaseIsRefusedAtTooOnlyWarns(t *testing.T) {
	all := refusedAt("a.corp", "b.corp")
	today := judged(t, all, nil)
	got := judged(t, all, &egress.Beside{Base: all})
	require.Len(t, got, 1)
	f := got[0]
	require.Equal(t, report.LevelWarn, f.Level)
	require.Equal(t, "The app copy tried to reach 2 hosts that antifailure.yaml does not mention, as it does on the base branch.", f.Title)
	require.Equal(t, "The request was refused, so nothing left the app copy. The version before this change calls the same host.", f.Detail)
	require.Equal(t, "a.corp, b.corp", f.Where)
	require.Equal(t, 2, f.Count)
	require.Equal(t, today[0].Fix, f.Fix)
	require.Equal(t, today[0].Rule, f.Rule)
}

func TestFindings_AHostOnlyTheChangeTriedFails(t *testing.T) {
	got := judged(t, refusedAt("new.corp"), &egress.Beside{Base: refusedAt("old.corp")})
	require.Len(t, got, 1)
	require.Equal(t, report.LevelFail, got[0].Level)
	require.Equal(t, "The app copy tried to reach 1 host that antifailure.yaml does not mention.", got[0].Title)
	require.Contains(t, got[0].Detail, "The base branch did not try new.corp. It may not have reached that part.")
}

func TestFindings_WithoutABaseNothingChanges(t *testing.T) {
	all := refusedAt("a.corp")
	require.Equal(t, []report.Finding{*egress.Finding(egress.Summarise(all), report.Policy{EgressSurprise: report.LevelFail})}, judged(t, all, nil))
	require.Empty(t, judged(t, refusedAt(), &egress.Beside{Base: all}))
	require.Empty(t, egress.Findings(egress.Summarise(all), report.Policy{EgressSurprise: report.LevelIgnore}, &egress.Beside{Base: all}))
}

func TestFindings_SomeOfBoth(t *testing.T) {
	all := append(refusedAt("old.corp", "new.corp"), local.Decision{Host: "font.corp", Mode: "block", Browser: true})
	got := judged(t, all, &egress.Beside{Base: refusedAt("old.corp")})
	require.Len(t, got, 2)
	require.Equal(t, report.LevelFail, got[0].Level)
	require.Equal(t, "new.corp", got[0].Where)
	require.Equal(t, 1, got[0].Count)
	require.Contains(t, got[0].Detail, "font.corp")
	require.Equal(t, report.LevelWarn, got[1].Level)
	require.Equal(t, "old.corp", got[1].Where)
	require.NotContains(t, got[1].Detail, "font.corp", "said once")
}

func TestFindings_OneHostInAnySpelling(t *testing.T) {
	for _, spelled := range [][2]string{
		{"API.Acme.corp", "api.acme.corp"}, {"api.acme.corp:8443", "API.acme.corp.:8443"},
		{"api.acme.corp.", "api.acme.corp"},
	} {
		got := judged(t, refusedAt(spelled[0]), &egress.Beside{Base: refusedAt(spelled[1])})
		require.Equal(t, report.LevelWarn, got[0].Level, spelled)
		require.Equal(t, spelled[0], got[0].Where)
	}
	got := judged(t, refusedAt("api.acme.corp.evil.corp"), &egress.Beside{Base: refusedAt("api.acme.corp")})
	require.Equal(t, report.LevelFail, got[0].Level)
}

// A host that the base calls can get a new call. The log knows the path of a plain
// request, and only the port of one that is encrypted.
func TestFindings_ANewCallToAKnownHost(t *testing.T) {
	call := func(method, path string, port int) local.Decision {
		return local.Decision{Host: "api.corp", Mode: "block", Method: method, Path: path, Port: port}
	}
	base := []local.Decision{call("POST", "/v1/events/17", 80), call("CONNECT", "", 443)}
	for name, c := range map[string]struct {
		now   local.Decision
		level report.Level
		says  string
	}{
		"the same":        {call("post", "/v1/events/17", 80), report.LevelWarn, "makes the same calls, so this change did not add them."},
		"another number":  {call("POST", "/v1/events/18", 80), report.LevelWarn, "makes the same calls"},
		"encrypted":       {call("CONNECT", "", 443), report.LevelWarn, "calls the same host."},
		"another path":    {call("POST", "/v1/users/17", 80), report.LevelFail, "calls api.corp too, but not in this way"},
		"another version": {call("POST", "/v2/events/17", 80), report.LevelFail, "not in this way"},
		"another method":  {call("DELETE", "/v1/events/17", 80), report.LevelFail, "not in this way"},
		"another port":    {call("POST", "/v1/events/17", 8080), report.LevelFail, "not in this way"},
		"another tunnel":  {call("CONNECT", "", 8443), report.LevelFail, "not in this way"},
	} {
		got := judged(t, []local.Decision{c.now}, &egress.Beside{Base: base})
		require.Len(t, got, 1, name)
		require.Equal(t, c.level, got[0].Level, name)
		require.Contains(t, got[0].Detail, c.says, name)
	}
	got := judged(t, append([]local.Decision{call("GET", "/new", 80)}, base...), &egress.Beside{Base: base})
	require.Equal(t, report.LevelFail, got[0].Level, "one new call among old ones")
	got = egress.Findings(egress.Summarise(base), report.Policy{EgressSurprise: report.LevelFail}, &egress.Beside{Base: base})
	require.Equal(t, report.LevelFail, got[0].Level, "nobody could read what this change called")
}

// Only a refused call that no rule mentions is excused, and only by another one.
func TestFindings_WhatIsNeverExcused(t *testing.T) {
	for _, host := range []string{
		"169.254.169.254", "[::ffff:169.254.169.254]:80", "[fe80::1%eth0]:80", "168.63.129.16", "10.0.0.7", "93.184.216.34", "2001:db8::1",
		"Metadata.Google.Internal.", "metadata", "instance-data.ec2.internal",
		"2852039166", "0xa9fea9fe", "0251.0376.0251.0376", "169.254.169.254.nip.corp", "a.169-254-169-254.nip.corp",
	} {
		got := judged(t, refusedAt(host), &egress.Beside{Base: refusedAt(host)})
		require.Len(t, got, 1, host)
		require.Equal(t, report.LevelFail, got[0].Level, host)
		require.Contains(t, got[0].Detail, "the address of a cloud's own credentials", host)
	}
	require.Equal(t, report.LevelWarn, judged(t, refusedAt("otel-collector"), &egress.Beside{Base: refusedAt("otel-collector")})[0].Level)

	let := append(refusedAt("api.corp"), local.Decision{Host: "API.corp:443", Mode: "allow", Allowed: true, Rule: "r"})
	got := judged(t, let, &egress.Beside{Base: refusedAt("api.corp")})
	require.Equal(t, report.LevelFail, got[0].Level)
	require.Contains(t, got[0].Detail, "another call to it was let out here")

	for name, base := range map[string]local.Decision{
		"let out on the base":          {Host: "api.corp", Mode: "allow", Allowed: true},
		"a rule blocks it on the base": {Host: "api.corp", Mode: "block", Rule: "api.corp"},
		"a page asked for it there":    {Host: "api.corp", Mode: "block", Browser: true},
	} {
		got := judged(t, refusedAt("api.corp"), &egress.Beside{Base: []local.Decision{base}})
		require.Equal(t, report.LevelFail, got[0].Level, name)
	}
}

// The base runs with the settings of the change. A call that a new setting makes is
// made there as well.
func TestFindings_NewSettingsExcuseNoCall(t *testing.T) {
	all := refusedAt("hook.corp", "169.254.169.254")
	got := judged(t, all, &egress.Beside{Base: all, Settings: "antifailure.yaml is different in this change"})
	require.Len(t, got, 1)
	require.Equal(t, report.LevelFail, got[0].Level)
	require.Equal(t, 2, got[0].Count)
	require.Contains(t, got[0].Detail, "The base branch tried hook.corp too, but it ran with the settings of this change, and "+
		"antifailure.yaml is different in this change. So nobody can tell whether the call is new.")
	require.Contains(t, got[0].Detail, "The base branch tries 169.254.169.254 too. It still counts")
}
