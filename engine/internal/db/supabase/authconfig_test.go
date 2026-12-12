package supabase

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const (
	authCfgProject      = "proj"
	authCfgDefaultRow   = "default-row"
	authCfgEnvBranchID  = "br-env"
	authCfgEnvBranchRef = "abcdefghijklmnopqrst"
)

// authCfgRow is one branch of the fake project for auth config tests.
type authCfgRow struct {
	ID         string
	Name       string
	Ref        string
	Default    bool
	Persistent bool
	GitBranch  string
	Created    time.Time
}

func (r authCfgRow) listing() map[string]any {
	return map[string]any{
		"id":                     r.ID,
		"name":                   r.Name,
		"project_ref":            r.Ref,
		"parent_project_ref":     authCfgProject,
		"is_default":             r.Default,
		"persistent":             r.Persistent,
		"with_data":              false,
		"git_branch":             r.GitBranch,
		"status":                 "FUNCTIONS_DEPLOYED",
		"preview_project_status": "ACTIVE_HEALTHY",
		"created_at":             r.Created.UTC().Format(time.RFC3339),
	}
}

// authCfgAPI is a fake Supabase Management API for auth config tests.
// It holds a stateful config that starts as an INHERITED production config
// and validates field types like the real API.
type authCfgAPI struct {
	mu               sync.Mutex
	rows             []authCfgRow
	calls            []string
	detail404        map[string]bool
	patch429         bool
	readBack500      bool
	patchError       string
	customDetails    map[string]map[string]any
	patchBodies      []map[string]any
	lastPatchBody    map[string]any
	readBackBody     map[string]any
	failPatchWithKey string
	ignoreMailPatch  bool

	// Internal config state, starts as inherited production config.
	cfg map[string]any
}

