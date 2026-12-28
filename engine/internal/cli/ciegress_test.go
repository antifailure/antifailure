package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
)

func refusedAt(hosts ...string) []local.Decision {
	var out []local.Decision
	for _, h := range hosts {
		out = append(out, local.Decision{Host: h, Mode: "block"})
	}
	return out
}

func surprises(run report.Run) []report.Finding {
	var out []report.Finding
	for _, f := range run.Findings {
		if f.Rule == ruleEgressSurprise {
			out = append(out, f)
		}
	}
	return out
}

// An app that has always called three hosts failed on every change, whatever the
// change was.
func TestAfCI_ACallTheBaseMakesTooDoesNotFailTheChange(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		f := newFakeCopy("Dockerfile")
		f.decisions = refusedAt("a.corp", "B.corp", "c.corp")
		f.baseDecisions = refusedAt("a.corp", "b.corp", "c.corp")
		out := onMachine(t, f, beside, nil)
		got := surprises(out.Run)
		require.Len(t, got, 1)
		require.Equal(t, report.LevelWarn, got[0].Level)
		require.Contains(t, got[0].Title, "3 hosts")
		require.Contains(t, got[0].Title, "as it does on the base branch")
		failed, _ := out.Run.Counts()
		require.Zero(t, failed)
		require.Contains(t, out.Run.Markdown(), "B.corp", "it stays visible")
	})
}

func TestAfCI_ACallOnlyTheChangeMakesFailsIt(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		f := newFakeCopy("Dockerfile")
		f.decisions, f.baseDecisions = refusedAt("old.corp", "new.corp"), refusedAt("old.corp")
		got := surprises(onMachine(t, f, beside, nil).Run)
		require.Len(t, got, 2)
		require.Equal(t, report.LevelFail, got[0].Level)
		require.Equal(t, "new.corp", got[0].Where)
		require.Contains(t, got[0].Detail, "did not try new.corp")
		require.Equal(t, "old.corp", got[1].Where)
		require.Equal(t, report.LevelWarn, got[1].Level)
	})
}

func TestAfCI_WithoutABaseACallNobodyDeclaredFailsAsBefore(t *testing.T) {
	for name, err := range map[string]error{"did not start": errors.New("no image"), "same commit": env.ErrBaselineSameCommit} {
		t.Run(name, func(t *testing.T) {
			f := newFakeCopy("Dockerfile")
			f.decisions, f.baseDecisions, f.baseErr = refusedAt("a.corp"), refusedAt("a.corp"), err
			got := surprises(onMachine(t, f, true, nil).Run)
			require.Len(t, got, 1)
			require.Equal(t, report.LevelFail, got[0].Level)
			require.NotContains(t, got[0].Title+got[0].Detail, "base branch")
		})
	}
}

// The base excuses one finding and no other. What a server was talked into, and a call
// that left, count as they did.
func TestAfCI_TheBaseExcusesNothingElse(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.decisions = append(refusedAt("10.0.0.7", "169.254.169.254"),
		local.Decision{Host: "pay.corp", Mode: "sandbox", Allowed: true, Rule: "pay.corp"},
		local.Decision{Host: "pay.corp", Mode: "block"})
	f.baseDecisions = f.decisions
	run := onMachine(t, f, true, nil).Run
	got := surprises(run)
	require.Len(t, got, 1)
	require.Equal(t, report.LevelFail, got[0].Level)
	require.Equal(t, "10.0.0.7, 169.254.169.254, pay.corp", got[0].Where)
	internal := 0
	for _, f := range run.Findings {
		if f.Rule == "security.ssrf.internal_host" {
			internal++
			require.Equal(t, report.LevelFail, f.Level)
		}
	}
	require.Equal(t, 2, internal)
	require.Equal(t, 1, run.Egress.Unsubstituted)
}

// The base ran with the settings of the change, so nothing it did is older than them.
func TestAfCI_NewSettingsExcuseNothingAndAreSaid(t *testing.T) {
	const why = "antifailure.yaml is different in this change"
	crashed := servicehealth.Reading{Watched: time.Minute, Events: []servicehealth.Event{{
		Service: "api", Kind: "web", Rule: servicehealth.RuleCrashed, ExitCode: 3, Count: 1, Signature: "x"}}}
	eachMachine(t, func(t *testing.T, beside bool) {
		for _, settings := range []string{"", why} {
			f := newFakeCopy("antifailure.yaml")
			f.decisions, f.baseDecisions, f.baseSettings = refusedAt("hook.corp"), refusedAt("hook.corp"), settings
			f.services, f.baseServices = crashed, crashed
			f.queries, f.baseQueries = asked(400), asked(4)
			run := onMachine(t, f, beside, nil).Run
			level := report.LevelWarn
			if settings != "" {
				level = report.LevelFail
			}
			require.Equal(t, level, surprises(run)[0].Level)
			crashes, said := 0, 0
			for _, one := range run.Findings {
				if one.Rule == servicehealth.RuleCrashed {
					crashes++
					require.Equal(t, level, one.Level)
				}
			}
			for _, n := range run.Notes {
				if strings.HasPrefix(n, sharedSettings) {
					said++
					require.Contains(t, n, why)
				}
			}
			require.Equal(t, 1, crashes)
			require.Equal(t, settings != "", said == 1, "what the query counts cannot show is said")
			require.Len(t, regressions(run), 1, "the code is still compared")
		}
	})
}

// An image that both versions run hides nothing about the queries and the crashes of the
// services beside it. A call can be its own, so none is excused.
func TestAfCI_OneImageDoesNotSwitchTheComparisonOff(t *testing.T) {
	crash := func(service string) servicehealth.Event {
		return servicehealth.Event{Service: service, Kind: "worker", Rule: servicehealth.RuleCrashed, ExitCode: 3, Count: 1, Signature: "x"}
	}
	f := newFakeCopy("Dockerfile")
	f.basePublished = []string{"mail"}
	f.decisions, f.baseDecisions = refusedAt("old.corp"), refusedAt("old.corp")
	f.services = servicehealth.Reading{Watched: time.Minute, Events: []servicehealth.Event{crash("api"), crash("mail")}}
	f.baseServices = f.services
	f.queries, f.baseQueries = asked(400), asked(4)
	run := onMachine(t, f, true, nil).Run
	require.Len(t, regressions(run), 1)
	require.Equal(t, report.LevelFail, surprises(run)[0].Level, "nobody knows which service called")
	require.Contains(t, surprises(run)[0].Detail, "mail ran the same published image in both versions (if it is not made here, set external: true")
	levels := map[string]report.Level{}
	for _, one := range run.Findings {
		if one.Rule == servicehealth.RuleCrashed {
			levels[one.Where] = one.Level
		}
	}
	require.Equal(t, map[string]report.Level{"api": report.LevelWarn, "mail": report.LevelFail}, levels)

	f.basePublished = nil
	require.Equal(t, report.LevelWarn, surprises(onMachine(t, f, true, nil).Run)[0].Level)
	f.baseSameCode = "both versions ran the same code"
	require.Equal(t, report.LevelFail, surprises(onMachine(t, f, true, nil).Run)[0].Level)
}
