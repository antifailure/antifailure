package cli

// Internal, because the release gate is unexported: the functions that turn a
// measurement into a finding are the part of af ci most worth testing and the
// part hardest to reach through a command that wants Docker, a Postgres and a
// browser. Testing them here is what makes "a lock over the threshold fails
// the check" a property with a test rather than a sentence in a comment.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func defaultGate() report.Policy { return report.Configure(nil) }

func lockRun(heldMS float64, blocking bool) insights.Full {
	return insights.Full{Rehearsal: &insights.Rehearsal{
		Tool: "sql", Applier: "sql", TotalMS: heldMS,
		Pending: []insights.Migration{{Name: "0003_add_index.sql", Version: "0003"}},
		Locks: []insights.LockHold{{
			Table: "orders", Mode: "AccessExclusiveLock", HeldMS: heldMS, Blocking: blocking,
		}},
	}}
}

func TestGate_ALockOverTheFailingThresholdReachesTheReport(t *testing.T) {
	t.Parallel()
	// The product's headline promise: catch exclusive locks before they take
	// checkout down. Before af ci called insights, no lock finding reached a
	// pull request at all.
	findings, migration := migrationFindings(lockRun(4200, true), defaultGate())
	require.Len(t, findings, 1)
	require.Equal(t, ruleMigrationLock, findings[0].Rule)
	require.Equal(t, report.LevelFail, findings[0].Level)
	require.Equal(t, "A migration held locks on orders for at least 4.2s, the strongest was AccessExclusiveLock.",
		findings[0].Title, "the time is of every lock, and not of the strongest alone")
	require.Contains(t, findings[0].Detail, "the strongest may have been held for less")
	require.Contains(t, findings[0].Detail, "Another session was seen waiting on it")

	r := report.Run{Findings: findings, Migration: migration,
		Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}}}
	require.Equal(t, report.VerdictFail, r.Verdict())
	out := r.Markdown()
	require.Contains(t, out, "the strongest was AccessExclusiveLock")
	require.Contains(t, out, "`migration_lock`")
	// The evidence as well as the answer.
	require.Contains(t, out, "| `orders` | AccessExclusiveLock |")
}

func TestGate_ALockBetweenTheThresholdsWarnsAndDoesNotFail(t *testing.T) {
	t.Parallel()
	findings, _ := migrationFindings(lockRun(900, false), defaultGate())
	require.Len(t, findings, 1)
	require.Equal(t, report.LevelWarn, findings[0].Level)

	r := report.Run{Findings: findings,
		Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}}}
	require.Equal(t, report.VerdictWarn, r.Verdict())
	require.NoError(t, ciExit(r), "a warning must not fail the build")
}

