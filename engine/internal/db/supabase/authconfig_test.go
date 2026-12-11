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
type authCfgAPI struct {
	mu            sync.Mutex
	rows          []authCfgRow
	calls         []string
	detail404     map[string]bool
	patch429      bool
	readBackBody  map[string]string
	readBack500   bool
	patchError    string
	customDetails map[string]map[string]any
	patchBodies   []map[string]string
	lastPatchBody map[string]string
}

func newAuthCfgAPI(t *testing.T) (*authCfgAPI, *Provider) {
	t.Helper()
	f := &authCfgAPI{
		detail404:     map[string]bool{},
		readBackBody:  map[string]string{"site_url": "http://127.0.0.1:46000", "uri_allow_list": "http://127.0.0.1:46000/**", "smtp_host": "127.0.0.1"},
		readBack500:   false,
		customDetails: map[string]map[string]any{},
		patchBodies:   []map[string]string{},
		lastPatchBody: map[string]string{},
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
		// Record the PATCH body for assertions.
		if body != nil {
			patchBody := map[string]string{}
			for k, v := range body {
				if s, ok := v.(string); ok {
					patchBody[k] = s
				}
			}
			f.patchBodies = append(f.patchBodies, patchBody)
			f.lastPatchBody = patchBody
		}
		// Echo back what was sent for the read-back verification.
		answer(http.StatusOK, body)

	case r.Method == http.MethodGet && r.URL.Path == configAuthPrefix:
		// Read-back: return configured body or 500 if configured.
		// Use readBackBody as the primary source; it can be overridden by tests
		// to simulate different server responses (e.g., inherited host).
		if f.readBack500 {
			message(http.StatusInternalServerError, "internal server error")
			return
		}
		resp := make(map[string]string)
		for k, v := range f.readBackBody {
			resp[k] = v
		}
		answer(http.StatusOK, resp)

	case r.Method == http.MethodPatch && r.URL.Path == parentConfigAuthPrefix:
		// This should NEVER be called. If it is, the test will fail by assertion.
		answer(http.StatusOK, body)

	case r.Method == http.MethodGet && r.URL.Path == parentConfigAuthPrefix:
		answer(http.StatusOK, map[string]string{
			"site_url":       "https://posthouse.dev",
			"uri_allow_list": "https://posthouse.dev/**",
		})

	default:
		message(http.StatusNotFound, "Not Found")
	}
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

// patchBodies returns the recorded PATCH bodies for assertion.
func (f *authCfgAPI) patchBodiesRecorded() []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]map[string]string, len(f.patchBodies))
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
	require.Len(t, patches, 1)
	require.Equal(t, "PATCH /projects/"+authCfgEnvBranchRef+"/config/auth", patches[0])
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
	require.Len(t, bodies, 1)
	require.Equal(t, map[string]string{
		"site_url":              "http://127.0.0.1:46000",
		"uri_allow_list":        "http://127.0.0.1:46000/**",
		"smtp_host":             "127.0.0.1",
		"smtp_port":             "1",
		"smtp_user":             "",
		"smtp_pass":             "",
		"rate_limit_email_sent": "1",
	}, bodies[0])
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
	require.Len(t, bodies, 1)
	// uri_allow_list should be normalized (trailing slash stripped before adding /**)
	require.Equal(t, map[string]string{
		"site_url":              "http://127.0.0.1:46000/",
		"uri_allow_list":        "http://127.0.0.1:46000/**",
		"smtp_host":             "127.0.0.1",
		"smtp_port":             "1",
		"smtp_user":             "",
		"smtp_pass":             "",
		"rate_limit_email_sent": "1",
	}, bodies[0])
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
	// Override the env branch's ref to be the parent project.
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
		f.calls = nil // reset for next iteration
	}
}

func TestPatchAuthSite_ReadBackDifferentSiteURL_ReturnsError(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	// Override the read-back to return a different site_url.
	f.mu.Lock()
	f.readBackBody = map[string]string{
		"site_url":       "https://different.example.com",
		"uri_allow_list": "https://different.example.com/**",
	}
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.Error(t, err)
	require.Contains(t, err.Error(), "the branch's auth did not keep the site URL")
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
	require.Len(t, patches, 2, "PATCH retried after 429")
	require.Equal(t, "PATCH /projects/"+authCfgEnvBranchRef+"/config/auth", patches[0])
	require.Equal(t, "PATCH /projects/"+authCfgEnvBranchRef+"/config/auth", patches[1])
}

