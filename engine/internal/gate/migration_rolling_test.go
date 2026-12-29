package gate_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const (
	renameName = "ALTER TABLE customers RENAME COLUMN name TO full_name"
	release    = "ac5f6d8912abac5f6d8912abac5f6d8912abac5f"
)

func workflow(name, verdict string) insights.RunnerOutcome {
	return insights.RunnerOutcome{Name: name, Verdict: verdict, Detail: "the page said something"}
}

// rolled grades a check the way the engine does, after a rehearsal that applied.
func rolled(migrated, control []insights.RunnerOutcome, output ...string) insights.Full {
	stmts := []insights.Statement{{Migration: "0002", Index: 1, SQL: renameName}}
	byName := map[string]insights.RunnerOutcome{}
	for _, c := range control {
		byName[c.Name] = c
	}
	r := insights.GradeRolling(migrated, byName, insights.NarrowingChanges(stmts), output, release[:12])
	r.Against = release
	return applied(&r)
}

func applied(r *insights.Rolling) insights.Full {
	return insights.Full{
		Rehearsal: &insights.Rehearsal{Pending: []insights.Migration{{Name: "0002", SQL: renameName}}},
		Rolling:   r,
	}
}

func TestRolling_ABreakIsAFindingThatNamesTheWorkflowAndTheColumn(t *testing.T) {
	t.Parallel()
	full := rolled(
		[]insights.RunnerOutcome{workflow("browse", "fail")},
		[]insights.RunnerOutcome{workflow("browse", "pass")},
		`list: ERROR: column "name" does not exist, password hunter2`)

	findings, m := gate.MigrationFindings(full, report.Configure(nil))
	require.Len(t, findings, 1)
	f := findings[0]
	require.Equal(t, gate.RuleRollingBreak, f.Rule)
	require.Equal(t, report.LevelFail, f.Level)
	require.False(t, f.NotChecked)
	require.Equal(t, 1, f.Count)
	require.Equal(t, "browse fails against the migrated schema, and ac5f6d8912ab still reads "+
		"customers.name, which this migration renamed to full_name.", f.Detail)
	require.NotContains(t, f.Detail, "hunter2", "the application's own output stays out of the report")
	require.Empty(t, m.Notes)
	require.Equal(t, report.VerdictFail, report.Run{
		Workflows: []report.Workflow{{Name: "w", Verdict: report.VerdictPass}}, Findings: findings,
	}.Verdict())

	require.Equal(t, full.Rolling.Broken()[0], f.Detail, "af insights prints the same sentence")
}

func TestRolling_ABreakWithNoErrorListsWhatTheMigrationChanged(t *testing.T) {
	t.Parallel()
	full := rolled(
		[]insights.RunnerOutcome{workflow("a", "fail"), workflow("b", "fail"), workflow("c", "fail"),
			workflow("d", "fail"), workflow("e", "fail")},
		[]insights.RunnerOutcome{workflow("a", "pass"), workflow("b", "flaky"), workflow("c", "pass"),
			workflow("d", "pass"), workflow("e", "pass")})
	findings, _ := gate.MigrationFindings(full, report.Configure(nil))
	require.Len(t, findings, 1)
	require.Equal(t, 5, findings[0].Count)
	require.Contains(t, findings[0].Detail, "c fails against the migrated schema and passes without the migrations")
	require.NotContains(t, findings[0].Detail, "d fails")
	require.Contains(t, findings[0].Detail, "2 more tasks fail too.")
	require.Contains(t, findings[0].Detail, "This migration renamed customers.name to full_name.")
}

func TestRolling_TheProjectSetsTheLevel(t *testing.T) {
	t.Parallel()
	broke := rolled([]insights.RunnerOutcome{workflow("browse", "fail")},
		[]insights.RunnerOutcome{workflow("browse", "pass")})
	blocked := applied(&insights.Rolling{Verdict: insights.RollingBlocked, Reason: "x"})

	warn := report.Configure(&schema.Policy{RollingCompatibility: schema.PolicyWarn})
	findings, _ := gate.MigrationFindings(broke, warn)
	require.Len(t, findings, 1)
	require.Equal(t, report.LevelWarn, findings[0].Level)

	ignore := report.Configure(&schema.Policy{RollingCompatibility: schema.PolicyIgnore})
	for _, full := range []insights.Full{broke, blocked} {
		findings, m := gate.MigrationFindings(full, ignore)
		require.Empty(t, findings)
		require.Empty(t, m.Notes)
	}
}

