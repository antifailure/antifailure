package local

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestDownloadEvidence(t *testing.T) {
	const start = "2026-01-02T03:04:05Z"
	const peer = "10.1.0.3"
	var decisions string
	transport := pageTransport(func(req *http.Request) (*http.Response, error) {
		body := `{"Id":"test","State":{"Running":true,"StartedAt":"` + start + `"},"NetworkSettings":{"Networks":{"private":{"NetworkID":"inner","IPAddress":"10.1.0.3"}}}}`
		if strings.HasSuffix(req.URL.Path, "/logs") {
			body = decisions
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	c, err := client.New(client.WithHost("http://test.invalid"), client.WithHTTPClient(&http.Client{Transport: transport}), client.WithAPIVersion("1.48"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	r := &Runtime{cli: c, redactor: redact.New()}
	origin, _, _ := r.startupInfo(t.Context(), "test", "inner")
	require.Equal(t, peer, origin.ip)
	require.Equal(t, start, origin.started.Format(time.RFC3339))
	for _, tc := range []struct {
		cmd, log, code, source, at, mode string
		want                             bool
	}{
		{"apt-get update", "E: Failed to fetch http://pretend.test/key", "100", peer, start, "block", true},
		{"apk add curl", "unable to select packages", "1", peer, start, "block", true},
		{"curl -fSL", "curl: (22) failed", "22", peer, start, "block", true},
		{"wget", "wget: server returned error", "1", peer, start, "block", true},
		{"pip install", "ProxyError", "1", peer, start, "block", true},
		{"npm ci", "npm error E403", "1", peer, start, "block", true},
		{"npm start", "missing script", "1", peer, start, "block", false},
		{"curl", "curl: (22) failed", "22", "10.1.0.9", start, "block", false},
		{"wget", "wget: error", "1", peer, "2026-01-02T03:04:16Z", "block", false},
		{"wget", "wget: error", "1", peer, "2025-01-02T03:04:05Z", "block", false},
		{"apt-get update", "Failed to fetch", "100", peer, start, "allow", false},
		{"apt-get update", "Failed to fetch", "100", peer, start, "", false},
	} {
		decisions = fmt.Sprintf(`{"event":"decision","at":"%s","host":"packages.test","peer":"%s","status":403,"mode":"%s","allowed":false}`, tc.at, tc.source, tc.mode)
		if tc.mode == "" {
			decisions = ""
		}
		e := aferrors.Coded(aferrors.AFRUN005, "service", "store", "code", tc.code, "finished", "2026-01-02T03:04:15Z")
		got := r.explainStop(context.Background(), "env", provider.ServiceSpec{Command: tc.cmd}, origin, tc.log, e)
		require.Equal(t, tc.want, strings.Contains(got.Error(), "packages.test"), tc.cmd)
		require.NotContains(t, got.Error(), "pretend.test")
		if tc.want {
			require.Contains(t, e.NextStep(), "image")
			require.Contains(t, e.NextStep(), "egress rule")
		}
	}
}
