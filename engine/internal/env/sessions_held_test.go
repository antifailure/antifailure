package env

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const heldSays = " was not deleted, and it can still hold real people's sessions."

// sessionsFail makes every emptying fail until the returned function is called.
func sessionsFail(t *testing.T) (works func()) {
	t.Helper()
	was := emptySessionsAt
	t.Cleanup(func() { emptySessionsAt = was })
	emptySessionsAt = func(context.Context, string, personas.SessionRules) (personas.EmptiedSessions, error) {
		return personas.EmptiedSessions{}, errors.New("permission denied for table sessions")
	}
	return func() { emptySessionsAt = was }
}

// upHeld is what af up does with a database whose sessions cannot be removed: it takes
// the one that is there or makes one, and then removes the app copy.
func (f *guardFixture) upHeld(t *testing.T, fresh bool) error {
	t.Helper()
	f.o.opts.FreshDatabase = fresh
	_, b, _, _, err := f.o.branchFrom(t.Context(), f.s, "v1", "a test")
	require.NoError(t, err)
	_, err = f.o.emptySessions(t.Context(), f.s, b, nil)
	require.Equal(t, aferrors.AFDB053, codeOf(err))
	return f.o.removeAfter(t.Context(), f.s, err, sessionsStay)
}

func requireHeld(t *testing.T, td *Teardown, name string) {
	t.Helper()
	require.Len(t, td.Pending, 1)
	p := td.Pending[0]
	require.Equal(t, "database", p.Kind)
	require.True(t, p.Sessions)
	require.False(t, p.Unproven, "it counts against the change")
	require.Contains(t, p.Reason, "The database "+name+heldSays)
	require.Contains(t, p.Reason, "Delete it where your databases are hosted")
	require.Contains(t, p.Reason, "Or empty its session tables there")
}

func requireSaysHeld(t *testing.T, err error, name string) {
	t.Helper()
	require.Equal(t, aferrors.AFDB053, codeOf(err))
	var held *HeldDatabaseError
	require.ErrorAs(t, err, &held)
	require.Equal(t, name, held.Name)
	var coded *aferrors.Error
	require.ErrorAs(t, err, &coded)
	for _, said := range []string{err.Error(), coded.Message()} { // the report and the terminal
		require.Contains(t, said, "permission denied for table sessions. The database "+name+heldSays)
		require.Contains(t, said, "Delete it where your databases are hosted")
	}
}

// Whoever made the database, and however its provider says so: one that stays with real
// sessions in it is named, and is never a leftover that does not count. That is so in the
// run itself, in the teardown at its end and in every later one, until it is gone.
func TestADatabaseThatKeepsItsSessionsHoldsTheChange(t *testing.T) {
	for name, c := range map[string]struct {
		wrap    func(*onceDB) provider.Database
		another bool // checkout made it
	}{
		"only found, log":            {func(d *onceDB) provider.Database { return d }, true},
		"nobody knows, own server":   {func(d *onceDB) provider.Database { return &serverDB{onceDB: d, refusal: ownedBy("")} }, true},
		"nobody knows, Docker":       {func(d *onceDB) provider.Database { return &refusingDB{&checkedDB{onceDB: d, refusal: ownedBy("")}} }, true},
		"it searches the account":    {func(d *onceDB) provider.Database { return searchingDB{d} }, true},
		"made here, will not go":     {func(d *onceDB) provider.Database { return stuckDB{d} }, false},
		"made here, says it is gone": {func(d *onceDB) provider.Database { return ghostDB{d} }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, db, did := freshFixture(t)
			sessionsFail(t)
			if c.another {
				_, err := db.Branch(t.Context(), "v1", f.o.envID)
				require.NoError(t, err)
			}
			f.s.dbProv = c.wrap(db)
			f.o.MarkFreshDatabase() // af ci goes on with the database it finds

			requireSaysHeld(t, f.upHeld(t, true), "database-1")
			require.NotContains(t, strings.Join(*did, "\n"), "deleted")

			requireHeld(t, f.down(t), "database-1")
			// Another process knows it from the state of the checkout.
			g := newGuardFixture(t, f.w, f.root)
			g.s.dbProv, g.s.runtime = f.s.dbProv, f.s.runtime
			requireHeld(t, g.down(t), "database-1")
			requireHeld(t, g.down(t), "database-1")

			// Somebody deleted it by hand.
			f.s.dbProv = emptied{db}
			require.Empty(t, f.down(t).Pending)
			f.s.dbProv = &onceDB{fakeDB: newFakeDB("probe"), did: did}
			f.o.opts.goOn = nil
			require.NoError(t, f.up(t, false))
			require.Empty(t, f.down(t).Pending, "a new database under that name is not the old one")
		})
	}
}

