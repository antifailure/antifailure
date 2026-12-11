package env

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// fakeGoTrueSession is a fake GoTrue that serves both generate_link and verify.
type fakeGoTrueSession struct {
	t                    *testing.T
	key                  string
	publishableKey       string
	generateCalls        int
	verifyCalls          int
	generateStatus       int
	verifyStatus         int
	retryAfter           int
	cooldownOnce         bool   // if true, only return 429 on first generate_link call
	generateLinkResponse string // if set, used as the generate_link response body
}

func (g *fakeGoTrueSession) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/auth/v1/admin/generate_link":
		require.Equal(g.t, http.MethodPost, r.Method)
		require.Equal(g.t, "Bearer "+g.key, r.Header.Get("Authorization"))
		require.Equal(g.t, g.key, r.Header.Get("apikey"))
		body, _ := io.ReadAll(r.Body)
		var got map[string]any
		require.NoError(g.t, json.Unmarshal(body, &got))
		g.generateCalls++

		// If cooldownOnce is set, return 429 only on first call, then succeed.
		if g.cooldownOnce && g.generateCalls == 1 && g.generateStatus == http.StatusTooManyRequests {
			if g.retryAfter > 0 {
				w.Header().Set("Retry-After", fmt.Sprintf("%d", g.retryAfter))
			}
			w.WriteHeader(g.generateStatus)
			_, _ = w.Write([]byte(`{"msg":"rate limited"}`))
			return
		}

		if g.generateStatus != 0 && (!g.cooldownOnce || g.generateCalls <= 1) {
			if g.generateStatus == http.StatusTooManyRequests && g.retryAfter > 0 {
				w.Header().Set("Retry-After", fmt.Sprintf("%d", g.retryAfter))
			}
			w.WriteHeader(g.generateStatus)
			_, _ = w.Write([]byte(`{"msg":"rate limited"}`))
			return
		}

		// If a custom response is set, use it.
		if g.generateLinkResponse != "" {
			_, _ = w.Write([]byte(g.generateLinkResponse))
			return
		}

		redirectTo := got["redirect_to"].(string)
		_, _ = fmt.Fprintf(w, `{"action_link":"%s/auth/v1/verify?token=abc&type=magiclink&redirect_to=%s","email_otp":"482913","hashed_token":"zzz"}`, g.publishableKey, redirectTo)

	case "/auth/v1/verify":
		require.Equal(g.t, http.MethodPost, r.Method)
		require.Equal(g.t, g.publishableKey, r.Header.Get("apikey"))
		body, _ := io.ReadAll(r.Body)
		var got map[string]any
		require.NoError(g.t, json.Unmarshal(body, &got))
		require.Equal(g.t, "email", got["type"])
		require.Equal(g.t, "482913", got["token"])
		g.verifyCalls++

		if g.verifyStatus != 0 {
			w.WriteHeader(g.verifyStatus)
			_, _ = w.Write([]byte(`{"msg":"verify failed"}`))
			return
		}

		sessionJSON := `{"access_token":"tok-CANARY-9","refresh_token":"refresh-CANARY","expires_in":3600,"token_type":"bearer","user":{"id":"user-1","email":"customer@example.test"}}`
		_, _ = w.Write([]byte(sessionJSON))

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// fakeSessionProvider implements authAdminer and publicKeyer for tests.
// AuthAdmin returns the httptest server URL (for generate_link).
// AuthPublic returns a Supabase-style base URL (for session key derivation).
type fakeSessionProvider struct {
	provider.Database
	adminBase        string // httptest server URL for AuthAdmin
	publicBase       string // Supabase-style URL for AuthPublic
	serviceKey       string
	publishableKey   string
	seenAdminBranch  provider.Branch
	seenPublicBranch provider.Branch
}

func (f *fakeSessionProvider) Name() string { return "supabase" }

func (f *fakeSessionProvider) AuthAdmin(_ context.Context, b provider.Branch) (string, secrets.Value, error) {
	f.seenAdminBranch = b
	return f.adminBase, secrets.New(f.serviceKey), nil
}

