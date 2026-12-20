package env

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// TestDecideExistingBranch_SameOwnerResets tests that when the existing branch
// belongs to this checkout (same owner hash), it is reset.
func TestDecideExistingBranch_SameOwnerResets(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "owner123",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-time.Hour),
		},
		Owner:    self,
		HasOwner: true,
	}

	registry := map[string]ownerRegistryEntry{
		"owner123": {CheckoutPath: "/checkout", LockPath: "/lock"},
	}

	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return true },
		EnvironmentHasResources:   func(context.Context) bool { return true },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.True(t, dec.Reset)
	require.Empty(t, dec.Line)
	require.NoError(t, dec.Err)
}

// TestDecideExistingBranch_SameHostDifferentOwnerAliveRefuses tests that when
// another checkout on the same host owns the branch and is alive (lock or
// environment resources), we refuse with AF-DB-051.
func TestDecideExistingBranch_SameHostDifferentOwnerAliveRefuses(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	otherOwner := provider.OwnerRecord{
		OwnerHash: "otherowner",
		HostHash:  "host123", // Same host
		PID:       999,
		Created:   now.Add(-2 * time.Hour),
		Expires:   now.Add(time.Hour),
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-2 * time.Hour),
		},
		Owner:    otherOwner,
		HasOwner: true,
	}

	registry := map[string]ownerRegistryEntry{
		"otherowner": {CheckoutPath: "/other/checkout", LockPath: "/lock/other"},
	}

	// Lock is alive
	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return true },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.False(t, dec.Reset)
	require.Error(t, dec.Err)
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Contains(t, ae.Message(), "/other/checkout")
}

// TestDecideExistingBranch_SameHostDifferentOwnerEnvAliveRefuses tests that when
// another checkout on the same host owns the branch and environment has
// resources, we refuse with AF-DB-051.
func TestDecideExistingBranch_SameHostDifferentOwnerEnvAliveRefuses(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	otherOwner := provider.OwnerRecord{
		OwnerHash: "otherowner",
		HostHash:  "host123",
		PID:       999,
		Created:   now.Add(-2 * time.Hour),
		Expires:   now.Add(time.Hour),
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-2 * time.Hour),
		},
		Owner:    otherOwner,
		HasOwner: true,
	}

	registry := map[string]ownerRegistryEntry{
		"otherowner": {CheckoutPath: "/other/checkout", LockPath: "/lock/other"},
	}

	// Lock dead but environment has resources
	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return true },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.False(t, dec.Reset)
	require.Error(t, dec.Err)
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Contains(t, ae.Message(), "/other/checkout")
}

// TestDecideExistingBranch_SameHostDifferentOwnerBothGoneResets tests that when
// another checkout on the same host owns the branch but both lock and
// environment are gone, we reset with a message.
func TestDecideExistingBranch_SameHostDifferentOwnerBothGoneResets(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	otherOwner := provider.OwnerRecord{
		OwnerHash: "otherowner",
		HostHash:  "host123",
		PID:       999,
		Created:   now.Add(-2 * time.Hour),
		Expires:   now.Add(time.Hour),
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-2 * time.Hour),
		},
		Owner:    otherOwner,
		HasOwner: true,
	}

	registry := map[string]ownerRegistryEntry{
		"otherowner": {CheckoutPath: "/other/checkout", LockPath: "/lock/other"},
	}

	// Both lock and environment gone
	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.True(t, dec.Reset)
	require.Contains(t, dec.Line, "was no longer in use, so it was reset")
	require.Contains(t, dec.Line, "/other/checkout")
	require.NoError(t, dec.Err)
}

// TestDecideExistingBranch_SameHostDifferentOwnerNoRegistryEntryRefuses tests
// that when another checkout on the same host owns the branch but there is no
// registry entry for that owner, we refuse (fail closed).
func TestDecideExistingBranch_SameHostDifferentOwnerNoRegistryEntryRefuses(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	otherOwner := provider.OwnerRecord{
		OwnerHash: "otherowner",
		HostHash:  "host123",
		PID:       999,
		Created:   now.Add(-2 * time.Hour),
		Expires:   now.Add(time.Hour),
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-2 * time.Hour),
		},
		Owner:    otherOwner,
		HasOwner: true,
	}

	// Empty registry - no entry for otherowner
	registry := map[string]ownerRegistryEntry{}

	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.False(t, dec.Reset)
	require.Error(t, dec.Err)
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Contains(t, ae.Message(), "another checkout on this machine")
}

// TestDecideExistingBranch_DifferentHostBeforeExpiryRefuses tests that when the
// owner is on a different host and the lease hasn't expired, we refuse with
// AF-DB-051.
func TestDecideExistingBranch_DifferentHostBeforeExpiryRefuses(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	otherOwner := provider.OwnerRecord{
		OwnerHash: "otherowner",
		HostHash:  "differenthost",
		PID:       999,
		Created:   now.Add(-2 * time.Hour),
		Expires:   now.Add(time.Hour), // Not expired
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-2 * time.Hour),
		},
		Owner:    otherOwner,
		HasOwner: true,
	}

	registry := map[string]ownerRegistryEntry{
		"otherowner": {CheckoutPath: "/other/checkout", LockPath: "/lock/other"},
	}

	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.False(t, dec.Reset)
	require.Error(t, dec.Err)
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Contains(t, ae.Message(), "another machine")
	require.Contains(t, ae.Message(), otherOwner.Expires.Format(time.RFC3339))
}

// TestDecideExistingBranch_DifferentHostZeroExpiryRefuses tests that when the
// owner is on a different host with zero expiry, we treat it as not expired
// (fail closed) and refuse.
func TestDecideExistingBranch_DifferentHostZeroExpiryRefuses(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	otherOwner := provider.OwnerRecord{
		OwnerHash: "otherowner",
		HostHash:  "differenthost",
		PID:       999,
		Created:   now.Add(-2 * time.Hour),
		Expires:   time.Time{}, // Zero expiry
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-2 * time.Hour),
		},
		Owner:    otherOwner,
		HasOwner: true,
	}

	registry := map[string]ownerRegistryEntry{
		"otherowner": {CheckoutPath: "/other/checkout", LockPath: "/lock/other"},
	}

	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.False(t, dec.Reset)
	require.Error(t, dec.Err)
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Contains(t, ae.Message(), "another machine")
	require.Contains(t, ae.Message(), "unknown")
}

