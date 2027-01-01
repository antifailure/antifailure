package personas

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// VerifyCode exchanges a minted sign in code for a session by calling the
// branch's /auth/v1/verify endpoint, the same call the application's verifyOtp
// makes. The response body is returned as raw bytes so the caller can store it
// as a secret.
func VerifyCode(
	ctx context.Context,
	client *http.Client,
	base string,
	publishableKey secrets.Value,
	email, code string,
) ([]byte, error) {
	if client == nil {
		client = airgap.SameOriginClient(airgap.SitePersonas, 20*time.Second, 5)
	}

	endpoint := strings.TrimRight(base, "/") + "/auth/v1/verify"
	payload := map[string]any{
		"type":  "email",
		"email": email,
		"token": code,
	}
	req, err := jsonRequest(http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	req.Header.Set("apikey", publishableKey.Reveal())
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("verifying the sign in code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("reading the branch's answer: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the branch's auth refused the sign in code (HTTP %d)", resp.StatusCode)
	}

	var sessionObj map[string]json.RawMessage
	if err := json.Unmarshal(body, &sessionObj); err != nil {
		return nil, fmt.Errorf("the branch's auth answered with something that is not JSON: %w", err)
	}

	// Validate required fields
	accessToken, hasAccessToken := sessionObj["access_token"]
	refreshToken, hasRefreshToken := sessionObj["refresh_token"]
	_, hasUser := sessionObj["user"]

	if !hasAccessToken || !hasRefreshToken || !hasUser {
		return nil, errors.New("the branch's auth answered with a session the engine does not understand")
	}

	var accessTokenStr, refreshTokenStr string
	if err := json.Unmarshal(accessToken, &accessTokenStr); err != nil || accessTokenStr == "" {
		return nil, errors.New("the branch's auth answered with a session the engine does not understand")
	}
	if err := json.Unmarshal(refreshToken, &refreshTokenStr); err != nil || refreshTokenStr == "" {
		return nil, errors.New("the branch's auth answered with a session the engine does not understand")
	}

	// Add expires_at if missing but expires_in is present
	if _, hasExpiresAt := sessionObj["expires_at"]; !hasExpiresAt {
		if expiresInRaw, hasExpiresIn := sessionObj["expires_in"]; hasExpiresIn {
			var expiresIn float64
			if err := json.Unmarshal(expiresInRaw, &expiresIn); err == nil && expiresIn > 0 {
				expiresAt := time.Now().Unix() + int64(expiresIn)
				sessionObj["expires_at"] = json.RawMessage(fmt.Sprintf("%d", expiresAt))
				// Re-encode preserving all fields
				body, err = json.Marshal(sessionObj)
				if err != nil {
					return nil, fmt.Errorf("re-encoding session with expires_at: %w", err)
				}
			}
		}
	}

	return body, nil
}

// StorageCookie and StorageLocal are the two session storage modes the
// application's auth library uses.
const (
	StorageCookie = "cookie"
	StorageLocal  = "local_storage"
)

// SessionItem is one stored session value, matching the shape @supabase/ssr
// and supabase-js write.
type SessionItem struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

// SessionBundle is the complete session payload the engine writes for a
// persona, either as one localStorage item or as one or more cookies.
type SessionBundle struct {
	Storage string        `json:"storage"`
	Items   []SessionItem `json:"items"`
}

// BuildSessionBundle constructs the SessionBundle the application's auth
// library expects, given the raw session bytes returned by VerifyCode.
func BuildSessionBundle(base, storage string, session []byte) (SessionBundle, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return SessionBundle{}, errors.New("base must be an absolute http or https URL with a host")
	}

	if storage != StorageCookie && storage != StorageLocal {
		return SessionBundle{}, errors.New("storage must be cookie or local_storage")
	}

	// First label of the host (e.g. "abcdefghijklmnopqrst" from
	// "abcdefghijklmnopqrst.supabase.co")
	host := u.Host
	if colon := strings.IndexByte(host, ':'); colon >= 0 {
		host = host[:colon]
	}
	firstLabel := host
	if dot := strings.IndexByte(host, '.'); dot >= 0 {
		firstLabel = host[:dot]
	}
	key := "sb-" + firstLabel + "-auth-token"

	bundle := SessionBundle{Storage: storage}

	if storage == StorageLocal {
		bundle.Items = []SessionItem{
			{Kind: StorageLocal, Name: key, Value: string(session)},
		}
		return bundle, nil
	}

	// StorageCookie: @supabase/ssr format (version 0.6.1, dist/main/cookies.js and
	// dist/main/utils/chunker.js). The library encodes the whole session as
	// base64url, prepends "base64-" ONCE, then splits that string into
	// consecutive pieces of at most 3180 characters. A value <= 3180 chars is
	// one cookie named exactly key; otherwise cookies are key.0, key.1, key.2...
	// and the application joins them in order and strips the single prefix.
	const maxCookieLen = 3180

	encoded := "base64-" + base64.RawURLEncoding.EncodeToString(session)

	if len(encoded) <= maxCookieLen {
		bundle.Items = []SessionItem{
			{Kind: StorageCookie, Name: key, Value: encoded},
		}
		return bundle, nil
	}

	// Split the encoded string (with single prefix) into chunks of maxCookieLen.
	// When chunked, ALL cookies are named key.0, key.1, key.2... (the first
	// cookie is NOT named just key).
	var items []SessionItem
	chunkIndex := 0
	for i := 0; i < len(encoded); i += maxCookieLen {
		end := i + maxCookieLen
		if end > len(encoded) {
			end = len(encoded)
		}
		chunk := encoded[i:end]
		name := fmt.Sprintf("%s.%d", key, chunkIndex)
		chunkIndex++
		items = append(items, SessionItem{
			Kind:  StorageCookie,
			Name:  name,
			Value: chunk,
		})
	}
	bundle.Items = items
	return bundle, nil
}

