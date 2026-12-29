package env

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func TestStartupAndRehearsalAgree(t *testing.T) {
	for _, message := range []string{"No space left on device", "syntax error at or near private-row (SQLSTATE 53100)", "SQLSTATE 53100", "Database error code: 53200", "SQLSTATE 08006", "connection lost", "statement timeout"} {
		t.Run(message, func(t *testing.T) {
			stop := insights.PrintedInterruption(message)
			require.NotEmpty(t, stop)
			cause, fix := stop.Advice()
			f, why := migrationFrom(t, "ERROR: "+message)
			require.Empty(t, f)
			require.Contains(t, why, cause)
			require.Contains(t, why, fix)
		})
	}
}