// TestDecideExistingBranch_DifferentHostAfterExpiryResets tests that when the
// owner is on a different host and the lease has expired, we reset with a message.
func TestDecideExistingBranch_DifferentHostAfterExpiryResets(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	otherOwner := provider.OwnerRecord{
		OwnerHash: "otherowner",
		HostHash:  "differenthost",
		PID:       999,
		Created:   now.Add(-25 * time.Hour),
		Expires:   now.Add(-time.Hour), // Expired
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-25 * time.Hour),
		},
		Owner:    otherOwner,
		HasOwner: true,
	}

	registry := map[string]ownerRegistryEntry{
		"otherowner": {CheckoutPath: "/other/checkout", LockPath: "/lock/other"},
	}

	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.True(t, dec.Reset)
	require.Contains(t, dec.Line, "passed its expiry, so it was reset")
	require.NoError(t, dec.Err)
}

// TestDecideExistingBranch_LegacyBranchWithJournalRecordResets tests that a
// legacy branch (no owner recorded) with a journal record is reset.
func TestDecideExistingBranch_LegacyBranchWithJournalRecordResets(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-time.Hour),
		},
		Owner:    provider.OwnerRecord{}, // No owner
		HasOwner: false,
	}

	registry := map[string]ownerRegistryEntry{}

	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: true, // Has journal record
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.True(t, dec.Reset)
	require.Contains(t, dec.Line, "A leftover database for this environment was found and reset")
	require.NoError(t, dec.Err)
}

// TestDecideExistingBranch_LegacyBranchAfterTTLResets tests that a legacy branch
// without a journal record but past TTL expiry is reset.
func TestDecideExistingBranch_LegacyBranchAfterTTLResets(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-25 * time.Hour), // Created before TTL
		},
		Owner:    provider.OwnerRecord{Created: now.Add(-25 * time.Hour)},
		HasOwner: false,
	}

	registry := map[string]ownerRegistryEntry{}

	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false, // No journal record
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.True(t, dec.Reset)
	require.Contains(t, dec.Line, "A leftover database for this environment was found and reset")
	require.NoError(t, dec.Err)
}

// TestDecideExistingBranch_LegacyBranchBeforeTTLRefuses tests that a legacy
// branch without a journal record and before TTL expiry is refused.
func TestDecideExistingBranch_LegacyBranchBeforeTTLRefuses(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-time.Hour),
		},
		Owner:    provider.OwnerRecord{Created: now.Add(-time.Hour)},
		HasOwner: false,
	}

	registry := map[string]ownerRegistryEntry{}

	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.False(t, dec.Reset)
	require.Error(t, dec.Err)
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Contains(t, ae.Message(), "a checkout that did not record its owner")
}

// TestDecideExistingBranch_UnknownCaseFailsClosed tests the fail-closed default
// case (should not be reached but handles any unexpected state).
func TestDecideExistingBranch_UnknownCaseFailsClosed(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{
		OwnerHash: "selfowner",
		HostHash:  "host123",
		PID:       100,
		Created:   now.Add(-time.Hour),
		Expires:   now.Add(time.Hour),
	}

	// Branch with owner but owner hash doesn't match self, host hash doesn't
	// match self, and HasOwner is true - this should hit one of the cases above
	// but we test the fail-closed path by providing an owner that doesn't fit
	// any specific case (this is defensive)
	existing := provider.ExistingBranch{
		Branch: provider.Branch{
			EnvID:       "test-env",
			From:        "gv_123",
			ProviderRef: "branch-123",
			CreatedAt:   now.Add(-time.Hour),
		},
		Owner: provider.OwnerRecord{
			OwnerHash: "unknown",
			HostHash:  "unknown",
		},
		HasOwner: true,
	}

	registry := map[string]ownerRegistryEntry{}

	input := ownerPolicyInput{
		Existing:                  existing,
		Self:                      self,
		Now:                       now,
		Registry:                  registry,
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, input)
	require.False(t, dec.Reset)
	require.Error(t, dec.Err)
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Contains(t, ae.Message(), "unknown")
}

// TestOwnerRegistryPath_ReturnsValidPath tests that ownerRegistryPath returns
// a valid path in the user's config directory.
func TestOwnerRegistryPath_ReturnsValidPath(t *testing.T) {
	path, err := ownerRegistryPath()
	require.NoError(t, err)
	require.Contains(t, path, "antifailure")
	require.True(t, strings.HasSuffix(path, "owners.json"))
	// Path should be under the config directory (XDG_CONFIG_HOME or equivalent)
	// On macOS this is ~/Library/Application Support, on Linux it's ~/.config
	// Just verify it's a valid absolute path
	require.True(t, filepath.IsAbs(path))
}

// TestReadOwnerRegistry_NoFileReturnsEmptyMap tests that reading a non-existent
// registry returns an empty map.
func TestReadOwnerRegistry_NoFileReturnsEmptyMap(t *testing.T) {
	oldHome := os.Getenv("HOME")
	oldXDG := os.Getenv("XDG_CONFIG_HOME")
	defer func() {
		os.Setenv("HOME", oldHome)
		os.Setenv("XDG_CONFIG_HOME", oldXDG)
	}()

	tmpDir := t.TempDir()
	os.Setenv("HOME", tmpDir)
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))

	// Create the directory structure so the lock file can be created
	regDir := filepath.Join(tmpDir, "config", "antifailure")
	require.NoError(t, os.MkdirAll(regDir, 0o700))

	reg, err := readOwnerRegistry(filepath.Join(regDir, "owners.json"))
	require.NoError(t, err)
	require.Empty(t, reg)
}

// TestReadOwnerRegistry_ReadsValidJSON tests that a valid registry file is
// parsed correctly.
func TestReadOwnerRegistry_ReadsValidJSON(t *testing.T) {
	oldHome := os.Getenv("HOME")
	oldXDG := os.Getenv("XDG_CONFIG_HOME")
	defer func() {
		os.Setenv("HOME", oldHome)
		os.Setenv("XDG_CONFIG_HOME", oldXDG)
	}()

	tmpDir := t.TempDir()
	os.Setenv("HOME", tmpDir)
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))

	regPath := filepath.Join(tmpDir, "config", "antifailure", "owners.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(regPath), 0o700))
	require.NoError(t, os.WriteFile(regPath, []byte(`{"owner1": {"checkoutPath": "/c1", "lockPath": "/l1"}}`), 0o600))

	reg, err := readOwnerRegistry(regPath)
	require.NoError(t, err)
	require.Len(t, reg, 1)
	require.Equal(t, "/c1", reg["owner1"].CheckoutPath)
	require.Equal(t, "/l1", reg["owner1"].LockPath)
}

