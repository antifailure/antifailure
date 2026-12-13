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
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const ownerTestVersion = "20260101000000-owner1"
const ownerEnvID = "owner-env-branch-id"

// fakeAPIForOwner serves a fake Supabase Management API for owner tests.
type fakeAPIForOwner struct {
	mu       sync.Mutex
	branches []Branch
	golden   Branch
}

func (f *fakeAPIForOwner) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/branches"):
		// List branches
		_ = json.NewEncoder(w).Encode(f.branches)

	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/branches"):
		// Create branch
		var req createBranchBody
		_ = json.NewDecoder(r.Body).Decode(&req)
		newBranch := Branch{
			ID:               ownerEnvID,
			Name:             req.BranchName,
			ProjectRef:       ownerEnvID, // Different from parent project to avoid AF-DB-047
			ParentProjectRef: "stageproj",
			IsDefault:        false,
			Persistent:       true,
			WithData:         false,
			CreatedAt:        time.Now().UTC(),
			GitBranch:        req.GitBranch,
			Status:           "MIGRATIONS_PASSED",
			PreviewStatus:    "ACTIVE_HEALTHY",
		}
		f.branches = append(f.branches, newBranch)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(newBranch)

	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/branches/"):
		// Rename or set persistent
		w.WriteHeader(http.StatusOK)

	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/branches/"):
		// Delete branch
		w.WriteHeader(http.StatusOK)

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/branches/"):
		// Get detail
		id := strings.TrimPrefix(r.URL.Path, "/branches/")
		for _, b := range f.branches {
			if b.ID == id {
				_ = json.NewEncoder(w).Encode(Detail{
					Ref:             b.ID,
					PostgresVersion: "17",
					PostgresEngine:  "17",
					Status:          "ACTIVE_HEALTHY",
					DBHost:          "db." + b.ID + ".supabase.co",
					DBPort:          5432,
					DBUser:          "postgres",
					DBPass:          secrets.New("testpass"),
				})
				return
			}
		}
		http.Error(w, `{"message":"not found"}`, http.StatusNotFound)

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/projects/") && strings.Contains(r.URL.Path, "/api-keys"):
		// Get API keys
		_ = json.NewEncoder(w).Encode([]APIKey{
			{Name: "anon", Type: "legacy", Key: secrets.New("anon-key")},
			{Name: "service_role", Type: "legacy", Key: secrets.New("service-key")},
		})

	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/projects/") && strings.Contains(r.URL.Path, "/config/database/pooler"):
		// Get pooler config
		_ = json.NewEncoder(w).Encode([]Pooler{
			{Identifier: "primary", DatabaseType: "PRIMARY", DBUser: "postgres", DBHost: "pooler.supabase.co", DBPort: 5432, DBName: "postgres", PoolMode: "session"},
		})

	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

func providerForOwnerTest(t *testing.T, fake *fakeAPIForOwner, conn func(Detail) secrets.Value) *Provider {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	p, err := New(Options{
		Token:        secrets.New("sbp_test"),
		ProjectRef:   "stageproj",
		BaseURL:      srv.URL,
		Clock:        clock.New(),
		SeedSQL:      "SELECT 1",
		Version:      17,
		PollInterval: 10 * time.Millisecond,
		PollTimeout:  30 * time.Second,
		ConnOverride: conn,
	})
	require.NoError(t, err)
	return p
}

