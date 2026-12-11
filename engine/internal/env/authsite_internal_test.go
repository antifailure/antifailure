package env

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

type authSiteProvider struct {
	provider.Database
	seenBranch provider.Branch
	seenURL    string
	err        error
}

func (a *authSiteProvider) Name() string { return "supabase" }

func (a *authSiteProvider) ConfigureAuthSite(_ context.Context, b provider.Branch, siteURL string) error {
	a.seenBranch = b
	a.seenURL = siteURL
	return a.err
}

func authSiteFixture(t *testing.T, journalBranchRef string) (*Orchestrator, *session, *authSiteProvider) {
	t.Helper()
	o, s, _, _ := emptySourceFixture(t, nil)
	ap := &authSiteProvider{}
	s.dbProv = ap
	// The reference the provider needs is in the journal, as it is after af up.
	rec, err := s.journal.Intent(context.Background(), o.envID, "supabase", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(context.Background(), rec.ID, journalBranchRef))
	return o, s, ap
}

func TestConfigureAuthSiteCallsProviderWithJournalledBranchAndURL(t *testing.T) {
	ctx := context.Background()
	o, s, ap := authSiteFixture(t, "branch-ref-1")

	done, err := o.configureAuthSite(ctx, s, "https://env.example.test")
	require.NoError(t, err)
	require.True(t, done)
	require.Equal(t, "branch-ref-1", ap.seenBranch.ProviderRef)
	require.Equal(t, o.envID, ap.seenBranch.EnvID)
	require.Equal(t, "https://env.example.test", ap.seenURL)
}

func TestConfigureAuthSiteDoesNothingWhenURLIsEmpty(t *testing.T) {
	ctx := context.Background()
	o, s, ap := authSiteFixture(t, "branch-ref-1")

	done, err := o.configureAuthSite(ctx, s, "")
	require.NoError(t, err)
	require.False(t, done)
	require.Empty(t, ap.seenBranch.ProviderRef)
	require.Empty(t, ap.seenURL)
}

func TestConfigureAuthSiteDoesNothingWhenProviderDoesNotImplementInterface(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil) // in-memory fake database, no ConfigureAuthSite
	rec, err := s.journal.Intent(ctx, o.envID, "inmemory", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, rec.ID, "branch-ref-1"))

	done, err := o.configureAuthSite(ctx, s, "https://env.example.test")
	require.NoError(t, err)
	require.False(t, done)
}

func TestConfigureAuthSiteRecordsFailureAndRedactsError(t *testing.T) {
	ctx := context.Background()
	o, s, ap := authSiteFixture(t, "branch-ref-1")

	// Register a canary secret that should be redacted.
	canary := "CANARY-KEY-123"
	o.opts.Redactor.Register(canary)
	ap.err = errors.New("supabase: the request failed with " + canary)

	var result Result
	done, err := o.configureAuthSite(ctx, s, "https://env.example.test")
	require.True(t, done)
	require.Error(t, err)

	o.recordAuthSiteFailure(s, &result, err)

	require.Len(t, result.Degraded, 1)
	require.Contains(t, result.Degraded[0], "sign in site address could not be set")
	require.NotContains(t, result.Degraded[0], canary, "the canary secret must be redacted")
}

func TestConfigureAuthSiteDoesNothingWhenNoJournalRecord(t *testing.T) {
	ctx := context.Background()
	o, s, ap := authSiteFixture(t, "") // empty branch ref

	done, err := o.configureAuthSite(ctx, s, "https://env.example.test")
	require.NoError(t, err)
	require.False(t, done)
	require.Empty(t, ap.seenBranch.ProviderRef)
	require.Empty(t, ap.seenURL)
}

func TestApplyAuthSiteSuccessAppendsNothingAndEmitsProgress(t *testing.T) {
	ctx := context.Background()
	o, s, ap := authSiteFixture(t, "branch-ref-1")

	var progressLines []string
	o.progress = func(line string) { progressLines = append(progressLines, line) }

	var result Result
	o.applyAuthSite(ctx, s, &result, "https://env.example.test")

	require.Empty(t, result.Degraded, "success must not append to Degraded")
	require.Len(t, progressLines, 1)
	require.Equal(t, "the branch's sign in site address is the environment's own, and its outbound auth mail is switched off", progressLines[0])
	require.Equal(t, "branch-ref-1", ap.seenBranch.ProviderRef)
	require.Equal(t, "https://env.example.test", ap.seenURL)
}

func TestApplyAuthSiteErrorAppendsDegradedEntry(t *testing.T) {
	ctx := context.Background()
	o, s, ap := authSiteFixture(t, "branch-ref-1")

	canary := "CANARY-KEY-456"
	o.opts.Redactor.Register(canary)
	ap.err = errors.New("supabase: configure failed with " + canary)

	var progressLines []string
	o.progress = func(line string) { progressLines = append(progressLines, line) }

	var result Result
	o.applyAuthSite(ctx, s, &result, "https://env.example.test")

	require.Len(t, result.Degraded, 1)
	require.Contains(t, result.Degraded[0], "sign in site address could not be set")
	require.NotContains(t, result.Degraded[0], canary, "the canary secret must be redacted")
	require.Len(t, progressLines, 1)
	require.Contains(t, progressLines[0], "sign in site address could not be set")
}

func TestApplyAuthSiteNotDoneEmitsNothingAndAppendsNothing(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil) // in-memory fake database, no ConfigureAuthSite
	rec, err := s.journal.Intent(ctx, o.envID, "inmemory", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, rec.ID, "branch-ref-1"))

	var progressLines []string
	o.progress = func(line string) { progressLines = append(progressLines, line) }

	var result Result
	o.applyAuthSite(ctx, s, &result, "https://env.example.test")

	require.Empty(t, result.Degraded, "not done must not append to Degraded")
	require.Empty(t, progressLines, "not done must not emit progress")
}