func newAuthCfgAPI(t *testing.T) (*authCfgAPI, *Provider) {
	t.Helper()
	f := &authCfgAPI{
		detail404:        map[string]bool{},
		readBack500:      false,
		customDetails:    map[string]map[string]any{},
		patchBodies:      []map[string]any{},
		lastPatchBody:    map[string]any{},
		readBackBody:     nil, // nil means use internal cfg
		failPatchWithKey: "",
		ignoreMailPatch:  false,
		cfg: map[string]any{
			"site_url":               "https://prod.example.test",
			"uri_allow_list":         "https://prod.example.test/**",
			"smtp_host":              "smtp.prod-mail.example.test",
			"smtp_port":              "465",
			"smtp_user":              "CANARY-SMTP-USER",
			"smtp_pass":              "CANARY-SMTP-PASS",
			"smtp_admin_email":       "ops@prod.example.test",
			"rate_limit_email_sent":  float64(100),
			"external_email_enabled": true,
			"mailer_autoconfirm":     false,
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	p, err := New(Options{
		BaseURL:    srv.URL,
		Token:      secrets.New("sbp_test"),
		ProjectRef: authCfgProject,
		Clock:      clock.NewFake(time.Now()),
		Version:    17,
	})
	require.NoError(t, err)
	p.client.Sleep = func(context.Context, time.Duration) error { return nil }
	p.client.PollInterval = time.Millisecond
	p.client.PollTimeout = 10 * time.Second
	p.client.VisibleTimeout = 10 * time.Second
	return f, p
}

func (f *authCfgAPI) handle(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)

	answer := func(code int, v any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	message := func(code int, text string) { answer(code, map[string]string{"message": text}) }

	branchesPath := "/projects/" + authCfgProject + "/branches"
	branchDetailPrefix := "/branches/"
	configAuthPrefix := "/projects/" + authCfgEnvBranchRef + "/config/auth"
	parentConfigAuthPrefix := "/projects/" + authCfgProject + "/config/auth"

	switch {
	case r.Method == http.MethodGet && r.URL.Path == branchesPath:
		out := make([]map[string]any, 0, len(f.rows))
		for _, row := range f.rows {
			out = append(out, row.listing())
		}
		answer(http.StatusOK, out)

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, branchDetailPrefix):
		id := strings.TrimPrefix(r.URL.Path, branchDetailPrefix)
		if f.detail404[id] {
			message(http.StatusNotFound, "Not Found")
			return
		}
		if detail, ok := f.customDetails[id]; ok {
			answer(http.StatusOK, detail)
			return
		}
		var row *authCfgRow
		for i := range f.rows {
			if f.rows[i].ID == id {
				row = &f.rows[i]
				break
			}
		}
		if row == nil {
			message(http.StatusNotFound, "Not Found")
			return
		}
		detail := map[string]any{
			"ref":              row.Ref,
			"status":           "ACTIVE_HEALTHY",
			"db_host":          "db." + row.Ref + ".supabase.co",
			"db_port":          5432,
			"postgres_version": "17",
			"postgres_engine":  "17",
		}
		if !row.Default {
			detail["db_user"], detail["db_pass"] = "postgres", "branch-password"
		}
		answer(http.StatusOK, detail)

	case r.Method == http.MethodPatch && r.URL.Path == configAuthPrefix:
		if f.patch429 {
			f.patch429 = false
			message(http.StatusTooManyRequests, "rate limited")
			return
		}
		if f.patchError != "" {
			message(http.StatusBadRequest, f.patchError)
			return
		}

		// Record the PATCH body for assertions (even if it will fail).
		if body != nil {
			patchBody := make(map[string]any)
			for k, v := range body {
				patchBody[k] = v
			}
			f.patchBodies = append(f.patchBodies, patchBody)
			f.lastPatchBody = patchBody
		}

		if f.failPatchWithKey != "" && body != nil {
			if _, ok := body[f.failPatchWithKey]; ok {
				message(http.StatusBadRequest, "boom")
				return
			}
		}

		// Validate field types like the real API.
		for k, v := range body {
			switch k {
			case "site_url", "uri_allow_list", "smtp_host", "smtp_port", "smtp_user", "smtp_pass", "smtp_admin_email", "smtp_sender_name":
				if v != nil {
					if _, ok := v.(string); !ok {
						message(http.StatusBadRequest, k+": Invalid input: expected string, received "+typeName(v))
						return
					}
				}
			case "smtp_max_frequency", "rate_limit_email_sent":
				if v != nil {
					switch vt := v.(type) {
					case float64:
						if vt != float64(int64(vt)) {
							message(http.StatusBadRequest, k+": Invalid input: expected integer, received float")
							return
						}
					case int, int64:
						// ok
					default:
						message(http.StatusBadRequest, k+": Invalid input: expected number, received "+typeName(v))
						return
					}
				}
			case "external_email_enabled", "mailer_autoconfirm":
				if v != nil {
					if _, ok := v.(bool); !ok {
						message(http.StatusBadRequest, k+": Invalid input: expected boolean, received "+typeName(v))
						return
					}
				}
			}
		}

		// Apply the patch to internal config, unless ignoreMailPatch is set.
		// Special behavior: if the resulting smtp_user is empty/absent after merge,
		// delete all custom SMTP fields and set rate_limit_email_sent to 2.
		// If the request contained rate_limit_email_sent or smtp_sender_name while
		// the resulting smtp_user is empty, answer 401 and apply nothing.
		if body != nil && (!f.ignoreMailPatch || !isMailPatch(body)) {
			// Check if request contains rate_limit_email_sent or smtp_sender_name
			hasRateLimit := false
			hasSenderName := false
			if _, ok := body["rate_limit_email_sent"]; ok {
				hasRateLimit = true
			}
			if _, ok := body["smtp_sender_name"]; ok {
				hasSenderName = true
			}

			// Apply the merge to a temporary copy to check resulting smtp_user
			tmpCfg := make(map[string]any)
			for k, v := range f.cfg {
				tmpCfg[k] = v
			}
			for k, v := range body {
				if v == nil {
					delete(tmpCfg, k)
				} else {
					tmpCfg[k] = v
				}
			}

			// Check resulting smtp_user
			smtpUserVal, hasUser := tmpCfg["smtp_user"]
			userIsEmpty := !hasUser || (smtpUserVal == "") || (smtpUserVal == nil)

			if userIsEmpty && (hasRateLimit || hasSenderName) {
				message(http.StatusUnauthorized, "Custom SMTP required to configure SMTP_SENDER_NAME or RATE_LIMIT_EMAIL_SENT. Missing SMTP_USER fields.")
				return
			}

			// Apply to real config
			for k, v := range body {
				if v == nil {
					delete(f.cfg, k)
				} else {
					f.cfg[k] = v
				}
			}

			// If resulting smtp_user is empty/absent, clear all custom SMTP fields
			smtpUserVal2, hasUser2 := f.cfg["smtp_user"]
			userIsEmpty2 := !hasUser2 || (smtpUserVal2 == "") || (smtpUserVal2 == nil)
			if userIsEmpty2 {
				delete(f.cfg, "smtp_host")
				delete(f.cfg, "smtp_port")
				delete(f.cfg, "smtp_user")
				delete(f.cfg, "smtp_pass")
				delete(f.cfg, "smtp_admin_email")
				delete(f.cfg, "smtp_sender_name")
				f.cfg["rate_limit_email_sent"] = float64(2)
			}
		}

		// Echo back the merged config for read-back verification.
		resp := make(map[string]any)
		for k, v := range f.cfg {
			resp[k] = v
		}
		answer(http.StatusOK, resp)

	case r.Method == http.MethodGet && r.URL.Path == configAuthPrefix:
		if f.readBack500 {
			message(http.StatusInternalServerError, "internal server error")
			return
		}
		// If readBackBody is set (non-nil), use it as override.
		if f.readBackBody != nil {
			resp := make(map[string]any)
			for k, v := range f.readBackBody {
				resp[k] = v
			}
			answer(http.StatusOK, resp)
			return
		}
		// Otherwise return internal cfg. When custom SMTP is cleared (no smtp_host),
		// return smtp_port as JSON null to match live API behavior.
		resp := make(map[string]any)
		for k, v := range f.cfg {
			resp[k] = v
		}
		// If smtp_host is absent (custom SMTP cleared), ensure smtp_port is null
		if _, hasHost := f.cfg["smtp_host"]; !hasHost {
			resp["smtp_port"] = nil // JSON null
		}
		answer(http.StatusOK, resp)

	case r.Method == http.MethodPatch && r.URL.Path == parentConfigAuthPrefix:
		// This should NEVER be called. If it is, the test will fail by assertion.
		answer(http.StatusOK, body)

	case r.Method == http.MethodGet && r.URL.Path == parentConfigAuthPrefix:
		answer(http.StatusOK, map[string]any{
			"site_url":       "https://posthouse.dev",
			"uri_allow_list": "https://posthouse.dev/**",
		})

	default:
		message(http.StatusNotFound, "Not Found")
	}
}

func typeName(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case float64:
		return "number"
	case int, int64:
		return "number"
	case bool:
		return "boolean"
	default:
		return "unknown"
	}
}