func (f *fakeSessionProvider) AuthPublic(_ context.Context, b provider.Branch) (string, secrets.Value, error) {
	f.seenPublicBranch = b
	return f.publicBase, secrets.New(f.publishableKey), nil
}

func sessionFixture(t *testing.T, storage string) (*Orchestrator, *session, *fakeSessionProvider, *fakeGoTrueSession, issueDeps) {
	t.Helper()
	o, s, _, _ := emptySourceFixture(t, nil)

	// Create fake GoTrue that serves both endpoints.
	g := &fakeGoTrueSession{
		t:              t,
		key:            "branch-service-key-1",
		publishableKey: "branch-publishable-key-1",
	}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)

	// Create fake provider implementing both authAdminer and publicKeyer.
	// AuthAdmin gets the httptest URL (for generate_link).
	// AuthPublic gets a Supabase-style base URL (for session key derivation).
	supabaseBase := "https://abcdefghijklmnopqrst.supabase.co"
	fp := &fakeSessionProvider{
		adminBase:      srv.URL,
		publicBase:     supabaseBase,
		serviceKey:     "branch-service-key-1",
		publishableKey: "branch-publishable-key-1",
	}
	s.dbProv = fp

	// Persona with login: session.
	persona := schema.Persona{
		Name:  "customer",
		Email: "customer@example.test",
		Login: schema.LoginSession,
	}
	if storage != "" {
		persona.SessionStorage = storage
	}
	o.opts.Manifest.Personas = []schema.Persona{persona}

	// Write a journal entry for the branch so the provider has a reference.
	rec, err := s.journal.Intent(context.Background(), o.envID, "supabase", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(context.Background(), rec.ID, "branch-ref-1"))

	// Build issueDeps that uses the fake provider via the passed session.
	testIssueDeps := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return nil, nil // No captured messages in these tests
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			// Use the session's provider (which is our fake) to mint.
			return o.mintFor(ctx, s, to, "http://127.0.0.1:46000")
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			timer := o.opts.Clock.After(d)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer:
				return nil
			}
		},
		now: o.opts.Clock.Now,
	}

	return o, s, fp, g, testIssueDeps
}

func TestPersonaSession_CookieStorage(t *testing.T) {
	o, s, fp, g, testDeps := sessionFixture(t, personas.StorageCookie)

	bundle, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://127.0.0.1:46000", nil },
		issue:    testDeps,
	}, "customer", 10*time.Second)

	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, bundle.Storage)
	require.Len(t, bundle.Items, 1)
	require.Equal(t, "cookie", bundle.Items[0].Kind)
	require.True(t, strings.HasPrefix(bundle.Items[0].Value, "base64-"))

	// Verify the cookie value decodes to the session JSON.
	decoded := strings.TrimPrefix(bundle.Items[0].Value, "base64-")
	sessionBytes, err := decodeBase64URL(decoded)
	require.NoError(t, err)

	var session map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(sessionBytes, &session))
	require.Contains(t, session, "access_token")
	require.Contains(t, session, "refresh_token")
	require.Contains(t, session, "user")

	// Verify the access_token is the canary value.
	var accessToken string
	require.NoError(t, json.Unmarshal(session["access_token"], &accessToken))
	require.Equal(t, "tok-CANARY-9", accessToken)

	// Verify provider calls.
	require.Equal(t, 1, g.generateCalls)
	require.Equal(t, 1, g.verifyCalls)
	require.Equal(t, "branch-ref-1", fp.seenAdminBranch.ProviderRef)
	require.Equal(t, "branch-ref-1", fp.seenPublicBranch.ProviderRef)
}