// A time without a look in which a lock over the limit fits is a check that did not
// run. A shorter one is a normal limit.
func TestGate_LocksNobodyLookedAtForAsLongAsTheLimitAreNotChecked(t *testing.T) {
	t.Parallel()
	project := report.Configure(&schema.Policy{MigrationLock: &schema.LockPolicy{WarnMS: 100, FailMS: 5000}})
	strict := report.Configure(&schema.Policy{MigrationLock: &schema.LockPolicy{WarnMS: 100, FailMS: 700}})
	tiny := report.Configure(&schema.Policy{MigrationLock: &schema.LockPolicy{WarnMS: 45, FailMS: 50}})
	accepts := report.Configure(&schema.Policy{Unevaluated: schema.PolicyWarn})
	for _, c := range []struct {
		name    string
		unread  float64
		cutOff  bool
		policy  report.Policy
		level   report.Level
		says    string
		checked bool
	}{
		{name: "below", unread: 1999, policy: defaultGate(), checked: true},
		{name: "equal", unread: 2000, policy: defaultGate(), level: report.LevelFail, says: "was not read for 2.0s, and the limit for a lock is 2.0s"},
		{name: "above", unread: 4300, policy: defaultGate(), level: report.LevelFail, says: "was not read for 4.3s, and the limit for a lock is 2.0s"},
		{name: "below the project's higher limit", unread: 4300, policy: project, checked: true},
		{name: "above the project's lower limit", unread: 800, policy: strict, level: report.LevelFail, says: "the limit for a lock is 700ms"},
		{name: "a normal time, over a very low limit", unread: 250, policy: tiny, checked: true},
		{name: "more than a normal time, over a very low limit", unread: 251, policy: tiny, level: report.LevelFail, says: "the limit for a lock is 50ms"},
		{name: "the project accepts what was not checked", unread: 4300, policy: accepts, level: report.LevelWarn, says: "4.3s"},
		{name: "lost, and below", unread: 900, cutOff: true, policy: defaultGate(), level: report.LevelFail, says: "was lost before the migrations ended, and for up to 900ms"},
	} {
		full := lockRun(40, false)
		note := insights.LocksUnread + "1.9s at a time, so a lock may have been held that much longer"
		full.Rehearsal.LocksUnreadMS, full.Rehearsal.LocksCutOff = c.unread, c.cutOff
		full.Missing = []string{note}
		findings, migration := migrationFindings(full, c.policy)
		run := report.Run{Findings: findings, Migration: migration,
			Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}}}
		out := run.Markdown()
		if c.checked {
			require.Empty(t, findings, c.name)
			require.Contains(t, migration.Notes, note, c.name)
			require.Contains(t, out, "Ready to merge", c.name)
			continue
		}
		require.Len(t, findings, 1, c.name)
		require.Equal(t, "migration_lock_not_checked", findings[0].Rule, c.name)
		require.Equal(t, c.level, findings[0].Level, c.name)
		require.Contains(t, findings[0].Detail, c.says, c.name)
		require.NotContains(t, migration.Notes, note, "%s: the note calls it a normal limit", c.name)
		require.NotContains(t, out, "Ready to merge", c.name)
		require.Equal(t, c.level == report.LevelFail, ciExit(run) != nil, c.name)
	}
}

// What was seen over the limit fails, whatever went unseen beside it.
func TestGate_ALockSeenOverTheLimitFailsBesideATimeWithoutALook(t *testing.T) {
	t.Parallel()
	full := lockRun(4200, false)
	full.Rehearsal.LocksUnreadMS = 3000
	findings, _ := migrationFindings(full, report.Configure(&schema.Policy{Unevaluated: schema.PolicyWarn}))
	require.Len(t, findings, 2)
	i := slices.IndexFunc(findings, func(f report.Finding) bool { return f.Rule == ruleMigrationLock })
	require.GreaterOrEqual(t, i, 0)
	require.Equal(t, report.LevelFail, findings[i].Level)
	run := report.Run{Findings: findings, Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}}}
	require.Contains(t, run.Markdown(), "Not ready to merge")
}

func TestGate_TheReportSaysHowOftenLocksAreLookedAt(t *testing.T) {
	t.Parallel()
	full := lockRun(900, false)
	full.Rehearsal.Locks = append(full.Rehearsal.Locks, insights.LockHold{
		Table: "customers", Mode: "AccessExclusiveLock", Blocking: true,
	})
	findings, migration := migrationFindings(full, defaultGate())
	out := report.Run{Findings: findings, Migration: migration}.Markdown()
	require.Contains(t, out, "Sampled every "+insights.LockSampleInterval.String()+
		", so each figure is a lower bound", "the line under the table of locks")
	require.Contains(t, out, "| `customers` | AccessExclusiveLock | not seen long enough to time | yes |",
		"a lock that one look saw has no time, and 0ms would be one")
}

func TestGate_ALockUnderBothThresholdsIsNotAFinding(t *testing.T) {
	t.Parallel()
	// A gate that reports every lock is a gate people turn off. Every
	// statement takes a lock.
	findings, migration := migrationFindings(lockRun(120, false), defaultGate())
	require.Empty(t, findings)
	require.Empty(t, migration.Locks)
}

