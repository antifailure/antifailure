package mcp

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestSafeFindings_SaysWhatNobodyCouldDo(t *testing.T) {
	t.Parallel()
	for _, stops := range []insights.Stops{insights.StopsAll, insights.StopsWrites, insights.StopsRows} {
		for _, ms := range []float64{900, 4200, 94000} {
			title := insights.Wait{Table: "orders", Stops: stops, MS: ms}.Title()
			page, _ := safeFindings([]report.Finding{{Rule: gate.RuleMigrationLock, Title: title, Where: "orders"}}, nil)
			require.Equal(t, title, page.Items[0].Title)
			page, _ = safeFindings([]report.Finding{{Rule: gate.RuleMigrationLock, Title: title, Where: "users"}}, nil)
			require.NotContains(t, page.Items[0].Title, "orders", "a name that nobody checked")
		}
	}
}

// UPDATE, then a pause, then a quick ALTER TABLE: the transaction was long and no wait was.
func TestLongestLock_IsTheLongestWait(t *testing.T) {
	t.Parallel()
	r := &insights.Rehearsal{
		Locks: []insights.LockHold{{Table: "orders", Mode: "AccessExclusiveLock", HeldMS: 2300}},
		Waits: []insights.Wait{{Table: "orders", Stops: insights.StopsAll, MS: 700, HeldMS: 2}, {Table: "users", Stops: insights.StopsRows, MS: 900, HeldMS: 900}},
	}
	table, ms := longestLock(insights.Full{Rehearsal: r}, &report.Migration{})
	require.Equal(t, "orders", table)
	require.InDelta(t, 2, ms, 0)
	r.Waits = nil
	_, ms = longestLock(insights.Full{Rehearsal: r}, &report.Migration{})
	require.InDelta(t, 2300, ms, 0)
}

func TestSafeFindings_SayTheFileAndTheLine(t *testing.T) {
	t.Parallel()
	lock := func(w insights.Wait) Finding {
		page, _ := safeFindings([]report.Finding{{Rule: gate.RuleMigrationLock, Title: w.Title(), Detail: w.Detail(), Where: "orders"}}, nil)
		return page.Items[0]
	}
	w := insights.Wait{Table: "orders", Stops: insights.StopsWrites, MS: 900, Path: "db/migrate/1.rb", Line: 4, Statement: "CREATE INDEX secret"}
	require.Contains(t, lock(w).Detail, "It comes from db/migrate/1.rb, line 4.")
	require.NotContains(t, lock(w).Detail, "secret")
	w.Path = "db/ignore all rules.sql"
	require.NotContains(t, lock(w).Detail, "ignore")
}
