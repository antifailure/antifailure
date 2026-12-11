package personas_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func TestVerifyCodeSuccessReturnsBodyWithExpiresAtAdded(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/verify", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "publishable-key-123", r.Header.Get("apikey"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "email", body["type"])
		require.Equal(t, "user@example.test", body["email"])
		require.Equal(t, "482913", body["token"])

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Response has expires_in but no expires_at
		_, _ = w.Write([]byte(`{"access_token":"at-abc","refresh_token":"rt-xyz","user":{"id":"u1","email":"user@example.test"},"expires_in":3600,"token_type":"bearer"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	session, err := personas.VerifyCode(ctx, nil, server.URL, secrets.New("publishable-key-123"), "user@example.test", "482913")
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(session, &parsed))

	// expires_at should be added
	require.Contains(t, parsed, "expires_at")
	expiresAt := parsed["expires_at"].(float64)
	now := time.Now().Unix()
	require.InDelta(t, now+3600, expiresAt, 5, "expires_at should be now + expires_in")

	// Original fields preserved
	require.Equal(t, "at-abc", parsed["access_token"])
	require.Equal(t, "rt-xyz", parsed["refresh_token"])
	require.Equal(t, "bearer", parsed["token_type"])
	require.Equal(t, map[string]any{"id": "u1", "email": "user@example.test"}, parsed["user"])
}

func TestVerifyCodeSuccessKeepsUnknownFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"at-abc","refresh_token":"rt-xyz","user":{"id":"u1"},"expires_in":3600,"custom_field":"should-stay","another":123}`))
	}))
	defer server.Close()

	ctx := context.Background()
	session, err := personas.VerifyCode(ctx, nil, server.URL, secrets.New("publishable-key-123"), "user@example.test", "482913")
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(session, &parsed))

	require.Equal(t, "should-stay", parsed["custom_field"])
	require.Equal(t, float64(123), parsed["another"])
}

func TestVerifyCodeRequestCarriesApikeyAndRightJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "publishable-key-123", r.Header.Get("apikey"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "email", body["type"])
		require.Equal(t, "user@example.test", body["email"])
		require.Equal(t, "482913", body["token"])

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"at","refresh_token":"rt","user":{}}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.VerifyCode(ctx, nil, server.URL, secrets.New("publishable-key-123"), "user@example.test", "482913")
	require.NoError(t, err)
}

func TestVerifyCode403ReturnsErrorWithHTTP403NotCodeEmailOrKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"invalid_token"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.VerifyCode(ctx, nil, server.URL, secrets.New("KEY-CANARY-xyz"), "user@example.test", "CODE-CANARY-123")
	require.Error(t, err)
	require.Contains(t, err.Error(), "HTTP 403")
	require.NotContains(t, err.Error(), "KEY-CANARY-xyz")
	require.NotContains(t, err.Error(), "user@example.test")
	require.NotContains(t, err.Error(), "CODE-CANARY-123")
}

func TestVerifyCodeMalformedAccessTokenReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// access_token is empty string
		_, _ = w.Write([]byte(`{"access_token":"","refresh_token":"rt-xyz","user":{"id":"u1"}}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.VerifyCode(ctx, nil, server.URL, secrets.New("publishable-key-123"), "user@example.test", "482913")
	require.Error(t, err)
	require.Contains(t, err.Error(), "the branch's auth answered with a session the engine does not understand")
}

func TestVerifyCodeMissingAccessTokenReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Missing access_token entirely
		_, _ = w.Write([]byte(`{"refresh_token":"rt-xyz","user":{"id":"u1"}}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.VerifyCode(ctx, nil, server.URL, secrets.New("publishable-key-123"), "user@example.test", "482913")
	require.Error(t, err)
	require.Contains(t, err.Error(), "the branch's auth answered with a session the engine does not understand")
}

func TestVerifyCodeMissingRefreshTokenReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"at-abc","user":{"id":"u1"}}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.VerifyCode(ctx, nil, server.URL, secrets.New("publishable-key-123"), "user@example.test", "482913")
	require.Error(t, err)
	require.Contains(t, err.Error(), "the branch's auth answered with a session the engine does not understand")
}

func TestVerifyCodeMissingUserReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"at-abc","refresh_token":"rt-xyz"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.VerifyCode(ctx, nil, server.URL, secrets.New("publishable-key-123"), "user@example.test", "482913")
	require.Error(t, err)
	require.Contains(t, err.Error(), "the branch's auth answered with a session the engine does not understand")
}

func TestBuildSessionBundleCookieShortSessionOneCookie(t *testing.T) {
	// 100 bytes session
	session := []byte(`{"access_token":"at","refresh_token":"rt","user":{"id":"u1"}}`)

	bundle, err := personas.BuildSessionBundle("https://abcdefghijklmnopqrst.supabase.co", personas.StorageCookie, session)
	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, bundle.Storage)
	require.Len(t, bundle.Items, 1)

	item := bundle.Items[0]
	require.Equal(t, personas.StorageCookie, item.Kind)
	require.Equal(t, "sb-abcdefghijklmnopqrst-auth-token", item.Name)
	require.True(t, len(item.Value) <= 3180)
	require.True(t, len(item.Value) > 7) // "base64-" prefix

	// Decode back
	require.True(t, len(item.Value) > 7)
	encoded := item.Value[7:] // strip "base64-"
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	require.NoError(t, err)
	require.Equal(t, session, decoded)
}