func TestGate_ALockNothingWaitedForIsStillShownWhenSomethingWaited(t *testing.T) {
	t.Parallel()
	// Blocking is the other half of the question. A short lock another session
	// waited on cost somebody something, so it reaches the evidence table even
	// though it is under the warning threshold.
	_, migration := migrationFindings(lockRun(120, true), defaultGate())
	require.Len(t, migration.Locks, 1)
	require.True(t, migration.Locks[0].Blocking)
}

func TestGate_TheThresholdsComeFromTheManifest(t *testing.T) {
	t.Parallel()
	strict := defaultGate()
	strict.LockWarnMS, strict.LockFailMS = 50, 100
	findings, _ := migrationFindings(lockRun(120, false), strict)
	require.Len(t, findings, 1)
	require.Equal(t, report.LevelFail, findings[0].Level)

	relaxed := defaultGate()
	relaxed.LockWarnMS, relaxed.LockFailMS = 30000, 60000
	findings, _ = migrationFindings(lockRun(4200, false), relaxed)
	require.Empty(t, findings)
}

func TestGate_AFailedRehearsalIsTheWorstMigrationFinding(t *testing.T) {
	t.Parallel()
	full := insights.Full{Rehearsal: &insights.Rehearsal{
		Failed: true, Error: `relation "orders" does not exist`,
		Pending: []insights.Migration{{Name: "0004.sql", Version: "0004"}},
	}}
	findings, _ := migrationFindings(full, defaultGate())
	require.Len(t, findings, 1)
	require.Equal(t, ruleMigrationFailed, findings[0].Rule)
	require.Equal(t, report.LevelFail, findings[0].Level)
	require.Contains(t, findings[0].Detail, `relation "orders" does not exist`)
}

func TestGate_ALintFindingCarriesItsOwnRuleName(t *testing.T) {
	t.Parallel()
	// The stable identifier for a lint finding is the rule name, not the
	// policy key that governs all six. "migration_lint" in a comment tells
	// nobody what to change.
	full := insights.Full{Rehearsal: &insights.Rehearsal{
		Pending: []insights.Migration{{Name: "0005.sql", Version: "0005"}},
		Lint: []insights.LintFinding{{
			Rule: insights.RuleIndexNotConcurrent, Migration: "0005.sql",
			Statement: "CREATE INDEX ON orders (customer_id)", Table: "orders", Rows: 2100000,
			Detail: "This locks writes on orders for the length of the build.",
			Fix:    "CREATE INDEX CONCURRENTLY, outside a transaction.",
		}},
	}}
	findings, _ := migrationFindings(full, defaultGate())
	require.Len(t, findings, 1)
	require.Equal(t, "index_not_concurrent", findings[0].Rule)
	require.Equal(t, report.LevelWarn, findings[0].Level)
	require.Contains(t, findings[0].Detail, "about 2100000 rows in orders")
}

func TestGate_ARewriteIsReportedByTheDatabaseAndNotGuessed(t *testing.T) {
	t.Parallel()
	full := insights.Full{Rehearsal: &insights.Rehearsal{
		Pending: []insights.Migration{{Name: "0006.sql", Version: "0006"}},
		Statements: []insights.StatementTiming{{
			SQL: "ALTER TABLE orders ALTER COLUMN total TYPE numeric", MS: 94000,
			Rewrote: []string{"orders"},
		}},
	}}
	findings, migration := migrationFindings(full, defaultGate())
	require.Len(t, findings, 1)
	require.Equal(t, ruleMigrationRewrite, findings[0].Rule)
	require.Equal(t, "orders", findings[0].Where)
	require.Len(t, migration.Slowest, 1)
	require.Equal(t, []string{"orders"}, migration.Slowest[0].Rewrote)
}

