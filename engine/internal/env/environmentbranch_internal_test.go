package env

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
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
	require.Contains(t, result.Degraded[0], "test users could not be created")
	require.Contains(t, result.Degraded[0], "404")
	require.Len(t, *progress, 1)
	require.Eventually(t, func() bool { return len(sink.OfType(events.Warning)) == 1 },
		2*time.Second, 10*time.Millisecond, "a warning event was emitted")
}

// spyDatabase records what Destroy was asked to remove and answers
// BranchExists from a flag, standing for a hosted provider.
type spyDatabase struct {
	provider.Database
	destroyed []provider.Branch
	listed    bool
}

func (d *spyDatabase) Destroy(_ context.Context, b provider.Branch) error {
	d.destroyed = append(d.destroyed, b)
	return nil
}

func (d *spyDatabase) BranchExists(context.Context, provider.Branch) (bool, error) {
	return d.listed, nil
}

// af down printed "removed the database branch" for a Destroy that had been
// given only the environment id, and the paid Supabase branch survived (P4-11).
func TestTeardownDestroysTheBranchByItsJournalledReferenceAndChecksItIsGone(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil)
	spy := &spyDatabase{Database: s.dbProv}
	s.dbProv = spy
	rec, err := s.journal.Intent(ctx, o.envID, spy.Name(), journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, rec.ID, "br-777"))

	require.NoError(t, o.destroyDatabase(ctx, s, o.envID))
	require.Len(t, spy.destroyed, 1)
	require.Equal(t, "br-777", spy.destroyed[0].ProviderRef, "the reference from the journal, not an empty one")

	spy.listed = true
	err = o.destroyDatabase(ctx, s, o.envID)
	require.Error(t, err, "a branch still listed after Destroy is not a removal")
	require.Contains(t, err.Error(), "still listed")
}

// searchingDatabase is a hosted provider that finds a branch by its environment
// when it is given no reference, as Neon and Xata do.
type searchingDatabase struct{ *spyDatabase }

func (searchingDatabase) DestroySearchesAccount() bool { return true }

// Two runs of one pull request have the same environment identifier. The second
// one, stopped before it made a database, must not have the provider look for the
// first one's by that identifier.
func TestTeardownLooksThroughTheAccountOnlyForABranchThisCheckoutBegan(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil)
	spy := &spyDatabase{Database: s.dbProv}
	s.dbProv = searchingDatabase{spy}

	require.ErrorIs(t, o.destroyDatabase(ctx, s, o.envID), errNoBranchMadeHere)
	require.Empty(t, spy.destroyed, "nothing was begun here, so another run's database may be the one it finds")

	rec, err := s.journal.Intent(ctx, o.envID, spy.Name(), journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, o.destroyDatabase(ctx, s, o.envID))
	require.Len(t, spy.destroyed, 1, "a create that never reported back may have left a branch")

	require.NoError(t, s.journal.Compensated(ctx, rec.ID))
	require.ErrorIs(t, o.destroyDatabase(ctx, s, o.envID), errNoBranchMadeHere)
	require.Len(t, spy.destroyed, 1, "that one is gone, so there is nothing left to look for")

	require.NoError(t, s.db.Close())
	err = o.destroyDatabase(ctx, s, o.envID)
	require.Error(t, err)
	require.NotErrorIs(t, err, errNoBranchMadeHere, "a record that cannot be read is said, not taken for an empty one")
	require.Len(t, spy.destroyed, 1)
}

// A create that was refused made nothing, so its record is closed; one that failed
// any other way may have left a branch, so its record stays open.
func TestOnlyACreateThatMadeNothingIsClosedWhenItFails(t *testing.T) {
	for code, made := range map[aferrors.Code]bool{
		aferrors.AFDB004: false, aferrors.AFDB006: false, aferrors.AFDB051: false, aferrors.AFMSK001: false,
		aferrors.AFDB002: true, aferrors.AFDB052: true,
	} {
		require.Equal(t, !made, refusedBeforeMaking(aferrors.Coded(code, "test")), code)
	}
	require.False(t, refusedBeforeMaking(context.DeadlineExceeded), "no answer is not a refusal")
	require.True(t, refusedBeforeMaking(fmt.Errorf("af up: %w", &provider.NotAskedError{Err: context.DeadlineExceeded})),
		"the branches could not be listed, so nothing was asked for")
}

// leavingDatabase finds a branch by the environment's name that is another run's.
type leavingDatabase struct{ *spyDatabase }

func (leavingDatabase) DestroySearchesAccount() bool { return true }

func (d leavingDatabase) Destroy(ctx context.Context, b provider.Branch) error {
	_ = d.spyDatabase.Destroy(ctx, b)
	return &provider.LeftAloneError{Names: []string{"af-env-1"}}
}