func TestPatchAuthSite_ErrorDoesNotContainSecrets(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	// Make the PATCH fail with an error that would include the body if not careful.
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
	// Seed a row with is_default=true but a different ref (not the parent project ref).
	f.seed(authCfgRow{
		ID:         "br-default-other",
		Name:       PrefixEnv + "env_1",
		Ref:        "differentrefabcdefgh", // 20 lowercase letters, different from authCfgProject
		Default:    true,
		Persistent: true,
	})
	// Override detail to return that same different ref.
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
		{"19 letters", "abcdefghijklmnopqrs"},   // 19 letters
		{"21 letters", "abcdefghijklmnopqrstu"}, // 21 letters
		{"uppercase", "ABCDEFGHIJKLMNOPQRST"},   // uppercase
		{"with digits", "abcdefghijklmnopqr12"}, // digits
		{"with dash", "abcdefghijklmnopq-rs"},   // dash
		{"empty", ""},                           // empty
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			f, p := newAuthCfgAPI(t)
			f.seed(
				authCfgProduction("main"),
				authCfgEnvBranch(PrefixEnv+"x"),
			)
			// Override the env branch's detail to return the invalid ref.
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
	// Seed a row with project_ref = "rowrefabcdefghijklmn" (20 letters)
	f.seed(authCfgRow{
		ID:         "br-mismatch",
		Name:       PrefixEnv + "env_1",
		Ref:        "rowrefabcdefghijklmn",
		Default:    false,
		Persistent: true,
	})
	// But the detail returns a DIFFERENT ref.
	f.customDetails["br-mismatch"] = map[string]any{
		"ref":              "detailrefabcdefghijk", // different 20-letter ref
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
	// Enable read-back 500.
	f.mu.Lock()
	f.readBack500 = true
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.Error(t, err)
	require.Contains(t, err.Error(), "internal server error")
	// PATCH should have been sent once before the read-back failed.
	require.Equal(t, 1, len(f.patches()), "one PATCH sent before read-back 500")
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

// TestPatchAuthSite_NeutralizingFieldsInPatchBody verifies the PATCH body
// carries exactly the five neutralizing fields with the correct values and
// goes only to the branch's own ref.
func TestPatchAuthSite_NeutralizingFieldsInPatchBody(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.NoError(t, err)
	require.False(t, f.anyCallTo("/projects/"+authCfgProject+"/config/auth"), "PATCH must go to branch ref, never parent")
	require.True(t, f.anyCallTo("/projects/"+authCfgEnvBranchRef+"/config/auth"), "PATCH must go to branch project ref")

	bodies := f.patchBodiesRecorded()
	require.Len(t, bodies, 1)
	body := bodies[0]

	// Verify exactly the five neutralizing fields with correct values.
	require.Equal(t, "127.0.0.1", body["smtp_host"])
	require.Equal(t, "1", body["smtp_port"])
	require.Equal(t, "", body["smtp_user"])
	require.Equal(t, "", body["smtp_pass"])
	require.Equal(t, "1", body["rate_limit_email_sent"])

	// Verify smtp_admin_email and smtp_sender_name are NOT sent.
	_, hasAdminEmail := body["smtp_admin_email"]
	_, hasSenderName := body["smtp_sender_name"]
	require.False(t, hasAdminEmail, "smtp_admin_email must not be sent")
	require.False(t, hasSenderName, "smtp_sender_name must not be sent")

	// Verify the original fields are still present.
	require.Equal(t, "http://127.0.0.1:46000", body["site_url"])
	require.Equal(t, "http://127.0.0.1:46000/**", body["uri_allow_list"])
}

// TestPatchAuthSite_ReadBackInheritedHostReturnsError verifies that a read-back
// answering the inherited host "smtp.resend.com" returns the new error.
func TestPatchAuthSite_ReadBackInheritedHostReturnsError(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	// Override the read-back to return the inherited (parent) SMTP host.
	f.mu.Lock()
	f.readBackBody = map[string]string{
		"site_url":       "http://127.0.0.1:46000",
		"uri_allow_list": "http://127.0.0.1:46000/**",
		"smtp_host":      "smtp.resend.com",
	}
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.Error(t, err)
	require.Equal(t, "the branch's auth did not switch off its outbound mail", err.Error())
	require.Equal(t, 1, len(f.patches()), "one PATCH sent before read-back failed")
}

// TestPatchAuthSite_CanaryNoSecretsInMemory verifies that the fake's GET
// response can include canary values for smtp_pass and smtp_user, but neither
// appears in any returned error string, captured progress, or log.
func TestPatchAuthSite_CanaryNoSecretsInMemory(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	// Configure the fake to return canary secrets in the read-back.
	// The real code's AuthConfigResponse struct does not have these fields,
	// so they should never be held in memory or appear in errors.
	f.mu.Lock()
	f.readBackBody = map[string]string{
		"site_url":       "http://127.0.0.1:46000",
		"uri_allow_list": "http://127.0.0.1:46000/**",
		"smtp_host":      "127.0.0.1",
		"smtp_pass":      "SMTP-PASS-CANARY",
		"smtp_user":      "SMTP-USER-CANARY",
	}
	f.mu.Unlock()

	err := p.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")

	require.NoError(t, err)

	// The canary values must not appear in any error (there is none, but
	// verify the error text from a failing read-back run too).
	// Simulate a failing read-back with canaries to check error text.
	f2, p2 := newAuthCfgAPI(t)
	f2.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f2.mu.Lock()
	f2.readBackBody = map[string]string{
		"site_url":       "http://127.0.0.1:46000",
		"uri_allow_list": "http://127.0.0.1:46000/**",
		"smtp_host":      "smtp.resend.com", // wrong host to trigger error
		"smtp_pass":      "SMTP-PASS-CANARY",
		"smtp_user":      "SMTP-USER-CANARY",
	}
	f2.mu.Unlock()

	err2 := p2.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	require.Error(t, err2)
	errStr := err2.Error()
	require.NotContains(t, errStr, "SMTP-PASS-CANARY", "canary password must not appear in error")
	require.NotContains(t, errStr, "SMTP-USER-CANARY", "canary user must not appear in error")

	// Verify no canary in recorded calls (progress/log simulation).
	calls := f2.recorded()
	for _, c := range calls {
		require.NotContains(t, c, "SMTP-PASS-CANARY")
		require.NotContains(t, c, "SMTP-USER-CANARY")
	}
}

// TestPatchAuthSite_RefusalTestsStillZeroRequestsForParent verifies that the
// existing refusal tests still show ZERO requests of any kind for the parent
// project ref and zero PATCH for the default branch row.
func TestPatchAuthSite_RefusalTestsStillZeroRequestsForParent(t *testing.T) {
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

	// Test 3: detail ref is parent -> zero PATCH
	f3, p3 := newAuthCfgAPI(t)
	f3.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)
	f3.mu.Lock()
	for i := range f3.rows {
		if f3.rows[i].ID == authCfgEnvBranchID {
			f3.rows[i].Ref = authCfgProject
		}
	}
	f3.mu.Unlock()

	err3 := p3.client.PatchAuthSite(context.Background(), authCfgEnvBranchID, "http://127.0.0.1:46000")
	require.ErrorIs(t, err3, aferrors.Coded(aferrors.AFDB048))
	require.Equal(t, 0, len(f3.patches()), "zero PATCH when detail ref is parent")

	// Test 4: golden branch -> zero PATCH
	f4, p4 := newAuthCfgAPI(t)
	f4.seed(
		authCfgProduction("main"),
		authCfgGolden(PrefixGolden+"gv_1"),
	)

	err4 := p4.client.PatchAuthSite(context.Background(), "br-golden", "http://127.0.0.1:46000")
	require.Error(t, err4)
	require.Contains(t, err4.Error(), "only an environment branch may have its auth configured")
	require.Equal(t, 0, len(f4.patches()), "zero PATCH when target is a golden branch")
}
