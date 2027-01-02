package local

import (
	"context"
	"errors"
	"io"
	"path"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// ErrProgramNotStarted means Docker rejected the executable before launch.
var ErrProgramNotStarted = errors.New("the configured program could not start in the service container")

// ExecOutcome is what a command run inside a running container reported.
type ExecOutcome struct {
	// ExitCode is the status the command exited with, when it finished.
	ExitCode int
	// ImageID is the image the container was created from, so a check result can
	// name the build of the toolchain that ran it.
	ImageID string
	// TimedOut reports that the deadline passed before the command finished. The
	// connection is closed, and the process inside the container is left to the
	// container, because Docker offers no kill for an exec process.
	TimedOut bool
}

// ExecInContainer runs argv in a running container, with the container's own
// environment and working directory, and copies its output to out. argv is run
// directly and never through a shell, the same rule the host runner follows.
//
// cwd is empty for the container's working directory. A relative cwd is taken
// from that directory, and an absolute one is used as written. The container's
// environment is inherited by an exec process, which is the point: a check run
// in a service sees the DATABASE_URL and the other settings that service runs
// with, and nothing the checking machine has.
//
// A command that does not finish by timeout is reported as TimedOut with no
// error, because the command started and did not finish, which is a finding.
// Anything that stops the command from starting, such as a missing binary the
// daemon refuses or a container that is not running, is returned as an error.
func (r *Runtime) ExecInContainer(
	ctx context.Context, containerID string, argv []string, cwd string, timeout time.Duration, out io.Writer,
) (ExecOutcome, error) {
	insp, err := r.cli.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		return ExecOutcome{}, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	workdir := ""
	if insp.Container.Config != nil {
		workdir = insp.Container.Config.WorkingDir
	}
	dir := workdir
	if cwd != "" {
		dir = cwd
		if !path.IsAbs(cwd) && workdir != "" {
			dir = path.Join(workdir, cwd)
		}
	}

	// The deadline covers the whole exec, from creating it to reading its exit
	// status. Its own context, so the caller's cancellation is still told apart
	// from it below.
	ectx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	image := insp.Container.Image
	created, err := r.cli.ExecCreate(ectx, containerID, client.ExecCreateOptions{
		AttachStdout: true, AttachStderr: true, Cmd: argv, WorkingDir: dir,
	})
	if err != nil {
		return execCallFailed(ctx, ectx, image, err)
	}
	attached, err := r.cli.ExecAttach(ectx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return execCallFailed(ctx, ectx, image, err)
	}
	defer attached.Close()

	// The hijacked connection ignores its context once it is open, so a timed out
	// read would block until the command ends by itself. Closing it when the
	// deadline passes is what lets the copy return.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ectx.Done():
			attached.Close()
		case <-done:
		}
	}()

	// One writer for both streams, so stderr lands in the same excerpt as stdout
	// in the order the daemon delivered it.
	_, copyErr := stdcopy.StdCopy(out, out, attached.Reader)
	if deadlinePassed(ctx, ectx) {
		return ExecOutcome{ImageID: image, TimedOut: true}, nil
	}
	if ctx.Err() != nil {
		return ExecOutcome{ImageID: image}, ctx.Err()
	}
	if copyErr != nil {
		return ExecOutcome{ImageID: image}, aferrors.Wrap(copyErr, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}

	// The stream ends when the command closes its output, which is not the same as
	// the command having exited: the daemon can report Running for a moment after
	// that. Reading the exit code at that point would report a status for a process
	// still running, so the status is only taken once Running is false.
	started := false
	exit, timedOut, err := waitExit(ectx, func(c context.Context) (bool, int, error) {
		inspected, err := r.cli.ExecInspect(c, created.ID, client.ExecInspectOptions{})
		if err != nil {
			return false, 0, err
		}
		started = started || inspected.PID > 0
		return inspected.Running, inspected.ExitCode, nil
	}, execInspectInterval)
	if err != nil {
		if ctx.Err() != nil {
			return ExecOutcome{ImageID: image}, ctx.Err()
		}
		return ExecOutcome{ImageID: image}, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	if timedOut {
		if ctx.Err() != nil {
			return ExecOutcome{ImageID: image}, ctx.Err()
		}
		return ExecOutcome{ImageID: image, TimedOut: true}, nil
	}
	// The daemon may attach successfully but then fail to launch argv.
	// Status 127 alone is ambiguous: a real process can return it too.
	if !started && (exit == 126 || exit == 127) {
		return ExecOutcome{ImageID: image}, ErrProgramNotStarted
	}
	return ExecOutcome{ExitCode: exit, ImageID: image}, nil
}

// execInspectInterval is how often an exec that has closed its output is asked
// whether it has exited yet.
const execInspectInterval = 100 * time.Millisecond

// waitExit polls inspect until the exec reports it is no longer running, and
// returns its exit code. The exit code is never returned while the process may
// still run: if ctx ends first, the result is timedOut with no exit code. An
// inspect error that is not caused by ctx ending is returned as it is.
func waitExit(
	ctx context.Context, inspect func(context.Context) (running bool, exit int, err error), interval time.Duration,
) (exit int, timedOut bool, err error) {
	for {
		running, code, err := inspect(ctx)
		if err != nil {
			// The inspect call runs under ctx, so a deadline that passes during it
			// surfaces as an error. That is a command that did not finish in time.
			if ctx.Err() != nil {
				return 0, true, nil
			}
			return 0, false, err
		}
		if !running {
			return code, false, nil
		}
		select {
		case <-ctx.Done():
			return 0, true, nil
		case <-time.After(interval):
		}
	}
}

// deadlinePassed reports that the exec's own deadline ended it while the caller
// was still willing to wait. That is a command that did not finish in time,
// which is a finding about the command, and it must not be confused with the
// caller giving up, which is a gap in the run.
func deadlinePassed(parent, ectx context.Context) bool {
	return parent.Err() == nil && ectx.Err() == context.DeadlineExceeded
}

// execCallFailed is the outcome of an exec call that returned an error before
// the command produced anything. A deadline that passed is a timed out command;
// the caller's cancellation is returned as itself; anything else means the
// command could not be started, which is an error for the caller to report as a
// blocked check.
func execCallFailed(parent, ectx context.Context, image string, err error) (ExecOutcome, error) {
	if deadlinePassed(parent, ectx) {
		return ExecOutcome{ImageID: image, TimedOut: true}, nil
	}
	if parent.Err() != nil {
		return ExecOutcome{ImageID: image}, parent.Err()
	}
	return ExecOutcome{ImageID: image}, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
}

// ContainerImageID is the image a container was created from, as the daemon
// names it. It is the digest a check result records, read without running
// anything, so a check can be keyed on the build of the toolchain it would run in.
func (r *Runtime) ContainerImageID(ctx context.Context, containerID string) (string, error) {
	insp, err := r.cli.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		return "", aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", dockerutil.Host())
	}
	return insp.Container.Image, nil
}
