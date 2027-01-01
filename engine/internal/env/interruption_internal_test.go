package env

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func TestStartupAndRehearsalAgree(t *testing.T) {
	for _, message := range []string{"SQLSTATE 53100", "Database error code: 53200", "SQLSTATE[53300]"} {
		t.Run(message, func(t *testing.T) {
			stop := insights.PrintedInterruption(message)
			require.Equal(t, insights.UnconfirmedResource, stop)
			cause, fix := stop.Advice()
			f, why := migrationFrom(t, "ERROR: "+message)
			require.Empty(t, f)
			require.Contains(t, why, cause)
			require.Contains(t, why, fix)
		})
	}
	for _, message := range []string{"No space left on device", "SQLSTATE 08006", "connection lost", "statement timeout", "fatal: connection closed", "error: timeout", "SQLSTATE 53100"} {
		t.Run("mixed "+message, func(t *testing.T) {
			f, why := migrationFrom(t, "ERROR: "+noNulls+" (SQLSTATE 23502)\n"+message)
			require.Empty(t, why)
			require.Equal(t, "ERROR: "+noNulls, f.Message)
			f, why = migrationFrom(t, message)
			require.Empty(t, f)
			require.NotEmpty(t, why)
		})
	}
	f, why := migrationFrom(t, "ERROR: syntax error at or near private-row (SQLSTATE 53100)")
	require.Empty(t, why)
	require.Equal(t, "ERROR: syntax error", f.Message)
}