func isMailPatch(body map[string]any) bool {
	mailKeys := map[string]bool{
		"smtp_host":             true,
		"smtp_port":             true,
		"smtp_user":             true,
		"smtp_pass":             true,
		"rate_limit_email_sent": true,
	}
	for k := range body {
		if mailKeys[k] {
			return true
		}
	}
	return false
}

func (f *authCfgAPI) seed(rows ...authCfgRow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range rows {
		if row.Created.IsZero() {
			row.Created = time.Now()
		}
		f.rows = append(f.rows, row)
	}
}

func (f *authCfgAPI) recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

func (f *authCfgAPI) patches() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "PATCH ") {
			out = append(out, c)
		}
	}
	return out
}

// patchBodiesRecorded returns the recorded PATCH bodies for assertion.
func (f *authCfgAPI) patchBodiesRecorded() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]map[string]any, len(f.patchBodies))
	copy(out, f.patchBodies)
	return out
}

func (f *authCfgAPI) anyCallTo(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.Contains(c, path) {
			return true
		}
	}
	return false
}

func authCfgProduction(name string) authCfgRow {
	return authCfgRow{ID: authCfgDefaultRow, Name: name, Ref: authCfgProject, Default: true}
}

func authCfgEnvBranch(name string) authCfgRow {
	return authCfgRow{ID: authCfgEnvBranchID, Name: name, Ref: authCfgEnvBranchRef, Persistent: true}
}

func authCfgGolden(name string) authCfgRow {
	return authCfgRow{ID: "br-golden", Name: name, Ref: "goldenbranchrefabcde", Persistent: true}
}

func TestPatchAuthSite_HappyPath(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.NoError(t, err)
	require.False(t, f.anyCallTo("/projects/"+authCfgProject+"/config/auth"), "PATCH must go to branch ref, never parent")
	require.True(t, f.anyCallTo("/projects/"+authCfgEnvBranchRef+"/config/auth"), "PATCH must go to branch project ref")
	patches := f.patches()
	require.Len(t, patches, 2, "exactly 2 PATCH: mail first, then site")
	require.Equal(t, "PATCH /projects/"+authCfgEnvBranchRef+"/config/auth", patches[0])
	require.Equal(t, "PATCH /projects/"+authCfgEnvBranchRef+"/config/auth", patches[1])

	// Verify final config state: custom SMTP cleared, built-in mailer active
	f.mu.Lock()
	require.NotContains(t, f.cfg, "smtp_host", "smtp_host should be absent after clearing")
	require.NotContains(t, f.cfg, "smtp_port", "smtp_port should be absent after clearing")
	require.NotContains(t, f.cfg, "smtp_user", "smtp_user should be absent after clearing")
	require.NotContains(t, f.cfg, "smtp_pass", "smtp_pass should be absent after clearing")
	require.NotContains(t, f.cfg, "smtp_admin_email", "smtp_admin_email should be absent after clearing")
	require.NotContains(t, f.cfg, "smtp_sender_name", "smtp_sender_name should be absent after clearing")
	require.Equal(t, float64(2), f.cfg["rate_limit_email_sent"], "rate_limit_email_sent should be 2 (built-in mailer)")
	require.Equal(t, "http://127.0.0.1:46000", f.cfg["site_url"])
	require.Equal(t, "http://127.0.0.1:46000/**", f.cfg["uri_allow_list"])
	f.mu.Unlock()

	// What the API reports now: host absent, port JSON null, user and pass absent.
	var cfg AuthConfigResponse
	require.NoError(t, p.client.do(context.Background(), http.MethodGet, "/projects/"+authCfgEnvBranchRef+"/config/auth", nil, &cfg))
	require.Nil(t, cfg.SMTPHost, "smtp_host absent after clearing")
	require.Nil(t, cfg.SMTPPort, "smtp_port reads back as JSON null after clearing")
	require.Nil(t, cfg.SMTPUser, "smtp_user absent after clearing")
	require.Nil(t, cfg.SMTPPass, "smtp_pass absent after clearing")
	require.Equal(t, float64(2), cfg.RateLimitEmailSent, "built-in mailer limit of 2 per hour")
	require.Equal(t, "http://127.0.0.1:46000", cfg.SiteURL)
}

func TestPatchAuthSite_PatchBodyAsserted(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.NoError(t, err)
	bodies := f.patchBodiesRecorded()
	require.Len(t, bodies, 2)
	// First PATCH: mail fields only. rate_limit_email_sent must NOT be present.
	require.Equal(t, map[string]any{
		"smtp_host": "127.0.0.1",
		"smtp_port": "1",
		"smtp_user": "",
		"smtp_pass": "",
	}, bodies[0])
	require.NotContains(t, bodies[0], "rate_limit_email_sent", "mail PATCH must not contain rate_limit_email_sent")
	// Second PATCH: site fields only.
	require.Equal(t, map[string]any{
		"site_url":       "http://127.0.0.1:46000",
		"uri_allow_list": "http://127.0.0.1:46000/**",
	}, bodies[1])
}