// refusingDB refuses to delete what it cannot name the owner of, as Docker does.
type refusingDB struct{ *checkedDB }

func (d *refusingDB) Destroy(ctx context.Context, b provider.Branch) error {
	if _, there := d.branches[b.EnvID]; there {
		return d.refusal
	}
	return nil
}

// searchingDB is a provider that needs a reference, or looks through the whole account.
type searchingDB struct{ *onceDB }

func (searchingDB) DestroySearchesAccount() bool { return true }

type stuckDB struct{ *onceDB }

func (d stuckDB) Destroy(_ context.Context, b provider.Branch) error {
	if _, there := d.branches[b.EnvID]; there {
		return errors.New("no answer")
	}
	return nil
}

// ghostDB answers a removal with success and still has the database.
type ghostDB struct{ *onceDB }

func (ghostDB) Destroy(context.Context, provider.Branch) error { return nil }

// af up --fresh makes the database itself, so it can delete it, and says nothing of one.
func TestUpFresh_ADatabaseWithSessionsThatItMadeIsRemoved(t *testing.T) {
	f, db, did := freshFixture(t)
	require.NoError(t, f.up(t, false))
	*did = nil
	sessionsFail(t)
	err := f.upHeld(t, true)
	require.Equal(t, aferrors.AFDB053, codeOf(err))
	require.NotContains(t, err.Error(), heldSays)
	require.Equal(t, []string{"stopped the services", "deleted database-1", "made database-2", "deleted database-2"}, *did)
	require.Empty(t, db.branches)
	require.Empty(t, f.down(t).Pending)
}

// A provider that can be asked for the owner of a branch.
func TestADatabaseThatKeepsItsSessions_WithAnInspectingProvider(t *testing.T) {
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	isolateGuardRegistry(t)
	id, db := f.o.envID, f.w.db
	branch := provider.Branch{EnvID: id, ProviderRef: "branch-" + id}
	leave := func(what func() error) *Teardown {
		t.Helper()
		sessionsFail(t)
		f.create(t)
		_, err := f.o.emptySessions(t.Context(), f.s, branch, nil)
		require.Equal(t, aferrors.AFDB053, codeOf(err))
		require.NoError(t, what())
		requireSaysHeld(t, f.o.removeAfter(t.Context(), f.s, err, sessionsStay), branch.ProviderRef)
		return f.down(t)
	}
	// Another checkout owns it by the time it is to be removed.
	stored := provider.ExistingBranch{}
	requireHeld(t, leave(func() error {
		stored = db.stored(id)
		other := stored
		other.Owner.OwnerHash, other.Owner.HostHash, other.HasOwner = "another", "far", true
		db.plant(id, other)
		return nil
	}), branch.ProviderRef)

	// It is that run's own now, so the removal is a quiet success. The rows are the same.
	var held *HeldDatabaseError
	require.ErrorAs(t, f.o.stillHeld(t.Context(), f.s, id, nil), &held)

	// A run that replaced it by a new one has nothing of the old one in it.
	other := stored
	other.Branch.ProviderRef = "a-new-one"
	db.plant(id, other)
	require.NoError(t, f.o.stillHeld(t.Context(), f.s, id, nil))
	left, err := f.s.db.Meta(t.Context(), heldKey(id))
	require.NoError(t, err)
	require.Empty(t, left)
}

