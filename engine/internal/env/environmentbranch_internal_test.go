package env

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
)

// The personas step, the SQL loader and the connection helpers asked the
// database provider for a connection to provider.Branch{EnvID: ...} with no
// reference, and the Supabase provider answered GET /v1/branches/ with an empty
// id, so signing in could not work on any hosted run. The reference exists only
// in the journal.
func TestEnvironmentBranchCarriesTheProvidersReferenceFromTheJournal(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil)
	provName := s.dbProv.Name()

	// Nothing journalled yet: no reference, and the environment id is there.
	b := o.environmentBranch(ctx, s)
	require.Equal(t, o.envID, b.EnvID)
	require.Empty(t, b.ProviderRef)

	// An intent that never committed is not a branch.
	_, err := s.journal.Intent(ctx, o.envID, provName, journal.KindDatabaseBranch, "pending-key", nil)
	require.NoError(t, err)
	require.Empty(t, o.environmentBranch(ctx, s).ProviderRef)

	// A committed record for this provider is the branch.
	rec, err := s.journal.Intent(ctx, o.envID, provName, journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, rec.ID, "br-123"))
	require.Equal(t, "br-123", o.environmentBranch(ctx, s).ProviderRef)

	// A record of another provider, or another kind, is not.
	other, err := s.journal.Intent(ctx, o.envID, "someone-else", journal.KindDatabaseBranch, "k2", nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, other.ID, "br-other"))
	vol, err := s.journal.Intent(ctx, o.envID, provName, journal.KindVolume, "k3", nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, vol.ID, "vol-1"))
	require.Equal(t, "br-123", o.environmentBranch(ctx, s).ProviderRef)

	// A branch that was deleted is gone, and a newer one replaces it.
	require.NoError(t, s.journal.Compensated(ctx, rec.ID))
	require.Empty(t, o.environmentBranch(ctx, s).ProviderRef)
	again, err := s.journal.Intent(ctx, o.envID, provName, journal.KindDatabaseBranch, "k4", nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, again.ID, "br-456"))
	require.Equal(t, "br-456", o.environmentBranch(ctx, s).ProviderRef)
}

// A read only session builds no journal, and the helper must still find the
// branch through the state database.
func TestEnvironmentBranchWorksWithoutASessionJournal(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil)
	rec, err := s.journal.Intent(ctx, o.envID, s.dbProv.Name(), journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, rec.ID, "br-789"))
	s.journal = nil
	require.Equal(t, "br-789", o.environmentBranch(ctx, s).ProviderRef)
}

func TestAFailedPersonasStepIsReportedAsDegradedNotJustPrintedOnce(t *testing.T) {
	o, s, progress, sink := emptySourceFixture(t, nil)
	var result Result
	o.recordPersonaFailure(s, &result, errors.New("supabase: 404: Cannot GET /v1/branches/"))

	require.Len(t, result.Degraded, 1)
	require.Contains(t, result.Degraded[0], "personas could not be created")
	require.Contains(t, result.Degraded[0], "404")
	require.Len(t, *progress, 1)
	require.Eventually(t, func() bool { return len(sink.OfType(events.Warning)) == 1 },
		2*time.Second, 10*time.Millisecond, "a warning event was emitted")
}