func TestPatchAuthSite_PatchBodyTrailingSlashNormalized(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000/")

	require.NoError(t, err)
	bodies := f.patchBodiesRecorded()
	require.Len(t, bodies, 2)
	require.NotContains(t, bodies[0], "rate_limit_email_sent", "mail PATCH must not contain rate_limit_email_sent")
	require.Equal(t, map[string]any{
		"site_url":       "http://127.0.0.1:46000/",
		"uri_allow_list": "http://127.0.0.1:46000/**",
	}, bodies[1])
}

func TestPatchAuthSite_BranchIDIsDefaultRow_ReturnsAFDB048(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(authCfgProduction(PrefixEnv + "env_1"))

	err := p.client.PatchAuthSite(context.Background(), authCfgDefaultRow, "http://127.0.0.1:46000")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Equal(t, 0, len(f.patches()), "zero PATCH when branch is default row")
}

func TestPatchAuthSite_BranchIDEqualsProjectRef_ReturnsAFDB048(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(authCfgProduction("main"))

	err := p.client.PatchAuthSite(context.Background(), authCfgProject, "http://127.0.0.1:46000")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Equal(t, 0, len(f.recorded()), "zero requests of any kind when branchID equals project ref")
}

func TestPatchAuthSite_DetailRefIsParent_ReturnsAFDB048(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.mu.Lock()
	for i := range f.rows {
		if f.rows[i].ID == authCfgEnvBranchID {
			f.rows[i].Ref = authCfgProject
		}
	}
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Equal(t, 0, len(f.patches()), "zero PATCH when detail ref is parent")
}

func TestPatchAuthSite_BranchIDNotInListing_ReturnsError(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(authCfgProduction("main"))
	f.customDetails["nonexistent"] = map[string]any{
		"ref":              "abcdefghijklmnopqrst",
		"status":           "ACTIVE_HEALTHY",
		"db_host":          "db.abcdefghijklmnopqrst.supabase.co",
		"db_port":          5432,
		"postgres_version": "17",
		"postgres_engine":  "17",
		"db_user":          "postgres",
		"db_pass":          "branch-password",
	}

	err := p.client.PatchAuthSite(context.Background(), "nonexistent", "http://127.0.0.1:46000")

	require.Error(t, err)
	require.Contains(t, err.Error(), "branch not found in listing")
	require.Equal(t, 0, len(f.patches()), "zero PATCH when branch not in listing")
}

func TestPatchAuthSite_GoldenBranchRefused(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgGolden(PrefixGolden+"gv_1"),
	)

	err := p.client.PatchAuthSite(context.Background(), "br-golden", "http://127.0.0.1:46000")

	require.Error(t, err)
	require.Contains(t, err.Error(), "only an environment branch may have its auth configured")
	require.Equal(t, 0, len(f.patches()), "zero PATCH when target is a golden branch")
}

func TestPatchAuthSite_InvalidSiteURL_ReturnsError(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	invalidURLs := []string{
		"javascript:alert(1)",
		"/relative",
		"http://",
		"http://u:p@h.example",
		"https://example.com?query=1",
		"https://example.com#fragment",
		"ftp://example.com",
	}
	for _, u := range invalidURLs {
		err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, u)
		require.Error(t, err, "URL %q should be rejected", u)
		require.Equal(t, 0, len(f.recorded()), "zero requests for invalid URL %q", u)
		f.calls = nil
	}
}

func TestPatchAuthSite_ReadBackDifferentSiteURL_ReturnsError(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.mu.Lock()
	f.readBackBody = map[string]any{
		"site_url":       "https://different.example.com",
		"uri_allow_list": "https://different.example.com/**",
		"smtp_host":      "127.0.0.1",
		"smtp_port":      "1",
		"smtp_user":      "",
		"smtp_pass":      "",
	}
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.Error(t, err)
	require.Contains(t, err.Error(), "the branch's auth did not keep the site URL")
	require.Len(t, f.patches(), 2, "mail patch + site patch both sent before read-back")
}

func TestPatchAuthSite_RetryOn429(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.patch429 = true // first PATCH returns 429, second succeeds

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.NoError(t, err)
	patches := f.patches()
	require.Len(t, patches, 3, "mail PATCH retried after 429 (2) + site PATCH (1)")
}

func TestPatchAuthSite_ErrorDoesNotContainSecrets(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.patchError = "invalid config: site_url=http://127.0.0.1:46000"

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.Error(t, err)
	errStr := err.Error()
	require.NotContains(t, errStr, "sbp_test", "error must not contain the token")
}