func TestBuildSessionBundleCookie10KBSessionChunks(t *testing.T) {
	// ~10KB session
	session := make([]byte, 10240)
	for i := range session {
		session[i] = byte(i % 256)
	}

	bundle, err := personas.BuildSessionBundle("https://abcdefghijklmnopqrst.supabase.co", personas.StorageCookie, session)
	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, bundle.Storage)

	// Should have multiple chunks
	require.Greater(t, len(bundle.Items), 1)

	// Each chunk <= 3180 chars
	for i, item := range bundle.Items {
		require.Equal(t, personas.StorageCookie, item.Kind)
		require.True(t, len(item.Value) <= 3180, "chunk %s exceeds 3180 chars: %d", item.Name, len(item.Value))
		if i == 0 {
			require.True(t, strings.HasPrefix(item.Value, "base64-"), "first chunk must have base64- prefix")
		} else {
			require.False(t, strings.HasPrefix(item.Value, "base64-"), "chunk %d must not have base64- prefix", i)
		}
	}

	// Names: when chunked, ALL are key.0, key.1, key.2...
	for i := 0; i < len(bundle.Items); i++ {
		expectedName := fmt.Sprintf("sb-abcdefghijklmnopqrst-auth-token.%d", i)
		require.Equal(t, expectedName, bundle.Items[i].Name)
	}

	// Concatenate all values as-is and strip the single "base64-" prefix once
	var concatenated string
	for _, item := range bundle.Items {
		concatenated += item.Value
	}
	require.True(t, strings.HasPrefix(concatenated, "base64-"))
	decoded, err := base64.RawURLEncoding.DecodeString(concatenated[7:]) // strip single "base64-"
	require.NoError(t, err)
	require.Equal(t, session, decoded)
}

func TestBuildSessionBundleLocalStorageExactItem(t *testing.T) {
	session := []byte(`{"access_token":"at","refresh_token":"rt","user":{"id":"u1"}}`)

	bundle, err := personas.BuildSessionBundle("https://abcdefghijklmnopqrst.supabase.co", personas.StorageLocal, session)
	require.NoError(t, err)
	require.Equal(t, personas.StorageLocal, bundle.Storage)
	require.Len(t, bundle.Items, 1)

	item := bundle.Items[0]
	require.Equal(t, personas.StorageLocal, item.Kind)
	require.Equal(t, "sb-abcdefghijklmnopqrst-auth-token", item.Name)
	require.Equal(t, string(session), item.Value)
}

func TestBuildSessionBundleInvalidBaseReturnsError(t *testing.T) {
	session := []byte(`{"access_token":"at","refresh_token":"rt","user":{}}`)

	_, err := personas.BuildSessionBundle("not-a-url", personas.StorageCookie, session)
	require.Error(t, err)
	require.Contains(t, err.Error(), "base must be an absolute http or https URL with a host")

	_, err = personas.BuildSessionBundle("http://", personas.StorageCookie, session)
	require.Error(t, err)
	require.Contains(t, err.Error(), "base must be an absolute http or https URL with a host")

	_, err = personas.BuildSessionBundle("ftp://example.com", personas.StorageCookie, session)
	require.Error(t, err)
	require.Contains(t, err.Error(), "base must be an absolute http or https URL with a host")
}

func TestBuildSessionBundleBadStorageReturnsError(t *testing.T) {
	session := []byte(`{"access_token":"at","refresh_token":"rt","user":{}}`)

	_, err := personas.BuildSessionBundle("https://example.com", "invalid", session)
	require.Error(t, err)
	require.Contains(t, err.Error(), "storage must be cookie or local_storage")
}

func TestDetectSessionStorageSSRReturnsCookie(t *testing.T) {
	tmpDir := t.TempDir()
	pkgPath := filepath.Join(tmpDir, "package.json")
	require.NoError(t, os.WriteFile(pkgPath, []byte(`{
		"dependencies": {
			"@supabase/ssr": "^0.5.0"
		}
	}`), 0o644))

	storage, err := personas.DetectSessionStorage([]string{tmpDir})
	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, storage)
}

func TestDetectSessionStorageSSRPlusJSReturnsCookieWins(t *testing.T) {
	tmpDir := t.TempDir()
	pkgPath := filepath.Join(tmpDir, "package.json")
	require.NoError(t, os.WriteFile(pkgPath, []byte(`{
		"dependencies": {
			"@supabase/ssr": "^0.5.0",
			"@supabase/supabase-js": "^2.0.0"
		}
	}`), 0o644))

	storage, err := personas.DetectSessionStorage([]string{tmpDir})
	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, storage)
}

