package insights_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Exercise both appliers of SQL files without filling a machine's disk.
func TestLive_RehearsalInterruption(t *testing.T) {
	const disk = "DO $$ BEGIN RAISE EXCEPTION USING ERRCODE='53100', MESSAGE='No space left on device'; END $$;"
	for _, tc := range []struct {
		name, sql        string
		shipped, blocked bool
	}{
		{"pending", disk, false, true},
		{"shipped", disk, true, true},
		{"raised", "DO $$ BEGIN RAISE EXCEPTION 'No space left on device'; END $$;", false, false},
		{"own_limit", "SET LOCAL statement_timeout='50ms'; SELECT pg_sleep(2);", false, false},
		{"reset_limit", "SET LOCAL statement_timeout='5s'; RESET statement_timeout; DO $$ BEGIN RAISE EXCEPTION USING ERRCODE='57014', MESSAGE='canceling statement due to statement timeout'; END $$;", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"0002_change.sql": tc.sql}
			var base map[string]string
			if tc.shipped {
				base = files
			}
			full := tested(t, "interruption_"+tc.name, "", files, base, "")
			require.Equal(t, tc.blocked, full.IsBlocked(), full.Explain())
			require.Equal(t, !tc.blocked, full.Rehearsal.Broke())
			if tc.blocked {
				require.Empty(t, full.PlanFindings)
				require.Empty(t, full.Plans)
				require.Empty(t, full.Rehearsal.Records)
				require.Zero(t, full.Rehearsal.RecordsCompared)
				require.Contains(t, full.Explain(), "Could not tell")
			}
			if tc.name == "own_limit" {
				require.Equal(t, "statement_timeout", full.Rehearsal.OwnTimeout)
			}
		})
	}
}