// The next run that empties the database settles it.
func TestADatabaseThatWasEmptiedAfterAllIsNotHeldAnyMore(t *testing.T) {
	f, db, _ := freshFixture(t)
	_, err := db.Branch(t.Context(), "v1", f.o.envID)
	require.NoError(t, err)
	works := sessionsFail(t)
	requireSaysHeld(t, f.upHeld(t, false), "database-1")
	requireHeld(t, f.down(t), "database-1")
	works()
	require.NoError(t, f.up(t, false))
	_, err = f.o.emptySessions(t.Context(), f.s, db.branches[f.o.envID], nil)
	require.NoError(t, err)
	require.Empty(t, f.down(t).Pending, "it was only found, and there is nothing in it")
	require.Len(t, db.branches, 1)
}

// Nobody is told to delete what may be production.
func TestAHeldDatabaseThatMayBeProductionIsNotToBeDeleted(t *testing.T) {
	for source, same := range map[string]bool{"postgres://fake/database-1": true, "postgres://%%": true, "postgres://prod.test/shop": false} {
		f, db, _ := freshFixture(t)
		_, err := db.Branch(t.Context(), "v1", f.o.envID)
		require.NoError(t, err)
		sessionsFail(t)
		f.o.opts.Manifest.Database.SourceURLEnv = "PROD_URL"
		f.o.opts.Secrets = secrets.NewChain(secrets.NewProvidedSource("production", map[string]string{"PROD_URL": source}))
		err = f.upHeld(t, false)
		require.ErrorContains(t, err, "The database database-1"+heldSays)
		require.Equal(t, same, strings.Contains(err.Error(), "Do not delete it before you have made sure that it is a copy"), source)
		require.Equal(t, !same, strings.Contains(err.Error(), "Delete it where"), source)
	}
}

// The temporary copies of the checks have names of their own, and af down finds them in the log.
func TestATemporaryCopyThatKeepsItsSessionsIsHeldToo(t *testing.T) {
	f, db, _ := freshFixture(t)
	sessionsFail(t)
	b, err := f.o.scratchBranch(t.Context(), f.s, "v1", f.o.envID+"-rehearsal", nil)
	require.NoError(t, err)
	_, err = f.o.emptySessions(t.Context(), f.s, b, nil)
	require.Error(t, err)
	// Nothing in the log proves that it was made here.
	_, err = f.s.db.SQL().ExecContext(t.Context(), "UPDATE journal SET compensation = '{}'")
	require.NoError(t, err)
	requireHeld(t, f.down(t), b.ProviderRef)
	requireHeld(t, f.down(t), b.ProviderRef)
	records, err := f.s.journal.Pending(t.Context(), f.o.envID)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, journal.KindDatabaseCopy, records[0].Kind)

	// The copy of the check with the previous release has the name of its environment.
	rolling := f.o.envID + rollingSuffix
	b, err = db.Branch(t.Context(), "v1", rolling)
	require.NoError(t, err)
	_, err = f.o.emptySessions(t.Context(), f.s, b, nil)
	require.Error(t, err)
	td := &Teardown{EnvID: f.o.envID}
	f.o.rollingDown(t.Context(), f.s, f.o.envID, td, false)
	requireHeld(t, td, b.ProviderRef)
	require.Nil(t, td.held, "the error of af up is about its own database")
}