// TestBranchCreateRecordsTheOwnerInTheAnnotation verifies that when an owner
// is present in the context, it is recorded in the branch's annotation.
func TestBranchCreateRecordsTheOwnerInTheAnnotation(t *testing.T) {
	ctx := context.Background()
	srcURL, tgtURL := stageSourceDBs(t)

	fake := &fakeAPIForOwner{
		branches: []Branch{
			{
				ID: stageGoldenID, Name: PrefixGolden + ownerTestVersion, Status: "MIGRATIONS_PASSED",
				CreatedAt: time.Now().UTC(),
			},
		},
		golden: Branch{
			ID: stageGoldenID, Name: PrefixGolden + ownerTestVersion, Status: "MIGRATIONS_PASSED",
			CreatedAt: time.Now().UTC(),
		},
	}
	p := providerForOwnerTest(t, fake, goldenToSource(srcURL, tgtURL))

	owner := provider.OwnerRecord{
		OwnerHash: "owner-hash-123",
		HostHash:  "host-hash-456",
		PID:       12345,
		Created:   time.Now().UTC(),
		Expires:   time.Now().Add(24 * time.Hour),
	}
	ctxWithOwner := provider.WithOwner(ctx, owner)

	rec := phasetime.New(clock.New(), nil)
	b, err := p.Branch(phasetime.WithStages(ctxWithOwner, rec, "database"), ownerTestVersion, "owner-env")
	require.NoError(t, err)
	require.Equal(t, ownerEnvID, b.ProviderRef)

	// Verify the branch was created with the owner in its annotation
	fake.mu.Lock()
	for _, br := range fake.branches {
		if br.Name == PrefixEnv+branchSafe("owner-env") {
			ann := parseAnnotation(br.GitBranch)
			require.Equal(t, owner.OwnerHash, ann.OwnerHash)
			require.Equal(t, owner.HostHash, ann.HostHash)
			require.Equal(t, owner.PID, ann.PID)
			require.True(t, ann.Expires.Equal(owner.Expires) || ann.Expires.Sub(owner.Expires) < time.Second)
			require.True(t, ann.CreatedAt.Equal(owner.Created) || ann.CreatedAt.Sub(owner.Created) < time.Second)
			require.Equal(t, ownerTestVersion, ann.From)
			require.Equal(t, "owner-env", ann.EnvID)
			fake.mu.Unlock()
			return
		}
	}
	fake.mu.Unlock()
	require.Fail(t, "environment branch not found in fake")
}

// TestAnnotationCarriesNoPathUserOrHostName verifies that the annotation
// built from an OwnerRecord contains no path-looking value, no fake hostname,
// and no fake username.
func TestAnnotationCarriesNoPathUserOrHostName(t *testing.T) {
	owner := provider.OwnerRecord{
		OwnerHash: "owner-hash-123",
		HostHash:  "host-hash-456",
		PID:       12345,
		Created:   time.Now().UTC(),
		Expires:   time.Now().Add(24 * time.Hour),
	}

	ann := annotationFromOwner(owner)
	ann.From = "test-version"
	ann.EnvID = "test-env"
	s := strings.TrimPrefix(ann.String(), annotationPrefix)

	// Should not contain path-looking values (containing / or \)
	require.NotContains(t, s, "/")
	require.NotContains(t, s, "\\")

	// Should not contain the fake hostname or username
	require.NotContains(t, s, "fake-host")
	require.NotContains(t, s, "fake-user")
	require.NotContains(t, s, "localhost")
	require.NotContains(t, s, "127.0.0.1")

	// Should contain the expected hash fields
	require.Contains(t, s, "owner=owner-hash-123")
	require.Contains(t, s, "host=host-hash-456")
	require.Contains(t, s, "pid=12345")
	require.Contains(t, s, "expires=")
}

// TestOldAnnotationStillParses verifies that annotations without the new
// owner fields parse exactly as before.
func TestOldAnnotationStillParses(t *testing.T) {
	oldAnnotation := "antifailure/from=gv_20260101000000_test;env=old-env;rules=rules-hash;project=proj-hash;created=2026-01-01T00%3A00%3A00Z"
	ann := parseAnnotation(oldAnnotation)

	require.Equal(t, "gv_20260101000000_test", ann.From)
	require.Equal(t, "old-env", ann.EnvID)
	require.Equal(t, "rules-hash", ann.Rules)
	require.Equal(t, "proj-hash", ann.Provenance)
	require.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ann.CreatedAt)
	// New fields should be zero
	require.Empty(t, ann.OwnerHash)
	require.Empty(t, ann.HostHash)
	require.Zero(t, ann.PID)
	require.True(t, ann.Expires.IsZero())
}

