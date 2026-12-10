package dockerutil

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// testContextKey is a private type for context values in tests to avoid
// collisions (SA1029).
type testContextKey struct{}

func TestCleanupContext_OutlivesACancelledParentButIsBounded(t *testing.T) {
	parent := context.WithValue(context.Background(), testContextKey{}, "test-value")
	parent, cancel := context.WithCancel(parent)
	cancel() // parent is now cancelled

	child, childCancel := CleanupContext(parent)
	defer childCancel()

	// Child is not cancelled even though parent is.
	require.Nil(t, child.Err())

	// Child has a deadline no later than InterruptWait from now.
	deadline, ok := child.Deadline()
	require.True(t, ok)
	require.LessOrEqual(t, time.Until(deadline), InterruptWait+100*time.Millisecond) // allow small slack

	// Child keeps parent's values.
	require.Equal(t, parent.Value(testContextKey{}), child.Value(testContextKey{}))
}

func TestCleanupContext_UsesTheLongerWaitWhenNothingWasCancelled(t *testing.T) {
	parent := context.Background() // not cancelled

	child, childCancel := CleanupContext(parent)
	defer childCancel()

	// Child has a deadline of CleanupWait from now.
	deadline, ok := child.Deadline()
	require.True(t, ok)
	require.LessOrEqual(t, time.Until(deadline), CleanupWait+100*time.Millisecond)
	require.Greater(t, time.Until(deadline), InterruptWait)
}

func TestCleanupContextWithin_RespectsLimitWhenNotCancelled(t *testing.T) {
	parent := context.Background()
	limit := 30 * time.Second

	child, childCancel := CleanupContextWithin(parent, limit)
	defer childCancel()

	deadline, ok := child.Deadline()
	require.True(t, ok)
	require.LessOrEqual(t, time.Until(deadline), limit+100*time.Millisecond)
	require.Greater(t, time.Until(deadline), InterruptWait)
}

func TestCleanupContextWithin_UsesInterruptWaitWhenCancelled(t *testing.T) {
	parent := context.Background()
	parent, cancel := context.WithCancel(parent)
	cancel()                  // parent is now cancelled
	limit := 30 * time.Second // longer than InterruptWait

	child, childCancel := CleanupContextWithin(parent, limit)
	defer childCancel()

	deadline, ok := child.Deadline()
	require.True(t, ok)
	require.LessOrEqual(t, time.Until(deadline), InterruptWait+100*time.Millisecond)
}

func TestCleanupContextWithin_KeepsValues(t *testing.T) {
	parent := context.WithValue(context.Background(), testContextKey{}, "test-value")
	parent, cancel := context.WithCancel(parent)
	cancel()

	child, childCancel := CleanupContextWithin(parent, 5*time.Second)
	defer childCancel()

	require.Equal(t, "test-value", child.Value(testContextKey{}))
}