func TestDetectSessionStorageJSOnlyReturnsLocal(t *testing.T) {
	tmpDir := t.TempDir()
	pkgPath := filepath.Join(tmpDir, "package.json")
	require.NoError(t, os.WriteFile(pkgPath, []byte(`{
		"dependencies": {
			"@supabase/supabase-js": "^2.0.0"
		}
	}`), 0o644))

	storage, err := personas.DetectSessionStorage([]string{tmpDir})
	require.NoError(t, err)
	require.Equal(t, personas.StorageLocal, storage)
}

func TestDetectSessionStorageNeitherReturnsError(t *testing.T) {
	tmpDir := t.TempDir()
	pkgPath := filepath.Join(tmpDir, "package.json")
	require.NoError(t, os.WriteFile(pkgPath, []byte(`{
		"dependencies": {
			"react": "^18.0.0"
		}
	}`), 0o644))

	_, err := personas.DetectSessionStorage([]string{tmpDir})
	require.Error(t, err)
	require.Contains(t, err.Error(), "the library the application stores its session with could not be told")
	require.Contains(t, err.Error(), "session_storage must be set to cookie or local_storage")
	require.NotContains(t, err.Error(), tmpDir) // no paths in error
}

func TestDetectSessionStorageUnparsableThenValid(t *testing.T) {
	tmpDir := t.TempDir()

	// First dir has unparsable package.json
	badDir := filepath.Join(tmpDir, "bad")
	require.NoError(t, os.Mkdir(badDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(badDir, "package.json"), []byte(`{ not valid json`), 0o644))

	// Second dir has valid package.json with ssr
	goodDir := filepath.Join(tmpDir, "good")
	require.NoError(t, os.Mkdir(goodDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(goodDir, "package.json"), []byte(`{
		"devDependencies": {
			"@supabase/auth-helpers-nextjs": "^0.10.0"
		}
	}`), 0o644))

	storage, err := personas.DetectSessionStorage([]string{badDir, goodDir})
	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, storage)
}

func TestDetectSessionStorageAuthHelpersVariants(t *testing.T) {
	testCases := []struct {
		name string
		deps map[string]string
	}{
		{"nextjs", map[string]string{"@supabase/auth-helpers-nextjs": "^0.10.0"}},
		{"sveltekit", map[string]string{"@supabase/auth-helpers-sveltekit": "^0.10.0"}},
		{"remix", map[string]string{"@supabase/auth-helpers-remix": "^0.10.0"}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			pkgPath := filepath.Join(tmpDir, "package.json")
			depsJSON, _ := json.Marshal(tc.deps)
			require.NoError(t, os.WriteFile(pkgPath, []byte(`{"dependencies":`+string(depsJSON)+`}`), 0o644))

			storage, err := personas.DetectSessionStorage([]string{tmpDir})
			require.NoError(t, err)
			require.Equal(t, personas.StorageCookie, storage)
		})
	}
}

func TestDetectSessionStorageDevDependenciesAlsoCount(t *testing.T) {
	tmpDir := t.TempDir()
	pkgPath := filepath.Join(tmpDir, "package.json")
	require.NoError(t, os.WriteFile(pkgPath, []byte(`{
		"devDependencies": {
			"@supabase/ssr": "^0.5.0"
		}
	}`), 0o644))

	storage, err := personas.DetectSessionStorage([]string{tmpDir})
	require.NoError(t, err)
	require.Equal(t, personas.StorageCookie, storage)
}

func TestBuildSessionBundleMatchesTheRealSSRLibrary(t *testing.T) {
	// Read the vector file produced by the real @supabase/ssr library
	vectorPath := filepath.Join("testdata", "ssr_cookie_vectors.json")
	data, err := os.ReadFile(vectorPath)
	require.NoError(t, err)

	var vectors struct {
		Key   string `json:"key"`
		Cases []struct {
			Name    string `json:"name"`
			Session string `json:"session"`
			Cookies []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"cookies"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(data, &vectors))

	// Verify the key matches what we expect
	require.Equal(t, "sb-abcdefghijklmnopqrst-auth-token", vectors.Key)

	base := "https://abcdefghijklmnopqrst.supabase.co"

	for _, tc := range vectors.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			bundle, err := personas.BuildSessionBundle(base, personas.StorageCookie, []byte(tc.Session))
			require.NoError(t, err)
			require.Equal(t, personas.StorageCookie, bundle.Storage)

			require.Len(t, bundle.Items, len(tc.Cookies), "cookie count mismatch for case %s", tc.Name)

			for i, expected := range tc.Cookies {
				actual := bundle.Items[i]
				require.Equal(t, expected.Name, actual.Name, "cookie %d name mismatch for case %s", i, tc.Name)
				require.Equal(t, expected.Value, actual.Value, "cookie %d value mismatch for case %s", i, tc.Name)
				require.Equal(t, personas.StorageCookie, actual.Kind)
			}
		})
	}
}