// TestPatchAuthSite_DefaultFlagAloneRefuses tests that a listing row flagged
// is_default true whose branch detail answers a DIFFERENT 20 letter ref (not
// production's) must still be refused with AF-DB-048 and zero PATCH.
// Production is recognised by the default flag as well as by the ref; either sign is enough.
func TestPatchAuthSite_DefaultFlagAloneRefuses(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(authCfgRow{
		ID:         "br-default-other",
		Name:       PrefixEnv + "env_1",
		Ref:        "differentrefabcdefgh",
		Default:    true,
		Persistent: true,
	})
	f.customDetails["br-default-other"] = map[string]any{
		"ref":              "differentrefabcdefgh",
		"status":           "ACTIVE_HEALTHY",
		"db_host":          "db.differentrefabcdefgh.supabase.co",
		"db_port":          5432,
		"postgres_version": "17",
		"postgres_engine":  "17",
		"db_user":          "postgres",
		"db_pass":          "branch-password",
	}

	err := p.client.PatchAuthSite(context.Background(), "br-default-other", "http://127.0.0.1:46000")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
	require.Equal(t, 0, len(f.patches()), "zero PATCH when listing row has is_default=true")
}

// TestPatchAuthSite_DetailRefShapeRefused tests that a branch whose detail
// answers a ref that is not shaped like a project reference (for example
// "NOT-A-REF" or 19 letters) must be refused with zero PATCH.
func TestPatchAuthSite_DetailRefShapeRefused(t *testing.T) {
	testCases := []struct {
		name string
		ref  string
	}{
		{"NOT-A-REF", "NOT-A-REF"},
		{"19 letters", "abcdefghijklmnopqrs"},
		{"21 letters", "abcdefghijklmnopqrstu"},
		{"uppercase", "ABCDEFGHIJKLMNOPQRST"},
		{"with digits", "abcdefghijklmnopqr12"},
		{"with dash", "abcdefghijklmnopq-rs"},
		{"empty", ""},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f, p := newAuthCfgAPI(t)
			f.seed(
				authCfgProduction("main"),
				authCfgEnvBranch(PrefixEnv+"x"),
			)
			f.customDetails[authCfgEnvBranchID] = map[string]any{
				"ref":              tc.ref,
				"status":           "ACTIVE_HEALTHY",
				"db_host":          "db." + tc.ref + ".supabase.co",
				"db_port":          5432,
				"postgres_version": "17",
				"postgres_engine":  "17",
				"db_user":          "postgres",
				"db_pass":          "branch-password",
			}

			err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

			require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048), "ref %q should be refused with AFDB048", tc.ref)
			require.Equal(t, 0, len(f.patches()), "zero PATCH when detail ref shape is invalid for %q", tc.ref)
		})
	}
}

// TestPatchAuthSite_RowRefMismatchRefused tests that a listing row whose
// project_ref differs from the ref in the branch's detail must be refused
// with zero PATCH.
func TestPatchAuthSite_RowRefMismatchRefused(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(authCfgRow{
		ID:         "br-mismatch",
		Name:       PrefixEnv + "env_1",
		Ref:        "rowrefabcdefghijklmn",
		Default:    false,
		Persistent: true,
	})
	f.customDetails["br-mismatch"] = map[string]any{
		"ref":              "detailrefabcdefghijk",
		"status":           "ACTIVE_HEALTHY",
		"db_host":          "db.detailrefabcdefghijk.supabase.co",
		"db_port":          5432,
		"postgres_version": "17",
		"postgres_engine":  "17",
		"db_user":          "postgres",
		"db_pass":          "branch-password",
	}

	err := p.client.PatchAuthSite(context.Background(), "br-mismatch", "http://127.0.0.1:46000")

	require.Error(t, err)
	require.Contains(t, err.Error(), "branch project ref does not match detail ref")
	require.Equal(t, 0, len(f.patches()), "zero PATCH when row project_ref != detail ref")
}

// TestPatchAuthSite_ReadBack500ReturnsError tests that a GET after the PATCH
// that answers 500 for every attempt must return an error (not nil).
func TestPatchAuthSite_ReadBack500ReturnsError(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.mu.Lock()
	f.readBack500 = true
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.Error(t, err)
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB050))
	require.Contains(t, err.Error(), "the mail settings could not be read back")
	require.Len(t, f.patches(), 1, "only mail PATCH sent before read-back 500")
}

func TestConfigureAuthSite_CallsClient(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	b := provider.Branch{EnvID: "env_1", ProviderRef: authCfgEnvBranchID}
	err := p.ConfigureAuthSite(context.Background(), b, "http://127.0.0.1:46000")

	require.NoError(t, err)
	require.True(t, f.anyCallTo("/projects/"+authCfgEnvBranchRef+"/config/auth"))
}

// TestPatchAuthSite_MailPatchRefused returns AFDB050 when the mail PATCH
// gets a 400 (failPatchWithKey "smtp_host").
func TestPatchAuthSite_MailPatchRefused(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.failPatchWithKey = "smtp_host"

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB050))
	require.Contains(t, err.Error(), "the mail settings were refused")
	require.Len(t, f.patches(), 1, "exactly 1 PATCH attempt (mail), no retry on 400")
	bodies := f.patchBodiesRecorded()
	require.Len(t, bodies, 1)
	// Verify it was a mail patch, not a site patch.
	require.Contains(t, bodies[0], "smtp_host")
	require.NotContains(t, bodies[0], "site_url")
	require.NotContains(t, bodies[0], "rate_limit_email_sent", "mail PATCH must not contain rate_limit_email_sent")
}

