package env

import (
	"context"
	"errors"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// ErrAlreadyMasked is safe to show to both CLI and MCP callers.
var ErrAlreadyMasked = errors.New("This branch came from an already masked copy. Masking it again can bring back the original data. Use 'af mask plan' and 'af mask preview' to try rules. Run 'af golden refresh' to use them on a fresh copy.")

var errMaskOrigin = errors.New("The database provider could not confirm where this branch came from. Nothing was changed. Use 'af mask plan' and 'af mask preview' to try rules, then 'af golden refresh' to use them.")

// The journal carries the provider reference but not the source. Check
// the actual branch, even if its golden has since been deleted.
func withUnmaskedBranch(ctx context.Context, db provider.Database, b provider.Branch, apply func() (masking.Result, error)) (masking.Result, error) {
	refused := masking.Result{Refused: true}
	if b.From != "" {
		return refused, ErrAlreadyMasked
	}
	if inspector, ok := db.(provider.BranchInspector); ok {
		current, found, err := inspector.Existing(ctx, b.EnvID)
		if err != nil {
			return refused, errMaskOrigin
		}
		if found && current.Branch.From != "" {
			return refused, ErrAlreadyMasked
		}
	}
	resources, err := db.Inventory(ctx)
	if err != nil {
		return refused, errMaskOrigin
	}
	found := false
	for _, r := range resources {
		if r.EnvID != b.EnvID && (b.ProviderRef == "" || r.ID != b.ProviderRef) {
			continue
		}
		if r.Kind == "golden" || r.Kind == "candidate" {
			continue
		}
		// Providers store the source as a version, a parent or a snapshot.
		for _, key := range []string{"golden", "from", "version", "parent", "snapshot", "antifailure-version", "af-version-0"} {
			if r.Labels[key] != "" {
				return refused, ErrAlreadyMasked
			}
		}
		if r.Kind == "branch" || strings.HasSuffix(r.Kind, "/branch") || b.ProviderRef != "" && b.ProviderRef == r.ID {
			found = true
		}
	}
	if !found {
		return refused, errMaskOrigin
	}
	return apply()
}