// requireGap is a finding that says nobody could look: it never blocks the merge
// and it never lets the report say ready.
func requireGap(t *testing.T, full insights.Full, says string) {
	t.Helper()
	findings, _ := gate.MigrationFindings(full, report.Configure(nil))
	require.Len(t, findings, 1)
	require.Equal(t, gate.RuleRollingUnverified, findings[0].Rule)
	require.Equal(t, report.LevelWarn, findings[0].Level)
	require.True(t, findings[0].NotChecked)
	require.Contains(t, findings[0].Detail, says)
	body := report.Run{
		Workflows: []report.Workflow{{Name: "w", Verdict: report.VerdictPass}}, Findings: findings,
	}.Markdown()
	require.Contains(t, body, "Could not tell if this is ready to merge")
}

func TestRolling_ACheckThatCouldNotRunIsAGapWithItsReason(t *testing.T) {
	t.Parallel()
	requireGap(t, applied(&insights.Rolling{
		Verdict: insights.RollingBlocked, Reason: "the previous release's image would not build",
	}), "The previous release's image would not build.")
	requireGap(t, applied(&insights.Rolling{Verdict: "a new word"}), "a new word")
}

func TestRolling_AFailureNobodyCouldCompareIsAGapAndNotABreak(t *testing.T) {
	t.Parallel()
	alone := rolled([]insights.RunnerOutcome{workflow("browse", "fail")}, nil)
	alone.Rolling.Missing = []string{"the control run could not be brought up"}
	requireGap(t, alone, "these tasks failed: browse. Nobody could see")
	requireGap(t, alone, "the control run could not be brought up")

	// A second workflow that passed does not hide it.
	requireGap(t, rolled([]insights.RunnerOutcome{workflow("home", "pass"), workflow("browse", "fail")}, nil),
		"these tasks failed: browse.")

	// Nor does a second run that never reached the page.
	requireGap(t, rolled([]insights.RunnerOutcome{workflow("home", "pass"), workflow("browse", "fail")},
		[]insights.RunnerOutcome{workflow("browse", "blocked")}), "these tasks failed: browse.")
}

func TestRolling_AReleaseThatFailsWithoutTheMigrationTooIsNotTheMigration(t *testing.T) {
	t.Parallel()
	both := []insights.RunnerOutcome{workflow("browse", "fail")}
	requireGap(t, rolled(both, both), "does not pass these without them either: browse")
}

func TestRolling_ABlockThatFollowsFromTheRehearsalIsNotSaidTwice(t *testing.T) {
	t.Parallel()
	blocked := &insights.Rolling{Verdict: insights.RollingBlocked, Reason: "no migrated schema"}

	findings, m := gate.MigrationFindings(insights.Full{
		Rolling: blocked, Off: []string{"migration rehearsal, because insights.migration_rehearsal is false"},
	}, report.Configure(nil))
	require.Empty(t, findings, "the project turned the rehearsal off")
	require.Len(t, m.Notes, 1)

	findings, _ = gate.MigrationFindings(insights.Full{
		Rolling: blocked, Rehearsal: &insights.Rehearsal{Failed: true, Error: "x"},
	}, report.Configure(nil))
	require.Len(t, findings, 1)
	require.Equal(t, gate.RuleMigrationFailed, findings[0].Rule)
}

// ready is a run that says so, with whatever the check left in the notes.
func requireReady(t *testing.T, full insights.Full) []string {
	t.Helper()
	findings, m := gate.MigrationFindings(full, report.Configure(nil))
	require.Empty(t, findings)
	body := report.Run{
		Workflows: []report.Workflow{{Name: "w", Verdict: report.VerdictPass}}, Migration: m,
	}.Markdown()
	require.Contains(t, body, "Ready to merge")
	require.NotContains(t, body, "Could not tell")
	return m.Notes
}

func TestRolling_APassSaysNothing(t *testing.T) {
	t.Parallel()
	require.Empty(t, requireReady(t, rolled([]insights.RunnerOutcome{workflow("browse", "pass")}, nil)))

	notes := requireReady(t, rolled(
		[]insights.RunnerOutcome{workflow("browse", "pass"), workflow("pay", "blocked"), workflow("old", "fail")},
		[]insights.RunnerOutcome{workflow("old", "fail")}))
	require.Len(t, notes, 1)
	require.Contains(t, notes[0], ": old, pay")
}

