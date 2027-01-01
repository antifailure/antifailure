package fault

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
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

// takenPort is a daemon that cannot start a container until its port is free again.
type takenPort struct {
	Docker
	refusals, starts int
	why              error
}

func (d *takenPort) ContainerInspect(context.Context, string, client.ContainerInspectOptions) (client.ContainerInspectResult, error) {
	return client.ContainerInspectResult{Container: container.InspectResponse{State: &container.State{}}}, nil
}

func (d *takenPort) ContainerStart(context.Context, string, client.ContainerStartOptions) (client.ContainerStartResult, error) {
	if d.starts++; d.starts <= d.refusals {
		return client.ContainerStartResult{}, d.why
	}
	return client.ContainerStartResult{}, nil
}

func TestAStoppedContainerWaitsForItsPort(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		taken := errors.New("failed to bind host port 127.0.0.1:43002/tcp: address already in use")
		start := func(ctx context.Context, d *takenPort) error {
			return (&Injector{cli: d}).startUndo(t.Context(), Container{ID: "db"}, nil)(ctx)
		}

		d := &takenPort{refusals: 3, why: taken}
		require.NoError(t, start(t.Context(), d))
		require.Equal(t, 4, d.starts)

		before := time.Now()
		d = &takenPort{refusals: 1000, why: taken}
		require.ErrorIs(t, start(t.Context(), d), taken, "a port that stays taken is said")
		require.Equal(t, 21, d.starts)
		require.Equal(t, 10*time.Second, time.Since(before))

		d = &takenPort{refusals: 1000, why: errors.New("no such image")}
		require.Error(t, start(t.Context(), d))
		require.Equal(t, 1, d.starts, "nothing else gets better by waiting")

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(100*time.Millisecond, cancel)
		d = &takenPort{refusals: 1000, why: taken}
		err := start(ctx, d)
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, err, taken)
		require.Equal(t, 1, d.starts)
		require.ErrorIs(t, start(ctx, &takenPort{refusals: 1000, why: taken}), context.Canceled)
	})
}