// A branch that this run only found is named and is no failure, for the teardown and for
// the replay of the journal after it, and both hand over when the record was written.
func TestABranchOfAnotherRunIsNamedAndIsNoFailure(t *testing.T) {
	ctx := context.Background()
	o, s, progress, _ := emptySourceFixture(t, nil)
	spy := &spyDatabase{Database: s.dbProv}
	s.dbProv = leavingDatabase{spy}
	rec, err := s.journal.Intent(ctx, o.envID, spy.Name(), journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.NoteMade(ctx, rec.ID, "", rec.CreatedAt, o.Owner().Hash))

	require.ErrorIs(t, o.destroyDatabase(ctx, s, o.envID), errNoBranchMadeHere)
	require.Contains(t, strings.Join(*progress, "\n"), "af-env-1")

	reg := o.databaseDeleters(journal.NewRegistry(), s)
	res, err := s.journal.Replay(ctx, o.envID, reg)
	require.NoError(t, err)
	require.Empty(t, res.Failed)
	require.Len(t, spy.destroyed, 2)
	for _, b := range spy.destroyed {
		require.WithinDuration(t, rec.CreatedAt, b.CreatedAt, time.Second)
	}
}

// refusingDatabase refuses every branch because the limit is reached.
type refusingDatabase struct{ *spyDatabase }

func (refusingDatabase) Branch(context.Context, string, string) (provider.Branch, error) {
	return provider.Branch{}, aferrors.Coded(aferrors.AFDB006, "limit", "1")
}

// An af up that is refused closes the record it opened itself, and leaves the one of
// a branch an earlier af up made: that branch is still there.
func TestARefusedCreateLeavesTheRecordOfAnEarlierBranchOpen(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil)
	s.dbProv = refusingDatabase{&spyDatabase{Database: s.dbProv}}

	_, _, _, _, err := o.branchFrom(ctx, s, "v1", "a test")
	require.Error(t, err)
	mine, err := o.mayHaveMadeBranch(ctx, s, o.envID)
	require.NoError(t, err)
	require.False(t, mine, "nothing was made, so nothing is left to look for")

	rec, err := s.journal.Intent(ctx, o.envID, s.dbProv.Name(), journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, rec.ID, "br-777"))
	_, _, _, _, err = o.branchFrom(ctx, s, "v1", "a test")
	require.Error(t, err)
	require.Equal(t, "br-777", o.branchFor(ctx, s, o.envID).ProviderRef, "the earlier branch is still recorded")
}

// A rolling check that was interrupted leaves its copy recorded. af down removes
// it once; a second af down has nothing of its own left and looks for nothing.
func TestRollingDownRemovesAnInterruptedCopyOnceAndClosesItsRecord(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil)
	spy := &spyDatabase{Database: s.dbProv}
	s.dbProv = searchingDatabase{spy}
	child := o.envID + rollingSuffix
	_, err := s.journal.Intent(ctx, child, spy.Name(), journal.KindDatabaseBranch, child, nil)
	require.NoError(t, err)

	td := &Teardown{}
	o.rollingDown(ctx, s, o.envID, td, false)
	require.Empty(t, td.Pending)
	require.Len(t, spy.destroyed, 1, "the recorded copy, and not the control one that was never begun")
	require.Equal(t, child, spy.destroyed[0].EnvID)

	o.rollingDown(ctx, s, o.envID, td, false)
	require.Len(t, spy.destroyed, 1)
}

// A store's branch is found by its journalled reference too, and one store's
// record is not another's.
func TestDatastoreBranchForReadsTheStoresOwnJournalRecord(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil)
	h := &datastoreHandle{prov: &spyDatastore{name: "hosted"}, decl: schema.Datastore{Name: "search"}}
	require.Empty(t, o.datastoreBranchFor(ctx, s, h, o.envID).ProviderRef)

	mine, err := s.journal.Intent(ctx, o.envID, "hosted", journal.KindDatastoreBranch, o.envID+"/search", nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, mine.ID, "ds-1"))
	other, err := s.journal.Intent(ctx, o.envID, "hosted", journal.KindDatastoreBranch, o.envID+"/analytics", nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, other.ID, "ds-2"))
	require.Equal(t, "ds-1", o.datastoreBranchFor(ctx, s, h, o.envID).ProviderRef)
}

type spyDatastore struct {
	provider.Datastore
	name string
}

func (d *spyDatastore) Name() string { return d.name }

type reusedDatastore struct{ spyDatastore }

func (d *reusedDatastore) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	return []provider.GoldenVersion{{ID: "second", Verified: true, Provenance: d.name}}, nil
}

func (d *reusedDatastore) Branch(context.Context, string, string) (provider.Branch, error) {
	return provider.Branch{From: "first", ProviderRef: "ds-1"}, nil
}

