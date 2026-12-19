// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package secrets

// An AppRole configured the way the documentation says to configure one.
//
// Every other AppRole test in this package builds the backend by hand and calls
// Login on it before the first read, which is the one step the product itself
// never took: FromEnvironment built the source and nothing logged in, so a role
// id and secret id in place of a token sent the first read with no token at
// all. These go through FromEnvironment, because that is the only path an
// installation takes and it is the path the mistake was on.
//
// The server below is a stand-in and says so. It answers the calls this path
// makes, and the answers it is here for are the two a real Vault gives a read
// that carries no token. Vault 1.10 and later, including the 1.20 the live
// tests in this package run, refuse it with 403 "permission denied", which is a
// rejected credential, so the one refresh was spent on the first login. Vault
// 1.6 to 1.9 answer 400 "missing client token", which is not, so nothing ever
// logged in and every read failed.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/extension"
)

// noTokenAnswer is what the stand-in says to a read that carries no token.
type noTokenAnswer struct {
	status int
	body   string
}

var (
	// Vault 1.10 and later.
	currentVault = noTokenAnswer{http.StatusForbidden, `{"errors":["permission denied"]}`}
	// Vault 1.6 to 1.9.
	olderVault = noTokenAnswer{http.StatusBadRequest, `{"errors":["missing client token"]}`}
)

// appRoleVault is the login endpoint and a KV version 2 mount behind it, with
// one secret holding every variable at app and one secret per variable under
// it.
type appRoleVault struct {
	*httptest.Server
	mu sync.Mutex
	// issued is the one token the server currently honours. Each login issues a
	// new one, and expire withdraws it, which is a lease running out.
	issued string
	// logins counts successful AppRole logins, and refused the ones turned
	// away.
	logins  int
	refused int
	// unauthenticated counts reads that arrived carrying no token.
	unauthenticated int
	// failing is how many of the next logins answer 500 whatever they carry,
	// which is a Vault having a bad moment rather than a wrong secret id.
	failing int
}

func fakeAppRoleVault(t *testing.T, roleID, secretID string, noToken noTokenAnswer) *appRoleVault {
	t.Helper()
	v := &appRoleVault{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sys/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"initialized":true,"sealed":false}`))
	})
	mux.HandleFunc("POST /v1/auth/approle/login", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			RoleID   string `json:"role_id"`
			SecretID string `json:"secret_id"`
		}
		_ = json.Unmarshal(raw, &body)
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.failing > 0 {
			v.failing--
			v.refused++
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"errors":["internal error"]}`))
			return
		}
		if body.RoleID != roleID || body.SecretID != secretID {
			v.refused++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errors":["invalid role or secret ID"]}`))
			return
		}
		v.logins++
		v.issued = fmt.Sprintf("issued-by-login-%d", v.logins)
		_, _ = w.Write([]byte(`{"auth":{"client_token":"` + v.issued + `"}}`))
	})
	stored := map[string]string{
		"app":              `{"DATABASE_URL":"postgres://app@db.internal:5432/app"}`,
		"app/DATABASE_URL": `{"value":"postgres://app@db.internal:5432/app"}`,
		"app/API_KEY":      `{"value":"the-api-key"}`,
	}
	mux.HandleFunc("GET /v1/secret/data/{path...}", func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Vault-Token")
		v.mu.Lock()
		issued := v.issued
		if token == "" {
			v.unauthenticated++
		}
		v.mu.Unlock()
		switch {
		case token == "":
			w.WriteHeader(noToken.status)
			_, _ = w.Write([]byte(noToken.body))
		case token != issued:
			// What Vault says to a token whose lease has run out.
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errors":["permission denied"]}`))
		default:
			data, ok := stored[r.PathValue("path")]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"errors":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"data":` + data + `}}`))
		}
	})
	// The mount's own metadata, which Reach reads to catch a mount read as the
	// wrong KV version. Vault answers it only to a token.
	mux.HandleFunc("GET /v1/sys/internal/ui/mounts/secret", func(w http.ResponseWriter, r *http.Request) {
		v.mu.Lock()
		issued := v.issued
		v.mu.Unlock()
		if token := r.Header.Get("X-Vault-Token"); token == "" || token != issued {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errors":["permission denied"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"type":"kv","options":{"version":"2"}}}`))
	})
	v.Server = httptest.NewServer(mux)
	t.Cleanup(v.Close)
	return v
}