// TestPatchAuthSite_ReadBackShowsProductionSMTP returns AFDB050 when the
// mail PATCH succeeds but read-back shows production SMTP (ignoreMailPatch).
func TestPatchAuthSite_ReadBackShowsProductionSMTP(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.ignoreMailPatch = true

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB050))
	require.Contains(t, err.Error(), "the host field still held a mail provider")
	require.Len(t, f.patches(), 1, "only mail PATCH sent, no site PATCH")
}

// TestPatchAuthSite_ReadBackRequestFails returns AFDB050 when the GET after
// mail PATCH fails (readBack500).
func TestPatchAuthSite_ReadBackRequestFails(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.readBack500 = true

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB050))
	require.Contains(t, err.Error(), "the mail settings could not be read back")
	require.Len(t, f.patches(), 1, "only mail PATCH sent before read-back 500")
}

// TestPatchAuthSite_NoSMTPOnParent tests that when the parent has no SMTP
// configured (cfg without smtp_* keys), the flow succeeds.
func TestPatchAuthSite_NoSMTPOnParent(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	// Remove SMTP keys from internal cfg to simulate no SMTP on parent.
	f.mu.Lock()
	delete(f.cfg, "smtp_host")
	delete(f.cfg, "smtp_port")
	delete(f.cfg, "smtp_user")
	delete(f.cfg, "smtp_pass")
	delete(f.cfg, "smtp_admin_email")
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.NoError(t, err)
	require.Len(t, f.patches(), 2, "both PATCHes sent")
}

// TestPatchAuthSite_SitePatchFailsMailAlreadyNeutralized tests that when the
// site PATCH fails but mail PATCH succeeded, the error is plain (not AFDB050)
// and the custom SMTP block is already cleared.
func TestPatchAuthSite_SitePatchFailsMailAlreadyNeutralized(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.failPatchWithKey = "site_url"

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.Error(t, err)
	require.NotContains(t, err.Error(), "AFDB050", "error must not be AFDB050")
	require.Len(t, f.patches(), 2, "mail PATCH + site PATCH both attempted")
	// The mail PATCH cleared the custom SMTP block before the site PATCH failed.
	f.mu.Lock()
	require.NotContains(t, f.cfg, "smtp_host")
	require.NotContains(t, f.cfg, "smtp_user")
	require.NotContains(t, f.cfg, "smtp_pass")
	require.Equal(t, float64(2), f.cfg["rate_limit_email_sent"])
	f.mu.Unlock()
}

// TestPatchAuthSite_TypeValidationFalsification tests that sending
// rate_limit_email_sent as a string gets a 400 with the expected message.
func TestPatchAuthSite_TypeValidationFalsification(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	// Directly call do with a string rate_limit_email_sent to bypass the
	// client's PatchAuthSite logic and test the fake's validation.
	path := "/projects/" + authCfgEnvBranchRef + "/config/auth"
	body := map[string]any{"rate_limit_email_sent": "1"}
	err := p.client.do(context.Background(), http.MethodPatch, path, body, nil)

	require.Error(t, err)
	errStr := err.Error()
	require.Contains(t, errStr, "rate_limit_email_sent: Invalid input: expected number, received string")
	require.Contains(t, errStr, "400")
}

// TestPatchAuthSite_CanaryNoSecretsInErrorAfterSuccess verifies that after
// success, no canary values appear in any error text.
func TestPatchAuthSite_CanaryNoSecretsInErrorAfterSuccess(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	require.NoError(t, err)

	// Now force a failure with canaries in read-back to check error text.
	f2, p2 := newAuthCfgAPI(t)
	f2.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f2.mu.Lock()
	f2.readBackBody = map[string]any{
		"site_url":       "http://127.0.0.1:46000",
		"uri_allow_list": "http://127.0.0.1:46000/**",
		"smtp_host":      "smtp.prod-mail.example.test",
		"smtp_port":      "465",
		"smtp_user":      "CANARY-SMTP-USER",
		"smtp_pass":      "CANARY-SMTP-PASS",
	}
	f2.mu.Unlock()

	err2 := p2.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	require.Error(t, err2)
	errStr := err2.Error()
	require.NotContains(t, errStr, "CANARY-SMTP-USER", "canary user must not appear in error")
	require.NotContains(t, errStr, "CANARY-SMTP-PASS", "canary pass must not appear in error")
	require.NotContains(t, errStr, "smtp.prod-mail.example.test", "prod host must not appear in error")
	require.NotContains(t, errStr, "sbp_test", "token must not appear in error")

	// Verify no canary in recorded calls.
	calls := f2.recorded()
	for _, c := range calls {
		require.NotContains(t, c, "CANARY-SMTP-USER")
		require.NotContains(t, c, "CANARY-SMTP-PASS")
		require.NotContains(t, c, "smtp.prod-mail.example.test")
		require.NotContains(t, c, "sbp_test")
	}
}

