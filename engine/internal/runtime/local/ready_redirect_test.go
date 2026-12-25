package local

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The readiness check runs on the machine and not behind the environment's
// network rules. It followed redirects, so a page in a pull request chose what
// that machine asked for. An application that sends a visitor to a login page
// elsewhere was also not ready until that page could be reached from here.
func TestWaitReady_ARedirectIsAnAnswerAndIsNotFollowed(t *testing.T) {
	fakes.NewFakeDocker(t, map[string]http.HandlerFunc{
		"GET /containers/c1/json": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"c1","State":{"Running":true,"Status":"running"}}`))
		},
	}, fakes.BehaviorAnswer)
	r, err := New(Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	gone := "http://127.0.0.1:" + strconv.Itoa(closedLocalPort(t)) + "/login"

	for name, to := range map[string]string{
		"a server that answers": other.URL + "/latest/meta-data",
		"a server that is gone": gone,
		"itself, for ever":      "/health",
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				asked.Add(1)
				http.Redirect(w, req, to, http.StatusFound)
			}))
			defer app.Close()
			u, err := url.Parse(app.URL)
			require.NoError(t, err)
			port, err := strconv.Atoi(u.Port())
			require.NoError(t, err)

			s := provider.ServiceSpec{Name: "web", Kind: "web", Port: 8080, HealthPath: "/health"}
			require.NoError(t, r.waitReady(context.Background(), s, "c1", port, 2*time.Second, func(string) {}))
			require.Equal(t, int32(1), asked.Load(), "the first answer says that it is ready")
			require.Zero(t, elsewhere.Load(), "another server was asked")
		})
	}
}
