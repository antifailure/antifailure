package mockpack_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// The cross-boundary check stops at the run's deadline, not only at its work
// budget. The body has 3,000 complete escaped credential elements, each
// whole inside one run, so the check keeps all of them in place and does a great
// deal of work. The first
// run has a clock that never passes the deadline and counts every step. The
// second run's clock passes the deadline after the walk over the document is
// done, so only work inside the cross-boundary check can see it: that run must
// stop with far fewer steps. The full run keeps the document; the stopped run drops it whole.
func TestCrossBoundaryCheckStopsAtTheDeadline(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("<r>")
	for i := 0; i < 3000; i++ {
		b.WriteString("<a>&lt;password&gt;x&lt;/password&gt;</a>")
	}
	b.WriteString("</r>")
	body := []byte(b.String())
	deadline := time.Unix(1_700_000_000, 0)

	early := func() time.Time { return deadline.Add(-time.Hour) }
	full, fullSteps := mockpack.SanitizeWithClockForTest("application/xml", body, deadline, early)
	require.NotNil(t, full)

	// The walk reads the clock once per 64 steps; 3,000 elements make about
	// 21,000 steps in the walk, so 400 reads is past the walk.
	var reads atomic.Int64
	late := func() time.Time {
		if reads.Add(1) > 400 {
			return deadline.Add(time.Hour)
		}
		return deadline.Add(-time.Hour)
	}
	stopped, stoppedSteps := mockpack.SanitizeWithClockForTest("application/xml", body, deadline, late)
	require.Nil(t, stopped)
	require.Greater(t, fullSteps, 400*64+1000, "the full run must count work in the cross-boundary check")
	require.LessOrEqual(t, stoppedSteps, 401*64, "the run must stop within one clock read of the deadline passing inside the check")
}
