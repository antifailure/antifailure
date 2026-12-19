// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package secrets

// One secret per name, and a name that is not the operator's to choose.
//
// AF_VAULT_PATH says where an installation's variables live, and with
// AF_VAULT_PATH_PER_NAME each one is read at {path}/{NAME}. The name comes from
// the manifest, which is a file in the repository and is whatever the pull
// request under test says it is: `from:` takes any string. So the name is the
// one part of that address a contributor writes, and it was put into the
// address as written.
//
// The server below routes with net/http's ServeMux, which is what Vault's own
// HTTP handler is built on, and that is the detail the first test turns on. A
// request path holding a .. segment is answered with a redirect to the cleaned
// path, the client follows it with the token still attached, and the read
// lands wherever the name pointed.

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// perNameVault serves a KV version 2 mount holding one team's secrets under
// app/ and another team's beside it.
type perNameVault struct {
	*httptest.Server
	mu sync.Mutex
	// served are the paths a secret was actually returned from.
	served []string
	// queries are the raw query strings of every read that carried one.
	queries []string
}

func fakePerNameVault(t *testing.T) *perNameVault {
	t.Helper()
	v := &perNameVault{}
	secret := func(value string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			v.mu.Lock()
			v.served = append(v.served, r.URL.Path)
			if r.URL.RawQuery != "" {
				v.queries = append(v.queries, r.URL.RawQuery)
			}
			v.mu.Unlock()
			// An earlier version of the secret, which is what ?version=1 asks
			// a real KV version 2 mount for. Chosen per request, so that one
			// read of an old version does not change what every later read of
			// the same path is answered with.
			answer := value
			if r.URL.Query().Get("version") == "1" {
				answer = "the-credential-that-was-rotated-out"
			}
			_, _ = w.Write([]byte(`{"data":{"data":{"value":"` + answer + `"}}}`))
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/secret/data/app/DATABASE_URL", secret("postgres://app@db.internal:5432/app"))
	mux.HandleFunc("GET /v1/secret/data/app/nested/TOKEN", secret("a-token-one-level-down"))
	mux.HandleFunc("GET /v1/secret/data/other-team/ROOT_PASSWORD", secret("another-teams-root-password"))
	v.Server = httptest.NewServer(mux)
	t.Cleanup(v.Close)
	return v
}

func (v *perNameVault) taken() (served, queries []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.served...), append([]string(nil), v.queries...)
}

func perNameSource(address string) *Source {
	return New(newVaultBackend(VaultConfig{
		Address: address, Token: "a-token", Path: "app", PathPerName: true,
	}))
}

func TestAVaultNameCannotClimbOutOfTheConfiguredPath(t *testing.T) {
	t.Parallel()
	licensed := withFeatures(t.Context(), "enterprise_secrets")

	for _, name := range []string{
		"../other-team/ROOT_PASSWORD",
		"nested/../../other-team/ROOT_PASSWORD",
		"./../other-team/ROOT_PASSWORD",
		"/../other-team/ROOT_PASSWORD",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := fakePerNameVault(t)

			value, found, err := perNameSource(server.URL).Lookup(licensed, name)
			require.NotEqual(t, "another-teams-root-password", value,
				"a name in a manifest read a secret outside the path this installation was given")
			require.False(t, found)
			require.Error(t, err,
				"a name that leaves the configured path is a refusal, not a variable that is absent")
			require.ErrorContains(t, err, "secret/app",
				"the refusal does not say which path the name has to stay under")

			served, _ := server.taken()
			require.Empty(t, served, "the read was sent, so the token went with it")
		})
	}
}

func TestAVaultNameWithAnEmptyOrDotSegmentIsRefused(t *testing.T) {
	t.Parallel()
	// None of these leaves app/, and none of them is the name of a secret
	// either. A leading slash, a doubled one and a . segment are redirected by
	// the router to app/DATABASE_URL or app/nested/TOKEN, so the name read is
	// not the name written, and a trailing slash asks for a folder. They are
	// refused like .., so that a name is either read exactly as written below
	// the configured path or refused, and never quietly turned into another.
	licensed := withFeatures(t.Context(), "enterprise_secrets")

	for _, name := range []string{
		"/DATABASE_URL",
		"./DATABASE_URL",
		"nested//TOKEN",
		"nested/./TOKEN",
		"DATABASE_URL/",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := fakePerNameVault(t)

			value, found, err := perNameSource(server.URL).Lookup(licensed, name)
			require.Empty(t, value)
			require.False(t, found)
			require.ErrorContains(t, err, "secret/app",
				"a name with an empty or . segment was looked up rather than refused")

			served, _ := server.taken()
			require.Empty(t, served, "the read was sent and answered from a path the name does not spell")
		})
	}
}

func TestAVaultNameCannotCarryAQuery(t *testing.T) {
	t.Parallel()
	// ?version=1 on a KV version 2 read returns the first version of the
	// secret, which for a credential that has been rotated is the credential
	// that was rotated out. A name is a name: the question mark belongs to the
	// secret it names, and no secret here is called that.
	licensed := withFeatures(t.Context(), "enterprise_secrets")
	server := fakePerNameVault(t)

	value, found, err := perNameSource(server.URL).Lookup(licensed, "DATABASE_URL?version=1")
	require.NoError(t, err)
	require.False(t, found, "a name with a query in it was read as the secret in front of the query")
	require.Empty(t, value)

	_, queries := server.taken()
	require.Empty(t, queries, "the name's own text reached Vault as request parameters")
}

func TestAVaultNameStillReadsUnderTheConfiguredPath(t *testing.T) {
	t.Parallel()
	// The control against over refusing. The ordinary name, and a name that
	// goes further down, which stays inside the path and is how an
	// organization with a policy per path lays its secrets out.
	licensed := withFeatures(t.Context(), "enterprise_secrets")
	server := fakePerNameVault(t)
	source := perNameSource(server.URL)

	value, found, err := source.Lookup(licensed, "DATABASE_URL")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "postgres://app@db.internal:5432/app", value)

	value, found, err = source.Lookup(licensed, "nested/TOKEN")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "a-token-one-level-down", value)

	_, found, err = source.Lookup(licensed, "NOT_IN_VAULT")
	require.NoError(t, err, "a name that is simply not there is still a miss")
	require.False(t, found)
}