// TestPatchAuthSite_CanaryNoSecretsInErrorAfterMailPatchRefused verifies no
// canary in error when mail PATCH is refused.
func TestPatchAuthSite_CanaryNoSecretsInErrorAfterMailPatchRefused(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.failPatchWithKey = "smtp_host"

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB050))
	errStr := err.Error()
	require.NotContains(t, errStr, "CANARY-SMTP-USER")
	require.NotContains(t, errStr, "CANARY-SMTP-PASS")
	require.NotContains(t, errStr, "smtp.prod-mail.example.test")
	require.NotContains(t, errStr, "sbp_test")
}

// TestPatchAuthSite_CanaryNoSecretsInErrorAfterReadBackFails verifies no
// canary in error when read-back request fails.
func TestPatchAuthSite_CanaryNoSecretsInErrorAfterReadBackFails(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.readBack500 = true

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB050))
	errStr := err.Error()
	require.NotContains(t, errStr, "CANARY-SMTP-USER")
	require.NotContains(t, errStr, "CANARY-SMTP-PASS")
	require.NotContains(t, errStr, "smtp.prod-mail.example.test")
	require.NotContains(t, errStr, "sbp_test")
}

// TestPatchAuthSite_CanaryNoSecretsInErrorAfterSitePatchFails verifies no
// canary in error when site PATCH fails.
func TestPatchAuthSite_CanaryNoSecretsInErrorAfterSitePatchFails(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.failPatchWithKey = "site_url"

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	require.Error(t, err)
	errStr := err.Error()
	require.NotContains(t, errStr, "CANARY-SMTP-USER")
	require.NotContains(t, errStr, "CANARY-SMTP-PASS")
	require.NotContains(t, errStr, "smtp.prod-mail.example.test")
	require.NotContains(t, errStr, "sbp_test")
}

// TestPatchAuthSite_ZeroRequestsForParentAndDefaultBranch asserts that for
// branchID == parent ref and for the default row, zero PATCH and zero
// requests to /projects/proj/config/auth are recorded.
func TestPatchAuthSite_ZeroRequestsForParentAndDefaultBranch(t *testing.T) {
	// Test 1: branchID equals project ref (parent) -> zero requests of any kind
	f1, p1 := newAuthCfgAPI(t)
	f1.seed(authCfgProduction("main"))

	err1 := p1.client.PatchAuthSite(context.Background(), authCfgProject, "http://127.0.0.1:46000")
	require.ErrorIs(t, err1, aferrors.Coded(aferrors.AFDB048))
	require.Equal(t, 0, len(f1.recorded()), "zero requests of any kind when branchID equals project ref")

	// Test 2: default branch row -> zero PATCH
	f2, p2 := newAuthCfgAPI(t)
	f2.seed(authCfgProduction(PrefixEnv + "env_1"))

	err2 := p2.client.PatchAuthSite(context.Background(), authCfgDefaultRow, "http://127.0.0.1:46000")
	require.ErrorIs(t, err2, aferrors.Coded(aferrors.AFDB048))
	require.Equal(t, 0, len(f2.patches()), "zero PATCH when branch is default row")
	require.False(t, f2.anyCallTo("/projects/"+authCfgProject+"/config/auth"), "zero requests to parent config/auth")
}

// TestPatchAuthSite_ReadBackInheritedHostReturnsError verifies that a read-back
// answering the inherited host returns AFDB050 with the correct reason.
func TestPatchAuthSite_ReadBackInheritedHostReturnsError(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.mu.Lock()
	f.readBackBody = map[string]any{
		"site_url":       "http://127.0.0.1:46000",
		"uri_allow_list": "http://127.0.0.1:46000/**",
		"smtp_host":      "smtp.resend.com",
		"smtp_port":      "587",
		"smtp_user":      "user",
		"smtp_pass":      "pass",
	}
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB050))
	require.Contains(t, err.Error(), "the host field still held a mail provider")
	require.Len(t, f.patches(), 1, "only mail PATCH sent before read-back failed")
}

// TestPatchAuthSite_CanaryNoSecretsInMemory is the updated canary test.
func TestPatchAuthSite_CanaryNoSecretsInMemory(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f.mu.Lock()
	f.readBackBody = map[string]any{
		"site_url":       "http://127.0.0.1:46000",
		"uri_allow_list": "http://127.0.0.1:46000/**",
		"smtp_host":      "127.0.0.1",
		"smtp_port":      "1",
		"smtp_user":      "",
		"smtp_pass":      "",
	}
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	require.NoError(t, err)

	// Simulate a failing read-back with canaries to check error text.
	f2, p2 := newAuthCfgAPI(t)
	f2.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f2.mu.Lock()
	f2.readBackBody = map[string]any{
		"site_url":       "http://127.0.0.1:46000",
		"uri_allow_list": "http://127.0.0.1:46000/**",
		"smtp_host":      "smtp.resend.com",
		"smtp_user":      "CANARY-SMTP-USER",
		"smtp_pass":      "CANARY-SMTP-PASS",
	}
	f2.mu.Unlock()

	err2 := p2.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	require.Error(t, err2)
	errStr := err2.Error()
	require.NotContains(t, errStr, "CANARY-SMTP-USER", "canary user must not appear in error")
	require.NotContains(t, errStr, "CANARY-SMTP-PASS", "canary pass must not appear in error")

	// Verify no canary in recorded calls.
	calls := f2.recorded()
	for _, c := range calls {
		require.NotContains(t, c, "CANARY-SMTP-USER")
		require.NotContains(t, c, "CANARY-SMTP-PASS")
	}
}