func (v *appRoleVault) counts() (logins, refused, unauthenticated int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.logins, v.refused, v.unauthenticated
}

// failNextLogin makes the next login answer 500.
func (v *appRoleVault) failNextLogin() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.failing = 1
}

// expire withdraws the token the last login issued.
func (v *appRoleVault) expire() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.issued = ""
}

// appRoleEnvironment is the documented AppRole configuration and nothing else,
// plus whatever extra settings a test names.
func appRoleEnvironment(address, roleID, secretID string, extra ...string) func(string) string {
	env := map[string]string{
		SourcesEnv:        "vault",
		"VAULT_ADDR":      address,
		"VAULT_ROLE_ID":   roleID,
		"VAULT_SECRET_ID": secretID,
		"AF_VAULT_PATH":   "app",
	}
	for i := 0; i+1 < len(extra); i += 2 {
		env[extra[i]] = extra[i+1]
	}
	return func(name string) string { return env[name] }
}

func TestAVaultAppRoleLogsInBeforeItsFirstRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		noToken noTokenAnswer
	}{
		{"vault 1.10 and later", currentVault},
		{"vault 1.6 to 1.9", olderVault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			licensed := withFeatures(t.Context(), "enterprise_secrets")
			server := fakeAppRoleVault(t, "role", "secret", tc.noToken)

			sources, err := FromEnvironment(appRoleEnvironment(server.URL, "role", "secret"))
			require.NoError(t, err)
			require.Len(t, sources, 1)

			// Lookup with nothing asked first. A caller is entitled to reach the
			// method that returns the value directly, so the login cannot depend
			// on Available having run.
			value, found, err := sources[0].Lookup(licensed, "DATABASE_URL")
			require.NoError(t, err,
				"an AppRole in place of a token read the secret with no token and was refused")
			require.True(t, found)
			require.Equal(t, "postgres://app@db.internal:5432/app", value)

			// And once. Twenty variables are one login, not twenty.
			_, _, err = sources[0].Lookup(licensed, "DATABASE_URL")
			require.NoError(t, err)
			logins, _, unauthenticated := server.counts()
			require.Equal(t, 1, logins, "the role logged in more than once for one process")
			require.Zero(t, unauthenticated, "a read was sent before the login had produced a token")
		})
	}
}

func TestAVaultAppRoleLogsInWhenTheSourceIsAskedWhetherItCanBeUsed(t *testing.T) {
	t.Parallel()
	// The startup path. The enterprise binary asks every configured source
	// whether it is usable before any command runs, and that is where a role
	// that works should have logged in and a role that does not should say so.
	licensed := withFeatures(t.Context(), "enterprise_secrets")
	server := fakeAppRoleVault(t, "role", "secret", currentVault)

	sources, err := FromEnvironment(appRoleEnvironment(server.URL, "role", "secret"))
	require.NoError(t, err)
	ok, why := sources[0].Available(licensed)
	require.True(t, ok, "a working AppRole reported itself unusable: %s", why)
	logins, _, _ := server.counts()
	require.Equal(t, 1, logins, "the source was asked whether it is usable and never logged in")

	// The login made there is the one the read uses.
	value, found, err := sources[0].Lookup(licensed, "DATABASE_URL")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "postgres://app@db.internal:5432/app", value)
	logins, _, unauthenticated := server.counts()
	require.Equal(t, 1, logins)
	require.Zero(t, unauthenticated)
}

