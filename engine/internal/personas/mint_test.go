package personas_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func TestMintSignInSendsRedirectToAndReturnsCodeAndLinkWhenHostMatches(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/admin/generate_link", r.URL.Path)
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "Bearer branch-service-key", r.Header.Get("Authorization"))
		require.Equal(t, "branch-service-key", r.Header.Get("apikey"))

		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "magiclink", body["type"])
		require.Equal(t, "user@example.test", body["email"])
		require.Equal(t, "http://127.0.0.1:46000", body["redirect_to"])

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"action_link":"https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=http%3A%2F%2F127.0.0.1%3A46000","email_otp":"482913"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	minted, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.Equal(t, "482913", minted.Code)
	require.Equal(t, "https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=http%3A%2F%2F127.0.0.1%3A46000", minted.Link)
	require.False(t, minted.LinkRefused)
}

func TestMintSignInWithholdsLinkWhenRedirectToHostMismatches(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/admin/generate_link", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Link points to production (posthouse.dev) instead of the test environment
		_, _ = w.Write([]byte(`{"action_link":"https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=https%3A%2F%2Fposthouse.dev","email_otp":"482913"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	minted, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.Equal(t, "482913", minted.Code)
	require.Empty(t, minted.Link)
	require.True(t, minted.LinkRefused)
}

func TestMintSignInRefusedLinkAndNoCodeReturnsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/admin/generate_link", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Link refused (wrong host) AND no code
		_, _ = w.Write([]byte(`{"action_link":"https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=https%3A%2F%2Fposthouse.dev","email_otp":""}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.Error(t, err)
	require.Contains(t, err.Error(), "the branch's auth made a link that leaves the environment and no code")
}

func TestMintSignInRefusesLinkWhenNoRedirectToParameter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/admin/generate_link", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// action_link has no redirect_to parameter at all
		_, _ = w.Write([]byte(`{"action_link":"https://branch.example.test/auth/v1/verify?token=abc&type=magiclink","email_otp":"482913"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	minted, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.Equal(t, "482913", minted.Code)
	require.Empty(t, minted.Link)
	require.True(t, minted.LinkRefused)
}

func TestMintSignInEmptyOrRelativeRedirectToReturnsErrorNoRequest(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
	}))
	defer server.Close()

	ctx := context.Background()

	// Empty redirectTo
	_, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "a sign in code needs the environment's own address to send the link to")
	require.Equal(t, 0, requestCount, "no request should be made when redirectTo is empty")

	// Relative redirectTo
	_, err = personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "/relative/path")
	require.Error(t, err)
	require.Contains(t, err.Error(), "a sign in code needs the environment's own address to send the link to")
	require.Equal(t, 0, requestCount, "no request should be made when redirectTo is relative")

	// Invalid URL
	_, err = personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "not-a-url")
	require.Error(t, err)
	require.Contains(t, err.Error(), "a sign in code needs the environment's own address to send the link to")
	require.Equal(t, 0, requestCount, "no request should be made when redirectTo is invalid")

	// Missing scheme
	_, err = personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "127.0.0.1:46000")
	require.Error(t, err)
	require.Contains(t, err.Error(), "a sign in code needs the environment's own address to send the link to")
	require.Equal(t, 0, requestCount, "no request should be made when redirectTo has no scheme")

	// Missing host
	_, err = personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://")
	require.Error(t, err)
	require.Contains(t, err.Error(), "a sign in code needs the environment's own address to send the link to")
	require.Equal(t, 0, requestCount, "no request should be made when redirectTo has no host")
}

func TestMintSignIn429WithRetryAfterHeaderReturnsRateLimited(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "42")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"msg":"rate limited"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.Error(t, err)

	var rateLimited *personas.RateLimited
	require.True(t, errors.As(err, &rateLimited), "error should be *RateLimited")
	require.Equal(t, 42*time.Second, rateLimited.RetryAfter)
	require.NotContains(t, rateLimited.Error(), "user@example.test")
	require.NotContains(t, rateLimited.Error(), "branch-service-key")
	require.Contains(t, rateLimited.Error(), "retry in 42 seconds")
}

func TestMintSignIn400WithRateLimitErrorCodeReturnsRateLimitedFromBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error_code":"over_email_send_rate_limit","msg":"For security purposes, you can only request this after 57 seconds."}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.Error(t, err)

	var rateLimited *personas.RateLimited
	require.True(t, errors.As(err, &rateLimited), "error should be *RateLimited")
	require.Equal(t, 57*time.Second, rateLimited.RetryAfter)
	require.NotContains(t, rateLimited.Error(), "user@example.test")
	require.NotContains(t, rateLimited.Error(), "branch-service-key")
	require.Contains(t, rateLimited.Error(), "retry in 57 seconds")
}

func TestMintSignIn500EchoingAddressReturnsErrorWithoutAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		email := body["email"].(string)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"msg":"internal error for ` + email + `"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	_, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.Error(t, err)
	require.Contains(t, err.Error(), "HTTP 500")
	require.NotContains(t, err.Error(), "user@example.test")
	require.NotContains(t, err.Error(), "branch-service-key")
}

func TestMintSignInCanaryKeyNeverAppearsInErrors(t *testing.T) {
	canaryKey := "KEY-CANARY-xyz"
	testCases := []struct {
		name       string
		status     int
		body       string
		retryAfter string
	}{
		{"empty redirectTo validation", http.StatusOK, "", ""},
		{"relative redirectTo validation", http.StatusOK, "", ""},
		{"429 with Retry-After", http.StatusTooManyRequests, `{"msg":"rate limited"}`, "42"},
		{"400 with over_email_send_rate_limit", http.StatusBadRequest, `{"error_code":"over_email_send_rate_limit","msg":"For security purposes, you can only request this after 57 seconds."}`, ""},
		{"500 echoing address", http.StatusInternalServerError, `{"msg":"internal error"}`, ""},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			ctx := context.Background()
			var err error
			switch tc.name {
			case "empty redirectTo validation":
				_, err = personas.MintSignIn(ctx, nil, server.URL, secrets.New(canaryKey), "user@example.test", "")
			case "relative redirectTo validation":
				_, err = personas.MintSignIn(ctx, nil, server.URL, secrets.New(canaryKey), "user@example.test", "/relative")
			default:
				_, err = personas.MintSignIn(ctx, nil, server.URL, secrets.New(canaryKey), "user@example.test", "http://127.0.0.1:46000")
			}
			require.Error(t, err)
			require.NotContains(t, err.Error(), canaryKey, "canary key %s must not appear in error: %s", canaryKey, err.Error())
		})
	}
}

func TestMintSignInWithholdsLinkWhenOnlyTheHostDiffers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/admin/generate_link", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Same scheme (http), different host (evil.example vs 127.0.0.1:46000)
		_, _ = w.Write([]byte(`{"action_link":"https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=http%3A%2F%2Fevil.example","email_otp":"482913"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	minted, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.Equal(t, "482913", minted.Code)
	require.Empty(t, minted.Link)
	require.True(t, minted.LinkRefused)
}

func TestMintSignInWithholdsLinkWhenOnlyTheSchemeDiffers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/admin/generate_link", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Same host and port, scheme https against http
		_, _ = w.Write([]byte(`{"action_link":"https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=https%3A%2F%2F127.0.0.1%3A46000","email_otp":"482913"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	minted, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.Equal(t, "482913", minted.Code)
	require.Empty(t, minted.Link)
	require.True(t, minted.LinkRefused)
}

func TestMintSignInWithholdsLinkWhenOnlyThePortDiffers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/admin/generate_link", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Same host, different port (46001 against 46000)
		_, _ = w.Write([]byte(`{"action_link":"https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=http%3A%2F%2F127.0.0.1%3A46001","email_otp":"482913"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	minted, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.Equal(t, "482913", minted.Code)
	require.Empty(t, minted.Link)
	require.True(t, minted.LinkRefused)
}

func TestMintSignInHostComparisonIgnoresCase(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/admin/generate_link", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// redirect_to has lowercase localhost, redirectTo has uppercase LOCALHOST
		_, _ = w.Write([]byte(`{"action_link":"https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=http%3A%2F%2Flocalhost%3A46000","email_otp":"482913"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	minted, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://LOCALHOST:46000")
	require.NoError(t, err)
	require.Equal(t, "482913", minted.Code)
	require.Equal(t, "https://branch.example.test/auth/v1/verify?token=abc&type=magiclink&redirect_to=http%3A%2F%2Flocalhost%3A46000", minted.Link)
	require.False(t, minted.LinkRefused)
}

func TestMintSignInRetryAfterIsClampedAndDefaulted(t *testing.T) {
	testCases := []struct {
		name             string
		retryAfterHeader string
		body             string
		expected         time.Duration
	}{
		{"header 9999 clamped to 300s", "9999", `{"msg":"rate limited"}`, 300 * time.Second},
		{"header 0 defaults to 60s", "0", `{"msg":"rate limited"}`, 60 * time.Second},
		{"header 1 gives 1s", "1", `{"msg":"rate limited"}`, 1 * time.Second},
		{"no header, body with 42 seconds", "", `{"msg":"you can only request this after 42 seconds"}`, 42 * time.Second},
		{"no header, no digits in body defaults to 60s", "", `{"msg":"rate limited"}`, 60 * time.Second},
		{"body 5000 seconds clamped to 300s", "", `{"msg":"after 5000 seconds"}`, 300 * time.Second},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.retryAfterHeader != "" {
					w.Header().Set("Retry-After", tc.retryAfterHeader)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			ctx := context.Background()
			_, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
			require.Error(t, err)

			var rateLimited *personas.RateLimited
			require.True(t, errors.As(err, &rateLimited), "error should be *RateLimited")
			require.Equal(t, tc.expected, rateLimited.RetryAfter, "RetryAfter mismatch for %s", tc.name)
		})
	}
}

func TestMintSignInCodeWithoutALinkIsNotARefusedLink(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/auth/v1/admin/generate_link", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// No action_link at all, but a code is present
		_, _ = w.Write([]byte(`{"action_link":"","email_otp":"482913"}`))
	}))
	defer server.Close()

	ctx := context.Background()
	minted, err := personas.MintSignIn(ctx, nil, server.URL, secrets.New("branch-service-key"), "user@example.test", "http://127.0.0.1:46000")
	require.NoError(t, err)
	require.Equal(t, "482913", minted.Code)
	require.Empty(t, minted.Link)
	require.False(t, minted.LinkRefused)
}