// Where nobody can say that it is gone, it is not taken for gone.
func TestAHeldDatabaseIsNotForgottenWithoutAnAnswer(t *testing.T) {
	f, db, _ := freshFixture(t)
	sessionsFail(t)
	b, err := db.Branch(t.Context(), "v1", f.o.envID)
	require.NoError(t, err)
	_, err = f.o.emptySessions(t.Context(), f.s, b, nil)
	require.Error(t, err)
	var held *HeldDatabaseError
	id := f.o.envID

	f.s.dbProv = brokenList{db}
	require.ErrorAs(t, f.o.stillHeld(t.Context(), f.s, id, errNoBranchMadeHere), &held, "the list cannot be read")
	require.Equal(t, "database-1", held.Name)
	f.s.dbProv = emptied{db}
	require.ErrorAs(t, f.o.stillHeld(t.Context(), f.s, id, errors.New("no answer")), &held, "it is not listed, and the removal failed")
	require.ErrorContains(t, held, "no answer")

	f.s.dbProv = db
	require.NoError(t, f.s.db.SetMeta(t.Context(), heldKey(id), "not what we write"))
	require.ErrorAs(t, f.o.stillHeld(t.Context(), f.s, id, errNoBranchMadeHere), &held, "the note cannot be read")

	f.s.dbProv = emptied{db}
	require.ErrorAs(t, f.o.stillHeld(t.Context(), f.s, id, errNoBranchMadeHere), &held, "nobody knows any more which one it was")
	require.NoError(t, f.s.db.SetMeta(t.Context(), heldKey(id), `{"ref":"database-1"}`))
	require.NoError(t, f.s.db.SetMeta(t.Context(), sourceKey(id), "same"))
	require.ErrorIs(t, f.o.stillHeld(t.Context(), f.s, id, errNoBranchMadeHere), errNoBranchMadeHere)
	_, noted := f.o.heldNoteOf(t.Context(), f.s, id)
	require.False(t, noted, "nor is anything left of what it was")
}

// silentDB does not say that it made a database, nor when.
type silentDB struct{ *onceDB }

func (d silentDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	b, err := d.onceDB.Branch(ctx, version, envID)
	b.New, b.CreatedAt = false, time.Time{}
	return b, err
}

// The whole of af up, af ci and af down.
func TestUpAndDown_NameADatabaseThatKeepsItsSessions(t *testing.T) {
	for name, c := range map[string]struct {
		wrap  func(*onceDB) provider.Database
		there bool // before the run
		mark  func(*Orchestrator)
	}{
		"af up":                {func(d *onceDB) provider.Database { return d }, true, func(*Orchestrator) {}},
		"af up --fresh":        {func(d *onceDB) provider.Database { return silentDB{d} }, false, func(o *Orchestrator) { o.opts.FreshDatabase = true }},
		"af ci":                {func(d *onceDB) provider.Database { return d }, true, (*Orchestrator).MarkFreshDatabase},
		"af ci, an own server": {func(d *onceDB) provider.Database { return &serverDB{onceDB: d, refusal: ownedBy("")} }, true, (*Orchestrator).MarkFreshDatabase},
	} {
		t.Run(name, func(t *testing.T) {
			isolateGuardRegistry(t)
			sessionsFail(t)
			did := []string{}
			db := &onceDB{fakeDB: newFakeDB("acmedb"), did: &did}
			env := orderFixtureWith(t, c.wrap(db), builtManifest)
			if c.there {
				_, err := db.Branch(t.Context(), "gv_1", env.o.envID)
				require.NoError(t, err)
			}
			c.mark(env.o)
			_, err := env.o.Up(t.Context())
			requireSaysHeld(t, err, "database-1")
			require.NotContains(t, env.log.snapshot(), "runtime.up")
			for range 2 {
				td, err := env.o.Down(t.Context())
				require.NoError(t, err)
				requireHeld(t, td, "database-1")
			}
			require.Len(t, db.branches, 1)
		})
	}
}