func TestPersonaSession_LocalStorage(t *testing.T) {
	o, s, _, g, testDeps := sessionFixture(t, personas.StorageLocal)

	bundle, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://127.0.0.1:46000", nil },
		issue:    testDeps,
	}, "customer", 10*time.Second)

	require.NoError(t, err)
	require.Equal(t, personas.StorageLocal, bundle.Storage)
	require.Len(t, bundle.Items, 1)
	require.Equal(t, "local_storage", bundle.Items[0].Kind)
	// The key must come from the branch base URL (abcdefghijklmnopqrst), not
	// the environment address (127.0.0.1).
	require.Equal(t, "sb-abcdefghijklmnopqrst-auth-token", bundle.Items[0].Name)

	// The value should be the raw session JSON.
	var session map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(bundle.Items[0].Value), &session))
	require.Contains(t, session, "access_token")
	require.Contains(t, session, "refresh_token")
	require.Contains(t, session, "user")

	require.Equal(t, 1, g.generateCalls)
	require.Equal(t, 1, g.verifyCalls)
}

func TestPersonaSession_DetectStorageFromPackageJson(t *testing.T) {
	// Create a temp directory with package.json containing @supabase/ssr.
	tmpDir := t.TempDir()
	pkgJSON := `{"dependencies": {"@supabase/ssr": "^0.5.0"}}`
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "package.json"), []byte(pkgJSON), 0o644))

	o, s, _, g, testDeps := sessionFixture(t, "") // No explicit SessionStorage

	// Override the root for detection to use our temp dir.
	origRoot := o.opts.Root
	o.opts.Root = tmpDir
	t.Cleanup(func() { o.opts.Root = origRoot })

	bundle, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://127.0.0.1:46000", nil },
		issue:    testDeps,
	}, "customer", 10*time.Second)

	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, bundle.Storage)
	require.Equal(t, 1, g.generateCalls)
	require.Equal(t, 1, g.verifyCalls)
}

func TestPersonaSession_UnknownPersona(t *testing.T) {
	o, s, _, _, testDeps := sessionFixture(t, personas.StorageCookie)

	_, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://127.0.0.1:46000", nil },
		issue:    testDeps,
	}, "unknown", 10*time.Second)

	require.Error(t, err)
	require.Contains(t, err.Error(), "no persona named \"unknown\" is declared")
}

func TestPersonaSession_PasswordLoginRefused(t *testing.T) {
	o, s, _, _, testDeps := sessionFixture(t, personas.StorageCookie)
	// Change persona to password login.
	o.opts.Manifest.Personas[0].Login = schema.LoginPassword

	_, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://127.0.0.1:46000", nil },
		issue:    testDeps,
	}, "customer", 10*time.Second)

	require.Error(t, err)
	require.Contains(t, err.Error(), "does not sign in with a session the environment makes")
	require.Contains(t, err.Error(), "password")
}

func TestPersonaSession_ProviderWithoutAuthPublicRefused(t *testing.T) {
	o, s, _, g, testDeps := sessionFixture(t, personas.StorageCookie)
	// Replace provider with one that only implements authAdminer.
	s.dbProv = &adminProvider{base: g.key, key: g.key} // adminProvider only has AuthAdmin

	_, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://127.0.0.1:46000", nil },
		issue:    testDeps,
	}, "customer", 10*time.Second)

	require.Error(t, err)
	require.Contains(t, err.Error(), "only a hosted Supabase branch can")
}

func TestPersonaSession_Verify403ReturnsErrorNoSecrets(t *testing.T) {
	o, s, _, g, testDeps := sessionFixture(t, personas.StorageCookie)
	g.verifyStatus = http.StatusForbidden

	var progressLines []string
	o.opts.Progress = func(line string) { progressLines = append(progressLines, line) }

	_, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://127.0.0.1:46000", nil },
		issue:    testDeps,
	}, "customer", 10*time.Second)

	require.Error(t, err)
	errStr := err.Error()

	// Canary checks: the minted code, service key, and session access_token must not appear.
	require.NotContains(t, errStr, "482913", "minted code must not appear in error")
	require.NotContains(t, errStr, "branch-service-key-1", "service key must not appear in error")
	require.NotContains(t, errStr, "tok-CANARY-9", "session access_token must not appear in error")

	// Progress lines must not contain the session access_token.
	for _, line := range progressLines {
		require.NotContains(t, line, "tok-CANARY-9", "session access_token must not appear in progress output")
		require.NotContains(t, line, "482913", "minted code must not appear in progress output")
		require.NotContains(t, line, "branch-service-key-1", "service key must not appear in progress output")
	}
}

