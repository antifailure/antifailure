package env

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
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

func clearMailFixture(t *testing.T, journalBranchRef string) (*Orchestrator, *session, *clearMailProvider) {
	t.Helper()
	o, s, ap := authSiteFixture(t, journalBranchRef)
	cp := &clearMailProvider{authSiteProvider: ap}
	s.dbProv = cp
	return o, s, cp
}

func TestClearBranchMail_ClearsTheBranchTheJournalRecorded(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t, "branch-ref-1")

	require.NoError(t, o.clearBranchMail(ctx, s))

	require.Len(t, cp.cleared, 1)
	require.Equal(t, "branch-ref-1", cp.cleared[0].ProviderRef)
	require.Equal(t, o.envID, cp.cleared[0].EnvID)
	require.Empty(t, cp.destroyed, "a successful clear must not tear anything down")
}

// The clear takes no site address, so an empty one cannot skip it. The site
// step is the part that does nothing for an empty address.
func TestClearBranchMail_AnEmptySiteURLStillClears(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t, "branch-ref-1")

	done, err := o.configureAuthSite(ctx, s, "")
	require.NoError(t, err)
	require.False(t, done, "an empty site address sets nothing")
	require.Empty(t, cp.seenURL, "the site address is not set")

	require.NoError(t, o.clearBranchMail(ctx, s))
	require.Len(t, cp.cleared, 1, "the clear happens regardless of the site address")
}

func TestClearBranchMail_AFailedClearIsFatalAndTearsDown(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t, "branch-ref-1")
	cp.clearErr = aferrors.Coded(aferrors.AFDB050, "reason", "the mail settings were refused")

	var progress []string
	o.progress = func(line string) { progress = append(progress, line) }

	err := o.clearBranchMail(ctx, s)

	require.Equal(t, aferrors.AFDB050, codeOf(err), "the coded error is returned unchanged")
	require.NotZero(t, countEnv(cp.destroyed, o.envID), "teardown must destroy this environment's branch")
	require.True(t, containsLineWith(progress, "the branch's mail could not be switched away from production's provider"))
}

// A failure that carries no code is still fatal, and it is given AF-DB-050 with
// a fixed reason. The provider's own text, which here carries a canary, must
// reach neither the error nor any progress line.
func TestClearBranchMail_AnUncodedFailureBecomesAFDB050WithoutProviderText(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t, "branch-ref-1")
	canary := "CANARY-MAIL-321"
	o.opts.Redactor.Register(canary)
	cp.clearErr = errors.New("the provider answered with " + canary)

	var progress []string
	o.progress = func(line string) { progress = append(progress, line) }

	err := o.clearBranchMail(ctx, s)

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	require.NotContains(t, err.Error(), canary)
	for _, line := range progress {
		require.NotContains(t, line, canary, "progress must never carry the provider text")
	}
	require.NotZero(t, countEnv(cp.destroyed, o.envID))
}

// A provider without the capability (Docker, or a database with no mail) has
// nothing to clear. That is not an error, and nothing is torn down.
func TestClearBranchMail_AProviderWithoutTheCapabilityIsNotAnError(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil) // in-memory fake database, no ClearAuthMail
	rec, err := s.journal.Intent(ctx, o.envID, "inmemory", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, rec.ID, "branch-ref-1"))

	var progress []string
	o.progress = func(line string) { progress = append(progress, line) }

	require.NoError(t, o.clearBranchMail(ctx, s))
	require.Empty(t, progress, "nothing was cleared, so nothing is reported")
}

func TestClearBranchMail_NoBranchMeansNothingToClear(t *testing.T) {
	ctx := context.Background()
	o, s, cp := clearMailFixture(t, "") // no committed branch record yet

	require.NoError(t, o.clearBranchMail(ctx, s))
	require.Empty(t, cp.cleared)
}
