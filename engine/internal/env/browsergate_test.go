package env

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func dialGate(t *testing.T, address string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", address)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	require.NoError(t, c.SetDeadline(time.Now().Add(10*time.Second)))
	return c
}

func TestTheGateJoinsEachConnectionToItsOwnTunnel(t *testing.T) {
	far := make(chan net.Conn, 2)
	address, stop, err := serveBrowserGate(context.Background(), func(context.Context) (io.ReadWriteCloser, error) {
		near, other := net.Pipe()
		far <- other
		return near, nil
	}, func(err error) { t.Errorf("nothing went wrong, and it said %v", err) })
	require.NoError(t, err)

	first := dialGate(t, address)
	a := <-far
	second := dialGate(t, address)
	b := <-far
	for _, pair := range []struct {
		browser, sidecar net.Conn
		says             string
	}{{first, a, "one\n"}, {second, b, "two\n"}} {
		_, err = io.WriteString(pair.browser, pair.says)
		require.NoError(t, err)
		line, err := bufio.NewReader(pair.sidecar).ReadString('\n')
		require.NoError(t, err)
		require.Equal(t, pair.says, line)
		_, err = io.WriteString(pair.sidecar, "back "+pair.says)
		require.NoError(t, err)
		line, err = bufio.NewReader(pair.browser).ReadString('\n')
		require.NoError(t, err)
		require.Equal(t, "back "+pair.says, line)
	}

	// The browser hangs up, and its tunnel ends with it.
	_ = first.Close()
	_ = a.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err = a.Read(make([]byte, 1))
	require.ErrorIs(t, err, io.EOF)

	// Stopping ends the one that is still open, and nobody is let in after it.
	stop()
	_, err = second.Read(make([]byte, 1))
	require.Error(t, err)
	_, err = net.Dial("tcp", address)
	require.Error(t, err)
}

func TestAGateThatCannotReachTheSidecarClosesAndSaysWhyOnce(t *testing.T) {
	complaints := make(chan error, 4)
	address, stop, err := serveBrowserGate(context.Background(), func(context.Context) (io.ReadWriteCloser, error) {
		return nil, errors.New("no sidecar")
	}, once(func(err error) { complaints <- err }))
	require.NoError(t, err)
	defer stop()
	_, err = dialGate(t, address).Read(make([]byte, 1))
	require.Error(t, err, "a connection nothing can carry is closed, never sent on")
	select {
	case err := <-complaints:
		require.EqualError(t, err, "no sidecar")
	case <-time.After(10 * time.Second):
		t.Fatal("nobody was told that the browser reaches nothing outside")
	}
	_, _ = dialGate(t, address).Read(make([]byte, 1))
	stop()
	require.Empty(t, complaints, "a page asks many times, and one line is enough")
}

// Every job that drives a page reaches the runner through invokeRunner, so the
// document it writes is where a forgotten gate would show.
func TestEveryJobWithAPageCarriesAGate(t *testing.T) {
	dir := t.TempDir()
	runner := filepath.Join(dir, "runner.mjs")
	require.NoError(t, os.WriteFile(runner, []byte("process.stdin.pipe(process.stdout)\n"), 0o600))
	o := orchestratorFor(t, dir, steeringManifest())
	sent := func(job jobDocument) *gateDoc {
		t.Helper()
		job.Artifacts = filepath.Join(dir, "artifacts")
		out, err := o.invokeRunner(context.Background(), runner, job)
		require.NoError(t, err)
		var doc struct {
			Gate *gateDoc `json:"gate"`
		}
		require.NoError(t, json.Unmarshal(out, &doc), "%s", out)
		return doc.Gate
	}
	gate := sent(jobDocument{BaseURL: "http://127.0.0.1:4000"})
	require.NotNil(t, gate)
	require.Contains(t, gate.Proxy, "http://127.0.0.1:")
	require.Equal(t, []string{"127.0.0.1"}, gate.Own)
	require.Nil(t, sent(jobDocument{}), "a run with no page has no browser")
	require.Nil(t, sent(jobDocument{BaseURL: "http://127.0.0.1:4000", Surface: "terminal"}))

	// The gate goes when the runner does.
	_, err := net.Dial("tcp", gate.Proxy[len("http://"):])
	require.Error(t, err)
}

func TestTheRollingCheckNamesTheEnvironmentItDrives(t *testing.T) {
	require.Equal(t, "env-previous", documentFor(runnerJob{EnvID: "env-previous"}, "").envID)
}

func TestAServersFailureIsNotExcusedByWhatThePageWasRefused(t *testing.T) {
	now := time.Now()
	got := refusals([]local.Decision{
		{Host: "fonts.example.test", Mode: "block", At: now, Browser: true},
		{Host: "api.example.test", Mode: "block", At: now},
	}, now)
	require.Len(t, got, 1)
	require.Equal(t, "api.example.test", got[0].Host)
}

type publishing struct {
	provider.Runtime
	urls []string
}

func (p publishing) Status(context.Context, string) (provider.Env, error) {
	var e provider.Env
	for _, u := range p.urls {
		e.Services = append(e.Services, provider.RunningService{URL: u})
	}
	return e, nil
}

func TestTheApplicationsOtherAddressesAreNotOutside(t *testing.T) {
	rt := publishing{urls: []string{"https://Web.preview.example", "https://api.preview.example:8443", "", "https://web.preview.example"}}
	require.Equal(t, []string{"web.preview.example", "api.preview.example"},
		ownHosts(context.Background(), rt, "env", "https://web.preview.example/start"))
}
