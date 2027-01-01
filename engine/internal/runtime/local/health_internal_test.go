package local

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The container that runs a migration carries the service's own labels, so only
// its name tells them apart.
func TestRunsService(t *testing.T) {
	for name, want := range map[string]bool{
		"af-svc-env-api": true, "af-svc-env-api-2": true, "af-svc-env-api-10": true,
		"af-svc-env-api-migrate": false, "af-svc-env-api-1": false, "af-svc-env-other": false,
	} {
		require.Equal(t, want, runsService(name, "env", "api"), name)
	}
}
