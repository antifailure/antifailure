package gate_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestAStatementOverTheLimitOfProductionStopsTheMerge(t *testing.T) {
	no, yes := false, true
	slow := insights.SlowStatement{Migration: "001.sql", Index: 2, SQL: "UPDATE orders SET note = '...'", MS: 20_000,
		LimitMS: 15_000, Scope: insights.LimitForAll, Source: "database", Over: true, SomeLonger: &no}
	near, reader, others, unread, longer, unknown := slow, slow, slow, slow, slow, slow
	longer.SomeLonger, unknown.SomeLonger = &yes, nil
	near.Over, near.MS = false, 9000
	reader.Scope, others.Scope, unread.Unread = insights.LimitForReader, insights.LimitForOthers, true
	for _, tc := range []struct {
		name          string
		slow          insights.SlowStatement
		policy, level report.Level
		title, detail string
	}{
		{"over", slow, report.LevelFail, report.LevelFail, "one statement took 20.0s, and production stops a statement after 15s.", "found no login with a longer limit"},
		{"some logins have a longer one", longer, report.LevelFail, report.LevelWarn, "production can stop", "Some logins in production have a longer limit"},
		{"nobody knows whether they do", unknown, report.LevelFail, report.LevelWarn, "production can stop", "could not read whether"},
		{"close", near, report.LevelFail, report.LevelWarn, "one statement took 9.0s, and production stops a statement after 15s.", "Production is busier"},
		{"only the login that was read", reader, report.LevelFail, report.LevelWarn, "production can stop", "it may not count there"},
		{"every other login", others, report.LevelFail, report.LevelWarn, "production can stop", "this limit does not count"},
		{"a limit nobody could read", unread, report.LevelFail, report.LevelWarn, "production can stop", "could not be read from the file"},
		{"policy warns", slow, report.LevelWarn, report.LevelWarn, "production stops", ""},
		{"policy ignores", slow, report.LevelIgnore, report.LevelIgnore, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := report.Configure(nil)
			p.MigrationFailed = tc.policy
			found, _ := gate.MigrationFindings(insights.Full{Rehearsal: &insights.Rehearsal{Tool: insights.ToolSQLDir,
				Slow: []insights.SlowStatement{tc.slow}}}, p)
			require.Len(t, found, 1)
			require.Equal(t, "migration_time_limit", found[0].Rule)
			require.Equal(t, tc.level, found[0].Level)
			require.Contains(t, found[0].Title, tc.title)
			require.Contains(t, found[0].Detail, "001.sql, statement 2: UPDATE orders")
			require.Contains(t, found[0].Detail, tc.detail)
			fails := (report.Run{Findings: found, Workflows: []report.Workflow{{Name: "buy", Verdict: "pass"}}}).Answer().MayMerge == report.MayMergeNo
			require.Equal(t, tc.level == report.LevelFail, fails)
		})
	}
}
