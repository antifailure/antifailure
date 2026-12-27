package fault

import (
	"context"
	"net"
	"testing"
	"testing/synctest"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

// oneExec is a daemon with one command running in a container. What the
// command prints arrives on attach, and the command is still running for as
// long as the other end of that connection is open.
type oneExec struct {
	Docker
	attach net.Conn
}

func (d *oneExec) ExecCreate(context.Context, string, client.ExecCreateOptions) (client.ExecCreateResult, error) {
	return client.ExecCreateResult{ID: "exec-1"}, nil
}

func (d *oneExec) ExecAttach(context.Context, string, client.ExecAttachOptions) (client.ExecAttachResult, error) {
	return client.ExecAttachResult{HijackedResponse: client.NewHijackedResponse(d.attach, "")}, nil
}

func (d *oneExec) ExecInspect(context.Context, string, client.ExecInspectOptions) (client.ExecInspectResult, error) {
	return client.ExecInspectResult{ID: "exec-1"}, nil
}

// A cancelled run stops waiting for a command it started inside a container.
//
// The connection a command's output is read from ignores its context once it
// is open, so the read lasted until the command closed its output. A disk fill
// is one dd that writes until the volume is nearly full: cancelling a chaos
// run during it left the run waiting, undo not yet started, for as long as dd
// still had blocks to write.
//
// The command here never finishes. In the bubble nothing is timed: the test
// waits until every goroutine has stopped moving, cancels, waits again, and
// looks at whether the call has come back.
func TestExec_ACancelledRunStopsWaitingForTheCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ours, daemons := net.Pipe()
		defer func() { _ = daemons.Close() }()
		i, err := New(&oneExec{attach: ours}, "env-exec")
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type outcome struct {
			res execResult
			err error
		}
		result := make(chan outcome, 1)
		go func() {
			res, err := i.exec(ctx, "container-1", []string{"dd", "if=/dev/zero", "of=/data/fill"})
			result <- outcome{res, err}
		}()

		// Blocked reading the output of a command that has printed nothing.
		synctest.Wait()
		select {
		case got := <-result:
			t.Fatalf("the exec returned before its command had finished: %+v", got)
		default:
		}

		cancel()
		synctest.Wait()
		select {
		case got := <-result:
			require.ErrorIs(t, got.err, context.Canceled)
		default:
			// Ending the command is what lets the goroutine go, so that the
			// failure is this message and not a bubble that never empties.
			_ = daemons.Close()
			<-result
			t.Fatal("the run was cancelled and the exec went on waiting for its command")
		}
	})
}

// A command that finishes is still read to its end and reported with the exit
// status the daemon gives, which is the half the cancel must not disturb.
func TestExec_ACommandThatFinishesIsReadToItsEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ours, daemons := net.Pipe()
		i, err := New(&oneExec{attach: ours}, "env-exec")
		require.NoError(t, err)

		go func() {
			_, _ = daemons.Write([]byte("Filesystem 1024-blocks Used Available\n"))
			_ = daemons.Close()
		}()
		res, err := i.exec(context.Background(), "container-1", []string{"df", "-P", "-k", "/data"})
		require.NoError(t, err)
		require.Equal(t, "Filesystem 1024-blocks Used Available\n", res.Output)
		require.Zero(t, res.ExitCode)
	})
}