// authCfgReadBack runs PatchAuthSite against a fake whose config read-back
// returns the given mail fields. The site fields the second read-back needs are
// added, so a failure can only come from the mail check.
func authCfgReadBack(t *testing.T, mail map[string]any) (*authCfgAPI, error) {
	t.Helper()
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	rb := map[string]any{
		"site_url":       "http://127.0.0.1:46000",
		"uri_allow_list": "http://127.0.0.1:46000/**",
	}
	for k, v := range mail {
		rb[k] = v
	}
	f.mu.Lock()
	f.readBackBody = rb
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	return f, err
}

// TestPatchAuthSite_ReadBackClearedStatePasses: every cleared shape the live API
// or a sink read-back can return passes the mail check.
func TestPatchAuthSite_ReadBackClearedStatePasses(t *testing.T) {
	cases := []struct {
		name string
		mail map[string]any
	}{
		{"port JSON null and no host", map[string]any{"smtp_port": nil}},
		{"port and host absent", map[string]any{}},
		{"port empty string", map[string]any{"smtp_port": ""}},
		{"sink host with port string 1", map[string]any{"smtp_host": "127.0.0.1", "smtp_port": "1", "smtp_user": "", "smtp_pass": ""}},
		{"sink host with port number 1", map[string]any{"smtp_host": "127.0.0.1", "smtp_port": float64(1), "smtp_user": nil, "smtp_pass": nil}},
		{"host empty with port 1", map[string]any{"smtp_host": "", "smtp_port": "1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := authCfgReadBack(t, tc.mail)
			require.NoError(t, err)
			require.Len(t, f.patches(), 2, "mail PATCH and site PATCH both sent")
		})
	}
}

// TestPatchAuthSite_ReadBackNotClearedFailsAFDB050: every shape that is not the
// cleared state is refused with AFDB050 and the named field only. No value from
// the read-back reaches the error or the recorded calls.
func TestPatchAuthSite_ReadBackNotClearedFailsAFDB050(t *testing.T) {
	cases := []struct {
		name   string
		mail   map[string]any
		reason string
	}{
		{"sink host with port 465", map[string]any{"smtp_host": "127.0.0.1", "smtp_port": "465"}, "the port field was not the sink port"},
		{"sink host with port absent", map[string]any{"smtp_host": "127.0.0.1"}, "the port field was not the sink port"},
		{"sink host with port JSON null", map[string]any{"smtp_host": "127.0.0.1", "smtp_port": nil}, "the port field was not the sink port"},
		{"sink host with port number 465", map[string]any{"smtp_host": "127.0.0.1", "smtp_port": float64(465)}, "the port field was not the sink port"},
		{"no host with port 465", map[string]any{"smtp_port": "465"}, "the port field was not the sink port"},
		{"production host", map[string]any{"smtp_host": "smtp.prod-mail.example.test", "smtp_port": "465"}, "the host field still held a mail provider"},
		{"host is a number", map[string]any{"smtp_host": float64(5)}, "the host field still held a mail provider"},
		{"user is non-empty", map[string]any{"smtp_user": "CANARY-SMTP-USER"}, "the user or password field was not cleared"},
		{"pass is non-empty", map[string]any{"smtp_pass": "CANARY-SMTP-PASS"}, "the user or password field was not cleared"},
		{"user is a non-string", map[string]any{"smtp_user": float64(0)}, "the user or password field was not cleared"},
		{"pass is a non-string", map[string]any{"smtp_pass": true}, "the user or password field was not cleared"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := authCfgReadBack(t, tc.mail)
			require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB050))
			require.Contains(t, err.Error(), tc.reason)
			require.Len(t, f.patches(), 1, "only the mail PATCH was sent, no site PATCH")
			require.NotContains(t, err.Error(), "CANARY-SMTP")
			require.NotContains(t, err.Error(), "smtp.prod-mail.example.test")
			for _, c := range f.recorded() {
				require.NotContains(t, c, "CANARY-SMTP")
			}
		})
	}
}

// TestPatchAuthSite_FakeRefusesRateLimitWithEmptyUser: the fake answers 401 and
// applies nothing when a PATCH sends rate_limit_email_sent while smtp_user is
// empty, as the live API does.
func TestPatchAuthSite_FakeRefusesRateLimitWithEmptyUser(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	path := "/projects/" + authCfgEnvBranchRef + "/config/auth"
	body := map[string]any{"rate_limit_email_sent": float64(5), "smtp_user": ""}
	err := p.client.do(context.Background(), http.MethodPatch, path, body, nil)

	require.Error(t, err)
	require.Contains(t, err.Error(), "401")
	require.Contains(t, err.Error(), "Custom SMTP required to configure SMTP_SENDER_NAME or RATE_LIMIT_EMAIL_SENT. Missing SMTP_USER fields.")
	f.mu.Lock()
	require.Equal(t, float64(100), f.cfg["rate_limit_email_sent"], "nothing applied on 401")
	require.Equal(t, "CANARY-SMTP-USER", f.cfg["smtp_user"], "nothing applied on 401")
	f.mu.Unlock()
}