func TestGate_TurnedOffChecksAreSaidRatherThanPassedOver(t *testing.T) {
	t.Parallel()
	// A report that silently omits a check reads exactly like a check that
	// found nothing.
	full := insights.Full{
		Off:     []string{"migration rehearsal, because insights.migration_rehearsal is false"},
		Missing: []string{"the migrations were not rehearsed: no migration tool was recognised"},
	}
	_, migration := migrationFindings(full, defaultGate())
	require.Len(t, migration.Notes, 2)
	r := report.Run{Migration: migration}
	require.Contains(t, r.Markdown(), "no migration tool was recognised")
}

// egressFinding is the one finding of a run that has no base.
func egressFinding(e *report.Egress, p report.Policy) *report.Finding {
	for _, f := range egressFindings(e, p, nil) {
		return &f
	}
	return nil
}

func TestGate_InsightsTurnedOffIsSaidBeforeAnythingIsOpened(t *testing.T) {
	t.Parallel()
	// A manifest that turns the checks off must not pay for a session and a
	// connection to be told so, and the report must say the check did not run
	// rather than showing nothing, which reads like a check that found
	// nothing.
	var run report.Run
	findings := readDatabase(context.Background(), nil, nil, defaultGate(),
		insights.Config{Enabled: false}, &run, "", "", false)
	require.Nil(t, findings)
	require.Len(t, run.Notes, 1)
	require.Contains(t, run.Notes[0], "insights.enabled is false")
	require.Contains(t, run.Markdown(), "insights.enabled is false")
}

func TestGate_AnUnknownDestinationDoesNotReportPass(t *testing.T) {
	t.Parallel()
	// It used to. Run.Verdict ignored Run.Egress entirely, so a run whose
	// environment reached for a host nothing in the manifest mentions still
	// reported pass and exited zero.
	egress := &report.Egress{Allowed: 12, Refused: 1, Surprises: []string{"api.segment.io"}}
	f := egressFinding(egress, defaultGate())
	require.NotNil(t, f)
	require.Equal(t, report.LevelFail, f.Level)
	require.Equal(t, 1, f.Count)

	r := report.Run{Egress: egress, Findings: []report.Finding{*f},
		Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}}}
	require.Equal(t, report.VerdictFail, r.Verdict())
	require.Contains(t, r.Markdown(), "api.segment.io")

	err := ciExit(r)
	require.Error(t, err)
	require.Equal(t, aferrors.ExitPolicyDenied, exitCodeOfSilent(t, err))
}

func TestGate_AnUnknownDestinationCanBeSetToWarn(t *testing.T) {
	t.Parallel()
	gate := defaultGate()
	gate.EgressSurprise = report.LevelWarn
	f := egressFinding(&report.Egress{Surprises: []string{"api.segment.io"}}, gate)
	require.NotNil(t, f)
	require.Equal(t, report.LevelWarn, f.Level)

	gate.EgressSurprise = report.LevelIgnore
	require.Nil(t, egressFinding(&report.Egress{Surprises: []string{"api.segment.io"}}, gate))
}

func TestGate_RefusedHostsTheManifestMentionsAreNotASurprise(t *testing.T) {
	t.Parallel()
	// A host with a rule that says block was blocked on purpose.
	require.Nil(t, egressFinding(&report.Egress{Allowed: 3, Refused: 4}, defaultGate()))
}

func TestGate_AFailedTeardownDoesNotReportPass(t *testing.T) {
	t.Parallel()
	// Teardown used to run in a deferred function after the report was
	// written, and the error was discarded, so a run that could not remove its
	// database reported pass while the branch stayed up.
	c := &report.Cleanup{Removed: 4, Pending: []string{"database shop-x: provider unreachable"}}
	f := cleanupFinding(c, defaultGate())
	require.NotNil(t, f)
	require.Equal(t, report.LevelFail, f.Level)
	require.Equal(t, 1, f.Count)

	r := report.Run{Cleanup: c, Findings: []report.Finding{*f},
		Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}}}
	require.Equal(t, report.VerdictFail, r.Verdict())
	require.Equal(t, aferrors.ExitInterruptedDirty, exitCodeOfSilent(t, ciExit(r)))
	require.Contains(t, r.Markdown(), "provider unreachable")
}

