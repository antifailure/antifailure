package fakes

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// SupabaseAPIOptions configures the fake Supabase Management API.
type SupabaseAPIOptions struct {
	// ProductionRef is the project_ref of the default branch row and the project the provider is configured with.
	ProductionRef string
	// DefaultBranchID is the id of the default (production) branch row.
	DefaultBranchID string
	// DefaultBranchName is the name of the default (production) branch row in listings.
	// Default: "main".
	DefaultBranchName string
	// DBHost, DBPort, DBUser, DBPass are returned in every created branch's detail.
	DBHost string
	DBPort int
	DBUser string
	DBPass string
	// PostgresVersion is the version returned in branch details.
	PostgresVersion string
	// ListStatuses is the status a created branch shows in each successive LISTING.
	// The last value repeats. Default: CREATING_PROJECT, RUNNING_MIGRATIONS, FUNCTIONS_DEPLOYED, FUNCTIONS_DEPLOYED, MIGRATIONS_FAILED.
	ListStatuses []string
	// DetailStatuses is the status of GET /branches/{id} for a created branch, one per call.
	// The last value repeats. Default: COMING_UP, ACTIVE_HEALTHY.
	DetailStatuses []string
	// OnCreate runs after a branch row is created and before the 201 is written,
	// with the row's name, id, and ref. A test uses it to create the database that stands behind the row.
	OnCreate func(name, id, ref string)
}

// SupabaseRequest records one request received by the fake.
type SupabaseRequest struct {
	Method   string
	Path     string
	RawQuery string
	Body     string
}

// SupabaseRow represents a branch row in the listing.
type SupabaseRow struct {
	ID         string
	Name       string
	Ref        string
	IsDefault  bool
	Persistent bool
}

// SupabaseAPI is a fake Supabase Management API for tests.
type SupabaseAPI struct {
	mu                 sync.Mutex
	t                  testing.TB
	opts               SupabaseAPIOptions
	server             *httptest.Server
	requests           []SupabaseRequest
	defaultWrites      []SupabaseRequest
	rows               []branchRow
	listCounter        map[string]int
	detailCounter      map[string]int
	nextRefNum         int
	plants             map[string]string
	failGitBranchPatch bool
	onPatchGitBranch   func(id string)
}

type branchRow struct {
	id         string
	name       string
	ref        string
	isDefault  bool
	persistent bool
	gitBranch  string
	createdAt  time.Time
	listIdx    int
	detailIdx  int
}

func defaultListStatuses() []string {
	return []string{
		"CREATING_PROJECT",
		"RUNNING_MIGRATIONS",
		"FUNCTIONS_DEPLOYED",
		"FUNCTIONS_DEPLOYED",
		"MIGRATIONS_FAILED",
	}
}

func defaultDetailStatuses() []string {
	return []string{
		"COMING_UP",
		"ACTIVE_HEALTHY",
	}
}

// NewSupabaseAPI creates a new fake Supabase Management API.
func NewSupabaseAPI(t testing.TB, o SupabaseAPIOptions) *SupabaseAPI {
	t.Helper()

	if o.ProductionRef == "" {
		t.Fatalf("fakes: SupabaseAPIOptions.ProductionRef is required")
	}
	if o.DefaultBranchID == "" {
		o.DefaultBranchID = "default-main-id"
	}
	if o.DefaultBranchName == "" {
		o.DefaultBranchName = "main"
	}
	if o.PostgresVersion == "" {
		o.PostgresVersion = "17.6.1.054"
	}
	if len(o.ListStatuses) == 0 {
		o.ListStatuses = defaultListStatuses()
	}
	if len(o.DetailStatuses) == 0 {
		o.DetailStatuses = defaultDetailStatuses()
	}
	if o.DBPort == 0 {
		o.DBPort = 5432
	}
	if o.DBUser == "" {
		o.DBUser = "postgres"
	}
	if o.DBPass == "" {
		o.DBPass = "postgres"
	}
	if o.DBHost == "" {
		o.DBHost = "localhost"
	}

	a := &SupabaseAPI{
		t:             t,
		opts:          o,
		requests:      make([]SupabaseRequest, 0),
		defaultWrites: make([]SupabaseRequest, 0),
		rows:          make([]branchRow, 0),
		listCounter:   make(map[string]int),
		detailCounter: make(map[string]int),
		nextRefNum:    1,
	}

	// Seed the default branch row.
	defaultRow := branchRow{
		id:         o.DefaultBranchID,
		name:       o.DefaultBranchName,
		ref:        o.ProductionRef,
		isDefault:  true,
		persistent: true,
		gitBranch:  "",
		// Old, like a real default branch: a sweep of stale candidates only looks at rows older than its cutoff.
		createdAt: time.Now().AddDate(0, 0, -30),
		listIdx:   0,
		detailIdx: 0,
	}
	a.rows = append(a.rows, defaultRow)

	a.server = httptest.NewServer(http.HandlerFunc(a.handle))
	t.Cleanup(func() { a.server.Close() })

	return a
}

