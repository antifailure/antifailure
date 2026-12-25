package report

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The count is the environment's. A phone or a desktop application sends its own
// traffic past it, so the line says so when one ran and not otherwise.
func TestTheOutboundCountSaysWhatItLeavesOut(t *testing.T) {
	t.Parallel()
	const line = "The app's own traffic is not in this count."
	require.Contains(t, (&Egress{Allowed: 1, AppApart: true}).markdown(), line)
	require.NotContains(t, (&Egress{Allowed: 1}).markdown(), line)
}
