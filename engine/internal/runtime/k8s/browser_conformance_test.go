package k8s_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/conformance"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/runtime/k8s"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

var _ provider.BrowserTunneler = (*k8s.Runtime)(nil)

// The same claim as the local runtime's, in a pod: a host with no rule is refused to
// the browser, and a mocked one is answered.
func TestTheBrowserIsAnsweredByTheClustersSidecar(t *testing.T) {
	kubeContext := requireCluster(t)
	loader, ok := k8s.LocalClusterLoaderFor(kubeContext)
	require.True(t, ok, "this proof requires a disposable local cluster")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	ref, err := proxyImage(ctx)
	require.NoError(t, err)
	_, err = loader.Ensure(ctx, ref)
	require.NoError(t, err)
	require.NoError(t, pullLocally(ctx, conformance.DefaultShellImage))
	_, err = loader.Ensure(ctx, conformance.DefaultShellImage)
	require.NoError(t, err)
	r, err := k8s.New(k8s.Options{Context: kubeContext, ProxyImage: ref, Images: loader, ReadyTimeout: 3 * time.Minute, Clock: clock.New()})
	require.NoError(t, err)
	envID := fmt.Sprintf("browser-%x", time.Now().UnixNano())
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := r.Down(cleanup, envID); err != nil {
			t.Errorf("removing owned browser environment: %v", err)
		}
		_ = r.Close()
	})
	_, err = r.Up(ctx, provider.EnvSpec{EnvID: envID,
		Egress: &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{{Host: "pay.example.test", Mode: schema.ModeMock}}},
		MockPacks: []string{`{"name":"pay","hosts":["pay.example.test"],"routes":[
			{"name":"page","method":"GET","path":"/checkout","status":200,"body":{"paid":true}}]}`},
		Services: []provider.ServiceSpec{{Name: "worker", Kind: "worker", Image: conformance.DefaultShellImage, Command: "sleep 600"}},
	})
	require.NoError(t, err)
	ask := func(lines string) int {
		t.Helper()
		conn, err := r.BrowserTunnel(ctx, envID)
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		_, err = io.WriteString(conn, lines)
		require.NoError(t, err)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	require.Equal(t, http.StatusForbidden, ask("CONNECT login.example.test:443 HTTP/1.1\r\nHost: login.example.test:443\r\nConnection: close\r\n\r\n"))
	require.Equal(t, http.StatusOK, ask("GET http://pay.example.test/checkout HTTP/1.1\r\nHost: pay.example.test\r\nConnection: close\r\n\r\n"))
}
