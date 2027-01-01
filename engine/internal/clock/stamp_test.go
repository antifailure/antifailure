package clock_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

func TestStamp_IsNeverTheSameThoughTheTimeIs(t *testing.T) {
	now := time.Date(2026, 12, 29, 23, 12, 0, 81535739, time.UTC)
	c := clock.NewFake(now)
	got := make([]int64, 1000)
	var all sync.WaitGroup
	for i := range got {
		all.Add(1)
		go func() { defer all.Done(); got[i] = clock.Stamp(c) }()
	}
	all.Wait()
	seen := map[int64]bool{}
	for _, s := range got {
		require.False(t, seen[s], "%d was given twice", s)
		seen[s] = true
		// It is still the time, because old leftovers are found by it.
		require.WithinDuration(t, now, time.Unix(0, s), time.Millisecond)
	}
}