// What may be somebody else's is said, and is not the change's fault. Next to something
// that this run surely left it does not hide that.
func TestGate_ALeftoverThatMayBeSomebodyElsesDoesNotFailTheChange(t *testing.T) {
	t.Parallel()
	e := &Env{Redactor: redact.New()}
	maybe := provider.PendingResource{Kind: "database", ID: "af-1", Reason: "af may have made the database demo-1", Unproven: true}
	sure := provider.PendingResource{Kind: "volume", ID: "v", Reason: "no answer"}
	held := provider.PendingResource{Kind: "database", ID: "af-1", Reason: "The database demo-1 can still hold real people's sessions", Sessions: true}
	for _, c := range []struct {
		left  []provider.PendingResource
		twin  []env.Leftover
		fails bool
	}{
		{[]provider.PendingResource{maybe}, nil, false},
		{nil, []env.Leftover{{Line: "database demo-1", Unproven: true}}, false},
		{[]provider.PendingResource{maybe, sure}, nil, true},
		{[]provider.PendingResource{held}, nil, true},
		{[]provider.PendingResource{maybe, held}, nil, true},
		{[]provider.PendingResource{maybe}, []env.Leftover{{Line: "volume v"}}, true},
	} {
		td := &env.Teardown{Pending: c.left}
		for _, workflow := range []string{report.VerdictPass, report.VerdictBlocked} {
			r := report.Run{Cleanup: cleanupOf(cleanerFor(e), td, nil), Workflows: []report.Workflow{{Name: "checkout", Verdict: workflow}}}
			addLeftover(e, &r, c.twin)
			want := workflow
			f := cleanupFinding(r.Cleanup, defaultGate())
			require.Equal(t, c.fails, f != nil)
			if f != nil {
				r.Findings, want = []report.Finding{*f}, report.VerdictFail
			}
			require.Equal(t, want, r.Verdict())
			require.Contains(t, r.Markdown(), "demo-1")
			require.Equal(t, !c.fails, strings.Contains(r.Markdown(), "This does not count against the change."))
		}
		if c.twin == nil {
			said := teardownOutput(t, td, nil)
			require.Contains(t, said, "demo-1")
			require.Equal(t, !c.fails, strings.Contains(said, "This does not count against the change."))
		}
	}
	// A failed teardown is one, whatever else was left.
	broken := cleanupOf(cleanerFor(e), &env.Teardown{Pending: []provider.PendingResource{maybe}}, errors.New("no answer"))
	require.Equal(t, report.LevelFail, cleanupFinding(broken, defaultGate()).Level)
}

func TestGate_ACleanTeardownIsNotAFinding(t *testing.T) {
	t.Parallel()
	require.Nil(t, cleanupFinding(&report.Cleanup{Removed: 7}, defaultGate()))
	// Nil means teardown was not attempted, which is what --keep asks for. A
	// run that deliberately kept its environment has not failed to clean up.
	require.Nil(t, cleanupFinding(nil, defaultGate()))
}

func TestGate_UnmaskedDataDoesNotReportPass(t *testing.T) {
	t.Parallel()
	v := &report.Verification{Columns: 84, RowsSampled: 168000,
		Findings: []string{"public.users.email holds email (12 of the sampled rows, for example a***@e***)"}}
	f := maskingFinding(v, defaultGate())
	require.NotNil(t, f)
	require.Equal(t, report.LevelFail, f.Level)

	r := report.Run{Verification: v, Findings: []report.Finding{*f},
		Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}}}
	require.Equal(t, report.VerdictFail, r.Verdict())
	require.Equal(t, aferrors.ExitVerification, exitCodeOfSilent(t, ciExit(r)))
}