// URL returns the base URL to give to supabase.Options (no trailing slash).
func (a *SupabaseAPI) URL() string {
	return strings.TrimRight(a.server.URL, "/")
}

// Requests returns every request in order, with body.
func (a *SupabaseAPI) Requests() []SupabaseRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]SupabaseRequest, len(a.requests))
	copy(out, a.requests)
	return out
}

// DefaultBranchWrites returns every PATCH or DELETE addressed to the default branch id or to the production ref.
func (a *SupabaseAPI) DefaultBranchWrites() []SupabaseRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]SupabaseRequest, len(a.defaultWrites))
	copy(out, a.defaultWrites)
	return out
}

// Rows returns id, name, ref, default, persistent for every row now in the listing.
func (a *SupabaseAPI) Rows() []SupabaseRow {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]SupabaseRow, len(a.rows))
	for i, r := range a.rows {
		out[i] = SupabaseRow{
			ID:         r.id,
			Name:       r.name,
			Ref:        r.ref,
			IsDefault:  r.isDefault,
			Persistent: r.persistent,
		}
	}
	return out
}

func (a *SupabaseAPI) handle(w http.ResponseWriter, r *http.Request) {
	var bodyBytes []byte
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		bodyBytes, _ = readAllLimited(r.Body)
	}
	bodyStr := string(bodyBytes)

	req := SupabaseRequest{
		Method:   r.Method,
		Path:     r.URL.Path,
		RawQuery: r.URL.RawQuery,
		Body:     bodyStr,
	}

	a.mu.Lock()
	a.requests = append(a.requests, req)

	// Check if this is a write to the default branch or production ref.
	isDefaultWrite := false
	if r.Method == http.MethodPatch || r.Method == http.MethodDelete {
		if strings.HasSuffix(r.URL.Path, "/branches/"+a.opts.DefaultBranchID) ||
			strings.HasSuffix(r.URL.Path, "/branches/"+a.opts.ProductionRef) ||
			strings.HasSuffix(r.URL.Path, "/projects/"+a.opts.ProductionRef+"/branches") {
			isDefaultWrite = true
		}
	}
	if isDefaultWrite {
		a.defaultWrites = append(a.defaultWrites, req)
	}

	// Make a copy of state we need under the lock, then release for handler logic.
	// We'll re-acquire for mutations.
	prodRef := a.opts.ProductionRef
	defaultID := a.opts.DefaultBranchID
	rows := make([]branchRow, len(a.rows))
	copy(rows, a.rows)
	listCounter := make(map[string]int)
	for k, v := range a.listCounter {
		listCounter[k] = v
	}
	detailCounter := make(map[string]int)
	for k, v := range a.detailCounter {
		detailCounter[k] = v
	}
	nextRefNum := a.nextRefNum
	dbHost := a.opts.DBHost
	dbPort := a.opts.DBPort
	dbUser := a.opts.DBUser
	dbPass := a.opts.DBPass
	pgVersion := a.opts.PostgresVersion
	listStatuses := a.opts.ListStatuses
	detailStatuses := a.opts.DetailStatuses
	onCreate := a.opts.OnCreate
	a.mu.Unlock()

	answer := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	message := func(code int, text string) {
		answer(code, map[string]string{"message": text})
	}

	branchesPath := "/projects/" + prodRef + "/branches"

	switch {
	case r.Method == http.MethodGet && r.URL.Path == branchesPath:
		// GET /projects/{prod}/branches
		a.mu.Lock()
		defer a.mu.Unlock()

		// Advance list counters and build response.
		out := make([]map[string]any, 0, len(a.rows))
		for i := range a.rows {
			row := &a.rows[i]
			if row.isDefault {
				// Default row always first with fixed status.
				out = append(out, map[string]any{
					"id":                     row.id,
					"name":                   row.name,
					"project_ref":            row.ref,
					"parent_project_ref":     prodRef,
					"is_default":             true,
					"persistent":             row.persistent,
					"with_data":              false,
					"git_branch":             row.gitBranch,
					"status":                 "FUNCTIONS_DEPLOYED",
					"preview_project_status": "ACTIVE_HEALTHY",
					"created_at":             row.createdAt.UTC().Format(time.RFC3339),
				})
				continue
			}
			// Created rows: advance list status counter.
			idx := a.listCounter[row.id]
			if idx >= len(listStatuses) {
				idx = len(listStatuses) - 1
			}
			status := listStatuses[idx]
			a.listCounter[row.id] = idx + 1

			out = append(out, map[string]any{
				"id":                     row.id,
				"name":                   row.name,
				"project_ref":            row.ref,
				"parent_project_ref":     prodRef,
				"is_default":             false,
				"persistent":             row.persistent,
				"with_data":              false,
				"git_branch":             row.gitBranch,
				"status":                 status,
				"preview_project_status": "ACTIVE_HEALTHY",
				"created_at":             row.createdAt.UTC().Format(time.RFC3339),
			})
		}
		answer(http.StatusOK, out)

	case r.Method == http.MethodPost && r.URL.Path == branchesPath:
		// POST /projects/{prod}/branches
		var body map[string]any
		_ = json.Unmarshal(bodyBytes, &body)

		name, _ := body["branch_name"].(string)
		gitBranch, _ := body["git_branch"].(string)
		persistent, _ := body["persistent"].(bool)
		// region, instance_size, postgres_engine are accepted but not stored.

		// Check for duplicate name.
		a.mu.Lock()
		if gb, planted := a.plants[name]; planted {
			delete(a.plants, name)
			pid := fmt.Sprintf("br-%d", a.nextRefNum)
			a.nextRefNum++
			a.rows = append(a.rows, branchRow{id: pid, name: name, ref: generateRef(), persistent: true, gitBranch: gb, createdAt: time.Now()})
			a.listCounter[pid] = 0
			a.detailCounter[pid] = 0
			a.mu.Unlock()
			message(http.StatusConflict, "Branch name already exists")
			return
		}
		for _, row := range a.rows {
			if row.name == name {
				a.mu.Unlock()
				message(http.StatusConflict, "Branch name already exists")
				return
			}
		}

		// Generate new ref and id.
		newRef := generateRef()
		newID := fmt.Sprintf("br-%d", nextRefNum)
		a.nextRefNum++

		row := branchRow{
			id:         newID,
			name:       name,
			ref:        newRef,
			isDefault:  false,
			persistent: persistent,
			gitBranch:  gitBranch,
			createdAt:  time.Now(),
			listIdx:    0,
			detailIdx:  0,
		}
		a.rows = append(a.rows, row)
		a.listCounter[newID] = 0
		a.detailCounter[newID] = 0

		// Call OnCreate before answering.
		if onCreate != nil {
			onCreate(name, newID, newRef)
		}

		// Build response (same shape as listing row).
		resp := map[string]any{
			"id":                     newID,
			"name":                   name,
			"project_ref":            newRef,
			"parent_project_ref":     prodRef,
			"is_default":             false,
			"persistent":             persistent,
			"with_data":              false,
			"git_branch":             gitBranch,
			"status":                 listStatuses[0],
			"preview_project_status": "ACTIVE_HEALTHY",
			"created_at":             row.createdAt.UTC().Format(time.RFC3339),
		}
		a.mu.Unlock()
		answer(http.StatusCreated, resp)

	case strings.HasPrefix(r.URL.Path, "/branches/"):
		id := strings.TrimPrefix(r.URL.Path, "/branches/")

		// Find the row.
		a.mu.Lock()
		rowIdx := -1
		for i := range a.rows {
			if a.rows[i].id == id {
				rowIdx = i
				break
			}
		}
		isDefault := (id == defaultID)
		a.mu.Unlock()

		if rowIdx < 0 && !isDefault {
			message(http.StatusNotFound, "Branch not found")
			return
		}

		switch r.Method {
		case http.MethodGet:
			// GET /branches/{id}
			if isDefault {
				// Default branch detail: ref is ProductionRef, host is db.<ref>.supabase.co
				detail := map[string]any{
					"ref":              prodRef,
					"postgres_version": pgVersion,
					"postgres_engine":  "17",
					"release_channel":  "ga",
					"status":           "ACTIVE_HEALTHY",
					"db_host":          "db." + prodRef + ".supabase.co",
					"db_port":          5432,
					"db_user":          "postgres",
					"db_pass":          "postgres",
				}
				// Do NOT record as a write (provider reads it to refuse it).
				answer(http.StatusOK, detail)
				return
			}

			// Created branch detail: advance detail status counter.
			a.mu.Lock()
			idx := a.detailCounter[id]
			if idx >= len(detailStatuses) {
				idx = len(detailStatuses) - 1
			}
			status := detailStatuses[idx]
			a.detailCounter[id] = idx + 1

			detail := map[string]any{
				"ref":              a.rows[rowIdx].ref,
				"postgres_version": pgVersion,
				"postgres_engine":  "17",
				"release_channel":  "ga",
				"status":           status,
				"db_host":          dbHost,
				"db_port":          dbPort,
				"db_user":          dbUser,
				"db_pass":          dbPass,
			}
			a.mu.Unlock()
			answer(http.StatusOK, detail)

		case http.MethodPatch:
			// PATCH /branches/{id}
			var body map[string]any
			_ = json.Unmarshal(bodyBytes, &body)

			a.mu.Lock()
			if isDefault {
				// Apply to default row (index 0).
				if name, ok := body["branch_name"].(string); ok {
					a.rows[0].name = name
				}
				if persistent, ok := body["persistent"].(bool); ok {
					a.rows[0].persistent = persistent
				}
				answer(http.StatusOK, a.rows[0].listing(prodRef))
			} else if rowIdx >= 0 {
				gitBranchSet := false
				if gb, ok := body["git_branch"].(string); ok {
					if a.failGitBranchPatch {
						a.mu.Unlock()
						message(http.StatusInternalServerError, "git_branch update refused by the test")
						return
					}
					a.rows[rowIdx].gitBranch = gb
					gitBranchSet = true
				}
				if name, ok := body["branch_name"].(string); ok {
					a.rows[rowIdx].name = name
				}
				if persistent, ok := body["persistent"].(bool); ok {
					a.rows[rowIdx].persistent = persistent
				}
				listing := a.rows[rowIdx].listing(prodRef)
				hook := a.onPatchGitBranch
				a.mu.Unlock()
				// The hook runs after the write is applied and before the answer,
				// without the lock, so a test can overwrite the row the way a second
				// machine's later PATCH would.
				if gitBranchSet && hook != nil {
					hook(id)
				}
				answer(http.StatusOK, listing)
				return
			} else {
				a.mu.Unlock()
				message(http.StatusNotFound, "Branch not found")
				return
			}
			a.mu.Unlock()

		case http.MethodDelete:
			// DELETE /branches/{id}
			a.mu.Lock()
			if isDefault {
				// Default branch delete is recorded as a write but does not
				// actually remove the row (the provider refuses to delete it
				// for real, but the fake allows the call for testing).
				a.mu.Unlock()
				message(http.StatusOK, "ok")
				return
			}
			if rowIdx < 0 {
				a.mu.Unlock()
				message(http.StatusNotFound, "Branch not found")
				return
			}
			if a.rows[rowIdx].persistent {
				a.mu.Unlock()
				message(http.StatusUnprocessableEntity, "Branch is persistent and cannot be deleted")
				return
			}
			// Remove the row.
			a.rows = append(a.rows[:rowIdx], a.rows[rowIdx+1:]...)
			delete(a.listCounter, id)
			delete(a.detailCounter, id)
			a.mu.Unlock()
			message(http.StatusOK, "ok")

		default:
			a.mu.Lock()
			a.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			a.mu.Unlock()
			message(http.StatusNotFound, "unexpected request")
		}

	case strings.HasPrefix(r.URL.Path, "/projects/") && strings.HasSuffix(r.URL.Path, "/api-keys"):
		// GET /projects/{ref}/api-keys
		if r.URL.Query().Get("reveal") != "true" {
			message(http.StatusBadRequest, "reveal=true required")
			return
		}
		// Extract ref from path.
		ref := strings.TrimPrefix(strings.TrimSuffix(r.URL.Path, "/api-keys"), "/projects/")
		keys := []map[string]string{
			{"name": "anon", "type": "legacy", "api_key": "fake-anon-" + ref},
			{"name": "service_role", "type": "legacy", "api_key": "fake-service-" + ref},
		}
		answer(http.StatusOK, keys)

	case strings.HasPrefix(r.URL.Path, "/projects/") && strings.HasSuffix(r.URL.Path, "/config/database/pooler"):
		// GET /projects/{ref}/config/database/pooler
		answer(http.StatusOK, []any{})

	default:
		a.mu.Lock()
		a.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		a.mu.Unlock()
		message(http.StatusNotFound, "unexpected request")
	}
}