// TestExistingReturnsTheOwnerAndChangesNothing verifies that Existing returns
// the branch with its parsed owner and makes no changes.
func TestExistingReturnsTheOwnerAndChangesNothing(t *testing.T) {
	ctx := context.Background()
	srcURL, tgtURL := stageSourceDBs(t)

	owner := provider.OwnerRecord{
		OwnerHash: "owner-hash-789",
		HostHash:  "host-hash-012",
		PID:       54321,
		Created:   time.Now().UTC(),
		Expires:   time.Now().Add(24 * time.Hour),
	}

	ann := annotationFromOwner(owner)
	ann.From = ownerTestVersion
	ann.EnvID = "existing-env"

	fake := &fakeAPIForOwner{
		branches: []Branch{
			{
				ID: "existing-branch-id", Name: PrefixEnv + branchSafe("existing-env"),
				IsDefault: false, Status: "MIGRATIONS_PASSED", PreviewStatus: "ACTIVE_HEALTHY",
				CreatedAt: time.Now().UTC(), GitBranch: ann.String(),
			},
		},
		golden: Branch{
			ID: stageGoldenID, Name: PrefixGolden + ownerTestVersion, Status: "MIGRATIONS_PASSED",
			CreatedAt: time.Now().UTC(),
		},
	}
	p := providerForOwnerTest(t, fake, goldenToSource(srcURL, tgtURL))

	existing, found, err := p.Existing(ctx, "existing-env")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "existing-env", existing.Branch.EnvID)
	require.Equal(t, ownerTestVersion, existing.Branch.From)
	require.Equal(t, "existing-branch-id", existing.Branch.ProviderRef)
	require.True(t, existing.HasOwner)
	require.Equal(t, owner.OwnerHash, existing.Owner.OwnerHash)
	require.Equal(t, owner.HostHash, existing.Owner.HostHash)
	require.Equal(t, owner.PID, existing.Owner.PID)

	// Verify no write occurred - branches list unchanged
	fake.mu.Lock()
	require.Len(t, fake.branches, 1)
	require.Equal(t, PrefixEnv+branchSafe("existing-env"), fake.branches[0].Name)
	fake.mu.Unlock()
}

// TestExistingRefusesTheDefaultBranch verifies that Existing refuses with
// AF-DB-048 when the named row is the parent (default) branch.
func TestExistingRefusesTheDefaultBranch(t *testing.T) {
	ctx := context.Background()
	srcURL, tgtURL := stageSourceDBs(t)

	fake := &fakeAPIForOwner{
		branches: []Branch{
			{
				ID: "default-branch-id", Name: PrefixEnv + branchSafe("default-env"),
				IsDefault: true, Status: "MIGRATIONS_PASSED", PreviewStatus: "ACTIVE_HEALTHY",
				CreatedAt: time.Now().UTC(),
			},
		},
		golden: Branch{
			ID: stageGoldenID, Name: PrefixGolden + ownerTestVersion, Status: "MIGRATIONS_PASSED",
			CreatedAt: time.Now().UTC(),
		},
	}
	p := providerForOwnerTest(t, fake, goldenToSource(srcURL, tgtURL))

	existing, found, err := p.Existing(ctx, "default-env")
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-DB-048")
	require.False(t, found)
	require.Equal(t, provider.ExistingBranch{}, existing)
}

// TestExistingReportsNotFound verifies that Existing returns (zero, false, nil)
// when no branch exists for the environment.
func TestExistingReportsNotFound(t *testing.T) {
	ctx := context.Background()
	srcURL, tgtURL := stageSourceDBs(t)

	fake := &fakeAPIForOwner{
		branches: []Branch{},
		golden: Branch{
			ID: stageGoldenID, Name: PrefixGolden + ownerTestVersion, Status: "MIGRATIONS_PASSED",
			CreatedAt: time.Now().UTC(),
		},
	}
	p := providerForOwnerTest(t, fake, goldenToSource(srcURL, tgtURL))

	existing, found, err := p.Existing(ctx, "nonexistent-env")
	require.NoError(t, err)
	require.False(t, found)
	require.Equal(t, provider.ExistingBranch{}, existing)
}

