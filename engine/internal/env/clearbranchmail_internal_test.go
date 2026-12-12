package env

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// clearMailProvider adds the mail clear to the auth site fake. It records each
// branch it was asked to clear, and returns clearErr from the clear.
type clearMailProvider struct {
	*authSiteProvider
	cleared  []provider.Branch
	clearErr error
}

func (c *clearMailProvider) ClearAuthMail(_ context.Context, b provider.Branch) error {
	c.cleared = append(c.cleared, b)
	return c.clearErr
}

func clearMailFixture(t *testing.T) (*Orchestrator, *session, *clearMailProvider) {
	t.Helper()
	o, s, ap := authSiteFixture(t, "branch-ref-1")
	cp := &clearMailProvider{authSiteProvider: ap}
	s.dbProv = cp
	return o, s, cp
}

// The branch the helper clears is the one it is handed, which is the one the
// database provider returned. It is not looked up again.
func TestClearMailOnBranch_ClearsTheBranchItIsGiven(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t)
	b := provider.Branch{EnvID: o.envID, ProviderRef: "branch-ref-1"}

	require.NoError(t, o.clearMailOnBranch(ctx, s, b))

	require.Len(t, cp.cleared, 1)
	require.Equal(t, "branch-ref-1", cp.cleared[0].ProviderRef)
	require.Equal(t, o.envID, cp.cleared[0].EnvID)
	require.Empty(t, cp.destroyed, "a successful clear must not tear anything down")
}

// The clear takes no site address, so an empty one cannot skip it. The site
// step is the part that does nothing for an empty address.
func TestClearMailOnBranch_AnEmptySiteURLStillClears(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t)
	b := provider.Branch{EnvID: o.envID, ProviderRef: "branch-ref-1"}

	done, err := o.configureAuthSite(ctx, s, "")
	require.NoError(t, err)
	require.False(t, done, "an empty site address sets nothing")
	require.Empty(t, cp.seenURL, "the site address is not set")

	require.NoError(t, o.clearMailOnBranch(ctx, s, b))
	require.Len(t, cp.cleared, 1, "the clear happens regardless of the site address")
}

// The helper reports the failure and leaves the removal to its caller, which
// knows what it made. Here nothing is removed by the helper itself.
func TestClearMailOnBranch_AFailedClearIsFatalAndIsReturnedUnchanged(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t)
	cp.clearErr = aferrors.Coded(aferrors.AFDB050, "reason", "the mail settings were refused")
	b := provider.Branch{EnvID: o.envID, ProviderRef: "branch-ref-1"}

	err := o.clearMailOnBranch(ctx, s, b)

	require.Equal(t, aferrors.AFDB050, codeOf(err), "the coded error is returned unchanged")
	require.Empty(t, cp.destroyed, "the helper removes nothing; its caller decides")
}

// A failure that carries no code is still fatal, and it is given AF-DB-050 with
// a fixed reason. The provider's own text, which here carries a canary, must
// reach neither the error nor any progress line.
func TestClearMailOnBranch_AnUncodedFailureBecomesAFDB050WithoutProviderText(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t)
	canary := "CANARY-MAIL-321"
	o.opts.Redactor.Register(canary)
	cp.clearErr = errors.New("the provider answered with " + canary)
	b := provider.Branch{EnvID: o.envID, ProviderRef: "branch-ref-1"}

	var progress []string
	o.progress = func(line string) { progress = append(progress, line) }

	err := o.clearMailOnBranch(ctx, s, b)

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	require.NotContains(t, err.Error(), canary)
	for _, line := range progress {
		require.NotContains(t, line, canary, "progress must never carry the provider text")
	}
}

// A branch with no provider reference cannot be cleared, and a provider that
// can clear must not treat that as nothing to do. The refusal is AF-DB-050 and
// the provider is never asked.
func TestClearMailOnBranch_AnEmptyReferenceIsRefusedNotSkipped(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t)

	err := o.clearMailOnBranch(ctx, s, provider.Branch{EnvID: o.envID})

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	require.Empty(t, cp.cleared, "a branch with no reference is never sent to the provider")
}

// A provider without the capability (Docker, or a database with no mail) has
// nothing to clear. That is not an error, and nothing is reported.
func TestClearMailOnBranch_AProviderWithoutTheCapabilityIsNotAnError(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil) // in-memory fake database, no ClearAuthMail

	var progress []string
	o.progress = func(line string) { progress = append(progress, line) }

	require.NoError(t, o.clearMailOnBranch(ctx, s, provider.Branch{EnvID: o.envID}))
	require.Empty(t, progress, "nothing was cleared, so nothing is reported")
}
