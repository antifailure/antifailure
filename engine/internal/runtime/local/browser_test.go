package local_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The real sidecar, asked the way the engine's gate asks it. Nothing here goes to
// the internet: one host is refused, and the other is answered by a pack.
func TestTheBrowserIsAnsweredByTheEnvironmentsSidecar(t *testing.T) {
	r := requireRuntime(t)
	id := envID(t, r, "browser")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	_, err := r.Up(ctx, provider.EnvSpec{EnvID: id,
		Egress: &schema.Egress{Default: schema.ModeBlock, Rules: []schema.EgressRule{{Host: "pay.example.test", Mode: schema.ModeMock}}},
		MockPacks: []string{`{"name":"pay","hosts":["pay.example.test"],"routes":[
			{"name":"page","method":"GET","path":"/checkout","status":200,"body":{"paid":true}}]}`},
		Services: []provider.ServiceSpec{{Name: "web", Image: tinyWebImage(t, 8080, "browser"), Kind: "web", Port: 8080}},
	})
	require.NoError(t, err)

	ask := func(lines string) (int, string) {
		t.Helper()
		began := time.Now()
		conn, err := r.BrowserTunnel(ctx, id)
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		_, err = io.WriteString(conn, lines)
		require.NoError(t, err)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		t.Logf("answered in %s", time.Since(began))
		return resp.StatusCode, string(body)
	}
	status, body := ask("CONNECT login.example.test:443 HTTP/1.1\r\nHost: login.example.test:443\r\nConnection: close\r\n\r\n")
	require.Equal(t, http.StatusForbidden, status)
	require.Contains(t, body, "login.example.test")
	status, body = ask("GET http://pay.example.test/checkout HTTP/1.1\r\nHost: pay.example.test\r\nConnection: close\r\n\r\n")
	require.Equal(t, http.StatusOK, status, body)
	require.Contains(t, body, "paid")
	status, _ = ask("GET http://web:8080/ HTTP/1.1\r\nHost: web:8080\r\nConnection: close\r\n\r\n")
	require.Equal(t, http.StatusForbidden, status, "a service's own name is not opened to the browser")

	decisions, err := r.Decisions(ctx, id, -1)
	require.NoError(t, err)
	modes := map[string]string{}
	for _, d := range decisions {
		if d.Browser {
			modes[d.Host] = d.Mode
		}
	}
	require.Equal(t, map[string]string{"login.example.test": "block", "pay.example.test": "mock", "web": "block"}, modes)
}

func TestABrowserWithNoEnvironmentIsToldSo(t *testing.T) {
	r := requireRuntime(t)
	_, err := r.BrowserTunnel(context.Background(), "never-was")
	require.Error(t, err)
}

var _ provider.BrowserTunneler = (*local.Runtime)(nil)