func TestCommandWithoutSQLFilesIsANormalLimit(t *testing.T) {
	full := insights.Full{
		Rehearsal: &insights.Rehearsal{Tool: insights.ToolCommand, External: true, TotalMS: 150},
		Missing:   []string{insights.NoMigrationFiles},
		Rolling:   &insights.Rolling{Verdict: insights.RollingOff, Reason: "this change adds nothing that could break the previous release"},
	}
	notes := requireReady(t, full)
	require.Equal(t, []string{insights.NoMigrationFiles, gate.RollingNotNeeded + full.Rolling.Reason}, notes)
	_, migration := gate.MigrationFindings(full, report.Configure(nil))
	body := report.Run{Migration: migration}.Markdown()
	require.Contains(t, body, "No tasks ran.")
	require.NotContains(t, body, "**Checked:** nothing.")
	_, limits, _ := strings.Cut(body, "**Normal limits of this run**")
	require.Contains(t, limits, insights.NoMigrationFiles)
	full.Rolling = &insights.Rolling{Verdict: insights.RollingBlocked, Reason: "DROP TABLE feeds"}
	requireGap(t, full, "DROP TABLE feeds")
}

func TestRolling_ACheckThatIsOffIsANormalLimit(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{
		"these migrations only add things the previous release cannot notice. Set x",
		"the previous release already has every migration here that removes or narrows something",
	} {
		notes := requireReady(t, applied(&insights.Rolling{Verdict: insights.RollingOff, Reason: reason}))
		require.Len(t, notes, 1)
		require.Contains(t, notes[0], reason)
	}

	// The manifest turned it off: one note, not two.
	off := applied(&insights.Rolling{Verdict: insights.RollingOff, Reason: "when is never"})
	off.Off = []string{insights.RollingOffEntry + "when is never"}
	require.Len(t, requireReady(t, off), 1)

	// No migration, so there is nothing to say.
	none := insights.Full{Rehearsal: &insights.Rehearsal{}, Rolling: &insights.Rolling{Verdict: insights.RollingOff, Reason: "x"}}
	require.Empty(t, requireReady(t, none))
	require.Empty(t, requireReady(t, insights.Full{Rehearsal: &insights.Rehearsal{}}))
}

// A pull request chooses the names in its migration and its workflows, and it can
// make a build or a database say anything. Our bot posts the comment.
func TestRolling_WordsFromTheChangeAreNeverMarkup(t *testing.T) {
	t.Parallel()
	const hostile = "x</details><img src=https://evil.example/a.png> [merge](https://evil.example/b) @octocat"
	broke := rolled(
		[]insights.RunnerOutcome{workflow(hostile, "fail")},
		[]insights.RunnerOutcome{workflow(hostile, "pass")})
	renamed := rolled(
		[]insights.RunnerOutcome{workflow("browse", "fail")},
		[]insights.RunnerOutcome{workflow("browse", "pass")})
	renamed.Rolling.Changes[0].NewName = hostile

	for name, full := range map[string]insights.Full{
		"the name of a workflow": broke,
		"the name of a column":   renamed,
		"the message of a build": applied(&insights.Rolling{Verdict: insights.RollingBlocked, Reason: hostile}),
		"a workflow in a note": rolled(
			[]insights.RunnerOutcome{workflow("browse", "pass"), workflow(hostile, "blocked")}, nil),
	} {
		findings, m := gate.MigrationFindings(full, report.Configure(nil))
		body := report.Run{
			Workflows: []report.Workflow{{Name: "w", Verdict: report.VerdictPass}}, Findings: findings, Migration: m,
		}.Comment()
		require.Contains(t, body, "octocat", "%s: the words are still there to read", name)
		for _, live := range []string{"x</details>", "<img", "](https://evil", "https://evil", "@octocat"} {
			require.NotContains(t, body, live, name)
		}
	}
}

// A statement that Antifailure does not run says nothing against the migration, and
// nothing for it either.
func TestAMigrationThatWasNotRunIsNoFailureAndNoPass(t *testing.T) {
	full := insights.Full{Rehearsal: &insights.Rehearsal{Failed: true, Declined: true, Error: "ALTER ROLE for the login of this copy can change more"},
		Rolling: &insights.Rolling{Verdict: insights.RollingBlocked, Reason: "the migrations did not apply"}}
	findings, _ := gate.MigrationFindings(full, report.Configure(nil))
	require.Len(t, findings, 1)
	require.Equal(t, gate.RuleMigrationNotChecked, findings[0].Rule)
	require.True(t, findings[0].NotChecked)
	require.NotContains(t, findings[0].Fix, "production")
	require.Equal(t, report.LevelFail, findings[0].Level, "policy.unevaluated decides, as for every check that was meant to run")
	accepted, _ := gate.MigrationFindings(full, report.Configure(&schema.Policy{Unevaluated: schema.PolicyWarn}))
	require.Equal(t, report.LevelWarn, accepted[0].Level)
	run := report.Run{Findings: findings, Workflows: []report.Workflow{{Name: "buy", Verdict: report.VerdictPass}}}
	require.NotContains(t, run.Markdown(), "Ready to merge")
	require.NotContains(t, run.Markdown(), "Not ready to merge")
}
