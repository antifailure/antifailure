package local

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A 307 asks the sender to send the same body again. A webhook's body is signed
// and a cron carries the secret of the application, so neither goes to another
// server because the application says so, nor to a second address of its own,
// which the real sender would not ask either.
func TestRequestTo_ARedirectIsTheAnswer(t *testing.T) {
	const token = "tok3nplanted"
	fakes.NewFakeDocker(t, nil, fakes.BehaviorAnswer)
	r, err := New(Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	var elsewhere, second atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		elsewhere.Add(1)
		_, _ = w.Write([]byte("private"))
	}))
	defer other.Close()
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/out":
			http.Redirect(w, req, other.URL+"/", http.StatusTemporaryRedirect)
		case "/hook":
			http.Redirect(w, req, "/hook/", http.StatusPermanentRedirect)
		case "/unreadable":
			w.Header().Set("Location", "http://%zz/?code="+token)
			w.WriteHeader(http.StatusFound)
		case "/hook/":
			second.Add(1)
		}
	}))
	defer app.Close()

	send := func(path string) (Delivery, error) {
		return r.requestTo(context.Background(), provider.RunningService{Name: "web", URL: app.URL},
			http.MethodPost, path, []byte("signed"), map[string]string{"X-Signature": "s"}, 0)
	}
	out, err := send("/out")
	require.NoError(t, err)
	require.Equal(t, http.StatusTemporaryRedirect, out.Status)
	require.NotContains(t, out.Body, "private", "the answer of another server was shown")
	require.Zero(t, elsewhere.Load(), "the signed body went to another server")

	moved, err := send("/hook")
	require.NoError(t, err)
	require.Equal(t, http.StatusPermanentRedirect, moved.Status)
	require.Zero(t, second.Load(), "the body was sent twice")

	_, err = send("/unreadable")
	require.ErrorContains(t, err, "an address that could not be read")
	require.NotContains(t, err.Error(), token)
}
