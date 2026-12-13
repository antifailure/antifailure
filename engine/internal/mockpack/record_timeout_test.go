package mockpack_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// A run that ends after its deadline is dropped even when the worker's result is
// the one select takes. The limit is an hour, so the timer cannot fire, and the
// clock reads two hours later when the result arrives: only the check on the
// result can produce nil. Without it the body comes back.
func TestResultPastDeadlineIsDroppedWhenWorkerWinsTheSelect(t *testing.T) {
	t.Parallel()
	start := time.Unix(1_700_000_000, 0)
	for i := 0; i < 50; i++ {
		calls := 0
		now := func() time.Time {
			calls++
			if calls == 1 {
				return start
			}
			return start.Add(2 * time.Hour)
		}
		out := mockpack.SanitizeBoundedForTest("text/plain", []byte("hello world"), time.Hour, now)
		require.Nil(t, out)
	}
}

func TestResultBeforeDeadlineIsKept(t *testing.T) {
	t.Parallel()
	out := mockpack.SanitizeBoundedForTest("text/plain", []byte("hello world"), time.Hour, time.Now)
	require.Equal(t, "hello world", string(out))
}
