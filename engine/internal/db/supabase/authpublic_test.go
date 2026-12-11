package supabase

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const (
	canaryPublishableKey = "pk-CANARY-1"
)

func newAuthPublicAPI(t *testing.T) (*keysAPI, *Provider) {
	t.Helper()
	f := &keysAPI{t: t, branchRef: branchRef}
	srv := f.serve()
	p, err := New(Options{
		BaseURL: srv.URL, Token: secrets.New("sbp_test"), ProjectRef: parentRef, Clock: clock.New(),
	})
	require.NoError(t, err)
	p.client.Sleep = func(context.Context, time.Duration) error { return nil }
	return f, p
}

func TestAuthPublic_ReturnsBranchPublishableKeyAndBaseURL(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.entries = []map[string]any{
		{"name": "default", "type": "publishable", "api_key": canaryPublishableKey, "id": "k1", "prefix": "branc"},
	}
	url, key, err := p.AuthPublic(context.Background(), envBranch)
	require.NoError(t, err)
	require.Equal(t, "https://"+branchRef+".supabase.co", url)
	require.Equal(t, canaryPublishableKey, key.Reveal())
	require.Equal(t, []string{"GET /projects/" + branchRef + "/api-keys?reveal=true"}, f.calls("GET /projects/"))
}

func TestAuthPublic_NeverReturnsTheSecretKey(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	secretKey := "sb_secret_branchbranchbranchbranchbr"
	f.entries = []map[string]any{
		{"name": "default", "type": "secret", "api_key": secretKey, "id": "k1", "prefix": "branc"},
		{"name": "default", "type": "publishable", "api_key": canaryPublishableKey, "id": "k2", "prefix": "branc"},
	}
	_, key, err := p.AuthPublic(context.Background(), envBranch)
	require.NoError(t, err)
	require.Equal(t, canaryPublishableKey, key.Reveal())
	require.NotEqual(t, secretKey, key.Reveal())
}

func TestAuthPublic_ProductionRefReturnsErrorAndNeverCallsKeysEndpoint(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.branchRef = parentRef
	_, _, err := p.AuthPublic(context.Background(), envBranch)
	require.ErrorContains(t, err, "production")
	require.Empty(t, f.calls("GET /projects/"), "api-keys endpoint was called before the refusal")
}

func TestAuthPublic_InvalidRefReturnsErrorAndNeverCallsKeysEndpoint(t *testing.T) {
	for _, ref := range []string{"", "short", "UPPERUPPERUPPERUPPER", "has-a-dash-in-it-xxxx", "twentycharswith1digi", "evil.example/aaaaaaaa"} {
		t.Run(ref, func(t *testing.T) {
			f, p := newAuthPublicAPI(t)
			f.branchRef = ref
			_, _, err := p.AuthPublic(context.Background(), envBranch)
			require.ErrorContains(t, err, "no project of its own to mint a sign in code from", "%q", ref)
			require.Empty(t, f.calls("GET /projects/"))
		})
	}
}

func TestAuthPublic_NoPublishableKeyReturnsError(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.entries = []map[string]any{
		{"name": "default", "type": "secret", "api_key": "sb_secret_x", "id": "k1", "prefix": "branc"},
	}
	_, _, err := p.AuthPublic(context.Background(), envBranch)
	require.ErrorContains(t, err, "lists no publishable key")
	require.ErrorContains(t, err, branchRef)
}

func TestAuthPublic_ErrorTextNeverContainsTheKeyValue(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.entries = []map[string]any{
		{"name": "default", "type": "publishable", "api_key": canaryPublishableKey, "id": "k1", "prefix": "branc"},
	}
	_, _, err := p.AuthPublic(context.Background(), envBranch)
	require.NoError(t, err)

	f, p = newAuthPublicAPI(t)
	f.entries = []map[string]any{
		{"name": "default", "type": "secret", "api_key": "sb_secret_x", "id": "k1", "prefix": "branc"},
	}
	_, _, err = p.AuthPublic(context.Background(), envBranch)
	require.Error(t, err)
	require.NotContains(t, err.Error(), canaryPublishableKey)
	require.NotContains(t, err.Error(), "sb_secret")

	f, p = newAuthPublicAPI(t)
	f.branchRef = parentRef
	_, _, err = p.AuthPublic(context.Background(), envBranch)
	require.Error(t, err)
	require.NotContains(t, err.Error(), canaryPublishableKey)

	f, p = newAuthPublicAPI(t)
	f.branchRef = "invalidref"
	_, _, err = p.AuthPublic(context.Background(), envBranch)
	require.Error(t, err)
	require.NotContains(t, err.Error(), canaryPublishableKey)
}

func TestAuthPublic_ZeroKeyIsNotReturned(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.entries = []map[string]any{
		{"name": "default", "type": "publishable", "api_key": nil, "id": "k1", "prefix": "branc"},
	}
	_, key, err := p.AuthPublic(context.Background(), envBranch)
	require.Error(t, err)
	require.True(t, key.IsZero())
}

func TestAuthPublic_PrefersLegacyAnonWhenPreferNewerFalse(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	legacyAnon := "eyJhbGciOiJIUzI1NiJ9.legacy-anon.sig"
	f.entries = []map[string]any{
		{"name": "anon", "type": "legacy", "api_key": legacyAnon, "id": "k1", "prefix": "branc"},
		{"name": "default", "type": "publishable", "api_key": canaryPublishableKey, "id": "k2", "prefix": "branc"},
	}
	_, key, err := p.AuthPublic(context.Background(), envBranch)
	require.NoError(t, err)
	require.Equal(t, legacyAnon, key.Reveal())
}

func TestAuthPublic_RetriesOnServerError(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.keysStatus = http.StatusBadGateway
	p.client.Retries = 3
	_, _, err := p.AuthPublic(context.Background(), envBranch)
	require.Error(t, err)
	require.Len(t, f.calls("GET /projects/"), 3)
}

func TestAuthPublic_UnauthorizedTokenIsRecognized(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.keysStatus = http.StatusUnauthorized
	_, _, err := p.AuthPublic(context.Background(), envBranch)
	require.True(t, Unauthorized(err))
	require.ErrorContains(t, err, "SUPABASE_ACCESS_TOKEN")
}

func TestAuthPublic_ForbiddenTokenIsReported(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.keysStatus = http.StatusForbidden
	_, _, err := p.AuthPublic(context.Background(), envBranch)
	require.Error(t, err)
	var api *APIError
	require.True(t, errors.As(err, &api))
	require.Equal(t, http.StatusForbidden, api.Status)
	require.ErrorContains(t, err, "status 403")
	require.Len(t, f.calls("GET /projects/"), 1)
}

func TestAuthPublic_ProjectNotFoundIsReported(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.keysStatus = http.StatusNotFound
	_, _, err := p.AuthPublic(context.Background(), envBranch)
	require.Error(t, err)
	var api *APIError
	require.True(t, errors.As(err, &api))
	require.Equal(t, http.StatusNotFound, api.Status)
	require.ErrorContains(t, err, "status 404")
	require.Len(t, f.calls("GET /projects/"), 1)
}

func TestAuthPublic_ErrorDoesNotLeakToken(t *testing.T) {
	f, p := newAuthPublicAPI(t)
	f.keysStatus = http.StatusUnauthorized
	_, _, err := p.AuthPublic(context.Background(), envBranch)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "sbp_test")
}

var _ provider.ServiceEnvProvider = (*Provider)(nil)
