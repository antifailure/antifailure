package env

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

type maskInventory struct {
	provider.Database
	resources []provider.Resource
	err       error
}

func (db maskInventory) Inventory(context.Context) ([]provider.Resource, error) {
	return db.resources, db.err
}

type maskInspection struct{ maskInventory }

func (db maskInspection) Existing(context.Context, string) (provider.ExistingBranch, bool, error) {
	return provider.ExistingBranch{Branch: provider.Branch{From: "copy"}}, true, nil
}

func TestMaskApplySource(t *testing.T) {
	b := provider.Branch{EnvID: "test", ProviderRef: "ref"}
	apply := func(db provider.Database, branch provider.Branch, want error) {
		t.Helper()
		calls := 0
		result, err := withUnmaskedBranch(t.Context(), db, branch, func() (masking.Result, error) {
			calls++
			return masking.Result{Rows: 1}, nil
		})
		require.ErrorIs(t, err, want)
		if want == nil {
			require.Equal(t, 1, calls)
			require.EqualValues(t, 1, result.Rows)
			return
		}
		require.Zero(t, calls)
		require.True(t, result.Refused)
		require.Zero(t, result.Rows)
		for _, s := range []string{"af mask plan", "af mask preview", "af golden refresh"} {
			require.ErrorContains(t, err, s)
		}
	}
	clean := maskInventory{resources: []provider.Resource{{Kind: "branch", EnvID: b.EnvID, ID: b.ProviderRef}, {Kind: "branch", EnvID: "other", Labels: map[string]string{"golden": "copy"}}}}
	apply(clean, b, nil)
	apply(clean, provider.Branch{EnvID: "test", From: "copy"}, ErrAlreadyMasked)
	apply(maskInspection{clean}, b, ErrAlreadyMasked)
	apply(maskInventory{}, b, errMaskOrigin)
	apply(maskInventory{err: errors.New("unavailable")}, b, errMaskOrigin)
	for _, key := range []string{"golden", "from", "version", "snapshot", "parent", "antifailure-version", "af-version-0"} {
		apply(maskInventory{resources: []provider.Resource{{Kind: "branch", EnvID: "test", Labels: map[string]string{key: "copy"}}}}, b, ErrAlreadyMasked)
	}
	apply(maskInventory{resources: []provider.Resource{{Kind: "branch", EnvID: "sanitized", ID: "ref", Labels: map[string]string{"parent": "copy"}}}}, b, ErrAlreadyMasked)
}