func TestGate_AVerificationThatCouldNotRunIsNotAFinding(t *testing.T) {
	t.Parallel()
	// A scan that could not run is a fact about us. Counting it against the
	// change is exactly what blocked exists to prevent.
	v := &report.Verification{Unavailable: "the branch refused a connection"}
	require.Nil(t, maskingFinding(v, defaultGate()))
	r := report.Run{Verification: v,
		Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}}}
	require.Equal(t, report.VerdictPass, r.Verdict())
	require.Contains(t, r.Markdown(), "The app copy's database was not scanned for personal data")
}

// A disk that stumbled once was reported as a change that leaks real data in 0 columns.
func TestAColumnThatCouldNotBeReadIsNoRealDataAndNoPass(t *testing.T) {
	v := &report.Verification{Columns: 84, Unread: []string{"public.entries.title"}}
	f := maskingFinding(v, defaultGate())
	require.NotNil(t, f)
	require.True(t, f.NotChecked)
	require.Equal(t, report.LevelFail, f.Level, "real data may be there")
	require.Error(t, ciExit(report.Run{Findings: []report.Finding{*f}}))
	require.Contains(t, f.Title, "1 column of the app copy's database could not be read")
	require.Contains(t, f.Detail, "public.entries.title")
	v.Findings = []string{"public.people.email looks like an address"}
	f = maskingFinding(v, defaultGate())
	require.False(t, f.NotChecked, "what was seen counts, whatever else could not be read")
	require.Equal(t, report.LevelFail, f.Level)
}

func TestGate_ACleanVerificationSaysWhatItCovered(t *testing.T) {
	t.Parallel()
	r := report.Run{
		Verification: &report.Verification{Clean: true, Columns: 84, RowsSampled: 168000},
		Workflows:    []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}},
	}
	require.Contains(t, r.Markdown(), "84 columns read back, 168000 rows sampled")
}

func TestGate_ALoadBreachIsAFindingRatherThanAListing(t *testing.T) {
	t.Parallel()
	// The thresholds were compared and the breaches were listed, and they
	// changed nothing. A run whose p95 doubled reported pass.
	l := &report.Load{Sent: 4200, Rate: 70, P95Ms: 480, Regressed: []string{"GET /orders p95"}}
	f := loadFinding(l, defaultGate())
	require.NotNil(t, f)
	require.Equal(t, report.LevelWarn, f.Level, "the site says warn, and so does the default")
	require.Equal(t, 1, f.Count)
}

func TestCIExit_OnlyFailIsNonZero(t *testing.T) {
	t.Parallel()
	for _, verdict := range []string{
		report.VerdictPass, report.VerdictWarn, report.VerdictFlaky,
		report.VerdictBlocked, report.VerdictUnverified,
	} {
		r := report.Run{Workflows: []report.Workflow{{Name: "checkout", Verdict: verdict}}}
		if verdict == report.VerdictWarn {
			// No workflow produces warn, so it comes from a finding.
			r = report.Run{
				Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}},
				Findings: []report.Finding{{
					Rule: ruleMigrationLock, Level: report.LevelWarn, Title: "a warning",
				}},
			}
		}
		require.Equal(t, verdict, r.Verdict())
		require.NoError(t, ciExit(r), "%s must exit zero", verdict)
	}
}

func TestCIExit_BlockedStillExitsZeroWithAWarningPresent(t *testing.T) {
	t.Parallel()
	// The one rule that must not regress. A blocked workflow is a gap in our
	// tooling and must never fail somebody's build, whatever else the run
	// found.
	r := report.Run{
		Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictBlocked}},
		Findings: []report.Finding{{
			Rule: ruleMigrationLock, Level: report.LevelWarn, Title: "a warning",
		}},
	}
	require.NoError(t, ciExit(r))
}