// TestReadOwnerRegistry_CorruptFileReturnsError tests that a corrupt registry
// file returns an error.
func TestReadOwnerRegistry_CorruptFileReturnsError(t *testing.T) {
	oldHome := os.Getenv("HOME")
	oldXDG := os.Getenv("XDG_CONFIG_HOME")
	defer func() {
		os.Setenv("HOME", oldHome)
		os.Setenv("XDG_CONFIG_HOME", oldXDG)
	}()

	tmpDir := t.TempDir()
	os.Setenv("HOME", tmpDir)
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))

	regPath := filepath.Join(tmpDir, "config", "antifailure", "owners.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(regPath), 0o700))
	require.NoError(t, os.WriteFile(regPath, []byte(`{not valid json}`), 0o600))

	_, err := readOwnerRegistry(regPath)
	require.Error(t, err)
	require.Contains(t, err.Error(), "parse registry")
}

// TestRecordOwner_CreatesRegistryAtomically tests that recordOwner writes the
// registry atomically with correct permissions.
func TestRecordOwner_CreatesRegistryAtomically(t *testing.T) {
	oldHome := os.Getenv("HOME")
	oldXDG := os.Getenv("XDG_CONFIG_HOME")
	defer func() {
		os.Setenv("HOME", oldHome)
		os.Setenv("XDG_CONFIG_HOME", oldXDG)
	}()

	tmpDir := t.TempDir()
	os.Setenv("HOME", tmpDir)
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))

	regPath := filepath.Join(tmpDir, "config", "antifailure", "owners.json")

	err := recordOwner(context.Background(), regPath, "owner1", ownerRegistryEntry{
		CheckoutPath: "/checkout1",
		LockPath:     "/lock1",
	})
	require.NoError(t, err)

	// Verify file exists and has correct content
	data, err := os.ReadFile(regPath)
	require.NoError(t, err)
	require.Contains(t, string(data), "owner1")
	require.Contains(t, string(data), "/checkout1")
	require.Contains(t, string(data), "/lock1")

	// Verify permissions
	info, err := os.Stat(regPath)
	require.NoError(t, err)
	dirInfo, err := os.Stat(filepath.Dir(regPath))
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		// Windows has no POSIX permission bits: Go reports 0666 for any file
		// that is not read only, so the mode says nothing there.
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		require.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())
	}
}

// TestRecordOwnerSetsACorruptRegistryAside tests that a registry nobody can
// parse is kept beside the registry as .corrupt, and a new registry holding
// only the new entry takes its place, with the owner-only file mode.
func TestRecordOwnerSetsACorruptRegistryAside(t *testing.T) {
	isolateGuardRegistry(t)
	regPath, _ := guardRegistry(t)
	garbage := []byte("{ this is not json")
	require.NoError(t, os.WriteFile(regPath, garbage, 0o600))

	entry := ownerRegistryEntry{CheckoutPath: "/checkout/abc", LockPath: "/checkout/abc/.state/env.lock"}
	require.NoError(t, recordOwner(t.Context(), regPath, "abc123abc123", entry))

	kept, err := os.ReadFile(regPath + ".corrupt")
	require.NoError(t, err)
	require.Equal(t, garbage, kept, "the unreadable registry must be preserved unchanged")

	reg, err := readOwnerRegistry(regPath)
	require.NoError(t, err)
	require.Equal(t, map[string]ownerRegistryEntry{"abc123abc123": entry}, reg)

	info, err := os.Stat(regPath)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		// Windows has no POSIX permission bits: Go reports 0666 for any file
		// that is not read only, so the mode says nothing there.
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

// TestRecordOwner_ConcurrentWritesDontLoseEntries tests that concurrent writes
// don't lose entries (using the lock file).
func TestRecordOwner_ConcurrentWritesDontLoseEntries(t *testing.T) {
	oldHome := os.Getenv("HOME")
	oldXDG := os.Getenv("XDG_CONFIG_HOME")
	defer func() {
		os.Setenv("HOME", oldHome)
		os.Setenv("XDG_CONFIG_HOME", oldXDG)
	}()

	tmpDir := t.TempDir()
	os.Setenv("HOME", tmpDir)
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "config"))

	regPath := filepath.Join(tmpDir, "config", "antifailure", "owners.json")

	done := make(chan error, 2)
	go func() {
		done <- recordOwner(context.Background(), regPath, "owner1", ownerRegistryEntry{CheckoutPath: "/c1", LockPath: "/l1"})
	}()
	go func() {
		done <- recordOwner(context.Background(), regPath, "owner2", ownerRegistryEntry{CheckoutPath: "/c2", LockPath: "/l2"})
	}()

	for i := 0; i < 2; i++ {
		require.NoError(t, <-done)
	}

	reg, err := readOwnerRegistry(regPath)
	require.NoError(t, err)
	require.Len(t, reg, 2)
	require.Equal(t, "/c1", reg["owner1"].CheckoutPath)
	require.Equal(t, "/c2", reg["owner2"].CheckoutPath)
}

