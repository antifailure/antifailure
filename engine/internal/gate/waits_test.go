package gate_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestMigrationFindings_AWaitSaysWhoWaitsAndWhichLine(t *testing.T) {
	t.Parallel()
	p := report.Configure(nil)
	p.LockWarnMS, p.LockFailMS = 500, 2000
	wait := insights.Wait{Table: "orders", Stops: insights.StopsWrites, MS: 4200, HeldMS: 4200, Path: "db/2.sql", Line: 7,
		Statement: "CREATE INDEX i ON orders (a)", Rows: 1200000, Fix: "Do it like this."}
	with := func(change func(*insights.Wait)) insights.Wait {
		w := wait
		change(&w)
		return w
	}
	for name, c := range map[string]struct {
		full  insights.Full
		level report.Level
	}{
		"long":                        {insights.Full{Rehearsal: &insights.Rehearsal{Waits: []insights.Wait{wait}}}, report.LevelFail},
		"short":                       {insights.Full{Rehearsal: &insights.Rehearsal{Waits: []insights.Wait{with(func(w *insights.Wait) { w.MS, w.HeldMS = 80, 80 })}}}, ""},
		"only the same rows":          {insights.Full{Rehearsal: &insights.Rehearsal{Waits: []insights.Wait{with(func(w *insights.Wait) { w.Stops = insights.StopsRows })}}}, report.LevelWarn},
		"behind somebody":             {insights.Full{Rehearsal: &insights.Rehearsal{Waits: []insights.Wait{with(func(w *insights.Wait) { w.HeldMS, w.QueuedMS = 3, 4197 })}}}, report.LevelWarn},
		"it also held it":             {insights.Full{Rehearsal: &insights.Rehearsal{Waits: []insights.Wait{with(func(w *insights.Wait) { w.HeldMS, w.QueuedMS = 2100, 2100 })}}}, report.LevelFail},
		"held longer than unreadable": {insights.Full{Rehearsal: &insights.Rehearsal{Waits: []insights.Wait{with(func(w *insights.Wait) { w.MS, w.HeldMS = 1950, 2050 })}}}, report.LevelFail},
		// The table was only read for four seconds, and nobody had to wait for that.
		"a weak lock": {insights.Full{Rehearsal: &insights.Rehearsal{Waits: []insights.Wait{},
			Locks: []insights.LockHold{{Table: "orders", Mode: "AccessExclusiveLock", HeldMS: 4200}}}}, ""},
	} {
		found, _ := gate.MigrationFindings(c.full, p)
		if c.level == "" {
			require.Empty(t, found, name)
			continue
		}
		require.Len(t, found, 1, name)
		require.Equal(t, c.level, found[0].Level, name)
		require.Equal(t, gate.RuleMigrationLock, found[0].Rule, name)
	}
	found, _ := gate.MigrationFindings(insights.Full{Rehearsal: &insights.Rehearsal{Waits: []insights.Wait{wait}}}, p)
	require.Equal(t, "Nobody can change orders for at least 4.2s while this change runs.", found[0].Title)
	require.Contains(t, found[0].Detail, "db/2.sql, line 7: CREATE INDEX i ON orders (a).")
	require.Contains(t, found[0].Detail, "1,200,000 rows")
	require.Equal(t, "Do it like this.", found[0].Fix)
}

// Without an answer about who waits, the lock itself is told as before.
func TestMigrationFindings_ALongLockIsToldWhenNobodyKnowsWhoWaits(t *testing.T) {
	t.Parallel()
	found, _ := gate.MigrationFindings(insights.Full{Rehearsal: &insights.Rehearsal{
		Locks: []insights.LockHold{{Table: "orders", Mode: "AccessExclusiveLock", HeldMS: 4200}}}}, report.Configure(nil))
	require.Len(t, found, 1)
	require.Equal(t, gate.RuleMigrationLock, found[0].Rule)
	require.Equal(t, report.LevelFail, found[0].Level)
}
