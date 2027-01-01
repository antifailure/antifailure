package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func briefFixture() insights.Full {
	return insights.Full{
		Rehearsal: &insights.Rehearsal{
			Pending: []insights.Migration{{}},
			TotalMS: 27900,
			Statements: []insights.StatementTiming{{
				SQL: "ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint", MS: 27800,
				Rewrote: []string{"orders"},
			}},
			BranchRows: map[string]int64{"orders": 6000000},
			Locks: []insights.LockHold{
				{Table: "orders", Mode: "AccessExclusiveLock", HeldMS: 27800},
				{Table: "orders_pkey", Mode: "AccessExclusiveLock", HeldMS: 17800},
				{Table: "customers", Mode: "AccessShareLock", HeldMS: 900},
			},
			Lint: []insights.LintFinding{{
				ID: "LINT-001", Table: "orders", Rows: 6000000,
				Detail: "A long explanation that belongs in the full report.",
				Fix: "SET lock_timeout = '3s' before the first statement, and have the deploy retry " +
					"the migration. The statement then gives up instead of queueing.",
				Statement: "ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint",
			}},
		},
		Missing: []string{"no volume profile"},
	}
}

func TestBriefInsights_SaysWhatRanWhatItLockedAndWhatToWrite(t *testing.T) {
	var buf bytes.Buffer
	o := NewOutput(&buf, &buf)
	o.Width = 110
	got := briefInsights(o, briefFixture())

	require.Contains(t, got, "1 migration rehearsed in 27.9s")
	require.Contains(t, got, "ALTER TABLE orders ALTER COLUMN total_cents TYPE bigint")
	require.Contains(t, got, "rewrote orders (6.0M rows)")
	require.Contains(t, got, "27.8s")
	require.Contains(t, got, "orders_pkey")
	require.Contains(t, got, "LINT-001")
	require.Contains(t, got, "fix  SET lock_timeout = '3s' before the first statement")
	require.NotContains(t, got, "The statement then gives up", "only the fix's first sentence is shown")
	require.NotContains(t, got, "A long explanation", "the reasoning stays in the full report")
	require.NotContains(t, got, "customers", "a lock that stops nothing is not listed")
	for _, line := range strings.Split(got, "\n") {
		require.LessOrEqual(t, ansi.StringWidth(line), 100, "%q", line)
	}
}

// What the short report leaves out is named, so that a thing that could not
// be measured is never simply absent.
func TestBriefInsights_NamesWhatItLeftToTheFullReport(t *testing.T) {
	var buf bytes.Buffer
	o := NewOutput(&buf, &buf)
	o.Width = 110
	got := briefInsights(o, briefFixture())
	require.Contains(t, got, "1 thing that could not be measured")
	require.Contains(t, got, "af insights --verbose")
}

func TestBriefInsights_AFailedMigrationLeads(t *testing.T) {
	var buf bytes.Buffer
	o := NewOutput(&buf, &buf)
	o.Width = 110
	full := briefFixture()
	full.Rehearsal.Failed = true
	full.Rehearsal.Error = "column \"total_cents\" cannot be cast"
	got := briefInsights(o, full)
	require.True(t, strings.HasPrefix(strings.TrimSpace(got), "The migrations did not apply"), got)
	require.Contains(t, got, "cannot be cast")
}

func TestWrapWords(t *testing.T) {
	for _, line := range wrapWords("SET lock_timeout = '3s' before the first statement, and retry the migration.", 24) {
		require.LessOrEqual(t, cells(line), 24, "%q", line)
	}
	require.Equal(t, []string{"one"}, wrapWords("one", 2), "a word longer than the width is kept whole")
}

func TestLastRewrite(t *testing.T) {
	var buf bytes.Buffer
	o := NewOutput(&buf, &buf)
	o.Width = 110
	full := briefFixture()
	full.Rehearsal.Failed = true
	got := briefInsights(o, full)
	require.Contains(t, got, "rewrote orders (6.0M rows)")
	require.Contains(t, got, "27.8s")
	require.Contains(t, got, "1 migration rehearsed in 27.9s")
}

func TestSeparateBrief(t *testing.T) {
	var buf bytes.Buffer
	full := insights.Full{Rehearsal: &insights.Rehearsal{Tool: insights.ToolRails, Statements: []insights.StatementTiming{{SQL: "CREATE TABLE settings (token text DEFAULT 'private-value')", MS: 5}}}}
	full.Skipped = []insights.SkippedMigration{{Path: "billing/migrations/001.sql", Reason: insights.UncheckedFile}}
	got := briefInsights(NewOutput(&buf, &buf), full)
	require.NotContains(t, got, "private-value")
	require.Contains(t, got, "billing/migrations/001.sql")
	full.Rehearsal = nil
	require.Contains(t, briefInsights(NewOutput(&buf, &buf), full), "billing/migrations/001.sql")
}

// A command such as rails db:migrate does not say how many files it had. What
// it was slow at before it failed is still known, and it is often the reason.
func TestInsights_AFailureShowsItsSlowStatementWithoutAFileCount(t *testing.T) {
	full := insights.Full{Rehearsal: &insights.Rehearsal{Failed: true, External: true, Error: "it stopped",
		Statements: []insights.StatementTiming{{SQL: "ALTER TABLE orders ADD slow_part int", MS: 900}}}}
	for name, got := range map[string]string{"short": briefInsights(NewOutput(io.Discard, io.Discard), full), "long": full.Explain()} {
		require.Contains(t, got, "ALTER TABLE orders ADD slow_part int", name)
		require.Contains(t, got, "The number of pending files was unknown.", name)
		require.NotContains(t, got, "0 migration", name)
		require.NotContains(t, got, "0 pending", name)
	}
	full.Rehearsal.Failed = false
	require.NotContains(t, briefInsights(NewOutput(io.Discard, io.Discard), full), "slow_part")
	require.NotContains(t, full.Explain(), "slow_part")
}

func TestInsightsBrief_WithoutAdviceThereIsNoLineForIt(t *testing.T) {
	t.Parallel()
	full := briefFixture()
	require.Contains(t, briefInsights(&Output{}, full), "  fix  ")
	for i := range full.Rehearsal.Lint {
		full.Rehearsal.Lint[i].Fix = ""
	}
	require.NotContains(t, briefInsights(&Output{}, full), "  fix  ")
}

func TestGoMigrationSummary(t *testing.T) {
	full := insights.Full{
		Rehearsal: &insights.Rehearsal{External: true, Tool: insights.ToolCommand, TotalMS: 250},
		Missing:   []string{insights.NoMigrationFiles},
	}
	for _, text := range []string{briefInsights(NewOutput(io.Discard, io.Discard), full), full.Explain()} {
		require.Contains(t, text, "migration command ran")
		require.Contains(t, text, "SQL migration files")
		require.NotContains(t, text, "could not be measured")
		require.NotContains(t, text, "Not measured")
		require.NotContains(t, text, "nothing pending")
	}
	line, err := insightsSummary(full)
	require.NoError(t, err)
	require.Empty(t, line)
	full = insights.Full{Blocked: []string{"The migration checks did not run."}}
	require.Contains(t, briefInsights(NewOutput(io.Discard, io.Discard), full), "did not run")
	_, err = insightsSummary(full)
	require.Error(t, err)
}
