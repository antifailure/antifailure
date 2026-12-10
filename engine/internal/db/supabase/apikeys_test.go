package supabase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The first version of this decoder was written against a response nobody had
// looked at: an object with a "keys" member holding {key, key_type}. The fake
// beside it served the same invention, so every test passed and the first real
// project would have decoded to no keys at all. The shape below is the real
// one, read from Supabase's published OpenAPI document
// (https://api.supabase.com/api/v1-json, GET /v1/projects/{ref}/api-keys) and
// from a real project on 2026-12-10 with only field names and types printed:
//
//   - the body is a JSON ARRAY at the top level;
//   - an entry has name, api_key and type, with id, prefix, description, hash
//     and, on the newer kinds, inserted_at, updated_at and secret_jwt_template;
//   - only name is required: api_key and type are nullable;
//   - the two legacy entries are named anon and service_role and typed legacy;
//   - a publishable key and a secret key are BOTH named "default", so the
//     name says nothing about which is which;
//   - without reveal=true the secret key comes back masked.
//
// keysAPI answers that endpoint the way the real one does and refuses
// everything the real one refuses, so a decoder that drifts from the real
// shape fails here rather than on somebody's project.

const (
	parentRef = "parentparentparentpa"
	branchRef = "branchbranchbranchbr"
	branchID  = "5e2c6d0a-8f1b-4c3d-9a7e-1b2c3d4e5f60"

	anonKey        = "eyJhbGciOiJIUzI1NiJ9.anon-branch.sig"
	serviceRoleKey = "eyJhbGciOiJIUzI1NiJ9.service-role-branch.sig"
	publishableKey = "sb_publishable_branchbranchbranchbranch"
	secretKey      = "sb_secret_branchbranchbranchbranchbr"
)

type keysAPI struct {
	t  *testing.T
	mu sync.Mutex
	// requests records method, path and query of every call, in order.
	requests []string
	// entries is what the project's keys are. Nil serves the four a project
	// created today has.
	entries []map[string]any
	// keysStatus, when set, is what the keys endpoint answers instead.
	keysStatus int
	// branchRef is the project reference the branch detail reports.
	branchRef string
}

func fourKeys() []map[string]any {
	return []map[string]any{
		{"name": "anon", "type": "legacy", "api_key": anonKey, "id": "anon", "prefix": nil,
			"description": "Legacy anon API key", "hash": "h1"},
		{"name": "service_role", "type": "legacy", "api_key": serviceRoleKey, "id": "service_role",
			"prefix": nil, "description": "Legacy service_role API key", "hash": "h2"},
		{"name": "default", "type": "publishable", "api_key": publishableKey, "id": "k3",
			"prefix": "branc", "description": "", "hash": "h3",
			"inserted_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-01T00:00:00Z",
			"secret_jwt_template": nil},
		{"name": "default", "type": "secret", "api_key": secretKey, "id": "k4",
			"prefix": "branc", "description": "", "hash": "h4",
			"inserted_at": "2026-12-01T00:00:00Z", "updated_at": "2026-12-01T00:00:00Z",
			"secret_jwt_template": map[string]any{"role": "service_role"}},
	}
}

var keysPath = regexp.MustCompile(`^/projects/([^/]+)/api-keys$`)
var refShape = regexp.MustCompile(`^[a-z]{20}$`)