func TestAVaultAppRoleStillHasItsRefreshWhenTheTokenExpires(t *testing.T) {
	t.Parallel()
	// The refresh a rejected credential is given exists for a token whose lease
	// runs out while the process is still reading, and the documentation says
	// an AppRole logs in again, once. Spending it on the first login, after a
	// read Vault refused for carrying no token, left a token that expired with
	// nothing to renew it. One secret per variable, because that is the shape
	// that goes on reading after the first variable.
	licensed := withFeatures(t.Context(), "enterprise_secrets")
	server := fakeAppRoleVault(t, "role", "secret", currentVault)

	sources, err := FromEnvironment(appRoleEnvironment(server.URL, "role", "secret",
		"AF_VAULT_PATH_PER_NAME", "1"))
	require.NoError(t, err)
	ok, why := sources[0].Available(licensed)
	require.True(t, ok, why)

	value, found, err := sources[0].Lookup(licensed, "DATABASE_URL")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "postgres://app@db.internal:5432/app", value)

	server.expire()
	value, found, err = sources[0].Lookup(licensed, "API_KEY")
	require.NoError(t, err, "a token that expired was not renewed, because the one refresh was already spent")
	require.True(t, found)
	require.Equal(t, "the-api-key", value)
	logins, _, unauthenticated := server.counts()
	require.Equal(t, 2, logins, "the first login and the one renewal")
	require.Zero(t, unauthenticated)
}

func TestAVaultAppRoleThatIsRefusedIsNotTriedAgainForEveryVariable(t *testing.T) {
	t.Parallel()
	// From Vault 1.13 a role that fails five logins is locked out for fifteen
	// minutes by default, and every runner sharing the role is locked out with
	// it. So a refused login is tried once, plus the one refresh, however many
	// variables are looked up, and each lookup still says why it failed.
	licensed := withFeatures(t.Context(), "enterprise_secrets")
	server := fakeAppRoleVault(t, "role", "secret", currentVault)

	sources, err := FromEnvironment(appRoleEnvironment(server.URL, "role", "not-the-secret",
		"AF_VAULT_PATH_PER_NAME", "1"))
	require.NoError(t, err)
	for _, name := range []string{"DATABASE_URL", "API_KEY", "THIRD", "FOURTH", "FIFTH", "SIXTH"} {
		_, found, err := sources[0].Lookup(licensed, name)
		require.False(t, found)
		var rejected *extension.CredentialRejectedError
		require.ErrorAs(t, err, &rejected, "%s was not reported as a rejected credential", name)
		require.Contains(t, rejected.Detail, "invalid role or secret ID")
	}
	_, refused, unauthenticated := server.counts()
	require.LessOrEqual(t, refused, 2,
		"a refused login was tried again for every variable, which locks the role out")
	require.Zero(t, unauthenticated)
}

func TestAVaultAppRoleThatIsRefusedIsNotSkippedForALowerSource(t *testing.T) {
	t.Parallel()
	// A wrong or rotated secret id must fail loudly on every lookup rather than
	// take Vault out of the chain. The chain asks the next source whenever one
	// reports itself unusable, and Available is cached for the process, so a
	// refusal reported there handed DATABASE_URL to .env, or to nothing, until
	// a restart, with no error at all. Reported on Lookup it is AF-SEC-002, the
	// way a refused token is, and at startup Describe still says why.
	licensed := withFeatures(t.Context(), "enterprise_secrets")
	server := fakeAppRoleVault(t, "role", "secret", currentVault)

	sources, err := FromEnvironment(appRoleEnvironment(server.URL, "role", "not-the-secret"))
	require.NoError(t, err)
	ok, why := sources[0].Available(licensed)
	require.True(t, ok,
		"a reachable Vault whose login was refused reported itself unusable, so the chain "+
			"skips it and a lower source answers in its place: %s", why)
	_, refused, _ := server.counts()
	require.Equal(t, 1, refused, "the startup check did not try the login")

	startup := Describe(licensed, sources)
	require.Len(t, startup, 1)
	require.Contains(t, startup[0], "AppRole login")
	require.Contains(t, startup[0], "invalid role or secret ID")
	require.NotContains(t, startup[0], "not-the-secret", "the refusal quoted the secret id it was refused for")

	_, found, err := sources[0].Lookup(licensed, "DATABASE_URL")
	require.False(t, found)
	var rejected *extension.CredentialRejectedError
	require.ErrorAs(t, err, &rejected, "a refused login was not reported as a rejected credential")
	require.Contains(t, rejected.Detail, "invalid role or secret ID")
	require.NotContains(t, rejected.Detail, "not-the-secret")
}