// What is remembered of the stored views belongs to one database.
func TestWhatIsRememberedOfTheViewsGoesWithTheDatabase(t *testing.T) {
	f, _, _ := freshFixture(t)
	was := emptySessionsAt
	t.Cleanup(func() { emptySessionsAt = was })
	start := func(done personas.EmptiedSessions, fails error, fresh bool) (views []string, atStart bool) {
		require.NoError(t, f.up(t, fresh))
		atStart = f.o.viewsLeft(t.Context(), f.s, f.o.envID)
		emptySessionsAt = func(context.Context, string, personas.SessionRules) (personas.EmptiedSessions, error) {
			require.True(t, f.o.viewsLeft(t.Context(), f.s, f.o.envID), "a run that is killed here has said it")
			return done, fails
		}
		got, err := f.o.emptySessions(t.Context(), f.s, provider.Branch{EnvID: f.o.envID, ProviderRef: "x"}, nil)
		require.Equal(t, fails != nil, err != nil)
		return got.Views, atStart
	}
	nothing := personas.EmptiedSessions{Views: []string{"public.v"}}
	some := personas.EmptiedSessions{Tables: []personas.TableRows{{Table: "public.sessions", Rows: 3}}, Views: []string{"public.v"}}

	views, left := start(nothing, nil, false)
	require.Empty(t, views, "the copy came without sessions")
	require.False(t, left)
	start(personas.EmptiedSessions{}, errors.New("no connection"), false)
	views, left = start(nothing, nil, false)
	require.Empty(t, views, "the failed start removed nothing")
	require.False(t, left)
	views, _ = start(some, nil, false)
	require.Equal(t, []string{"public.v"}, views)
	start(personas.EmptiedSessions{}, errors.New("no connection"), false)
	views, left = start(nothing, nil, false)
	require.Equal(t, []string{"public.v"}, views, "an earlier start removed rows")
	require.True(t, left)
	views, left = start(nothing, nil, true)
	require.Empty(t, views, "this is another database")
	require.False(t, left)
}

// Somebody writes database.provider: none while a database that still has its sessions is
// there. Nobody can look it up any more, and it is not forgotten for that.
func TestAHeldDatabaseIsNotForgottenWhenTheManifestHasNoneAnyMore(t *testing.T) {
	for name, recorded := range map[string]bool{"its record is open": true, "nothing in the log names it": false} {
		t.Run(name, func(t *testing.T) {
			f, _, _ := freshFixture(t)
			sessionsFail(t)
			_, b, _, _, err := f.o.branchFrom(t.Context(), f.s, "v1", "a test")
			require.NoError(t, err)
			_, err = f.o.emptySessions(t.Context(), f.s, b, nil)
			require.Equal(t, aferrors.AFDB053, codeOf(err))
			if !recorded {
				f.o.closeBranchRecords(t.Context(), f.s, f.o.envID)
			}
			f.o.opts.Manifest.Database = &schema.Database{Provider: schema.DBNone}
			f.s.dbProv = nil
			td := f.down(t)
			require.NotEmpty(t, td.Pending)
			require.True(t, td.Pending[0].Sessions)
			require.Contains(t, td.Pending[0].Reason, "The database "+b.ProviderRef+heldSays)
			if recorded {
				require.Contains(t, td.Pending[0].Reason, "Put the old database settings back")
			}
		})
	}
}

// An app without Postgres has no copy, so there is nothing to empty and nothing to record.
func TestAnAppWithoutADatabaseHasNoSessionsToEmpty(t *testing.T) {
	f, _, _ := freshFixture(t)
	sessionsFail(t)
	f.s.dbProv = nil
	f.o.opts.Manifest.Database = &schema.Database{Provider: schema.DBNone}
	done, err := f.o.emptySessions(t.Context(), f.s, provider.Branch{}, nil)
	require.NoError(t, err)
	require.Empty(t, f.o.sessionsReport(t.Context(), f.s, "", done, done).Lines())

	f.o.opts.Manifest.Database = nil // Docker is the default, and a missing provider is then a defect.
	require.Panics(t, func() { _, _ = f.o.emptySessions(t.Context(), f.s, provider.Branch{}, nil) })
}
