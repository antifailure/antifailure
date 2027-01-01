// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.
package cloudgate

import (
	"context"
	"errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/stretchr/testify/require"
	"testing"
)

type trustedDatabase struct {
	provider.Database
	called bool
	err    error
}

func (d *trustedDatabase) TrustBundle(context.Context, provider.Branch) (string, error) {
	d.called = true
	return "public-ca", d.err
}
func TestDatabaseTrustSurvivesTheEntitlementWrapper(t *testing.T) {
	inner := &trustedDatabase{}
	wrapped := &gatedDatabase{inner: inner}
	bundle, err := wrapped.TrustBundle(context.Background(), provider.Branch{})
	require.NoError(t, err)
	require.Equal(t, "public-ca", bundle)
	require.True(t, inner.called)
	inner.err = errors.New("trust failed")
	_, err = wrapped.TrustBundle(context.Background(), provider.Branch{})
	require.ErrorIs(t, err, inner.err)
}

type findingDatabase struct {
	provider.Database
	err error
}

func (d *findingDatabase) BranchByRef(_ context.Context, b provider.Branch, id string) (provider.BranchState, error) {
	return provider.BranchState{There: true, Name: b.ProviderRef, ID: id}, d.err
}

// Without the question for one database, no removal could tell a renamed one.
func TestTheQuestionForOneDatabaseSurvivesTheEntitlementWrapper(t *testing.T) {
	inner := &findingDatabase{}
	wrapped := &gatedDatabase{inner: inner}
	got, err := wrapped.BranchByRef(context.Background(), provider.Branch{ProviderRef: "one"}, "7")
	require.NoError(t, err)
	require.Equal(t, provider.BranchState{There: true, Name: "one", ID: "7"}, got)
	inner.err = errors.New("no answer")
	_, err = wrapped.BranchByRef(context.Background(), provider.Branch{}, "")
	require.ErrorIs(t, err, inner.err)
	_, err = (&gatedDatabase{inner: &trustedDatabase{}}).BranchByRef(context.Background(), provider.Branch{}, "")
	require.ErrorIs(t, err, provider.ErrUnsupported)
}
