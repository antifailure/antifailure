package supabase

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// ClearBranchMail on its own must clear the branch's mail and nothing else: one
// PATCH, to the branch project, with no site address in it.
func TestClearBranchMail_ClearsTheBranchAndSetsNoSiteAddress(t *testing.T) {
	f, p := newAuthCfgAPI(t)
	f.seed(
		authCfgProduction("main"),
		authCfgEnvBranch(PrefixEnv+"x"),
	)

	require.NoError(t, p.client.ClearBranchMail(context.Background(), authCfgEnvBranchID))

	patches := f.patches()
	require.Len(t, patches, 1, "exactly one PATCH: the mail fields")
	require.Equal(t, "PATCH /projects/"+authCfgEnvBranchRef+"/config/auth", patches[0])
	require.False(t, f.anyCallTo("/projects/"+authCfgProject+"/config/auth"), "never the parent project")

	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotContains(t, f.cfg, "smtp_user", "smtp_user must be cleared")
	require.NotContains(t, f.cfg, "smtp_host", "smtp_host must be cleared")
}

// The production project is refused before any request is sent. The default
// branch row is refused after the detail lookup, so the check there is that no
// PATCH is sent, which is what PatchAuthSite's own test asserts too.
func TestClearBranchMail_RefusesProductionWithoutAPatch(t *testing.T) {
	t.Run("the project ref sends no request at all", func(t *testing.T) {
		f, p := newAuthCfgAPI(t)
		f.seed(authCfgProduction(PrefixEnv + "env_1"))

		err := p.client.ClearBranchMail(context.Background(), authCfgProject)

		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
		require.Empty(t, f.recorded(), "no request of any kind")
	})
	t.Run("the default row sends no PATCH", func(t *testing.T) {
		f, p := newAuthCfgAPI(t)
		f.seed(authCfgProduction(PrefixEnv + "env_1"))

		err := p.client.ClearBranchMail(context.Background(), authCfgDefaultRow)

		require.ErrorIs(t, err, aferrors.Coded(aferrors.AFDB048))
		require.Empty(t, f.patches(), "no PATCH reaches the default branch")
		require.False(t, f.anyCallTo("/projects/"+authCfgProject+"/config/auth"), "never the parent project")
	})
}