func TestCIExit_AWorkflowFailureOutranksAFindingForTheCode(t *testing.T) {
	t.Parallel()
	// A pipeline reads the exit code. The one it gets should be about the
	// change's own behaviour before it is about the database.
	r := report.Run{
		Workflows: []report.Workflow{{Name: "checkout", Verdict: report.VerdictFail}},
		Findings: []report.Finding{{
			Rule: ruleEgressSurprise, Level: report.LevelFail, Title: "a host", Count: 1,
		}},
	}
	require.Equal(t, aferrors.ExitTestFailure, exitCodeOfSilent(t, ciExit(r)))
}

func TestCIExit_AViolatedInvariantOutranksEverything(t *testing.T) {
	t.Parallel()
	r := report.Run{
		Workflows:  []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}},
		Invariants: []report.Invariant{{Name: "no_orphan_orders", Held: false}},
		Findings: []report.Finding{{
			Rule: ruleEgressSurprise, Level: report.LevelFail, Title: "a host", Count: 1,
		}},
	}
	require.Equal(t, aferrors.ExitTestFailure, exitCodeOfSilent(t, ciExit(r)))
}

func TestCIExit_AMigrationFindingNamesItsRule(t *testing.T) {
	t.Parallel()
	err := gateError(report.Finding{
		Rule: "index_not_concurrent", Level: report.LevelFail, Title: "index built without CONCURRENTLY",
	})
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFDB031, coded.Entry.Code)
	require.Contains(t, coded.Error(), "index_not_concurrent")
}

// exitCodeOfSilent reads the code off a silent failure, which is what af ci
// returns once its report has already said what is wrong.
func exitCodeOfSilent(t *testing.T, err error) aferrors.ExitCode {
	t.Helper()
	require.Error(t, err)
	var quiet *silentError
	require.True(t, aferrors.As(err, &quiet), "expected a silent failure, got %v", err)
	return quiet.ExitCode()
}

// A run in which every workflow was blocked is not a passing run.
//
// The defect this covers shipped in both of this repository's own answers. The
// control plane's dogfood job reported "6 workflows could not be carried
// through" and exited zero on every run, and the example corpus reported
// "Nothing ran" and went green, so a whole nightly could be green having
// verified nothing about any application.
func TestWorkflowsUnverified_EveryWorkflowBlockedIsAFinding(t *testing.T) {
	run := report.Run{Workflows: []report.Workflow{
		{Name: "sign-in", Verdict: report.VerdictBlocked},
		{Name: "place-an-order", Verdict: report.VerdictUnverified},
	}}
	f := workflowsUnverifiedFinding(run, defaultGate())
	require.NotNil(t, f, "a run that verified nothing must produce a finding")
	require.Equal(t, report.LevelFail, f.Level, "the default has to be the one that does not lie")
	require.Contains(t, f.Title, "No task got a result")
}

// A manifest that declares no workflows is the same fact wearing a hat.
func TestWorkflowsUnverified_NoWorkflowsAtAllIsAlsoAFinding(t *testing.T) {
	f := workflowsUnverifiedFinding(report.Run{}, defaultGate())
	require.NotNil(t, f)
	require.Contains(t, f.Title, "No tasks ran")
	require.Contains(t, f.Detail, "lists no tasks",
		"a manifest with no workflows is the one case where saying so is true")
}