func (f *keysAPI) serve() *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		line := r.Method + " " + r.URL.Path
		if r.URL.RawQuery != "" {
			line += "?" + r.URL.RawQuery
		}
		f.requests = append(f.requests, line)

		if r.Header.Get("Authorization") != "Bearer sbp_test" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Unauthorized"}`))
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		if r.URL.Path == "/branches/"+branchID {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ref": f.branchRef, "status": "ACTIVE_HEALTHY",
				"db_host": "db." + f.branchRef + ".supabase.co", "db_port": 5432,
				"db_user": "postgres", "db_pass": "branch-password",
			})
			return
		}

		m := keysPath.FindStringSubmatch(r.URL.Path)
		if m == nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"Not Found"}`))
			return
		}
		// The path parameter is a project reference: twenty lower case
		// letters, by the API's own schema. A branch id is not one, and the
		// real API answers it the way it answers any project the token
		// cannot see.
		if !refShape.MatchString(m[1]) || m[1] != f.branchRef {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"Project not found"}`))
			return
		}
		if f.keysStatus != 0 {
			w.WriteHeader(f.keysStatus)
			_, _ = fmt.Fprintf(w, `{"message":"status %d"}`, f.keysStatus)
			return
		}

		entries := f.entries
		if entries == nil {
			entries = fourKeys()
		}
		revealed := r.URL.Query().Get("reveal") == "true"
		out := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			c := map[string]any{}
			for k, v := range e {
				c[k] = v
			}
			// A secret key is masked unless the caller asked to see it.
			if key, ok := c["api_key"].(string); ok && c["type"] == "secret" && !revealed {
				c["api_key"] = key[:12] + strings.Repeat("·", len(key)-12)
			}
			out = append(out, c)
		}
		// A top level array. Never an object wrapping one.
		_ = json.NewEncoder(w).Encode(out)
	}))
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *keysAPI) calls(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if strings.HasPrefix(r, prefix) {
			out = append(out, r)
		}
	}
	return out
}

