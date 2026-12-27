package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A run that has one blocked invariant, one blocked check, both, neither, or a
// blocked workflow and nothing else. Each is judged at the three levels of
// policy.unevaluated. The blocked workflow is in the table so the test can see
// that a blocked workflow never reaches this finding, whatever the level.

func blockedInvariant(name string) report.Invariant {
	return report.Invariant{Name: name, Error: "the statement timed out after 30s"}
}

func heldInvariant(name string) report.Invariant {
	return report.Invariant{Name: name, Held: true}
}

func unevaluatedRuns() []struct {
	name        string
	run         report.Run
	unevaluated int
} {
	passing := report.Workflow{Name: "signup", Verdict: report.VerdictPass}
	blockedWorkflow := report.Workflow{Name: "checkout", Verdict: report.VerdictBlocked, Detail: "the browser crashed"}
	return []struct {
		name        string
		run         report.Run
		unevaluated int
	}{
		{"blocked invariant", report.Run{
			Workflows:  []report.Workflow{passing},
			Invariants: []report.Invariant{blockedInvariant("no-orphan-orders"), heldInvariant("no-dup-users")},
		}, 1},
		{"blocked check", report.Run{
			Workflows: []report.Workflow{passing},
			Checks:    []report.Check{checkBlocked("types"), checkPass("unit")},
		}, 1},
		{"both", report.Run{
			Workflows:  []report.Workflow{passing},
			Invariants: []report.Invariant{blockedInvariant("no-orphan-orders")},
			Checks:     []report.Check{checkBlocked("types")},
		}, 2},
		{"neither", report.Run{
			Workflows:  []report.Workflow{passing},
			Invariants: []report.Invariant{heldInvariant("no-dup-users")},
			Checks:     []report.Check{checkPass("unit")},
		}, 0},
		{"blocked workflow only", report.Run{
			Workflows: []report.Workflow{passing, blockedWorkflow},
			Declared:  2,
		}, 0},
	}
}

// The finding is present exactly when something was unevaluated and the policy
// does not ignore it, and it carries the level the policy gave it.
func TestUnevaluated_FindingPresenceAndLevel(t *testing.T) {
	t.Parallel()
	for _, c := range unevaluatedRuns() {
		for _, level := range []report.Level{report.LevelFail, report.LevelWarn, report.LevelIgnore} {
			p := defaultGate()
			p.Unevaluated = level
			f := unevaluatedFinding(c.run, p)
			if c.unevaluated == 0 || level == report.LevelIgnore {
				require.Nil(t, f, "%s at %s: no finding expected", c.name, level)
				continue
			}
			require.NotNil(t, f, "%s at %s: a finding is expected", c.name, level)
			require.Equal(t, ruleUnevaluated, f.Rule, c.name)
			require.Equal(t, level, f.Level, c.name)
			require.Equal(t, c.unevaluated, f.Count, "%s: the count is blocked checks plus errored invariants", c.name)
		}
	}
}

// The default is fail, so a policy that was never configured fails on a gap.
func TestUnevaluated_DefaultIsFail(t *testing.T) {
	t.Parallel()
	require.Equal(t, report.LevelFail, defaultGate().Unevaluated)
}

// The exit status: a finding at fail exits with the catalog's interrupted code,
// the one the no-verdict entry carries, and a finding at warn or ignore exits
// zero. A blocked workflow exits zero at every level, as it always has.
func TestUnevaluated_CIExit(t *testing.T) {
	t.Parallel()
	for _, c := range unevaluatedRuns() {
		for _, level := range []report.Level{report.LevelFail, report.LevelWarn, report.LevelIgnore} {
			p := defaultGate()
			p.Unevaluated = level
			run := c.run
			if f := unevaluatedFinding(run, p); f != nil {
				run.Findings = append(run.Findings, *f)
			}
			err := ciExit(run)
			if c.unevaluated > 0 && level == report.LevelFail {
				require.Equal(t, report.VerdictFail, run.Verdict(), "%s: a fail finding is a failing verdict", c.name)
				require.Equal(t, aferrors.ExitInterruptedClean, exitCodeOfSilent(t, err),
					"%s: an unevaluated gap at fail exits non zero", c.name)
				continue
			}
			require.NoError(t, err, "%s at %s must exit zero", c.name, level)
		}
	}
}

// The finding names the first reason the engine wrote down, invariants before
// checks, and never a check's command output.
func TestUnevaluated_DetailNamesCountsAndFirstReason(t *testing.T) {
	t.Parallel()
	run := report.Run{
		Invariants: []report.Invariant{blockedInvariant("no-orphan-orders")},
		Checks:     []report.Check{checkBlocked("types"), checkBlocked("lint")},
	}
	f := unevaluatedFinding(run, defaultGate())
	require.NotNil(t, f)
	require.Equal(t, "Something could not be checked, so the change is not proven.", f.Title)
	require.Equal(t, "no-orphan-orders", f.Where)
	require.Contains(t, f.Detail, "1 invariant could not be evaluated and 2 checks could not run")
	require.Contains(t, f.Detail, "the statement timed out after 30s", "the first reason is the invariant's")
	require.NotContains(t, f.Detail, "not on PATH", "a later check's reason is not quoted")
	require.Contains(t, f.Fix, "policy.unevaluated to warn")
}