// A run that never reached the workflows it does declare is told a different
// reason from a manifest that declares none.
//
// The two states arrived here identically, because both have no results, and
// both were told "the manifest declares no workflows". For the second that is
// false. Three legs of this repository's own nightly reported it, each of the
// three manifests declares a workflow, and the cause in all three was a runner
// the engine could not find. The verdict was right and the reason sent a
// reader to edit a manifest that was never the problem.
//
// Asserted as two separate requires because one assertion could not tell which
// half broke: a detail that says both things, or a detail that says neither,
// are different defects.
func TestWorkflowsUnverified_DeclaredButNoneRanIsNotAMissingManifest(t *testing.T) {
	f := workflowsUnverifiedFinding(report.Run{Declared: 3}, defaultGate())
	require.NotNil(t, f)
	require.NotContains(t, f.Detail, "lists no tasks",
		"the manifest declares three, and saying it declares none sends the reader "+
			"to edit the one file that is not the problem")
	require.Contains(t, f.Detail, "lists 3 tasks",
		"the reason has to say what the manifest actually asked for")
}

// The reason names the run rather than the manifest, and so does the fix.
//
// A reader who is told the manifest is not the thing to change and then given
// a fix that says "add a workflow to the manifest" has been told both things
// at once, which is the original defect with an extra step.
func TestWorkflowsUnverified_DeclaredButNoneRanPointsAwayFromTheManifest(t *testing.T) {
	f := workflowsUnverifiedFinding(report.Run{Declared: 1}, defaultGate())
	require.NotNil(t, f)
	require.Contains(t, f.Detail, "not change antifailure.yaml to fix this")
	require.NotContains(t, f.Fix, "Add a task",
		"the fix must not send the reader to the manifest either")
}

// One declared workflow reads as one, not as "1 workflows".
func TestWorkflowsUnverified_DeclaredCountReadsAsProse(t *testing.T) {
	f := workflowsUnverifiedFinding(report.Run{Declared: 1}, defaultGate())
	require.NotNil(t, f)
	require.Contains(t, f.Detail, "lists 1 task and")
}

// Results that exist but reached no verdict are a third state, and keep the
// wording they had. The run did reach the application and proved nothing about
// it, which is neither of the two above.
func TestWorkflowsUnverified_BlockedResultsKeepTheirOwnReason(t *testing.T) {
	run := report.Run{Declared: 2, Workflows: []report.Workflow{
		{Name: "sign-in", Verdict: report.VerdictBlocked},
		{Name: "place-an-order", Verdict: report.VerdictBlocked},
	}}
	f := workflowsUnverifiedFinding(run, defaultGate())
	require.NotNil(t, f)
	require.Contains(t, f.Detail, "Every task was blocked")
	require.NotContains(t, f.Detail, "lists no tasks")
}

// One verdict about the application is enough to clear it.
//
// The per workflow rule is untouched by this: five blocked workflows beside one
// that failed is a run that tested the application, and the failure is what it
// reports. Charging the five to the application is the mistake this must not
// start making while fixing the other one.
func TestWorkflowsUnverified_OneRealVerdictIsEnough(t *testing.T) {
	for _, verdict := range []string{report.VerdictPass, report.VerdictFail, report.VerdictFlaky} {
		run := report.Run{Workflows: []report.Workflow{
			{Name: "blocked-one", Verdict: report.VerdictBlocked},
			{Name: "real-one", Verdict: verdict},
		}}
		require.Nil(t, workflowsUnverifiedFinding(run, defaultGate()),
			"a %s verdict is a verdict about the application", verdict)
	}
}

// A project with no workflows yet can say so, and have that recorded.
func TestWorkflowsUnverified_IgnoreTurnsItOff(t *testing.T) {
	gate := defaultGate()
	gate.WorkflowsUnverified = report.LevelIgnore
	require.Nil(t, workflowsUnverifiedFinding(report.Run{}, gate))
}

// An unreadable verdict is blocked, so a runner ahead of this engine cannot
// make a run look verified by naming an outcome this build does not know.
func TestWorkflowsUnverified_AnUnknownVerdictDoesNotCount(t *testing.T) {
	run := report.Run{Workflows: []report.Workflow{
		{Name: "from-the-future", Verdict: "materialised"},
	}}
	require.NotNil(t, workflowsUnverifiedFinding(run, defaultGate()))
}