// TestAnnotationRoundTripsTheRunFields verifies that the CI run identity the
// owner record carries survives the annotation's encoding and parsing.
func TestAnnotationRoundTripsTheRunFields(t *testing.T) {
	owner := provider.OwnerRecord{
		OwnerHash: "owner-hash-run",
		HostHash:  "host-hash-run",
		PID:       777,
		Created:   time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC),
		Expires:   time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
		Family:    "family-hash-abc",
		RunID:     12345678901234,
		Attempt:   3,
		Job:       "job-hash-def",
	}

	ann := annotationFromOwner(owner)
	ann.From = ownerTestVersion
	ann.EnvID = "run-fields-env"
	parsed := parseAnnotation(ann.String())

	require.Equal(t, owner.Family, parsed.Family)
	require.Equal(t, owner.RunID, parsed.RunID)
	require.Equal(t, owner.Attempt, parsed.Attempt)
	require.Equal(t, owner.Job, parsed.Job)

	back := ownerFromAnnotation(parsed)
	require.Equal(t, owner, back)
}

// TestAnnotationOmitsZeroRunFields verifies that a branch with no CI run
// identity writes none of the run keys, the same as the other owner keys.
func TestAnnotationOmitsZeroRunFields(t *testing.T) {
	owner := provider.OwnerRecord{
		OwnerHash: "owner-hash-local",
		HostHash:  "host-hash-local",
		PID:       1,
		Created:   time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC),
		Expires:   time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
	}

	s := annotationFromOwner(owner).String()

	require.NotContains(t, s, "fam=")
	require.NotContains(t, s, "run=")
	require.NotContains(t, s, "att=")
	require.NotContains(t, s, "job=")
	require.Equal(t, owner, ownerFromAnnotation(parseAnnotation(s)))
}

// TestExistingReturnsTheRunFields verifies that Existing reports the CI run
// identity recorded on a branch, and that a branch carrying only run fields
// counts as owned.
func TestExistingReturnsTheRunFields(t *testing.T) {
	ctx := context.Background()
	srcURL, tgtURL := stageSourceDBs(t)

	owner := provider.OwnerRecord{
		Family:  "family-hash-existing",
		RunID:   987654321,
		Attempt: 2,
		Job:     "job-hash-existing",
		Created: time.Now().UTC().Truncate(time.Second),
		Expires: time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second),
	}

	ann := annotationFromOwner(owner)
	ann.From = ownerTestVersion
	ann.EnvID = "run-fields-env"

	fake := &fakeAPIForOwner{
		branches: []Branch{
			{
				ID: "run-fields-branch-id", Name: PrefixEnv + branchSafe("run-fields-env"),
				Status: "MIGRATIONS_PASSED", PreviewStatus: "ACTIVE_HEALTHY",
				CreatedAt: time.Now().UTC(), GitBranch: ann.String(),
			},
		},
		golden: Branch{
			ID: stageGoldenID, Name: PrefixGolden + ownerTestVersion, Status: "MIGRATIONS_PASSED",
			CreatedAt: time.Now().UTC(),
		},
	}
	p := providerForOwnerTest(t, fake, goldenToSource(srcURL, tgtURL))

	existing, found, err := p.Existing(ctx, "run-fields-env")
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, existing.HasOwner, "run fields alone make the branch owned")
	require.Equal(t, owner.Family, existing.Owner.Family)
	require.Equal(t, owner.RunID, existing.Owner.RunID)
	require.Equal(t, owner.Attempt, existing.Owner.Attempt)
	require.Equal(t, owner.Job, existing.Owner.Job)
}
