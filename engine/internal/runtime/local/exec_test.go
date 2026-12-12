package local_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
)

// execFixture is a running alpine container with a known environment and
// working directory, so the exec tests can check that a command inherits the
// container's own settings and not the test process's. It is removed when the
// test ends, whatever happened.
func execFixture(t *testing.T) (containerID, imageID string, cleanup func()) {
	t.Helper()
	// The daemon guard comes first, so a machine without Docker skips these
	// tests with the reason, and a CI job that requires Docker fails loudly.
	requireRuntime(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	require.NoError(t, pullIfMissing(ctx, proberImage))

	cli, err := dockerutil.Client()
	require.NoError(t, err)
	name := "af-exec-fixture-" + uuid.NewString()[:8]
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:      proberImage,
			Cmd:        []string{"sleep", "300"},
			Env:        []string{"AF_PROBE=from-the-container"},
			WorkingDir: "/etc",
			Labels:     dockerutil.Managed(dockerutil.KindService, "exec-fixture", time.Now()),
		},
		HostConfig: &container.HostConfig{},
		Name:       name,
	})
	require.NoError(t, err)
	_, err = cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{})
	require.NoError(t, err)
	inspected, err := cli.ContainerInspect(ctx, created.ID, client.ContainerInspectOptions{})
	require.NoError(t, err)
	return created.ID, inspected.Container.Image, func() {
		c, done := context.WithTimeout(context.Background(), time.Minute)
		defer done()
		_, _ = cli.ContainerRemove(c, created.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		_ = cli.Close()
	}
}

// runInFixture runs argv in the fixture and returns what it printed and what it
// reported, with the error the runtime gave.
func runInFixture(t *testing.T, id string, argv []string, cwd string, timeout time.Duration) (string, int, bool, string, error) {
	t.Helper()
	rt := requireRuntime(t)
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	oc, err := rt.ExecInContainer(ctx, id, argv, cwd, timeout, &out)
	return out.String(), oc.ExitCode, oc.TimedOut, oc.ImageID, err
}

// The live half of the service check path. Skipped on a machine without Docker
// and mandatory where AF_REQUIRE_DOCKER is set, through requireRuntime.
func TestExecInContainer_RunsArgvInTheContainersOwnEnvironment(t *testing.T) {
	id, image, cleanup := execFixture(t)
	t.Cleanup(cleanup)

	out, code, timedOut, imageID, err := runInFixture(t, id, []string{"echo", "hi"}, "", time.Minute)
	require.NoError(t, err)
	require.False(t, timedOut)
	require.Equal(t, 0, code)
	require.Equal(t, "hi\n", out)
	require.Equal(t, image, imageID, "the result names the image the container was created from")

	out, _, _, _, err = runInFixture(t, id, []string{"sh", "-c", "echo $AF_PROBE"}, "", time.Minute)
	require.NoError(t, err)
	require.Equal(t, "from-the-container\n", out, "the command sees the container's environment")
}

// A command that exits with a status other than zero is reported with that
// status and is not an error: it started and it finished.
func TestExecInContainer_ANonZeroExitIsAStatusNotAnError(t *testing.T) {
	id, _, cleanup := execFixture(t)
	t.Cleanup(cleanup)

	_, code, timedOut, _, err := runInFixture(t, id, []string{"false"}, "", time.Minute)
	require.NoError(t, err)
	require.False(t, timedOut)
	require.Equal(t, 1, code)
}

// argv is one entry per argument and never a shell. The separator and the
// substitution below would run a second command under a shell; here they are
// printed as written.
func TestExecInContainer_ArgumentsAreNeverInterpreted(t *testing.T) {
	id, _, cleanup := execFixture(t)
	t.Cleanup(cleanup)

	out, code, _, _, err := runInFixture(t, id, []string{"echo", "a  b", "; echo injected", "$(echo nested)"}, "", time.Minute)
	require.NoError(t, err)
	require.Equal(t, 0, code)
	require.Equal(t, "a  b ; echo injected $(echo nested)\n", out)
}

// The working directory is the container's own unless a cwd is given, and a
// relative cwd is taken from the container's directory.
func TestExecInContainer_WorkingDirectory(t *testing.T) {
	id, _, cleanup := execFixture(t)
	t.Cleanup(cleanup)

	out, _, _, _, err := runInFixture(t, id, []string{"pwd"}, "", time.Minute)
	require.NoError(t, err)
	require.Equal(t, "/etc\n", out, "the container's own working directory")

	out, _, _, _, err = runInFixture(t, id, []string{"pwd"}, "/tmp", time.Minute)
	require.NoError(t, err)
	require.Equal(t, "/tmp\n", out, "an absolute cwd is used as written")
}

// A command that runs past its timeout is a timed out result, not an error: the
// command started and did not finish, which is a finding about it.
func TestExecInContainer_ATimeoutIsReportedNotReturnedAsAnError(t *testing.T) {
	id, _, cleanup := execFixture(t)
	t.Cleanup(cleanup)

	_, _, timedOut, _, err := runInFixture(t, id, []string{"sleep", "30"}, "", 2*time.Second)
	require.NoError(t, err)
	require.True(t, timedOut)
}

// A binary the container does not have. The daemon either refuses to start it,
// which is an error, or starts it and reports it could not run, which is a
// non zero status. It must never read as a pass.
func TestExecInContainer_AMissingBinaryIsNeverAPass(t *testing.T) {
	id, _, cleanup := execFixture(t)
	t.Cleanup(cleanup)

	_, code, timedOut, _, err := runInFixture(t, id, []string{"af-no-such-binary-in-the-image"}, "", time.Minute)
	if err == nil {
		require.False(t, timedOut)
		require.NotEqual(t, 0, code, "a command that did not run must not exit zero")
	}
}
