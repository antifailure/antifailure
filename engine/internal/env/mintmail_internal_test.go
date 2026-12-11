package env

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A fake GoTrue: the only part of Supabase Auth a persona's sign in code needs.
type fakeGoTrue struct {
	t        *testing.T
	requests []map[string]any
	key      string
	status   int
}

func (g *fakeGoTrue) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	require.Equal(g.t, "/auth/v1/admin/generate_link", r.URL.Path)
	require.Equal(g.t, http.MethodPost, r.Method)
	require.Equal(g.t, "Bearer "+g.key, r.Header.Get("Authorization"))
	require.Equal(g.t, g.key, r.Header.Get("apikey"))
	body, _ := io.ReadAll(r.Body)
	var got map[string]any
	require.NoError(g.t, json.Unmarshal(body, &got))
	g.requests = append(g.requests, got)
	if g.status != 0 {
		w.WriteHeader(g.status)
		_, _ = w.Write([]byte(`{"msg":"echoes ` + got["email"].(string) + `"}`))
		return
	}
	_, _ = w.Write([]byte(`{"action_link":"https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=http%3A%2F%2F127.0.0.1%3A46000","email_otp":"482913","hashed_token":"zzz"}`))
}

type adminProvider struct {
	provider.Database
	base string
	key  string
	seen provider.Branch
}

func (a *adminProvider) Name() string { return "supabase" }
func (a *adminProvider) AuthAdmin(_ context.Context, b provider.Branch) (string, secrets.Value, error) {
	a.seen = b
	return a.base, secrets.New(a.key), nil
}

func mintFixture(t *testing.T, login schema.LoginStrategy, gotrue *fakeGoTrue) (*Orchestrator, *session, *adminProvider) {
	t.Helper()
	o, s, _, _ := emptySourceFixture(t, nil)
	o.opts.Manifest.Personas = []schema.Persona{{Name: "customer", Email: "customer@example.test", Login: login}}
	srv := httptest.NewServer(gotrue)
	t.Cleanup(srv.Close)
	ap := &adminProvider{base: srv.URL, key: gotrue.key}
	s.dbProv = ap
	// The reference the provider needs is in the journal, as it is after af up.
	rec, err := s.journal.Intent(context.Background(), o.envID, "supabase", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(context.Background(), rec.ID, "branch-ref-1"))
	return o, s, ap
}

// The fifth Posthouse proof's persona stopped at the emailed code: the branch's
// own mailer cannot send, and nothing the engine captures ever held the mail.
func TestMintForMakesTheCodeThroughTheBranchAuthAdminAPI(t *testing.T) {
	g := &fakeGoTrue{t: t, key: "branch-service-key-1"}
	o, s, ap := mintFixture(t, schema.LoginEmailCode, g)

	msg, ok, err := o.mintFor(context.Background(), s, "customer@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "482913", msg.Code)
	require.Equal(t, []string{"customer@example.test"}, msg.To)
	require.Contains(t, msg.Link(), "type=magiclink")
	require.Equal(t, "branch-ref-1", ap.seen.ProviderRef, "the branch's own reference, from the journal")
	require.Equal(t, []map[string]any{{"type": "magiclink", "email": "customer@example.test", "redirect_to": "http://127.0.0.1:46000"}}, g.requests)
}

func TestMintForDoesNothingForAPersonaThatDoesNotSignInByMail(t *testing.T) {
	g := &fakeGoTrue{t: t, key: "k"}
	o, s, _ := mintFixture(t, schema.LoginPassword, g)
	_, ok, err := o.mintFor(context.Background(), s, "customer@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, g.requests, "no request for a persona that signs in with a password")

	// And not for an address that is not a persona's.
	o2, s2, _ := mintFixture(t, schema.LoginEmailCode, &fakeGoTrue{t: t, key: "k"})
	_, ok, err = o2.mintFor(context.Background(), s2, "stranger@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestMintForDoesNothingWhenTheProviderCannotMint(t *testing.T) {
	g := &fakeGoTrue{t: t, key: "k"}
	o, s, _ := mintFixture(t, schema.LoginEmailCode, g)
	s.dbProv = nil
	_, ok, err := o.mintFor(context.Background(), s, "customer@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.False(t, ok)
}

func TestMintForReportsARefusalWithoutEchoingTheBody(t *testing.T) {
	g := &fakeGoTrue{t: t, key: "branch-service-key-1", status: http.StatusInternalServerError}
	o, s, _ := mintFixture(t, schema.LoginMagicLink, g)
	_, ok, err := o.mintFor(context.Background(), s, "customer@example.test", "http://127.0.0.1:46000")
	require.Error(t, err)
	require.False(t, ok)
	require.Contains(t, err.Error(), "HTTP 500")
	require.NotContains(t, err.Error(), "customer@example.test", "an error body can echo the address")
	require.NotContains(t, err.Error(), "branch-service-key-1")
}