// TestOwnerHashFor_DeterministicAnd12HexChars tests that ownerHashFor produces
// a deterministic 12-character hex string.
func TestOwnerHashFor_DeterministicAnd12HexChars(t *testing.T) {
	checkoutPath := "/home/user/project"
	hostname := "myhost"

	hash1 := ownerHashFor(checkoutPath, hostname)
	hash2 := ownerHashFor(checkoutPath, hostname)

	require.Equal(t, hash1, hash2)
	require.Len(t, hash1, 12)
	for _, c := range hash1 {
		require.True(t, (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'), "should be hex")
	}
}

// TestOwnerHashFor_DifferentInputsDifferentHashes tests that different inputs
// produce different hashes.
func TestOwnerHashFor_DifferentInputsDifferentHashes(t *testing.T) {
	hash1 := ownerHashFor("/home/user/project", "host1")
	hash2 := ownerHashFor("/home/user/project", "host2")
	hash3 := ownerHashFor("/home/user/other", "host1")

	require.NotEqual(t, hash1, hash2)
	require.NotEqual(t, hash1, hash3)
	require.NotEqual(t, hash2, hash3)
}

// TestHostHashFor_DeterministicAnd12HexChars tests that hostHashFor produces
// a deterministic 12-character hex string.
func TestHostHashFor_DeterministicAnd12HexChars(t *testing.T) {
	hostname := "myhost"

	hash1 := hostHashFor(hostname)
	hash2 := hostHashFor(hostname)

	require.Equal(t, hash1, hash2)
	require.Len(t, hash1, 12)
	for _, c := range hash1 {
		require.True(t, (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'), "should be hex")
	}
}

// TestHostHashFor_DifferentHostsDifferentHashes tests that different hostnames
// produce different hashes.
func TestHostHashFor_DifferentHostsDifferentHashes(t *testing.T) {
	hash1 := hostHashFor("host1")
	hash2 := hostHashFor("host2")

	require.NotEqual(t, hash1, hash2)
}

// TestOwnerRegistryEntry_Structure tests the ownerRegistryEntry struct fields.
// TestOwnerPolicyInput_Structure tests the ownerPolicyInput struct fields.
// TestOwnerDecision_Structure tests the ownerDecision struct fields.
// TestDecideSelfOwnerHashEmptyRefuses tests that a checkout with no owner hash
// refuses (fail closed), even when a journal record would otherwise reset.
func TestDecideSelfOwnerHashEmptyRefuses(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	in := ownerPolicyInput{
		Existing: provider.ExistingBranch{
			Branch:   provider.Branch{EnvID: "test-env", From: "gv_123", ProviderRef: "branch-123", CreatedAt: now.Add(-time.Hour)},
			HasOwner: false,
		},
		Self:                      provider.OwnerRecord{OwnerHash: ""},
		Now:                       now,
		Registry:                  map[string]ownerRegistryEntry{},
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: true,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, in)
	require.False(t, dec.Reset)
	require.Error(t, dec.Err)
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
}

// TestDecideLegacyZeroCreatedWithoutJournalRefuses tests that a legacy branch
// with no creation time and no journal record refuses, while a journal record
// still resets it first.
func TestDecideLegacyZeroCreatedWithoutJournalRefuses(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	self := provider.OwnerRecord{OwnerHash: "selfowner", HostHash: "host123"}
	existing := provider.ExistingBranch{
		Branch:   provider.Branch{EnvID: "test-env", From: "gv_123", ProviderRef: "branch-123"},
		HasOwner: false,
	}

	base := ownerPolicyInput{
		Existing:                existing,
		Self:                    self,
		Now:                     now,
		Registry:                map[string]ownerRegistryEntry{},
		LockAlive:               func(string) bool { return false },
		EnvironmentHasResources: func(context.Context) bool { return false },
		TTLExpiry:               func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	refused := decideExistingBranch(ctx, base)
	require.False(t, refused.Reset)
	require.Error(t, refused.Err)
	var ae *aferrors.Error
	require.True(t, errors.As(refused.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())
	require.Contains(t, ae.Message(), "a checkout that did not record its owner")

	withJournal := base
	withJournal.JournalHasCommittedBranch = true
	reset := decideExistingBranch(ctx, withJournal)
	require.True(t, reset.Reset)
	require.Contains(t, reset.Line, "A leftover database for this environment was found and reset")
	require.NoError(t, reset.Err)
}

// TestRegistryTempFileNeverBlocks tests that stale temp files left by earlier
// crashes never block a later registry write, and that no temp file is left behind.
func TestRegistryTempFileNeverBlocks(t *testing.T) {
	regDir := filepath.Join(t.TempDir(), "antifailure")
	require.NoError(t, os.MkdirAll(regDir, 0o700))
	regPath := filepath.Join(regDir, "owners.json")

	require.NoError(t, os.WriteFile(filepath.Join(regDir, "owners-stale.tmp"), []byte("garbage"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(regDir, "owners.json.tmp"), []byte("garbage"), 0o600))

	err := recordOwner(context.Background(), regPath, "owner1", ownerRegistryEntry{CheckoutPath: "/c1", LockPath: "/l1"})
	require.NoError(t, err)

	reg, err := readOwnerRegistry(regPath)
	require.NoError(t, err)
	require.Equal(t, "/c1", reg["owner1"].CheckoutPath)

	// Only the planted stale file matches the temp pattern; the write's own temp file was renamed away.
	matches, err := filepath.Glob(filepath.Join(regDir, "owners-*.tmp"))
	require.NoError(t, err)
	require.Len(t, matches, 1)
}

// TestLockBranchDecisionSerializes tests that a second lockBranchDecision for the
// same environment waits until the first is released.
func TestLockBranchDecisionSerializes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	regPath := filepath.Join(t.TempDir(), "antifailure", "owners.json")

	releaseA, err := lockBranchDecision(ctx, regPath, "env-1")
	require.NoError(t, err)

	type result struct {
		release func()
		err     error
	}
	bDone := make(chan result, 1)
	go func() {
		rel, err := lockBranchDecision(ctx, regPath, "env-1")
		bDone <- result{release: rel, err: err}
	}()

	select {
	case r := <-bDone:
		t.Fatalf("second lock returned while the first was still held (err=%v)", r.err)
	case <-time.After(500 * time.Millisecond):
	}

	releaseA()

	select {
	case r := <-bDone:
		require.NoError(t, r.err)
		require.NotNil(t, r.release)
		r.release()
	case <-time.After(15 * time.Second):
		t.Fatal("second lock was not acquired after the first was released")
	}
}

// TestLockBranchDecisionDifferentEnvsDoNotBlock tests that holding the lock for
// one environment does not block another environment.
func TestLockBranchDecisionDifferentEnvsDoNotBlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	regPath := filepath.Join(t.TempDir(), "antifailure", "owners.json")

	releaseA, err := lockBranchDecision(ctx, regPath, "env-a")
	require.NoError(t, err)
	defer releaseA()

	bDone := make(chan error, 1)
	go func() {
		rel, err := lockBranchDecision(ctx, regPath, "env-b")
		if err == nil {
			rel()
		}
		bDone <- err
	}()

	select {
	case err := <-bDone:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("a lock for a different environment was blocked")
	}
}

// TestMachineIDIsStableAndPrivate checks that the machine id survives repeated
// calls, is stored with private modes, and is not the hostname.
func TestMachineIDIsStableAndPrivate(t *testing.T) {
	registryPath := filepath.Join(t.TempDir(), "private", "owners.json")

	first, err := machineID(registryPath)
	require.NoError(t, err)
	require.NotEmpty(t, first)

	second, err := machineID(registryPath)
	require.NoError(t, err)
	require.Equal(t, first, second)

	host, _ := os.Hostname()
	require.NotEqual(t, host, first)
	require.NotContains(t, first, "/")
	require.NotContains(t, first, `\`)

	if runtime.GOOS == "windows" {
		return
	}
	dirInfo, err := os.Stat(filepath.Dir(registryPath))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())

	fileInfo, err := os.Stat(filepath.Join(filepath.Dir(registryPath), "machine-id"))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), fileInfo.Mode().Perm())
}

// TestMachineIDConcurrentFirstUseAgrees checks that many callers racing to create
// the machine id on a fresh directory all receive the same id.
func TestMachineIDConcurrentFirstUseAgrees(t *testing.T) {
	registryPath := filepath.Join(t.TempDir(), "owners.json")

	const callers = 20
	ids := make([]string, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			ids[i], errs[i] = machineID(registryPath)
		}(i)
	}
	close(start)
	wg.Wait()

	for i := 0; i < callers; i++ {
		require.NoError(t, errs[i])
		require.NotEmpty(t, ids[i])
		require.Equal(t, ids[0], ids[i])
	}
}

// TestMachineIDEmptyFileIsAnError checks that an empty machine-id file is never
// returned as an id. The retry wait is shortened so the test stays fast.
func TestMachineIDEmptyFileIsAnError(t *testing.T) {
	prev := machineIDRetries
	machineIDRetries = 2
	t.Cleanup(func() { machineIDRetries = prev })

	dir := t.TempDir()
	registryPath := filepath.Join(dir, "owners.json")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "machine-id"), nil, 0o600))

	id, err := machineID(registryPath)
	require.Error(t, err)
	require.Empty(t, id)
}

// TestOtherMachineIsStillRefusedInsideTheSkewMargin tests that a branch owned by
// another machine is kept while its expiry is only just past, because the two
// clocks may disagree by a few minutes.
func TestOtherMachineIsStillRefusedInsideTheSkewMargin(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	expires := now.Add(-5 * time.Minute)

	in := ownerPolicyInput{
		Existing: provider.ExistingBranch{
			Branch: provider.Branch{CreatedAt: now.Add(-time.Hour)},
			Owner: provider.OwnerRecord{
				OwnerHash: "otherowner", HostHash: "differenthost", Created: now.Add(-time.Hour), Expires: expires,
			},
			HasOwner: true,
		},
		Self:                    provider.OwnerRecord{OwnerHash: "selfowner", HostHash: "host123", Created: now, Expires: now.Add(time.Hour)},
		Now:                     now,
		Registry:                map[string]ownerRegistryEntry{},
		LockAlive:               func(string) bool { return false },
		EnvironmentHasResources: func(context.Context) bool { return false },
		TTLExpiry:               func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, in)
	require.False(t, dec.Reset)
	require.Equal(t, aferrors.AFDB051, codeOf(dec.Err))
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Contains(t, ae.Message(), expires.Format(time.RFC3339), "the refusal still reports the recorded expiry")
}

// TestOtherMachineIsResetAfterExpiryPlusSkew tests that the other machine's
// branch is reset once its expiry plus the skew margin has passed.
func TestOtherMachineIsResetAfterExpiryPlusSkew(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	in := ownerPolicyInput{
		Existing: provider.ExistingBranch{
			Branch: provider.Branch{CreatedAt: now.Add(-time.Hour)},
			Owner: provider.OwnerRecord{
				OwnerHash: "otherowner", HostHash: "differenthost", Created: now.Add(-time.Hour), Expires: now.Add(-ownerExpirySkew - time.Minute),
			},
			HasOwner: true,
		},
		Self:                    provider.OwnerRecord{OwnerHash: "selfowner", HostHash: "host123", Created: now, Expires: now.Add(time.Hour)},
		Now:                     now,
		Registry:                map[string]ownerRegistryEntry{},
		LockAlive:               func(string) bool { return false },
		EnvironmentHasResources: func(context.Context) bool { return false },
		TTLExpiry:               func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, in)
	require.NoError(t, dec.Err)
	require.True(t, dec.Reset)
	require.Contains(t, dec.Line, "passed its expiry")
}

// TestLegacyBranchInsideTheSkewMarginIsRefused tests that a legacy branch whose
// TTL has just passed is kept inside the skew margin.
func TestLegacyBranchInsideTheSkewMarginIsRefused(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	created := now.Add(-24*time.Hour - 5*time.Minute)

	in := ownerPolicyInput{
		Existing: provider.ExistingBranch{
			Branch:   provider.Branch{CreatedAt: created},
			HasOwner: false,
		},
		Self:                    provider.OwnerRecord{OwnerHash: "selfowner", HostHash: "host123", Created: now, Expires: now.Add(time.Hour)},
		Now:                     now,
		Registry:                map[string]ownerRegistryEntry{},
		LockAlive:               func(string) bool { return false },
		EnvironmentHasResources: func(context.Context) bool { return false },
		TTLExpiry:               func(c time.Time) time.Time { return c.Add(24 * time.Hour) },
	}

	dec := decideExistingBranch(ctx, in)
	require.False(t, dec.Reset, "a legacy branch 5 minutes past its TTL is inside the skew margin")
	require.Equal(t, aferrors.AFDB051, codeOf(dec.Err))
}

// TestCIIdentityReadsGitHubActionsAndGitLab tests the pure CI identity: the same
// repository, ref and workflow give the same owner and host on any runner, a
// different ref or workflow gives a different host, and GitLab uses its own
// variables.
func TestCIIdentityReadsGitHubActionsAndGitLab(t *testing.T) {
	gh := func(ref, workflow string) func(string) string {
		env := map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "acme/app", "GITHUB_REF": ref, "GITHUB_WORKFLOW": workflow}
		return func(k string) string { return env[k] }
	}
	c1, ok := ciIdentity(gh("refs/pull/7/merge", "ci"))
	require.True(t, ok)
	c2, ok := ciIdentity(gh("refs/pull/7/merge", "ci"))
	require.True(t, ok)
	require.Equal(t, c1.OwnerHash, c2.OwnerHash, "a rerun of the same workflow on the same ref owns the same branch")
	require.Equal(t, c1.HostHash, c2.HostHash)

	c3, ok := ciIdentity(gh("refs/pull/7/merge", "deploy"))
	require.True(t, ok)
	require.NotEqual(t, c1.OwnerHash, c3.OwnerHash, "another workflow is another owner")
	require.NotEqual(t, c1.HostHash, c3.HostHash, "another workflow on the same ref is another host, so it waits for expiry")

	c4, ok := ciIdentity(gh("refs/pull/8/merge", "ci"))
	require.True(t, ok)
	require.NotEqual(t, c1.HostHash, c4.HostHash, "another ref is another host")

	gl := map[string]string{"GITLAB_CI": "true", "CI_PROJECT_PATH": "acme/app", "CI_COMMIT_REF_NAME": "main", "CI_JOB_NAME": "test"}
	cg, ok := ciIdentity(func(k string) string { return gl[k] })
	require.True(t, ok)
	require.Len(t, cg.OwnerHash, 12)
	require.Len(t, cg.HostHash, 12)
}

// TestCIIdentityNeverContainsTheRepositoryOrRef tests that the CI hashes are
// twelve hex characters and reveal neither the repository nor the ref.
func TestCIIdentityNeverContainsTheRepositoryOrRef(t *testing.T) {
	env := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "secretorg/secretrepo",
		"GITHUB_REF": "refs/heads/secret-branch", "GITHUB_WORKFLOW": "secret-workflow",
	}
	ci, ok := ciIdentity(func(k string) string { return env[k] })
	require.True(t, ok)
	hex12 := regexp.MustCompile(`^[0-9a-f]{12}$`)
	require.True(t, hex12.MatchString(ci.OwnerHash), ci.OwnerHash)
	require.True(t, hex12.MatchString(ci.HostHash), ci.HostHash)
	for _, s := range []string{ci.OwnerHash, ci.HostHash, ci.Family, ci.Job} {
		require.NotContains(t, s, "secretorg")
		require.NotContains(t, s, "secretrepo")
		require.NotContains(t, s, "secret-branch")
	}
}

// sameHostMissingEntryInput is a branch owned by another checkout on this
// machine whose owner has no registry entry, so the decision cannot see its lock.
func sameHostMissingEntryInput(now, expires time.Time) ownerPolicyInput {
	return ownerPolicyInput{
		Existing: provider.ExistingBranch{
			Branch: provider.Branch{
				EnvID: "test-env", From: "gv_123", ProviderRef: "branch-123", CreatedAt: now.Add(-2 * time.Hour),
			},
			Owner: provider.OwnerRecord{
				OwnerHash: "otherowner", HostHash: "host123", PID: 999, Created: now.Add(-2 * time.Hour), Expires: expires,
			},
			HasOwner: true,
		},
		Self: provider.OwnerRecord{
			OwnerHash: "selfowner", HostHash: "host123", PID: 100, Created: now, Expires: now.Add(time.Hour),
		},
		Now:                       now,
		Registry:                  map[string]ownerRegistryEntry{},
		LockAlive:                 func(string) bool { return false },
		EnvironmentHasResources:   func(context.Context) bool { return false },
		JournalHasCommittedBranch: false,
		TTLExpiry:                 func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}
}

// TestDecideSameHostMissingRegistryEntryIsRefusedUntilExpiry tests that a
// missing registry entry on this machine refuses while the owner's expiry is in
// the future, and also when the expiry is unknown.
func TestDecideSameHostMissingRegistryEntryIsRefusedUntilExpiry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

	inside := sameHostMissingEntryInput(now, now.Add(time.Hour))
	dec := decideExistingBranch(ctx, inside)
	require.False(t, dec.Reset)
	var ae *aferrors.Error
	require.True(t, errors.As(dec.Err, &ae))
	require.Equal(t, aferrors.AFDB051, ae.Code())

	unknown := sameHostMissingEntryInput(now, time.Time{})
	dec = decideExistingBranch(ctx, unknown)
	require.False(t, dec.Reset, "a zero expiry is never treated as expired")
	require.Error(t, dec.Err)
}

// TestDecideSameHostMissingRegistryEntryResetsAfterExpiryPlusSkew tests that once
// the owner's expiry plus the skew margin has passed, the branch is reset with
// the same-machine line.
func TestDecideSameHostMissingRegistryEntryResetsAfterExpiryPlusSkew(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	expires := now.Add(-ownerExpirySkew)

	in := sameHostMissingEntryInput(now, expires)
	dec := decideExistingBranch(ctx, in)
	require.NoError(t, dec.Err)
	require.True(t, dec.Reset)
	require.Equal(t, "The database left by an earlier checkout on this machine had passed its expiry, so it was reset.", dec.Line)

	just := sameHostMissingEntryInput(now, now.Add(-ownerExpirySkew+time.Second))
	dec = decideExistingBranch(ctx, just)
	require.False(t, dec.Reset, "one second short of expiry plus skew is still refused")
	require.Error(t, dec.Err)
}

// boundaryOffsets are the instants, measured from an owner's expiry, that pin the
// skew margin: refused strictly inside it, reset from exactly its end on.
var boundaryOffsets = []struct {
	name  string
	off   time.Duration
	reset bool
}{
	{"expiry minus the skew", -ownerExpirySkew, false},
	{"exactly at expiry", 0, false},
	{"one second inside the skew margin", ownerExpirySkew - time.Second, false},
	{"exactly at expiry plus the skew", ownerExpirySkew, true},
	{"one second after expiry plus the skew", ownerExpirySkew + time.Second, true},
}

// TestOtherMachineBoundaryAtTheSkewMargin pins the edge of the skew margin for a
// branch owned by another machine.
func TestOtherMachineBoundaryAtTheSkewMargin(t *testing.T) {
	base := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	for _, c := range boundaryOffsets {
		t.Run(c.name, func(t *testing.T) {
			in := ownerPolicyInput{
				Existing: provider.ExistingBranch{
					Branch: provider.Branch{CreatedAt: base.Add(-time.Hour)},
					Owner: provider.OwnerRecord{
						OwnerHash: "otherowner", HostHash: "differenthost", Created: base.Add(-time.Hour), Expires: base,
					},
					HasOwner: true,
				},
				Self:                    provider.OwnerRecord{OwnerHash: "selfowner", HostHash: "host123", Created: base, Expires: base.Add(time.Hour)},
				Now:                     base.Add(c.off),
				Registry:                map[string]ownerRegistryEntry{},
				LockAlive:               func(string) bool { return false },
				EnvironmentHasResources: func(context.Context) bool { return false },
				TTLExpiry:               func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
			}
			dec := decideExistingBranch(context.Background(), in)
			if c.reset {
				require.NoError(t, dec.Err)
				require.True(t, dec.Reset)
				return
			}
			require.False(t, dec.Reset)
			require.Equal(t, aferrors.AFDB051, codeOf(dec.Err))
		})
	}
}

// TestLegacyBranchBoundaryAtTheSkewMargin pins the same five instants for a legacy
// branch with no owner record, judged against its TTL expiry.
func TestLegacyBranchBoundaryAtTheSkewMargin(t *testing.T) {
	base := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	for _, c := range boundaryOffsets {
		t.Run(c.name, func(t *testing.T) {
			// The TTL expiry is created plus 24 hours, so created = base - 24h puts it at base.
			in := ownerPolicyInput{
				Existing: provider.ExistingBranch{
					Branch:   provider.Branch{CreatedAt: base.Add(-24 * time.Hour)},
					HasOwner: false,
				},
				Self:                    provider.OwnerRecord{OwnerHash: "selfowner", HostHash: "host123", Created: base, Expires: base.Add(time.Hour)},
				Now:                     base.Add(c.off),
				Registry:                map[string]ownerRegistryEntry{},
				LockAlive:               func(string) bool { return false },
				EnvironmentHasResources: func(context.Context) bool { return false },
				TTLExpiry:               func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
			}
			dec := decideExistingBranch(context.Background(), in)
			if c.reset {
				require.NoError(t, dec.Err)
				require.True(t, dec.Reset)
				return
			}
			require.False(t, dec.Reset)
			require.Equal(t, aferrors.AFDB051, codeOf(dec.Err))
		})
	}
}

// TestFallbackMachineMixesTheMachineIDAndTheHostName tests the identity used when
// the per user config directory cannot be used: the first non-empty machine id
// file is mixed into the name, and with none the identity is not distinctive.
func TestFallbackMachineMixesTheMachineIDAndTheHostName(t *testing.T) {
	stubPlatformMachineID(t, "")
	files := func(m map[string]string) func(string) ([]byte, error) {
		return func(name string) ([]byte, error) {
			if body, ok := m[name]; ok {
				return []byte(body), nil
			}
			return nil, os.ErrNotExist
		}
	}

	mid, distinctive := fallbackMachine(files(map[string]string{"/etc/machine-id": "  abc123\n"}), "host1")
	require.True(t, distinctive)
	require.Equal(t, "nohome|"+digest12("abc123")+"|host1", mid)

	mid, distinctive = fallbackMachine(files(map[string]string{
		"/etc/machine-id":          " \n",
		"/var/lib/dbus/machine-id": "xyz\n",
	}), "host1")
	require.True(t, distinctive, "an empty first file falls through to the second")
	require.Equal(t, "nohome|"+digest12("xyz")+"|host1", mid)

	mid, distinctive = fallbackMachine(files(nil), "host1")
	require.False(t, distinctive)
	require.Equal(t, "nohome|host1", mid)
}

// TestDecideSameHostMissingRegistryEntryWithLocalResourcesIsRefused tests that a
// branch whose owner has no registry entry is not reset after its expiry while
// resources of its environment still exist on this machine.
func TestDecideSameHostMissingRegistryEntryWithLocalResourcesIsRefused(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	in := sameHostMissingEntryInput(now, now.Add(-ownerExpirySkew-time.Minute))
	in.EnvironmentHasResources = func(context.Context) bool { return true }

	dec := decideExistingBranch(ctx, in)
	require.False(t, dec.Reset, "resources still exist, so the owner is not gone")
	require.Equal(t, aferrors.AFDB051, codeOf(dec.Err))
	require.False(t, dec.Superseded)
}

// ciFamilyInput is a branch whose owner is a newer run of this checkout's CI
// family, with the given expiry, decided by an older run of the same family.
func ciFamilyInput(now, expires time.Time) ownerPolicyInput {
	return ownerPolicyInput{
		Existing: provider.ExistingBranch{
			Branch: provider.Branch{EnvID: "test-env", From: "gv_123", ProviderRef: "branch-123", CreatedAt: now.Add(-time.Hour)},
			Owner: provider.OwnerRecord{
				OwnerHash: "newerrun", HostHash: "cihost", Family: "fam", RunID: 6, Attempt: 1, Job: "jobx", Created: now.Add(-time.Hour), Expires: expires,
			},
			HasOwner: true,
		},
		Self: provider.OwnerRecord{
			OwnerHash: "olderrun", HostHash: "cihost", Family: "fam", RunID: 5, Attempt: 1, Job: "joby", Created: now, Expires: now.Add(time.Hour),
		},
		Now:                     now,
		Registry:                map[string]ownerRegistryEntry{},
		LockAlive:               func(string) bool { return false },
		EnvironmentHasResources: func(context.Context) bool { return false },
		TTLExpiry:               func(created time.Time) time.Time { return created.Add(24 * time.Hour) },
	}
}

// TestCIFamilyRecordInsideExpiryPlusSkewIsRefused tests that a newer run's record
// of the same family is refused until its expiry plus the skew margin, one second
// short of which it is still refused.
func TestCIFamilyRecordInsideExpiryPlusSkewIsRefused(t *testing.T) {
	ctx := context.Background()
	expires := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	in := ciFamilyInput(expires.Add(-time.Hour), expires)
	in.Now = expires.Add(ownerExpirySkew - time.Second)

	dec := decideExistingBranch(ctx, in)
	require.False(t, dec.Reset)
	require.Equal(t, aferrors.AFDB051, codeOf(dec.Err))
	require.True(t, dec.Superseded)
}

// TestCIFamilyRecordAtExpiryPlusSkewIsReclaimed tests that exactly at expiry plus
// the skew margin, a newer run's dead record is reset, with its own line.
func TestCIFamilyRecordAtExpiryPlusSkewIsReclaimed(t *testing.T) {
	ctx := context.Background()
	expires := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	in := ciFamilyInput(expires.Add(-time.Hour), expires)
	in.Now = expires.Add(ownerExpirySkew)

	dec := decideExistingBranch(ctx, in)
	require.NoError(t, dec.Err)
	require.True(t, dec.Reset)
	require.Equal(t, "A database left by another run of this workflow had passed its expiry, so it was reset.", dec.Line)
}

// TestCIFamilyRecordWithoutExpiryStillRefuses tests that a family record with no
// expiry is refused, since nothing says when it may be reclaimed.
func TestCIFamilyRecordWithoutExpiryStillRefuses(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	in := ciFamilyInput(now, time.Time{})
	in.Now = now.Add(365 * 24 * time.Hour)

	dec := decideExistingBranch(ctx, in)
	require.False(t, dec.Reset)
	require.Equal(t, aferrors.AFDB051, codeOf(dec.Err))
	require.True(t, dec.Superseded)
}

// stubPlatformMachineID makes the platform machine identifier read as id for the
// rest of the test, so no test runs ioreg. An empty id means none is readable.
func stubPlatformMachineID(t *testing.T, id string) {
	t.Helper()
	prev := platformMachineID
	t.Cleanup(func() { platformMachineID = prev })
	platformMachineID = func() string { return id }
}

// TestFallbackMachineUsesThePlatformIDWhenNoFileGivesOne tests that with no
// machine id file giving a value, the platform's own identifier makes the fallback
// name distinctive, and that a file still wins over it.
func TestFallbackMachineUsesThePlatformIDWhenNoFileGivesOne(t *testing.T) {
	files := func(m map[string]string) func(string) ([]byte, error) {
		return func(name string) ([]byte, error) {
			if body, ok := m[name]; ok {
				return []byte(body), nil
			}
			return nil, os.ErrNotExist
		}
	}
	stubPlatformMachineID(t, "1A2B3C4D-PLATFORM")

	mid, distinctive := fallbackMachine(files(nil), "host1")
	require.True(t, distinctive)
	require.Equal(t, "nohome|"+digest12("1A2B3C4D-PLATFORM")+"|host1", mid)

	mid, distinctive = fallbackMachine(files(map[string]string{"/etc/machine-id": "abc123\n"}), "host1")
	require.True(t, distinctive)
	require.Equal(t, "nohome|"+digest12("abc123")+"|host1", mid, "a machine-id file is preferred over the platform id")
}

// TestFallbackMachineIsUnknownWhenNeitherFilesNorThePlatformIDGiveOne tests that
// with no file and no platform id the fallback name is not distinctive.
func TestFallbackMachineIsUnknownWhenNeitherFilesNorThePlatformIDGiveOne(t *testing.T) {
	stubPlatformMachineID(t, "")
	mid, distinctive := fallbackMachine(func(string) ([]byte, error) { return nil, os.ErrNotExist }, "host1")
	require.False(t, distinctive)
	require.Equal(t, "nohome|host1", mid)
}

// TestParseIOPlatformUUID tests that the platform id is read from the IOPlatformUUID
// line of ioreg's output, and that no other output yields an empty id.
func TestParseIOPlatformUUID(t *testing.T) {
	real := `+-o Root  <class IORegistryEntry, id 0x100000100, retain 30>
  {
    "IOPlatformSerialNumber" = "C02XX0XXXXXX"
    "IOPlatformUUID" = "4E1F2A3B-5C6D-4E7F-8A9B-0C1D2E3F4A5B"
    "IOBusyInterest" = "IOCommand is not serializable"
  }`
	require.Equal(t, "4E1F2A3B-5C6D-4E7F-8A9B-0C1D2E3F4A5B", parseIOPlatformUUID(real))
	require.Equal(t, "", parseIOPlatformUUID(`  "IOPlatformSerialNumber" = "C02XX0XXXXXX"`), "no IOPlatformUUID line")
	require.Equal(t, "", parseIOPlatformUUID(""), "empty output")
	require.Equal(t, "", parseIOPlatformUUID(`"IOPlatformUUID" = ""`), "an empty value")
}

// TestIoregIsCalledByAbsolutePath tests that the platform id is read by the absolute
// path of ioreg, so a PATH entry that another program shadows cannot answer for it.
func TestIoregIsCalledByAbsolutePath(t *testing.T) {
	// ioreg is a macOS path, so it is absolute in the slash form on every
	// platform; filepath.IsAbs asks for a drive letter on Windows.
	require.True(t, strings.HasPrefix(ioregPath, "/"), ioregPath)
}

// TestCIIdentityWithoutARunnerNameHasNoRunOrder tests that a GitHub job whose runner
// name or job name is empty is still a CI identity, but with run 0, which the family
// rule never orders, so its owner cannot take over another job's branch.
func TestCIIdentityWithoutARunnerNameHasNoRunOrder(t *testing.T) {
	env := map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "acme/app", "GITHUB_REF": "refs/heads/main",
		"GITHUB_WORKFLOW": "ci", "GITHUB_RUN_ID": "6", "GITHUB_RUN_ATTEMPT": "1", "GITHUB_JOB": "build",
	}
	getenv := func(k string) string { return env[k] }

	ci, ok := ciIdentity(getenv)
	require.True(t, ok, "a missing runner name is still a CI identity")
	require.Equal(t, int64(0), ci.RunID, "a missing runner name is unordered")

	env["RUNNER_NAME"] = "runner-1"
	ci, ok = ciIdentity(getenv)
	require.True(t, ok)
	require.Equal(t, int64(6), ci.RunID, "with a runner name the run is ordered")

	env["RUNNER_NAME"] = ""
	ci, ok = ciIdentity(getenv)
	require.True(t, ok)
	require.Equal(t, int64(0), ci.RunID)
	env["RUNNER_NAME"] = "runner-1"
	env["GITHUB_JOB"] = ""
	ci, ok = ciIdentity(getenv)
	require.True(t, ok)
	require.Equal(t, int64(0), ci.RunID, "an empty job name is unordered too")
}
