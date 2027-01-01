package cli

// The Docker check's API version floor.
//
// The engine moved from github.com/docker/docker to github.com/moby/moby/client,
// and the new client will not negotiate below its MinAPIVersion. The old one
// fell back as far as 1.24. So a machine that worked before can stop working
// after, and the only honest place to say that is the check that exists to
// say what is wrong with the machine. These tests hold both directions: a
// daemon below the floor fails and names its version, a daemon at the floor
// passes, and a version that could not be read is not reported as fine.

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"

	dockerclient "github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
)

func dockerOnPath(api string, apiErr error) fakeProber {
	return fakeProber{
		lookPath:      map[string]string{"docker": "/usr/bin/docker"},
		dockerVersion: "18.09.9", dockerOS: "linux",
		dockerAPI: api, dockerAPIErr: apiErr,
	}
}

func TestCheckDocker_ADaemonBelowTheClientsFloorFailsAndNamesItsVersion(t *testing.T) {
	t.Parallel()
	r := checkDocker(context.Background(), nil, dockerOnPath("1.39", nil))
	require.Equal(t, CheckFail, r.Status,
		"a daemon the client cannot negotiate with must not read as a working Docker")
	require.Contains(t, r.Detail, "1.39", "the version found is what the reader needs to act")
	require.Contains(t, r.Detail, dockerclient.MinAPIVersion, "and so is the version it has to reach")
	require.Contains(t, r.Remediation, dockerclient.MinAPIVersion)
}

func TestCheckDocker_ADaemonAtTheFloorPasses(t *testing.T) {
	t.Parallel()
	r := checkDocker(context.Background(), nil, dockerOnPath(dockerclient.MinAPIVersion, nil))
	require.Equal(t, CheckPass, r.Status, "the floor is inclusive: the client negotiates down to it")
	require.Equal(t, "version 18.09.9, linux containers", r.Detail)
}

func TestCheckDocker_ACurrentDaemonPasses(t *testing.T) {
	t.Parallel()
	r := checkDocker(context.Background(), nil, dockerOnPath("1.51", nil))
	require.Equal(t, CheckPass, r.Status)
}

// A comparison of dotted versions as strings would put 1.100 below 1.40, and
// the day Docker's API reaches three digit minors every current daemon would
// start failing this check.
func TestCheckDocker_TheFloorComparesNumbersNotStrings(t *testing.T) {
	t.Parallel()
	r := checkDocker(context.Background(), nil, dockerOnPath("1.100", nil))
	require.Equal(t, CheckPass, r.Status)
}

func TestCheckDocker_AnUnreadableAPIVersionIsNotReportedAsFine(t *testing.T) {
	t.Parallel()
	r := checkDocker(context.Background(), nil,
		dockerOnPath("", errors.New("docker version: exit status 1")))
	require.Equal(t, CheckWarn, r.Status,
		"a check that could not look must say so rather than pass")
	require.Contains(t, r.Detail, "did not check")
	require.Contains(t, r.Remediation, dockerclient.MinAPIVersion)
}

// af start reads the same check, so the floor has to reach its Docker rung
// too, and in the right direction each way: below the floor blocks and points
// at af doctor, and a version that merely could not be read does not stop a
// daemon that answered.
func TestStart_ADaemonBelowTheFloorBlocksTheDockerRung(t *testing.T) {
	t.Parallel()
	p := startProbeFor(t, t.TempDir())
	p.Prober = dockerOnPath("1.39", nil)
	s := dockerState(context.Background(), nil, p)
	require.Equal(t, StageBlocked, s.state)
	require.Equal(t, "af doctor", s.command)
	require.Contains(t, s.detail, "1.39")
}

func TestStart_AnUnreadableAPIVersionDoesNotBlockADaemonThatAnswered(t *testing.T) {
	t.Parallel()
	p := startProbeFor(t, t.TempDir())
	p.Prober = dockerOnPath("", errors.New("docker version: exit status 1"))
	s := dockerState(context.Background(), nil, p)
	require.Equal(t, StageDone, s.state)
	require.Contains(t, s.detail, "did not check", "the note survives into the rung")
}

// The endpoint the engine dials.
//
// Every test above answers through the docker command, and so did the check.
// The engine never does: it dials DOCKER_HOST, or the default socket. A
// machine whose daemon is behind a docker context has a docker command that
// works and an engine that cannot connect, and this check passed on it, af
// start called Docker done, the MCP prerequisites said the machine was ready,
// and af up failed with AF-RUN-002 on its first call. Colima arrives that way.