func TestPersonaSession_Cooldown429ThenSucceeds(t *testing.T) {
	o, s, _, g, testDeps := sessionFixture(t, personas.StorageCookie)
	// First generate_link returns 429 with Retry-After 1, then succeeds.
	g.generateStatus = http.StatusTooManyRequests
	g.retryAfter = 1
	g.cooldownOnce = true

	bundle, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://127.0.0.1:46000", nil },
		issue:    testDeps,
	}, "customer", 10*time.Second)

	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, bundle.Storage)

	// Should have made two generate_link requests (one 429, one success).
	require.Equal(t, 2, g.generateCalls, "expected two generate_link requests (429 then success)")
	require.Equal(t, 1, g.verifyCalls)
}

func TestPersonaSession_PublicAPI_CallsPersonaSession(t *testing.T) {
	// This test verifies the public PersonaSession method delegates to personaSession.
	// It fails at the provider check (in-memory provider doesn't implement publicKeyer).
	o, _, _, _ := emptySourceFixture(t, nil)
	o.opts.Manifest.Personas = []schema.Persona{{
		Name:  "customer",
		Email: "customer@example.test",
		Login: schema.LoginSession,
	}}

	_, err := o.PersonaSession(context.Background(), "customer", 10*time.Second)
	require.Error(t, err)
	// Should fail because the in-memory provider doesn't implement publicKeyer.
	require.Contains(t, err.Error(), "only a hosted Supabase branch can")
}

// TestPersonaSessionKeyComesFromTheBranchBaseNotTheEnvironmentAddress verifies
// that the session storage key is derived from the branch's base URL (returned
// by AuthPublic), not the environment's own address. The two addresses must be
// different so the test fails if the environment address is used.
func TestPersonaSessionKeyComesFromTheBranchBaseNotTheEnvironmentAddress(t *testing.T) {
	// Create a fake GoTrue server.
	g := &fakeGoTrueSession{
		t:              t,
		key:            "branch-service-key-1",
		publishableKey: "branch-publishable-key-1",
	}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)

	// The httptest server's host is like "127.0.0.1:XXXXX" - first label "127".
	// The environment address we'll pass is "http://localhost:46000" - first label "localhost".
	// These are different, so if the code mistakenly uses the environment address,
	// the key would be "sb-localhost-auth-token" instead of "sb-127-auth-token".
	o, s, _, _, testDeps := sessionFixtureWithBases(t, personas.StorageLocal, srv.URL, "http://localhost:46000")

	bundle, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://localhost:46000", nil },
		issue:    testDeps,
	}, "customer", 10*time.Second)

	require.NoError(t, err)
	require.Equal(t, personas.StorageLocal, bundle.Storage)
	require.Len(t, bundle.Items, 1)
	// Key must come from the branch base (httptest server's host label "127"),
	// NOT from the environment address ("localhost").
	require.Equal(t, "sb-127-auth-token", bundle.Items[0].Name, "session key must come from branch base, not environment address")
}

// sessionFixtureWithBases creates a test fixture where the fake provider's
// AuthPublic returns the given branchBase (for key derivation) and AuthAdmin
// returns the given adminBase (for generate_link). The envAddress is the
// environment's own address (used for the redirect check).
func sessionFixtureWithBases(t *testing.T, storage, adminBase, envAddress string) (*Orchestrator, *session, *fakeSessionProvider, *fakeGoTrueSession, issueDeps) {
	t.Helper()
	o, s, _, _ := emptySourceFixture(t, nil)

	// Create fake GoTrue that serves both endpoints.
	g := &fakeGoTrueSession{
		t:              t,
		key:            "branch-service-key-1",
		publishableKey: "branch-publishable-key-1",
	}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)

	// Override the adminBase to use the provided value (typically the httptest server).
	// The publicBase is set to adminBase so the key derives from the httptest host label.
	fp := &fakeSessionProvider{
		adminBase:      adminBase,
		publicBase:     adminBase,
		serviceKey:     "branch-service-key-1",
		publishableKey: "branch-publishable-key-1",
	}
	s.dbProv = fp

	// Persona with login: session.
	persona := schema.Persona{
		Name:  "customer",
		Email: "customer@example.test",
		Login: schema.LoginSession,
	}
	if storage != "" {
		persona.SessionStorage = storage
	}
	o.opts.Manifest.Personas = []schema.Persona{persona}

	// Write a journal entry for the branch so the provider has a reference.
	rec, err := s.journal.Intent(context.Background(), o.envID, "supabase", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(context.Background(), rec.ID, "branch-ref-1"))

	// Build issueDeps that uses the fake provider via the passed session.
	testIssueDeps := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return nil, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			return o.mintFor(ctx, s, to, envAddress)
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			timer := o.opts.Clock.After(d)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer:
				return nil
			}
		},
		now: o.opts.Clock.Now,
	}

	return o, s, fp, g, testIssueDeps
}