// sessionLibraries are the packages that decide where an application keeps a session,
// and whether that is a cookie.
var sessionLibraries = map[string]string{
	"@supabase/ssr":                    StorageCookie,
	"@supabase/auth-helpers-nextjs":    StorageCookie,
	"@supabase/auth-helpers-sveltekit": StorageCookie,
	"@supabase/auth-helpers-remix":     StorageCookie,
	"@supabase/supabase-js":            StorageLocal,
}

// SessionLibraries is what a package.json says of where a session is kept: the names
// of those of its packages that decide it, sorted.
func SessionLibraries(packageJSON []byte) ([]string, error) {
	var pkg struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(packageJSON, &pkg); err != nil {
		return nil, err
	}
	names := []string{}
	for name := range sessionLibraries {
		_, dep := pkg.Dependencies[name]
		if _, dev := pkg.DevDependencies[name]; dep || dev {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// DetectSessionStorage inspects package.json files in the given directories
// to determine which Supabase auth library the application uses, and returns
// the corresponding storage mode.
func DetectSessionStorage(dirs []string) (string, error) {
	hasSupabaseJS := false

	for _, dir := range dirs {
		pkgPath := filepath.Join(dir, "package.json")
		data, err := os.ReadFile(pkgPath)
		if err != nil {
			// Missing or unreadable package.json is ignored
			continue
		}

		names, err := SessionLibraries(data)
		if err != nil {
			// Unparsable package.json is ignored
			continue
		}
		for _, name := range names {
			if sessionLibraries[name] == StorageCookie {
				return StorageCookie, nil
			}
			hasSupabaseJS = true
		}
	}

	if hasSupabaseJS {
		return StorageLocal, nil
	}

	return "", errors.New("the library the application stores its session with could not be told; the persona's session_storage must be set to cookie or local_storage")
}