func daemonBehindAContext() fakeProber {
	p := dockerOnPath("1.51", nil)
	p.engineHost = "unix:///var/run/docker.sock"
	p.engineErr = errors.New("dial unix /var/run/docker.sock: connect: no such file or directory")
	p.contextHost = "unix:///Users/somebody/.colima/default/docker.sock"
	return p
}

func TestCheckDocker_ADaemonOnlyTheDockerCommandReachesFails(t *testing.T) {
	t.Parallel()
	r := checkDocker(context.Background(), nil, daemonBehindAContext())
	require.Equal(t, CheckFail, r.Status,
		"a daemon the engine cannot dial must not read as a working Docker, whatever the docker command says")
	require.Contains(t, r.Detail, "unix:///var/run/docker.sock",
		"the endpoint that did not answer is the one the reader has to recognise")
	require.Contains(t, r.Detail, "no such file or directory",
		"and what the engine got there is said in its own words")
	// In the shell this platform leaves a person in: export on POSIX, the
	// PowerShell form on Windows, which is what setVariable writes.
	require.Contains(t, r.Remediation,
		setVariable(runtime.GOOS, "DOCKER_HOST", "unix:///Users/somebody/.colima/default/docker.sock"),
		"the value comes from the context, so nobody has to know what a context is to find it")
	require.Contains(t, r.Remediation, "af doctor")
	require.Equal(t, 1, strings.Count(r.Remediation, "unix:///Users/somebody/.colima/default/docker.sock"),
		"the endpoint is said once: the MCP tool cuts a long remediation and the second copy was the paste line")
	require.NotContains(t, r.Detail+r.Remediation, "—")
	require.NotContains(t, r.Detail+r.Remediation, " -- ")
}

// The context is a second command and can fail on its own. The check must
// still fail, and still say which variable, rather than print an empty export.
func TestCheckDocker_AnUnreadableContextStillNamesTheVariable(t *testing.T) {
	t.Parallel()
	p := daemonBehindAContext()
	p.contextHost, p.contextErr = "", errors.New("docker context inspect: exit status 1")
	r := checkDocker(context.Background(), nil, p)
	require.Equal(t, CheckFail, r.Status)
	require.Contains(t, r.Remediation, "DOCKER_HOST")
	require.Contains(t, r.Remediation, "docker context inspect")
	require.NotContains(t, r.Remediation, "DOCKER_HOST=", "there is no endpoint to print")
}

// A context that names the very endpoint the engine dialed is not the cause,
// so pointing DOCKER_HOST at it would send the reader in a circle. What is
// left is the engine's own reason, which is why the detail carries it.
func TestCheckDocker_AContextNamingTheSameEndpointIsNotOfferedAsTheFix(t *testing.T) {
	t.Parallel()
	p := daemonBehindAContext()
	p.engineHost = "tcp://build-host:2376"
	p.engineErr = errors.New("Client sent an HTTP request to an HTTPS server.")
	p.contextHost = p.engineHost
	r := checkDocker(context.Background(), nil, p)
	require.Equal(t, CheckFail, r.Status)
	require.NotContains(t, r.Remediation, "DOCKER_HOST=")
	require.NotContains(t, r.Remediation, "docker context inspect",
		"the context has been read and it is the same endpoint; sending the reader back to it is the circle")
	require.Contains(t, r.Remediation, "both using tcp://build-host:2376")
	require.Contains(t, r.Remediation, "DOCKER_TLS_VERIFY")
	require.Contains(t, r.Detail, "HTTP request to an HTTPS server")
}

// The docker command reaches an ssh:// context through a helper of its own.
// The engine has none, so handing it that endpoint fails a second time, and
// the second failure then reads as the same endpoint on both sides.
func TestCheckDocker_AnSSHContextIsNotOfferedAsALineToPaste(t *testing.T) {
	t.Parallel()
	p := daemonBehindAContext()
	p.contextHost = "ssh://deploy@build-host"
	r := checkDocker(context.Background(), nil, p)
	require.Equal(t, CheckFail, r.Status)
	require.NotContains(t, r.Remediation, "DOCKER_HOST=",
		"an export line for an endpoint af cannot dial sends the reader to a second failure")
	require.Contains(t, r.Remediation, "ssh://deploy@build-host")
	require.Contains(t, r.Remediation, "af cannot dial")
	require.Contains(t, r.Remediation, "tcp://")
}

