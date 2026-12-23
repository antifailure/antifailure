package airgap_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

func TestSameOriginClientNeverLeavesTheApplication(t *testing.T) {
	var outside, inside atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { outside.Add(1) }))
	defer other.Close()
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inside.Add(1)
		switch r.URL.Path {
		case "/out":
			http.Redirect(w, r, other.URL+"/latest/meta-data", http.StatusFound)
		case "/keep-method":
			http.Redirect(w, r, other.URL+"/", http.StatusTemporaryRedirect)
		case "/scheme":
			http.Redirect(w, r, "https://"+r.Host+"/", http.StatusFound)
		case "/in-then-out":
			http.Redirect(w, r, "/out", http.StatusFound)
		case "/in":
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/full":
			http.Redirect(w, r, "http://"+r.Host+"/page", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		}
	}))
	defer app.Close()

	for _, tc := range []struct {
		path   string
		hops   int
		status int
		asked  int32
	}{
		{"/page", 5, 200, 1},
		{"/out", 5, 302, 1},
		{"/keep-method", 5, 307, 1},
		{"/scheme", 5, 302, 1},
		{"/in-then-out", 5, 302, 2},
		{"/in", 5, 200, 2},
		{"/full", 5, 200, 2},
		{"/loop", 5, 302, 6},
		{"/in", 0, 302, 1},
	} {
		inside.Store(0)
		c := airgap.SameOriginClient(airgap.SiteServiceProbe, 5*time.Second, tc.hops)
		resp, err := c.Post(app.URL+tc.path, "text/plain", strings.NewReader("signed"))
		require.NoError(t, err, tc.path)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, tc.status, resp.StatusCode, "%s with %d hops", tc.path, tc.hops)
		require.Equal(t, tc.asked, inside.Load(), "%s with %d hops", tc.path, tc.hops)
	}
	require.Zero(t, outside.Load(), "another server was asked")
}
