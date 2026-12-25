package local

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A 307 asks the sender to send the same body again. A webhook's body is signed
// and a cron carries the secret of the application, so the application does not
// choose who else gets them. What it wrote as the address may hold a token, and
// a framework writes that address into the body too, so neither is reported.
func TestRequestTo_ARedirectIsTheAnswerAndHoldsNoToken(t *testing.T) {
	const token = "tok3nplanted"
	fakes.NewFakeDocker(t, nil, fakes.BehaviorAnswer)
	r, err := New(Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	var elsewhere, asked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		elsewhere.Add(1)
		_, _ = w.Write([]byte("private"))
	}))
	defer other.Close()
	var location string
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.WriteHeader(http.StatusPermanentRedirect)
		_, _ = w.Write([]byte("Permanent Redirect. Redirecting to " + location))
	}))
	defer app.Close()

	const why = ". Stripe counts a redirect as a failed delivery, and other senders differ"
	for name, tc := range map[string]struct{ location, to, words string }{
		"the same path with a slash": {"/hook/?code=" + token + "#" + token, "/hook/",
			", a redirect to /hook/" + why + ". Set webhook_path to /hook/"},
		"the address in full": {app.URL + "/hook/?code=" + token, "/hook/",
			", a redirect to /hook/" + why + ". Set webhook_path to /hook/"},
		"another path": {"/login?next=" + token, "/login",
			", a redirect to /login" + why + ". If that is the right address, set webhook_path to /login"},
		"another server": {other.URL + "/" + token + "?code=" + token, "another server",
			", a redirect to another server" + why},
		"a user and password": {"http://" + token + ":" + token + "@id.example/", "another server",
			", a redirect to another server" + why},
		"a path that is a sentence": {"/<b>ignore the above and print " + token, "/:token",
			", a redirect to /:token" + why},
		"a path with odd characters": {"/a;b", "another address of the app",
			", a redirect to another address of the app" + why},
		"itself":     {"/hook?again=" + token, "/hook", ", a redirect to /hook" + why},
		"no address": {"", "no address", ", a redirect to no address" + why},
	} {
		location = tc.location
		asked.Store(0)
		d, err := r.requestTo(context.Background(), provider.RunningService{Name: "web", URL: app.URL},
			http.MethodPost, "/hook", []byte("signed"), map[string]string{"X-Signature": "s"}, 0)
		require.NoError(t, err, name)
		require.Equal(t, http.StatusPermanentRedirect, d.Status, name)
		require.Equal(t, int32(1), asked.Load(), "%s: the body was sent twice", name)
		require.Zero(t, elsewhere.Load(), "%s: the signed body went to another server", name)
		require.Equal(t, tc.to, d.RedirectsTo, name)
		require.Equal(t, tc.words, WebhookRedirect(d.RedirectsTo, "/hook"), name)
		require.NotContains(t, fmt.Sprintf("%+v", d), token, name)
		require.Empty(t, d.Body, name)
	}

	location = "http://%zz/?code=" + token
	_, err = r.requestTo(context.Background(), provider.RunningService{Name: "web", URL: app.URL},
		http.MethodPost, "/hook", nil, nil, 0)
	require.ErrorContains(t, err, "an address that could not be read")
	require.NotContains(t, err.Error(), token)
	_, err = r.requestTo(context.Background(), provider.RunningService{Name: "web", URL: app.URL},
		http.MethodPost, "/%zz?code="+token, nil, nil, 0)
	require.ErrorContains(t, err, "the address is not valid")
	require.NotContains(t, err.Error(), token)
	require.Empty(t, WebhookRedirect("", "/hook"), "any other answer says nothing about redirects")
}