// The line is one to paste, so it is written for the shell the platform's
// installer leaves a person in. On Windows that is PowerShell, where export
// is not a command.
func TestDockerEndpointHint_OnWindowsTheLineIsPowerShell(t *testing.T) {
	t.Parallel()
	p := daemonBehindAContext()
	p.contextHost = "npipe:////./pipe/dockerDesktopLinuxEngine"
	hint := dockerEndpointHint(context.Background(), p, "npipe:////./pipe/docker_engine", "windows")
	require.Contains(t, hint, `$env:DOCKER_HOST = 'npipe:////./pipe/dockerDesktopLinuxEngine'`)
	require.NotContains(t, hint, "export ")

	hint = dockerEndpointHint(context.Background(), p, "unix:///var/run/docker.sock", "linux")
	require.Contains(t, hint, "'export DOCKER_HOST=npipe:////./pipe/dockerDesktopLinuxEngine'")
}

// A socket under a home directory with a space in it cannot sit unquoted in a
// command, and the sentence around it already uses the quotes. It is named,
// and the reader sets it themselves.
func TestDockerEndpointHint_AnEndpointThatCannotBePastedIsNamedAndNotWrapped(t *testing.T) {
	t.Parallel()
	for _, host := range []string{
		"unix:///Users/some body/.colima/default/docker.sock",
		"unix:///Users/o'brien/.colima/default/docker.sock",
		"unix:///tmp/$(id)/docker.sock",
		"unix:///tmp/a;b/docker.sock",
	} {
		p := daemonBehindAContext()
		p.contextHost = host
		for _, goos := range []string{"darwin", "windows"} {
			hint := dockerEndpointHint(context.Background(), p, "unix:///var/run/docker.sock", goos)
			require.Contains(t, hint, host, "the endpoint is still named")
			require.NotContains(t, hint, "export DOCKER_HOST=", host)
			require.NotContains(t, hint, "$env:DOCKER_HOST", host)
			require.Contains(t, hint, "Set DOCKER_HOST to that endpoint", host)
		}
	}
}

// A context for a daemon over TCP may carry certificates the variable alone
// does not, and the engine reads those from two more variables.
func TestDockerEndpointHint_ATCPEndpointMentionsTheTLSVariables(t *testing.T) {
	t.Parallel()
	p := daemonBehindAContext()
	p.contextHost = "tcp://build-host:2376"
	hint := dockerEndpointHint(context.Background(), p, "unix:///var/run/docker.sock", "linux")
	require.Contains(t, hint, "'export DOCKER_HOST=tcp://build-host:2376'")
	require.Contains(t, hint, "DOCKER_TLS_VERIFY")
	require.Contains(t, hint, "DOCKER_CERT_PATH")

	p.contextHost = "unix:///Users/somebody/.colima/default/docker.sock"
	hint = dockerEndpointHint(context.Background(), p, "unix:///var/run/docker.sock", "linux")
	require.NotContains(t, hint, "DOCKER_TLS_VERIFY", "a socket has no certificates to mention")
}

// A long message from the engine stays one bounded line of the table.
func TestCheckDocker_TheEnginesReasonIsOneBoundedLine(t *testing.T) {
	t.Parallel()
	p := daemonBehindAContext()
	p.engineErr = errors.New("first line\nsecond line " + strings.Repeat("x", 400))
	r := checkDocker(context.Background(), nil, p)
	require.NotContains(t, r.Detail, "\n")
	require.Contains(t, r.Detail, "first line second line")
	require.Less(t, len(r.Detail), 420)
}

// The engine's endpoint is asked before the API floor, because a version read
// through the docker command describes a daemon the engine is not talking to.
func TestCheckDocker_TheEnginesEndpointIsAskedBeforeTheFloor(t *testing.T) {
	t.Parallel()
	p := daemonBehindAContext()
	p.dockerAPI = "1.39"
	r := checkDocker(context.Background(), nil, p)
	require.Equal(t, CheckFail, r.Status)
	require.Contains(t, r.Detail, "af cannot")
	require.NotContains(t, r.Detail, "1.39")
}

func TestStart_ADaemonTheEngineCannotDialBlocksTheDockerRung(t *testing.T) {
	t.Parallel()
	p := startProbeFor(t, t.TempDir())
	p.Prober = daemonBehindAContext()
	s := dockerState(context.Background(), nil, p)
	require.Equal(t, StageBlocked, s.state,
		"af start called this rung done and sent the reader on to a command that could not connect")
	require.Equal(t, "af doctor", s.command)
	require.Contains(t, s.prose, "DOCKER_HOST")
}
