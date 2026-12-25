package personas_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Each request carries a key, and Go sends a header such as apikey along to
// whatever host a redirect names. A second server must get nothing, whichever
// status sends the request there.
func TestTheProviderAloneGetsTheKey(t *testing.T) {
	var elsewhere, moved atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	serve := func(status int, to string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/moved" {
				moved.Add(1)
				_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","user":{},"email_otp":"482913"}`)
				return
			}
			http.Redirect(w, r, to, status)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	ctx := context.Background()
	for name, tc := range map[string]struct {
		ask func(base string) error
		// follows says whether a redirect at the same address is followed. The
		// two that carry an admin key follow nothing.
		follows bool
	}{
		"the session": {func(base string) error {
			_, err := personas.VerifyCode(ctx, nil, base, secrets.New("key"), "user@example.test", "482913")
			return err
		}, true},
		"the code": {func(base string) error {
			_, err := personas.MintSignIn(ctx, nil, base, secrets.New("key"), "user@example.test", "http://127.0.0.1:46000")
			return err
		}, false},
		"the account": {func(base string) error {
			_, err := personas.NewAPIAdapter(personas.SupabaseHosted{URL: base},
				personas.APIOptions{Token: secrets.New("key"), Sandbox: true}).
				Provision(ctx, schema.Persona{Name: "owner", Email: "user@example.test"}, personas.Credentials{Password: secrets.New("p")})
			return err
		}, false},
	} {
		for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
			require.Error(t, tc.ask(serve(status, other.URL)), "%s, %d", name, status)
			require.Zero(t, elsewhere.Load(), "%s, %d: another server was asked", name, status)
		}
		moved.Store(0)
		err := tc.ask(serve(http.StatusTemporaryRedirect, "/moved"))
		if tc.follows {
			require.NoError(t, err, name)
			continue
		}
		require.ErrorContains(t, err, "307", name)
		require.Zero(t, moved.Load(), name)
	}
}
