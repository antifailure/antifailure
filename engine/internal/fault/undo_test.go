package fault

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// An undo that failed used to mark itself done, so the next one answered nil
// having tried nothing and a stopped database was reported as running again.
func TestAnUndoThatFailedIsTriedAgain(t *testing.T) {
	t.Parallel()
	calls := 0
	in := &Injection{undo: func(context.Context) error {
		if calls++; calls == 1 {
			return errors.New("the daemon did not answer")
		}
		return nil
	}}
	require.Error(t, in.Undo(t.Context()))
	require.False(t, in.Undone(), "nothing was undone")
	require.NoError(t, in.Undo(t.Context()))
	require.True(t, in.Undone())
	require.Equal(t, 2, calls, "the second try really tried")
	require.NoError(t, in.Undo(t.Context()))
	require.Equal(t, 2, calls, "and once it has worked it is not done again")
}