func decodeBase64URL(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(s)
}

// TestPersonaSessionRegistersTheCodeAndTheSessionWithTheRedactor verifies
// that after a successful personaSession, the minted code and the session
// JSON are registered with the redactor so they never appear in logs or
// error messages.
// Uses a code long enough (>=12 chars) to be registered as an exact secret.
func TestPersonaSessionRegistersTheCodeAndTheSessionWithTheRedactor(t *testing.T) {
	// Create a fake GoTrue that returns a code >=12 chars so the redactor
	// registers it as an exact secret (minExactLength=12).
	longCode := "482913-abcdef" // 12 chars
	g := &fakeGoTrueSessionWithLongCode{
		fakeGoTrueSession: &fakeGoTrueSession{
			t:              t,
			key:            "branch-service-key-1",
			publishableKey: "branch-publishable-key-1",
		},
		generateLinkResponse: fmt.Sprintf(`{"action_link":"%s/auth/v1/verify?token=%s&type=magiclink&redirect_to=%s","email_otp":"%s","hashed_token":"zzz"}`, "branch-publishable-key-1", longCode, "http://127.0.0.1:46000", longCode),
		expectedCode:         longCode,
	}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)

	supabaseBase := "https://abcdefghijklmnopqrst.supabase.co"
	fp := &fakeSessionProvider{
		adminBase:      srv.URL,
		publicBase:     supabaseBase,
		serviceKey:     "branch-service-key-1",
		publishableKey: "branch-publishable-key-1",
	}

	root := t.TempDir()
	st, err := state.Open(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	fakeClock := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	bus := events.NewBus(fakeClock)
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)

	var progress []string
	o, err := New(Options{
		Root: root, Manifest: &schema.Manifest{Name: "app"}, Branch: "main",
		Clock: fakeClock, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
		Progress: func(line string) { progress = append(progress, line) },
	})
	require.NoError(t, err)

	s := &session{db: st, bus: bus, dbProv: fp, journal: journal.New(st, fakeClock, bus)}

	rec, err := s.journal.Intent(context.Background(), o.envID, "supabase", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(context.Background(), rec.ID, "branch-ref-1"))

	persona := schema.Persona{
		Name:           "customer",
		Email:          "customer@example.test",
		Login:          schema.LoginSession,
		SessionStorage: personas.StorageCookie,
	}
	o.opts.Manifest.Personas = []schema.Persona{persona}

	testIssueDeps := issueDeps{
		captured: func(ctx context.Context, limit int) ([]local.Message, error) {
			return nil, nil
		},
		mint: func(ctx context.Context, to string) (local.Message, bool, error) {
			return o.mintFor(ctx, s, to, "http://127.0.0.1:46000")
		},
		sleep: func(ctx context.Context, d time.Duration) error {
			return fakeClock.Sleep(ctx, d)
		},
		now: fakeClock.Now,
	}

	bundle, err := o.personaSession(context.Background(), s, sessionDeps{
		redirect: func(ctx context.Context) (string, error) { return "http://127.0.0.1:46000", nil },
		issue:    testIssueDeps,
	}, "customer", 10*time.Second)

	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, bundle.Storage)

	// The bundle contains the session JSON (base64-encoded for cookie storage).
	// Decode it to get the exact JSON that was registered with the redactor.
	decoded := strings.TrimPrefix(bundle.Items[0].Value, "base64-")
	sessionBytes, err := decodeBase64URL(decoded)
	require.NoError(t, err)
	sessionJSON := string(sessionBytes)

	// Verify the redactor redacts the minted code (now 12 chars, so registered).
	redactedCode := o.opts.Redactor.String("the code is " + longCode)
	require.Equal(t, "the code is [redacted]", redactedCode, "minted code must be registered with redactor")

	// Verify the redactor redacts the session JSON (the whole JSON string is registered).
	redactedSession := o.opts.Redactor.String("session: " + sessionJSON)
	require.Equal(t, "session: [redacted]", redactedSession, "session JSON must be registered with redactor")

	// Verify the publishable key is also registered.
	publishableKey := "branch-publishable-key-1"
	redactedKey := o.opts.Redactor.String("key: " + publishableKey)
	require.Equal(t, "key: [redacted]", redactedKey, "publishable key must be registered with redactor")

	// Verify the service key is registered.
	serviceKey := "branch-service-key-1"
	redactedServiceKey := o.opts.Redactor.String("service: " + serviceKey)
	require.Equal(t, "service: [redacted]", redactedServiceKey, "service key must be registered with redactor")

	// Verify the generate and verify calls happened.
	require.Equal(t, 1, g.generateCalls)
	require.Equal(t, 1, g.verifyCalls)
}