func TestAVaultAppRoleWhoseStartupLoginGotA500IsUsedAndKeepsItsRefresh(t *testing.T) {
	t.Parallel()
	// A 500 is Vault having a bad moment, not a refused role. At startup it must
	// neither take the source out of the chain nor be remembered, so the first
	// read logs in again, and the one refresh is still there for the token that
	// expires later.
	licensed := withFeatures(t.Context(), "enterprise_secrets")
	server := fakeAppRoleVault(t, "role", "secret", currentVault)
	server.failNextLogin()

	sources, err := FromEnvironment(appRoleEnvironment(server.URL, "role", "secret",
		"AF_VAULT_PATH_PER_NAME", "1"))
	require.NoError(t, err)
	ok, why := sources[0].Available(licensed)
	require.True(t, ok, "a login that answered 500 at startup took Vault out of the chain: %s", why)

	value, found, err := sources[0].Lookup(licensed, "DATABASE_URL")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "postgres://app@db.internal:5432/app", value)

	server.expire()
	value, found, err = sources[0].Lookup(licensed, "API_KEY")
	require.NoError(t, err, "a token that expired was not renewed, because the 500 spent the one refresh")
	require.True(t, found)
	require.Equal(t, "the-api-key", value)
	logins, refused, unauthenticated := server.counts()
	require.Equal(t, 1, refused)
	require.Equal(t, 2, logins, "the first login and the one renewal")
	require.Zero(t, unauthenticated)
}

func TestAVaultAppRoleWhoseFirstReadLoginGotA500KeepsItsRefresh(t *testing.T) {
	t.Parallel()
	// The same 500 on the login a read makes when nothing asked Available
	// first. That lookup fails, as an error and not as a refused credential,
	// and the refresh is not spent on it: the next lookup logs in, and a token
	// that expires after that is still renewed.
	licensed := withFeatures(t.Context(), "enterprise_secrets")
	server := fakeAppRoleVault(t, "role", "secret", currentVault)
	server.failNextLogin()

	sources, err := FromEnvironment(appRoleEnvironment(server.URL, "role", "secret",
		"AF_VAULT_PATH_PER_NAME", "1"))
	require.NoError(t, err)
	_, found, err := sources[0].Lookup(licensed, "DATABASE_URL")
	require.Error(t, err, "a login that answered 500 was retried as the refresh, spending it")
	require.False(t, found)
	var rejected *extension.CredentialRejectedError
	require.False(t, errors.As(err, &rejected), "a 500 was reported as a refused credential: %v", err)
	require.Contains(t, err.Error(), "500")

	value, found, err := sources[0].Lookup(licensed, "DATABASE_URL")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "postgres://app@db.internal:5432/app", value)

	server.expire()
	value, found, err = sources[0].Lookup(licensed, "API_KEY")
	require.NoError(t, err, "a token that expired was not renewed, because the 500 spent the one refresh")
	require.True(t, found)
	require.Equal(t, "the-api-key", value)
	logins, refused, unauthenticated := server.counts()
	require.Equal(t, 1, refused)
	require.Equal(t, 2, logins)
	require.Zero(t, unauthenticated)
}

func TestAVaultAppRoleGetsTheKVVersionCheckATokenGets(t *testing.T) {
	t.Parallel()
	// Reach reads the mount's metadata to catch a version 2 mount configured as
	// version 1, which otherwise reports every variable as absent. That read
	// needs a token, so an AppRole that had not logged in skipped it and was
	// reported usable. Logging in first is what lets it run.
	licensed := withFeatures(t.Context(), "enterprise_secrets")
	server := fakeAppRoleVault(t, "role", "secret", currentVault)

	sources, err := FromEnvironment(appRoleEnvironment(server.URL, "role", "secret",
		"AF_VAULT_KV_V1", "1"))
	require.NoError(t, err)
	ok, why := sources[0].Available(licensed)
	require.False(t, ok, "a version 2 mount read as version 1 through an AppRole reported itself usable")
	require.Contains(t, why, "KV version 2")
	require.Contains(t, why, "report every variable as absent")
}