// PlantOnNextCreate makes the next create of a branch named name lose a race.
// Before it answers 409 Conflict, the fake inserts a ready persistent row with
// that name and gitBranch, as a concurrent process would.
func (a *SupabaseAPI) PlantOnNextCreate(name, gitBranch string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.plants == nil {
		a.plants = make(map[string]string)
	}
	a.plants[name] = gitBranch
}

// FailGitBranchPatch makes a PATCH that sets git_branch on a non-default branch
// answer 500 while on is true. Nothing is written when it fails.
func (a *SupabaseAPI) FailGitBranchPatch(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failGitBranchPatch = on
}

// SetOnPatchGitBranch runs fn after each PATCH that sets git_branch on a
// non-default branch has been applied, with the branch's id, and before the
// PATCH is answered. fn runs without the fake's lock held, so it may call
// SetGitBranch. Passing nil removes the hook.
func (a *SupabaseAPI) SetOnPatchGitBranch(fn func(id string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onPatchGitBranch = fn
}

// SetGitBranch replaces the git_branch value of the branch row with the given
// id, the way a later write by another machine would. An unknown id is ignored.
func (a *SupabaseAPI) SetGitBranch(id, gitBranch string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.rows {
		if a.rows[i].id == id {
			a.rows[i].gitBranch = gitBranch
		}
	}
}

// listing returns the listing representation of a branch row.
func (r *branchRow) listing(prodRef string) map[string]any {
	return map[string]any{
		"id":                     r.id,
		"name":                   r.name,
		"project_ref":            r.ref,
		"parent_project_ref":     prodRef,
		"is_default":             r.isDefault,
		"persistent":             r.persistent,
		"with_data":              false,
		"git_branch":             r.gitBranch,
		"status":                 "FUNCTIONS_DEPLOYED",
		"preview_project_status": "ACTIVE_HEALTHY",
		"created_at":             r.createdAt.UTC().Format(time.RFC3339),
	}
}

func readAllLimited(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, 8<<20))
}

func generateRef() string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	return "ref" + hex.EncodeToString(b[:])
}