// A blocked check with no recorded reason says so rather than leaving the
// detail empty, the same rule the workflow finding follows.
func TestUnevaluated_ABlockedCheckWithNoReasonSaysSo(t *testing.T) {
	t.Parallel()
	run := report.Run{Checks: []report.Check{{Name: "types", Verdict: report.VerdictBlocked}}}
	f := unevaluatedFinding(run, defaultGate())
	require.NotNil(t, f)
	require.Equal(t, "types", f.Where)
	require.Contains(t, f.Detail, "no reason was recorded")
}

// The invariants command's exit decision, which af invariants gives to both its
// text and its JSON output. A violated invariant fails at every level. An
// invariant that could not be checked fails by default, is noted and exits zero
// at warn, and is dropped at ignore.
func TestInvariantsVerdict_BlockedInvariant(t *testing.T) {
	t.Parallel()
	blocked := &env.TestReport{Invariants: []env.InvariantResult{{Name: "no-orphan-orders", Error: "timed out"}}}
	violated := &env.TestReport{Invariants: []env.InvariantResult{{Name: "no-orphan-orders", Rows: [][]string{{"42"}}}}}
	manifestAt := func(level schema.PolicyLevel) *schema.Manifest {
		return &schema.Manifest{Policy: &schema.Policy{Unevaluated: level}}
	}

	// Default: no policy block at all.
	_, exit := invariantsVerdict(&schema.Manifest{}, blocked)
	require.Equal(t, aferrors.ExitInterruptedClean, exitCodeOfSilent(t, exit), "a blocked invariant fails by default")

	note, exit := invariantsVerdict(manifestAt(schema.PolicyWarn), blocked)
	require.NoError(t, exit, "a blocked invariant at warn exits zero")
	require.Contains(t, note, "policy.unevaluated is warn")
	require.Contains(t, note, "Something could not be checked")

	note, exit = invariantsVerdict(manifestAt(schema.PolicyIgnore), blocked)
	require.NoError(t, exit, "a blocked invariant at ignore exits zero")
	require.Contains(t, note, "policy.unevaluated is ignore")

	// A violated invariant is a failure whatever the unevaluated level says.
	for _, level := range []schema.PolicyLevel{schema.PolicyWarn, schema.PolicyIgnore} {
		_, exit := invariantsVerdict(manifestAt(level), violated)
		require.Equal(t, aferrors.ExitTestFailure, exitCodeOfSilent(t, exit),
			"a violated invariant fails at %s, as it always has", level)
	}

	// Nothing blocked: no note, no failure.
	held := &env.TestReport{Invariants: []env.InvariantResult{{Name: "no-orphan-orders", Held: true}}}
	note, exit = invariantsVerdict(&schema.Manifest{}, held)
	require.NoError(t, exit)
	require.Empty(t, note)
}

// af test reads a blocked check and a blocked invariant through the same
// finding as af ci. At the default it fails the command with the no-verdict
// exit. At warn it returns the finding's title as a warning and exits zero.
func TestUnevaluatedVerdict_AfTestFollowsTheSamePolicy(t *testing.T) {
	t.Parallel()
	m := &schema.Manifest{}
	warning, err := unevaluatedVerdict(m, nil, []check.Result{{Name: "types", Verdict: check.VerdictBlocked, Detail: "not on PATH"}}, time.Now())
	require.Empty(t, warning)
	require.Equal(t, aferrors.ExitInterruptedClean, exitCodeOfSilent(t, err), "a blocked check fails af test by default")

	warned := &schema.Manifest{Policy: &schema.Policy{Unevaluated: schema.PolicyWarn}}
	warning, err = unevaluatedVerdict(warned, []env.InvariantResult{{Name: "no-orphan-orders", Error: "timed out"}}, nil, time.Now())
	require.NoError(t, err, "a blocked invariant at warn exits zero")
	require.Contains(t, warning, "Something could not be checked")
	require.Contains(t, warning, "policy.unevaluated is warn")

	ignored := &schema.Manifest{Policy: &schema.Policy{Unevaluated: schema.PolicyIgnore}}
	warning, err = unevaluatedVerdict(ignored, nil, []check.Result{{Name: "types", Verdict: check.VerdictBlocked}}, time.Now())
	require.NoError(t, err)
	require.Empty(t, warning, "ignore says nothing")
}

// A rule with always that nobody could watch holds when it is asked again, so its
// reason has to arrive everywhere. It is ours, and not what the database said.
func TestUnevaluated_ARuleThatNobodyCouldWatchHasItsOwnReason(t *testing.T) {
	t.Parallel()
	err := invariant.UnwatchedError{Name: "no-debt", Reason: "the database gave no answer for 12s"}
	results := env.InvariantResults(invariant.Summary{Results: []invariant.Result{{Name: "no-debt", Err: err}}}, redact.New())
	run := report.Run{Invariants: reportInvariants(results)}
	f := unevaluatedFinding(run, defaultGate())
	require.NotNil(t, f)
	require.Contains(t, f.Detail, "The first reason given: "+err.Error()+".")

	run.Findings = []report.Finding{*f}
	shared := run.ForSharing()
	require.Equal(t, f.Detail, shared.Findings[0].Detail)
	require.Equal(t, err.Error(), shared.Invariants[0].Error)
	require.Equal(t, err.Error(), shared.ForSharing().Invariants[0].Error, "shared twice")
	require.Equal(t, err.Error(), env.SharedInvariants(results)[0].Error)

	// Beside a rule the database refused, nobody can tell whose reason it is.
	run.Invariants = append(run.Invariants, report.Invariant{Name: "b", Error: "marker-error"})
	require.Equal(t, report.SeeError, run.ForSharing().Findings[0].Detail)
}
