package env

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTrafficStopsAtLogin(t *testing.T) {
	for _, status := range []int{401, 403, 302} {
		var extra, reads atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/orders" || r.Header.Get("X-Antifailure-Load") == "" {
				extra.Add(1)
			}
			reads.Add(1)
			w.Header().Set("Location", "/sign-in")
			w.WriteHeader(status)
		}))
		visits := PageVisits{pages: map[pageKey]http.Header{{srv.URL, "orders", "/orders"}: {"Cookie": {"test=old"}}}}
		o := loadOrchestrator(t, t.TempDir(), nil)
		sample, err := o.CheckPages(t.Context(), PageCheck{URL: srv.URL, Visits: &visits, Workflows: []WorkflowResult{{Workflow: "orders", Visited: []string{"/orders"}}}})
		srv.Close()
		require.NoError(t, err)
		require.Zero(t, extra.Load())
		require.Equal(t, int32(2), reads.Load())
		require.NotEmpty(t, sample.Skipped)
		require.Nil(t, sample.Builds.Candidate)
	}
}
