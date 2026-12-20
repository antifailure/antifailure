package cli

// The real probe, against endpoints this test owns.
//
// The checks around it are tested with a stand in for the machine, which says
// nothing about whether the machine is asked the right question. This asks it:
// the probe has to dial what DOCKER_HOST names, the way the engine does, and
// say which endpoint that was.

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
)

func TestSystemProber_TheEnginePingDialsDOCKER_HOSTAndNamesIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a unix socket DOCKER_HOST is not how an engine is reached on Windows, and the client reports one it cannot reach as its own connection error without the dial underneath")
	}
	// Not parallel: it sets the variable the engine's client reads.
	//
	// A short path, deliberately. t.TempDir() builds one from the test's name,
	// which for a name this long is past the 104 bytes a unix socket path may
	// have, and the client then fails while it is constructed. That is an error
	// too, so this test passed with the ping taken out. The assertion on the
	// dial below is what holds it to the thing it claims.
	dir, err := os.MkdirTemp("", "afd")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	dead := "unix://" + filepath.Join(dir, "dead.sock")
	t.Setenv("DOCKER_HOST", dead)
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")

	endpoint, err := systemProber{}.DockerEnginePing(context.Background())
	require.Error(t, err, "nothing listens there, and a probe that says otherwise is the defect this check had")
	var dial *net.OpError
	require.ErrorAs(t, err, &dial, "the failure has to come from connecting, not from building the client")
	require.Equal(t, "dial", dial.Op)
	require.Equal(t, dead, endpoint, "the endpoint reported is the one that was dialed")
	require.Equal(t, "dial unix "+strings.TrimPrefix(dead, "unix://")+": connect: no such file or directory",
		engineReason(err), "and the reason shown is the connection's own, without the client's paragraph around it")
}

func TestSystemProber_TheEnginePingPassesWhenTheEnginesEndpointAnswers(t *testing.T) {
	// Not parallel: the fake daemon points DOCKER_HOST at itself.
	fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /_ping": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("API-Version", "1.47")
			w.Header().Set("OSType", "linux")
			_, _ = w.Write([]byte("OK"))
		},
		"HEAD /_ping": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("API-Version", "1.47")
			w.Header().Set("OSType", "linux")
		},
	}, fakes.BehaviorAnswer)

	endpoint, err := systemProber{}.DockerEnginePing(context.Background())
	require.NoError(t, err)
	require.Contains(t, endpoint, "tcp://127.0.0.1:")
}