func (d *reusedDatastore) ConnString(context.Context, provider.Branch) (secrets.Value, error) {
	return secrets.New("mysql://localhost/copy"), nil
}

func TestADatastoreNamesTheGoldenItsCopyCameFrom(t *testing.T) {
	o, s, _, sink := emptySourceFixture(t, nil)
	prov, err := o.provenanceOf()
	require.NoError(t, err)
	h := &datastoreHandle{decl: schema.Datastore{Name: "search"},
		prov: &reusedDatastore{spyDatastore{name: prov.digest() + ":search"}}}
	_, err = o.datastoreGolden(t.Context(), s, h)
	require.NoError(t, err)
	require.NoError(t, s.bus.Close())
	said := sink.OfType(events.Progress)
	require.NotEmpty(t, said)
	require.Contains(t, said[len(said)-1].Msg, "is made from database copy first")
}

// A store that an app copy has already can be made from an old copy, and says so.
func TestADatastoreMadeFromAnOldCopySaysSo(t *testing.T) {
	o, s, said, _ := emptySourceFixture(t, nil)
	now, err := o.GoldenIdentity()
	require.NoError(t, err)
	for old := range o.oldGoldenIdentities() {
		h := &datastoreHandle{decl: schema.Datastore{Name: "search"}, prov: &stillOldDatastore{reusedDatastore{spyDatastore{name: now + ":search"}}, old + ":search"}}
		_, err = o.datastoreGolden(t.Context(), s, h)
		require.NoError(t, err)
	}
	require.Contains(t, strings.Join(*said, "\n"), "The datastore search of this app copy was made from a copy by an earlier version of af")
}

type stillOldDatastore struct {
	reusedDatastore
	old string
}

func (d *stillOldDatastore) ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	list, err := d.reusedDatastore.ListGoldens(ctx)
	return append(list, provider.GoldenVersion{ID: "first", Verified: true, Provenance: d.old}), err
}

type oldDatastore struct{ spyDatastore }

func (d *oldDatastore) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	return []provider.GoldenVersion{{ID: "gv_old", Verified: true, Provenance: d.name}}, nil
}

func TestADatastoreCopyFromOldDefaultsIsNotCalledSomebodyElses(t *testing.T) {
	for address, next := range map[string]string{
		"clickhouse://reader:secret@events.internal:9000/app": "Run 'af golden refresh' to make a new one",
		// Only the database's copies are published, so there is nothing to pull.
		"": "Set EVENTS_URL here, then run 'af golden refresh'.",
	} {
		o, s, _ := refreshFixture(t, &schema.Database{Golden: &schema.Golden{Storage: schema.StorageLocal, StorageURL: "AF_TEST_STORE"}},
			map[string]string{"EVENTS_URL": address, "AF_TEST_STORE": t.TempDir()})
		published, err := o.goldenStore()
		require.NoError(t, err)
		require.NotNil(t, published)
		require.NotEmpty(t, o.oldGoldenIdentities())
		for old := range o.oldGoldenIdentities() {
			h := &datastoreHandle{decl: schema.Datastore{Name: "events", SourceURLEnv: "EVENTS_URL"}, prov: &oldDatastore{spyDatastore{name: old + ":events"}}}
			_, err = o.datastoreGolden(t.Context(), s, h)
			require.ErrorContains(t, err, "gv_old was made by an earlier version of af")
			var coded *aferrors.Error
			require.True(t, aferrors.As(err, &coded))
			require.Contains(t, coded.NextStep(), next)
		}
	}
}

// Somebody writes database.provider: none while an app copy with a hosted
// database is up. That database still costs money after af down.
func TestTeardownDoesNotForgetADatabaseFromBeforeProviderNone(t *testing.T) {
	ctx := context.Background()
	o, s, _, _ := emptySourceFixture(t, nil)
	o.opts.Manifest.Database = &schema.Database{Provider: schema.DBNone}
	s.dbProv = nil
	require.ErrorIs(t, o.destroyDatabase(ctx, s, o.envID), errNoBranchMadeHere)

	rec, err := s.journal.Intent(ctx, o.envID, "neon", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, s.journal.Commit(ctx, rec.ID, "br-777"))
	err = o.destroyDatabase(ctx, s, o.envID)
	require.NotErrorIs(t, err, errNoBranchMadeHere)
	require.ErrorContains(t, err, "neon from before database.provider was none")
	require.NoError(t, s.journal.Compensated(ctx, rec.ID))

	_, err = s.journal.Intent(ctx, o.envID, "docker", journal.KindDatabaseBranch, o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, o.findEarlierDatabase(ctx, s, o.envID))
	require.Equal(t, "docker", s.dbProv.Name(), "a local one is removed without asking")
}