// fakeGoTrueSessionWithLongCode is a variant that allows customizing the generate_link response.
type fakeGoTrueSessionWithLongCode struct {
	*fakeGoTrueSession
	generateLinkResponse string
	expectedCode         string // code to accept at verify endpoint
}

func (g *fakeGoTrueSessionWithLongCode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/auth/v1/admin/generate_link":
		require.Equal(g.t, http.MethodPost, r.Method)
		require.Equal(g.t, "Bearer "+g.key, r.Header.Get("Authorization"))
		require.Equal(g.t, g.key, r.Header.Get("apikey"))
		body, _ := io.ReadAll(r.Body)
		var got map[string]any
		require.NoError(g.t, json.Unmarshal(body, &got))
		g.generateCalls++

		if g.generateLinkResponse != "" {
			_, _ = w.Write([]byte(g.generateLinkResponse))
			return
		}
		// Fall back to parent behavior.
		g.fakeGoTrueSession.ServeHTTP(w, r)

	case "/auth/v1/verify":
		require.Equal(g.t, http.MethodPost, r.Method)
		require.Equal(g.t, g.publishableKey, r.Header.Get("apikey"))
		body, _ := io.ReadAll(r.Body)
		var got map[string]any
		require.NoError(g.t, json.Unmarshal(body, &got))
		require.Equal(g.t, "email", got["type"])
		// Accept the expected code (defaults to "482913" if not set)
		expectedCode := g.expectedCode
		if expectedCode == "" {
			expectedCode = "482913"
		}
		require.Equal(g.t, expectedCode, got["token"])
		g.verifyCalls++

		if g.verifyStatus != 0 {
			w.WriteHeader(g.verifyStatus)
			_, _ = w.Write([]byte(`{"msg":"verify failed"}`))
			return
		}

		sessionJSON := `{"access_token":"tok-CANARY-9","refresh_token":"refresh-CANARY","expires_in":3600,"token_type":"bearer","user":{"id":"user-1","email":"customer@example.test"}}`
		_, _ = w.Write([]byte(sessionJSON))

	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// TestPersonaSessionZeroTimeoutMeansNinetySeconds is intentionally omitted.
// The public PersonaSession API applies a 90s default when timeout=0, but
// observing this requires a provider that implements authAdminer and publicKeyer
// while never returning a code. The orchestrator creates its own session via
// openReading() which uses the manifest's configured database provider (Docker,
// Neon, etc.), and there is no way to inject a fake provider without changing
// production code. Per the brief's guidance: "if the timeout is not observable
// without changing production code, SKIP this test and say so in your report
// rather than changing personasession.go".
