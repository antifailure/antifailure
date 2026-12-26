package injection

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/security"
)

// The prober sends hundreds of attack values. A page that answers with a
// redirect must not send them, or the prober, to another server.
func TestSend_StaysOnTheApplication(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/?"+r.URL.RawQuery, http.StatusFound)
	}))
	defer app.Close()

	got, err := New().(*family).send(context.Background(), security.Route{Path: "/go"}, app.URL, "next", "' OR 1=1")
	require.NoError(t, err)
	require.Equal(t, http.StatusFound, got.Status)
	require.Zero(t, elsewhere.Load(), "another server was asked")
	require.True(t, got.Moved, "the value was sent on")
}