func newKeysAPI(t *testing.T) (*keysAPI, *Provider) {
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

var envBranch = provider.Branch{EnvID: "e1", ProviderRef: branchID}

func reveal(vars map[string]secrets.Value) map[string]string {
	out := map[string]string{}
	for k, v := range vars {
		out[k] = v.Reveal()
	}
	return out
}

func TestAPIKeys_AreReadFromTheRealResponseShape(t *testing.T) {
	f, p := newKeysAPI(t)
	keys, err := p.client.GetAPIKeys(context.Background(), branchRef)
	require.NoError(t, err)
	require.Equal(t, anonKey, keys.Anon.Reveal())
	require.Equal(t, serviceRoleKey, keys.ServiceRole.Reveal())
	// Both of these are named "default". Filed by name, neither is found.
	require.Equal(t, publishableKey, keys.Publishable.Reveal())
	require.Equal(t, secretKey, keys.Secret.Reveal())

	// Asked for revealed, once.
	require.Equal(t, []string{"GET /projects/" + branchRef + "/api-keys?reveal=true"}, f.calls("GET /projects/"))
}

func TestAPIKeys_AnEntryIsFiledByWhatItIs(t *testing.T) {
	t.Parallel()
	entries := func(raw string) []APIKey {
		var out []APIKey
		require.NoError(t, json.Unmarshal([]byte(raw), &out))
		return out
	}

	// Before the newer kinds existed an entry had no type at all.
	old := sortAPIKeys(entries(`[{"name":"anon","api_key":"a"},{"name":"service_role","api_key":"s"}]`))
	require.Equal(t, "a", old.Anon.Reveal())
	require.Equal(t, "s", old.ServiceRole.Reveal())

	// A null key is a disabled key, and is no key. Decoded carelessly it is
	// the four letters n, u, l, l, which is not empty.
	disabled := sortAPIKeys(entries(`[
		{"name":"anon","type":"legacy","api_key":null},
		{"name":"service_role","type":"legacy","api_key":null},
		{"name":"default","type":"publishable","api_key":"sb_publishable_x"},
		{"name":"default","type":"secret","api_key":"sb_secret_x"}]`))
	require.True(t, disabled.Anon.IsZero(), "a null key was read as %q", disabled.Anon.Reveal())
	require.True(t, disabled.ServiceRole.IsZero())
	require.Equal(t, "sb_publishable_x", disabled.Publishable.Reveal())

	// A masked secret authenticates nothing and is not handed on.
	masked := sortAPIKeys(entries(`[{"name":"default","type":"secret","api_key":"sb_secret_ab····"}]`))
	require.True(t, masked.Secret.IsZero())

	// Several keys of one kind: the one named default, wherever it is listed.
	several := sortAPIKeys(entries(`[
		{"name":"mobile","type":"publishable","api_key":"sb_publishable_mobile"},
		{"name":"default","type":"publishable","api_key":"sb_publishable_default"},
		{"name":"web","type":"publishable","api_key":"sb_publishable_web"}]`))
	require.Equal(t, "sb_publishable_default", several.Publishable.Reveal())
	// None named default: the first, so two calls agree.
	first := sortAPIKeys(entries(`[
		{"name":"mobile","type":"secret","api_key":"sb_secret_mobile"},
		{"name":"web","type":"secret","api_key":"sb_secret_web"}]`))
	require.Equal(t, "sb_secret_mobile", first.Secret.Reveal())

	// A legacy entry under a name this does not know, and a kind it does not
	// know, are nothing rather than a guess.
	unknown := sortAPIKeys(entries(`[
		{"name":"default","type":"legacy","api_key":"x"},
		{"name":"anon","type":"experimental","api_key":"y"}]`))
	require.Equal(t, APIKeys{}, unknown)

	// The key never prints.
	printed := fmt.Sprintf("%v %+v", entries(`[{"name":"anon","type":"legacy","api_key":"topsecret"}]`), old)
	require.NotContains(t, printed, "topsecret")
}

func TestServiceEnv_GivesTheApplicationItsOwnProjectUnderEveryName(t *testing.T) {
	_, p := newKeysAPI(t)
	env, err := p.ServiceEnv(context.Background(), envBranch)
	require.NoError(t, err)

	url := "https://" + branchRef + ".supabase.co"
	require.Equal(t, map[string]string{
		"SUPABASE_URL":             url,
		"NEXT_PUBLIC_SUPABASE_URL": url,
		"VITE_SUPABASE_URL":        url,
		"PUBLIC_SUPABASE_URL":      url,
		"EXPO_PUBLIC_SUPABASE_URL": url,

		"SUPABASE_ANON_KEY":             anonKey,
		"NEXT_PUBLIC_SUPABASE_ANON_KEY": anonKey,
		"VITE_SUPABASE_ANON_KEY":        anonKey,
		"PUBLIC_SUPABASE_ANON_KEY":      anonKey,
		"EXPO_PUBLIC_SUPABASE_ANON_KEY": anonKey,

		"SUPABASE_PUBLISHABLE_KEY":                     publishableKey,
		"NEXT_PUBLIC_SUPABASE_PUBLISHABLE_KEY":         publishableKey,
		"NEXT_PUBLIC_SUPABASE_PUBLISHABLE_DEFAULT_KEY": publishableKey,

		"SUPABASE_SERVICE_ROLE_KEY": serviceRoleKey,
		"SUPABASE_SERVICE_KEY":      serviceRoleKey,
		"SUPABASE_SECRET_KEY":       secretKey,
	}, reveal(env.Vars))

	// The connection string under its other names, and the names an
	// environment cannot be given a value for. None of them is left out of
	// the answer, because a name left out keeps production's value, and here
	// that value is a working connection string or the secret that signs
	// production's tokens.
	require.ElementsMatch(t, []string{"POSTGRES_URL", "POSTGRES_PRISMA_URL"}, env.PooledURL)
	require.ElementsMatch(t, []string{"POSTGRES_URL_NON_POOLING", "SUPABASE_DB_URL", "DIRECT_URL"}, env.DirectURL)
	require.ElementsMatch(t, []string{
		"POSTGRES_HOST", "POSTGRES_USER", "POSTGRES_PASSWORD", "POSTGRES_DATABASE", "SUPABASE_JWT_SECRET",
	}, env.Unset)

	// What a browser bundle may carry is the address and the public key under
	// the prefixed names, and never a key that bypasses row level security.
	require.ElementsMatch(t, []string{
		"NEXT_PUBLIC_SUPABASE_URL", "VITE_SUPABASE_URL", "PUBLIC_SUPABASE_URL", "EXPO_PUBLIC_SUPABASE_URL",
		"NEXT_PUBLIC_SUPABASE_ANON_KEY", "VITE_SUPABASE_ANON_KEY", "PUBLIC_SUPABASE_ANON_KEY",
		"EXPO_PUBLIC_SUPABASE_ANON_KEY",
		"NEXT_PUBLIC_SUPABASE_PUBLISHABLE_KEY", "NEXT_PUBLIC_SUPABASE_PUBLISHABLE_DEFAULT_KEY",
	}, env.Public)
	for _, name := range env.Public {
		require.NotContains(t, []string{serviceRoleKey, secretKey}, env.Vars[name].Reveal(), name)
	}

	// The scope: this branch's hosts are its own, the parent is production's.
	require.NotNil(t, env.Scope)
	require.Equal(t, "Supabase", env.Scope.Platform)
	require.Equal(t, []string{".supabase.co", ".supabase.in"}, env.Scope.Suffixes)
	// The poolers and the Management API are under another domain, shared by
	// every project, and are in the scope as that.
	require.Equal(t, []string{".supabase.com"}, env.Scope.Shared)
	require.Contains(t, env.Scope.Hosts, branchRef+".supabase.co")
	require.Contains(t, env.Scope.Hosts, "db."+branchRef+".supabase.co")
	require.Contains(t, env.Scope.Origin, parentRef+".supabase.co")
	require.NotContains(t, env.Scope.Hosts, parentRef+".supabase.co")

	// Nothing in it prints a key.
	printed := fmt.Sprintf("%v %+v %#v", env, env, env.Vars)
	for _, key := range []string{anonKey, serviceRoleKey, publishableKey, secretKey} {
		require.NotContains(t, printed, key)
	}
}

// The mutation the first tests did not catch: the keys asked for by the
// BRANCH ID. The branch id names a branch among the parent's branches, the
// keys endpoint is addressed by project reference, and the two are different
// strings for every branch there is.
func TestServiceEnv_ReadsTheKeysOfTheBranchProjectAndNoOther(t *testing.T) {
	f, p := newKeysAPI(t)
	_, err := p.ServiceEnv(context.Background(), envBranch)
	require.NoError(t, err)
	require.Equal(t, []string{"GET /projects/" + branchRef + "/api-keys?reveal=true"}, f.calls("GET /projects/"),
		"the keys were not read for the branch's own project reference")
	for _, call := range f.calls("GET /projects/") {
		require.NotContains(t, call, branchID)
		require.NotContains(t, call, parentRef, "production's keys were read")
	}
}

// A project with only one generation of keys. Every name is still accounted
// for: filled from the generation that exists. The first version left the
// names of the missing generation alone, and what they were left holding was
// production's key.
func TestServiceEnv_FillsEveryNameFromWhicheverKeysTheProjectHas(t *testing.T) {
	all := append(append(append(append(append([]string{}, urlVars...), anonVars...), publishableVars...),
		serviceRoleVars...), secretVars...)

	t.Run("only the newer keys", func(t *testing.T) {
		f, p := newKeysAPI(t)
		f.entries = fourKeys()[2:]
		env, err := p.ServiceEnv(context.Background(), envBranch)
		require.NoError(t, err)
		require.ElementsMatch(t, removedVars, env.Unset)
		got := reveal(env.Vars)
		require.Len(t, got, len(all))
		require.Equal(t, publishableKey, got["NEXT_PUBLIC_SUPABASE_ANON_KEY"])
		require.Equal(t, publishableKey, got["SUPABASE_ANON_KEY"])
		require.Equal(t, secretKey, got["SUPABASE_SERVICE_ROLE_KEY"])
		require.Equal(t, secretKey, got["SUPABASE_SERVICE_KEY"])
	})

	t.Run("only the legacy keys", func(t *testing.T) {
		f, p := newKeysAPI(t)
		f.entries = fourKeys()[:2]
		env, err := p.ServiceEnv(context.Background(), envBranch)
		require.NoError(t, err)
		require.ElementsMatch(t, removedVars, env.Unset)
		got := reveal(env.Vars)
		require.Len(t, got, len(all))
		require.Equal(t, anonKey, got["NEXT_PUBLIC_SUPABASE_PUBLISHABLE_KEY"])
		require.Equal(t, anonKey, got["SUPABASE_PUBLISHABLE_KEY"])
		require.Equal(t, serviceRoleKey, got["SUPABASE_SECRET_KEY"])
	})

	// A project with no key that bypasses row level security readable at all.
	// Those names cannot be supplied, so they are listed for removal: every
	// name is in exactly one of the two lists and none is in neither.
	t.Run("no private key", func(t *testing.T) {
		f, p := newKeysAPI(t)
		f.entries = []map[string]any{fourKeys()[0], fourKeys()[2],
			{"name": "service_role", "type": "legacy", "api_key": nil}}
		env, err := p.ServiceEnv(context.Background(), envBranch)
		require.NoError(t, err)
		require.ElementsMatch(t, append([]string{
			"SUPABASE_SERVICE_ROLE_KEY", "SUPABASE_SERVICE_KEY", "SUPABASE_SECRET_KEY"}, removedVars...), env.Unset)
		for _, name := range all {
			_, set := env.Vars[name]
			unset := false
			for _, u := range env.Unset {
				unset = unset || u == name
			}
			require.True(t, set != unset, "%s is neither supplied nor removed, so it keeps production's value", name)
		}
	})

	t.Run("no public key", func(t *testing.T) {
		f, p := newKeysAPI(t)
		f.entries = []map[string]any{fourKeys()[1]}
		env, err := p.ServiceEnv(context.Background(), envBranch)
		require.NoError(t, err)
		require.ElementsMatch(t,
			append(append(append([]string{}, anonVars...), publishableVars...), removedVars...), env.Unset)
		// Only the address is left for a build to carry.
		require.ElementsMatch(t, []string{
			"NEXT_PUBLIC_SUPABASE_URL", "VITE_SUPABASE_URL", "PUBLIC_SUPABASE_URL", "EXPO_PUBLIC_SUPABASE_URL",
		}, env.Public, "a public key name was listed for a build with no key")
	})

	t.Run("no key at all", func(t *testing.T) {
		f, p := newKeysAPI(t)
		f.entries = []map[string]any{}
		_, err := p.ServiceEnv(context.Background(), envBranch)
		require.ErrorContains(t, err, "lists no usable API key")
		require.ErrorContains(t, err, "not given production's")
	})
}

func TestServiceEnv_ARefusalIsAnErrorThatSaysWhatWasRefused(t *testing.T) {
	t.Run("a rejected token", func(t *testing.T) {
		f, p := newKeysAPI(t)
		f.keysStatus = http.StatusUnauthorized
		_, err := p.ServiceEnv(context.Background(), envBranch)
		require.True(t, Unauthorized(err), "%v", err)
		require.ErrorContains(t, err, "SUPABASE_ACCESS_TOKEN")
	})

	for name, status := range map[string]int{
		"a project the token cannot see":     http.StatusNotFound,
		"a token that may not read the keys": http.StatusForbidden,
	} {
		t.Run(name, func(t *testing.T) {
			f, p := newKeysAPI(t)
			f.keysStatus = status
			_, err := p.ServiceEnv(context.Background(), envBranch)
			require.Error(t, err)
			// The status is read from the error's type. The first version
			// searched its text for "404", which also matches a project
			// reference or a message that happens to contain the digits.
			var api *APIError
			require.True(t, errors.As(err, &api), "the API error was not kept: %v", err)
			require.Equal(t, status, api.Status)
			require.ErrorContains(t, err, "cannot read the API keys of branch project "+branchRef)
			require.ErrorContains(t, err, "not given production's")
			// Asked once. A refusal is an answer, and the first version asked
			// a second time without reveal, which could only return keys with
			// the secret one masked.
			require.Len(t, f.calls("GET /projects/"), 1)
			require.NotContains(t, err.Error(), "sbp_test")
		})
	}

	t.Run("a server error is retried and then reported", func(t *testing.T) {
		f, p := newKeysAPI(t)
		f.keysStatus = http.StatusBadGateway
		p.client.Retries = 3
		_, err := p.ServiceEnv(context.Background(), envBranch)
		require.Error(t, err)
		require.Len(t, f.calls("GET /projects/"), 3)
	})
}

func TestServiceEnv_NeverHandsOutTheParentProject(t *testing.T) {
	// The default branch's row points at the parent project, which is
	// production. Its keys are production's keys.
	f, p := newKeysAPI(t)
	f.branchRef = parentRef
	_, err := p.ServiceEnv(context.Background(), envBranch)
	require.ErrorContains(t, err, "production")
	require.Empty(t, f.calls("GET /projects/"), "production's keys were read before the refusal")

	// And a reference that is not one becomes neither an address nor an
	// allowed host.
	for _, ref := range []string{"", "short", "UPPERUPPERUPPERUPPER", "has-a-dash-in-it-xxxx", "twentycharswith1digi", "evil.example/aaaaaaaa"} {
		f, p := newKeysAPI(t)
		f.branchRef = ref
		_, err := p.ServiceEnv(context.Background(), envBranch)
		require.ErrorContains(t, err, "no project reference of its own", "%q", ref)
		require.Empty(t, f.calls("GET /projects/"))
	}
}

var _ provider.ServiceEnvProvider = (*Provider)(nil)
