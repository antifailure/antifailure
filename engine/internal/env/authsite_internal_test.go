package env

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

type authSiteProvider struct {
	provider.Database
	seenBranch provider.Branch
	seenURL    string
	err        error
	destroyed  []string // the environment id of each Destroy call, in order
}

func (a *authSiteProvider) Name() string { return "supabase" }

func (a *authSiteProvider) Destroy(ctx context.Context, b provider.Branch) error {
	a.destroyed = append(a.destroyed, b.EnvID)
	return a.Database.Destroy(ctx, b)
}

func (a *authSiteProvider) ConfigureAuthSite(_ context.Context, b provider.Branch, siteURL string) error {
	a.seenBranch = b
	a.seenURL = siteURL
	return a.err
}

func authSiteFixture(t *testing.T, journalBranchRef string) (*Orchestrator, *session, *authSiteProvider) {
	t.Helper()
	o, s, _, _ := emptySourceFixture(t, nil)
	ap := &authSiteProvider{Database: fakes.NewInMemoryDatabase()}
	s.dbProv = ap
	s.runtime = fakes.NewRuntime()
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
	require.NoError(t, o.applyAuthSite(ctx, s, &result, "https://env.example.test"))

	require.Empty(t, result.Degraded, "success must not append to Degraded")
	require.Len(t, progressLines, 1)
	require.Equal(t, "the branch's sign in site address is the environment's own; the production mail provider was cleared before the services started (Supabase's built-in mailer, team addresses only, remains)", progressLines[0])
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
	require.NoError(t, o.applyAuthSite(ctx, s, &result, "https://env.example.test"))

	require.Len(t, result.Degraded, 1)
	require.Contains(t, result.Degraded[0], "sign in site address could not be set")
	require.NotContains(t, result.Degraded[0], canary, "the canary secret must be redacted")
	require.Empty(t, ap.destroyed, "a plain failure must not tear the environment down")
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
	require.NoError(t, o.applyAuthSite(ctx, s, &result, "https://env.example.test"))

	require.Empty(t, result.Degraded, "not done must not append to Degraded")
	require.Empty(t, progressLines, "not done must not emit progress")
}

func TestApplyAuthSiteMailRefusalTearsDownAndReturnsCodedError(t *testing.T) {
	ctx := context.Background()
	o, s, ap := authSiteFixture(t, "branch-ref-1")
	ap.err = aferrors.Coded(aferrors.AFDB050, "reason", "the mail settings were refused")

	var progressLines []string
	o.progress = func(line string) { progressLines = append(progressLines, line) }

	var result Result
	err := o.applyAuthSite(ctx, s, &result, "https://env.example.test")

	require.Error(t, err)
	require.Equal(t, aferrors.AFDB050, codeOf(err), "the returned error must carry AF-DB-050")
	// Teardown destroys the branch, then the journal replay in reconcile asks
	// for it again because the record is still committed. Both are the
	// existing af down path, so the proof is that the branch was destroyed.
	require.NotZero(t, countEnv(ap.destroyed, o.envID), "teardown must destroy this environment's branch database")
	require.Empty(t, result.Degraded, "a fatal refusal is not a degraded entry")
	require.True(t, containsLine(progressLines, "removed the database branch"), "teardown must report the database removal")
	require.True(t, containsLineWith(progressLines, "the branch's mail could not be switched away from production's provider"))
}

func TestApplyAuthSiteMailRefusalRedactsCanaryFromProgress(t *testing.T) {
	ctx := context.Background()
	o, s, ap := authSiteFixture(t, "branch-ref-1")
	canary := "CANARY-KEY-789"
	o.opts.Redactor.Register(canary)
	// The provider reason is fixed text by contract; the canary here stands in
	// for a secret that somehow reached a field, and must not reach progress.
	ap.err = aferrors.Coded(aferrors.AFDB050, "reason", "refused with "+canary)

	var progressLines []string
	o.progress = func(line string) { progressLines = append(progressLines, line) }

	var result Result
	err := o.applyAuthSite(ctx, s, &result, "https://env.example.test")

	require.Equal(t, aferrors.AFDB050, codeOf(err))
	require.Empty(t, result.Degraded)
	for _, line := range progressLines {
		require.NotContains(t, line, canary, "progress must never carry the canary")
	}
}

func TestApplyAuthSiteMailRefusalThenRetrySucceedsIsIdempotent(t *testing.T) {
	ctx := context.Background()
	o, s, ap := authSiteFixture(t, "branch-ref-1")
	ap.err = aferrors.Coded(aferrors.AFDB050, "reason", "the mail settings could not be read back")

	var result Result
	require.Error(t, o.applyAuthSite(ctx, s, &result, "https://env.example.test"))
	require.NotZero(t, countEnv(ap.destroyed, o.envID))

	// A retry after the environment is gone: the provider now succeeds, so
	// the second call must return nil and leave the result clean.
	ap.err = nil
	require.NoError(t, o.applyAuthSite(ctx, s, &result, "https://env.example.test"))
	require.Empty(t, result.Degraded)
}

func containsLine(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}
	return false
}

func containsLineWith(lines []string, part string) bool {
	for _, l := range lines {
		if strings.Contains(l, part) {
			return true
		}
	}
	return false
}

func countEnv(ids []string, want string) int {
	n := 0
	for _, id := range ids {
		if id == want {
			n++
		}
	}
	return n
}
