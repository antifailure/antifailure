package env

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The provider of these tests deletes whatever it is told to, and its first database has
// the address firstDatabase. When that is production, nothing may touch it.
const (
	firstDatabase = "postgres://fake/database-1"
	doNotDelete   = "Do not delete it before you have made sure that it is a copy"
)

// productionIs sets the address of production, and with "" takes the login away.
func (f *guardFixture) productionIs(url string) {
	f.o.opts.Manifest.Database.SourceURLEnv = "PROD_URL"
	f.o.opts.Secrets = secrets.NewChain(secrets.NewProvidedSource("production", secretsWith(url)))
}

func secretsWith(url string) map[string]string {
	all := maps.Clone(productionSecrets)
	all["PROD_URL"] = url
	return all
}

// countEmptied counts how often the tables of a database are emptied.
func countEmptied(t *testing.T) *int {
	t.Helper()
	n, was := 0, emptySessionsAt
	t.Cleanup(func() { emptySessionsAt = was })
	emptySessionsAt = func(context.Context, string, personas.SessionRules) (personas.EmptiedSessions, error) {
		n++
		return personas.EmptiedSessions{}, nil
	}
	return &n
}

// start is one af up as far as the emptying.
func (f *guardFixture) start(t *testing.T) error {
	t.Helper()
	f.o.opts.FreshDatabase = false
	_, b, _, _, err := f.o.branchFrom(t.Context(), f.s, "v1", "a test")
	if err != nil {
		return err
	}
	_, err = f.o.emptySessions(t.Context(), f.s, b, nil)
	return err
}

func (f *guardFixture) again(t *testing.T) *guardFixture {
	t.Helper()
	g := newGuardFixture(t, f.w, f.root)
	g.s.dbProv, g.s.runtime = f.s.dbProv, f.s.runtime
	return g
}

func requireNotDeleted(t *testing.T, did *[]string) {
	t.Helper()
	require.NotContains(t, strings.Join(*did, "\n"), "deleted", "nothing was deleted")
}

// requireKept says that a teardown names the one database that may be production, and
// tells nobody to delete it.
func requireKept(t *testing.T, td *Teardown) {
	t.Helper()
	require.Len(t, td.Pending, 1)
	require.True(t, td.Pending[0].Sessions, "it counts against the change")
	require.Contains(t, td.Pending[0].Reason, "The database database-1"+heldSays)
	require.Contains(t, td.Pending[0].Reason, doNotDelete)
	require.NotContains(t, td.Pending[0].Reason, "Delete it where")
}

// Every way to remove a database, after a run that was killed before it had compared
// anything, so that nothing is written down. One that may be production stays, whatever
// removes it. An ordinary copy goes, and so does one of a machine without the login.
func TestNoRemovalTakesWhatMayBeProduction(t *testing.T) {
	type path struct {
		make   func(*testing.T, *guardFixture)
		remove func(*testing.T, *guardFixture) error
	}
	own := func(t *testing.T, f *guardFixture) { require.NoError(t, f.up(t, false)) }
	left := func(td *Teardown) error {
		var all []error
		for _, p := range td.Pending {
			all = append(all, errors.New(p.Reason))
		}
		return errors.Join(all...)
	}
	var temporary provider.Branch
	for name, p := range map[string]path{
		"af down": {own, func(t *testing.T, f *guardFixture) error { return left(f.down(t)) }},
		"the run that fails": {own, func(t *testing.T, f *guardFixture) error {
			return left(f.o.teardown(t.Context(), f.s, f.o.envID, "af env reap"))
		}},
		"the replay of the log": {own, func(t *testing.T, f *guardFixture) error {
			out, err := f.s.journal.Replay(t.Context(), f.o.envID, f.o.databaseDeleters(journal.NewRegistry(), f.s))
			require.NoError(t, err)
			return errors.Join(out.Errors...)
		}},
		"af golden gc --with-environments": {own, func(t *testing.T, f *guardFixture) error {
			_, err := f.o.destroyEnvironmentDatabasesWithin(t.Context(), f.s, []string{f.o.envID})
			return err
		}},
		"a temporary copy": {func(t *testing.T, f *guardFixture) {
			var err error
			temporary, err = f.o.scratchBranch(t.Context(), f.s, "v1", f.o.envID+"-rehearsal", nil)
			require.NoError(t, err)
		}, func(t *testing.T, f *guardFixture) error { return f.o.dropCopy(t.Context(), f.s, temporary) }},
		"a temporary copy of a killed run": {func(t *testing.T, f *guardFixture) {
			_, err := f.o.scratchBranch(t.Context(), f.s, "v1", f.o.envID+"-rehearsal", nil)
			require.NoError(t, err)
		}, func(t *testing.T, f *guardFixture) error { return left(f.down(t)) }},
		"the previous release": {func(t *testing.T, f *guardFixture) {
			id := f.o.envID + rollingSuffix
			before := func(ctx context.Context) error {
				_, err := f.s.journal.Intent(ctx, id, f.s.dbProv.Name(), journal.KindDatabaseBranch, id, nil)
				return err
			}
			_, err := f.o.scratchBranch(t.Context(), f.s, "v1", id, before)
			require.NoError(t, err)
		}, func(t *testing.T, f *guardFixture) error {
			td := &Teardown{EnvID: f.o.envID}
			f.o.rollingDown(t.Context(), f.s, f.o.envID, td, false)
			return left(td)
		}},
	} {
		for source, kept := range map[string]bool{firstDatabase: true, "postgres://%%": true, "postgres://prod.test/shop": false, "": false} {
			t.Run(name+" "+source, func(t *testing.T) {
				f, db, did := freshFixture(t)
				p.make(t, f)
				f.productionIs(source)
				err := p.remove(t, f)
				if !kept {
					require.NoError(t, err)
					require.Contains(t, *did, "deleted database-1")
					require.Empty(t, db.branches)
					require.Empty(t, f.down(t).Pending)
					return
				}
				require.ErrorContains(t, err, "The database database-1"+heldSays)
				require.ErrorContains(t, err, doNotDelete)
				require.Equal(t, 1, strings.Count(err.Error(), doNotDelete), "said once")
				requireNotDeleted(t, did)
				// Another process, which has no login to compare with, does not take it either.
				g := f.again(t)
				g.productionIs("")
				for range 2 {
					requireKept(t, g.down(t))
				}
				requireNotDeleted(t, did)
				g.productionIs("postgres://prod.test/shop")
				if source == firstDatabase {
					// The same server under another name is still production.
					requireKept(t, g.down(t))
					requireNotDeleted(t, did)
					clear(db.branches) // Somebody made sure that it is a copy, and deleted it by hand.
					require.Empty(t, g.down(t).Pending)
					return
				}
				// Somebody corrected an address that could not be compared, and then it goes.
				require.Empty(t, g.down(t).Pending)
				require.Contains(t, *did, "deleted database-1")
			})
		}
	}
}

// af up --fresh asks before it stops anything.
func TestUpFresh_DoesNotReplaceWhatMayBeProduction(t *testing.T) {
	for source, kept := range map[string]bool{firstDatabase: true, "postgres://%%": true, "postgres://prod.test/shop": false, "": false} {
		f, db, did := freshFixture(t)
		require.NoError(t, f.up(t, false))
		f.productionIs(source)
		err := f.up(t, true)
		if !kept {
			require.NoError(t, err, source)
			require.Equal(t, []string{"made database-1", "stopped the services", "deleted database-1", "made database-2"}, *did)
			continue
		}
		require.Equal(t, aferrors.AFDB053, codeOf(err), source)
		require.Equal(t, []string{"made database-1"}, *did, source)
		require.Len(t, db.branches, 1)
		requireKept(t, f.down(t))
	}
}

// A run whose addresses could not be compared, and what comes after it. Only an address that
// is clearly another one takes the refusal back.
func TestWhatMayBeProductionStaysSoUntilItIsShownNotToBe(t *testing.T) {
	for name, later := range map[string]func(*guardFixture, *onceDB){
		"the login is missing now":       func(f *guardFixture, _ *onceDB) { f.productionIs("") },
		"the store of secrets is locked": func(f *guardFixture, _ *onceDB) { f.o.opts.Secrets = secrets.NewChain(lockedStore{}) },
		"the address cannot be read":     func(f *guardFixture, _ *onceDB) { f.productionIs("postgres://%%") },
		"no address, and no login":       func(f *guardFixture, d *onceDB) { f.productionIs(""); f.s.dbProv = addresslessDB{d} },
		"the provider gives no address":  func(f *guardFixture, d *onceDB) { f.s.dbProv = addresslessDB{d} },
	} {
		t.Run(name, func(t *testing.T) {
			f, db, did := freshFixture(t)
			emptied := countEmptied(t)
			f.productionIs("postgres://%%")
			err := f.start(t)
			require.Equal(t, aferrors.AFDB053, codeOf(err))
			err = f.o.removeAfter(t.Context(), f.s, err, sessionsStay)
			require.ErrorContains(t, err, doNotDelete)
			require.ErrorContains(t, err, "Correct the address of production and run the command again")
			require.ErrorContains(t, err, "If it is a copy, delete it where your databases are hosted and run the command again.")

			g := f.again(t)
			later(g, db)
			for range 2 {
				err := g.start(t)
				require.Equal(t, aferrors.AFDB053, codeOf(err))
				err = g.o.removeAfter(t.Context(), g.s, err, sessionsStay)
				require.ErrorContains(t, err, doNotDelete)
				require.NotContains(t, err.Error(), "Delete it where")
				requireKept(t, g.down(t))
			}
			require.Error(t, g.up(t, true), "--fresh replaces nothing either")
			require.Zero(t, *emptied, "nothing was emptied")
			require.Equal(t, []string{"made database-1"}, *did)

			// The address is corrected.
			g = g.again(t)
			g.s.dbProv = db
			g.productionIs("postgres://prod.test/shop")
			require.NoError(t, g.start(t))
			require.Equal(t, 1, *emptied)
			g.productionIs("") // and it stays shown
			require.NoError(t, g.start(t))
			require.Empty(t, g.down(t).Pending)
			require.Empty(t, db.branches)
		})
	}
}

// unlistedDB does not list what it has, and gives the address of it.
type unlistedDB struct{ *onceDB }

func (unlistedDB) Inventory(context.Context) ([]provider.Resource, error) { return nil, nil }

func TestADatabaseThatIsNotListedAndHasTheAddressOfProductionIsNotGone(t *testing.T) {
	f, db, did := freshFixture(t)
	require.NoError(t, f.up(t, false))
	f.s.dbProv = unlistedDB{db}
	f.productionIs(firstDatabase)
	for range 2 {
		requireKept(t, f.down(t))
	}
	requireNotDeleted(t, did)
}

// addresslessDB cannot give the address of a database that it has.
type addresslessDB struct{ *onceDB }

func (addresslessDB) ConnString(context.Context, provider.Branch, provider.ConnMode) (secrets.Value, error) {
	return secrets.Value{}, errors.New("no answer")
}

// Somebody made sure and deleted it by hand. What is made under that name is another one,
// also when af up is the first to see that.
func TestWhatWasSaidOfADeletedDatabaseIsNotSaidOfTheNextOne(t *testing.T) {
	for _, down := range []bool{true, false} {
		f, db, did := freshFixture(t)
		emptied := countEmptied(t)
		f.productionIs(firstDatabase)
		require.Error(t, f.start(t))
		delete(db.branches, f.o.envID)
		f.productionIs("")
		if down {
			require.Empty(t, f.down(t).Pending)
			_, noted := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
			require.False(t, noted, "nothing is remembered of it")
		}
		require.NoError(t, f.start(t))
		require.Equal(t, 1, *emptied)
		require.Empty(t, f.down(t).Pending)
		require.Equal(t, []string{"made database-1", "made database-2", "deleted database-2"}, *did)
	}
}

// The same way out where the addresses could not be compared, and still cannot be. A
// provider has no address for a database that is not there.
func TestACopyThatCouldNotBeComparedCanBeDeletedByHand(t *testing.T) {
	f, db, did := refFixture(t)
	f.productionIs("postgres://%%")
	require.Error(t, f.start(t))
	requireKept(t, f.down(t))
	delete(db.all, "database-1")
	require.Empty(t, f.down(t).Pending)
	_, noted := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
	require.False(t, noted)
	requireNotDeleted(t, did)
}

// One that says "gone" and has an address all the same contradicts itself.
func TestADatabaseThatIsGoneAndHasAnAddressStays(t *testing.T) {
	for _, address := range []string{firstDatabase, "postgres://%%"} {
		f, db, did := freshFixture(t)
		f.productionIs("postgres://%%")
		require.Error(t, f.start(t))
		delete(db.branches, f.o.envID)
		f.productionIs(address)
		for range 2 {
			requireKept(t, f.down(t))
			_, noted := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
			require.True(t, noted)
		}
		requireNotDeleted(t, did)
	}
}

// What cannot be read may have said that it is production.
func TestANoteThatCannotBeReadStopsEverything(t *testing.T) {
	f, db, did := freshFixture(t)
	emptied := countEmptied(t)
	require.NoError(t, f.up(t, false))
	require.NoError(t, f.s.db.SetMeta(t.Context(), heldKey(f.o.envID), "not what we write"))
	require.Equal(t, aferrors.AFDB053, codeOf(f.start(t)))
	require.Error(t, f.up(t, true))
	requireKept(t, f.down(t))
	require.Zero(t, *emptied)
	requireNotDeleted(t, did)

	require.NoError(t, f.s.db.SetMeta(t.Context(), heldKey(f.o.envID), "not what we write"))
	f.productionIs("postgres://prod.test/shop")
	require.Equal(t, aferrors.AFDB053, codeOf(f.start(t)), "it may have said that the address was the same")
	requireKept(t, f.down(t))
	clear(db.branches) // Somebody deleted it by hand.
	require.NoError(t, f.start(t))
	require.Equal(t, 1, *emptied)
	require.Empty(t, f.down(t).Pending)
}

// Without a place to write it down the refusal stands all the same, and says so.
func TestARefusalStandsWhenItCannotBeWrittenDown(t *testing.T) {
	f, _, did := freshFixture(t)
	emptied := countEmptied(t)
	require.NoError(t, f.up(t, false))
	_, err := f.s.db.SQL().ExecContext(t.Context(), "CREATE TRIGGER full BEFORE INSERT ON meta BEGIN SELECT RAISE(ABORT, 'the disk is full'); END")
	require.NoError(t, err)
	f.productionIs(firstDatabase)

	err = f.start(t)
	require.Equal(t, aferrors.AFDB053, codeOf(err))
	require.ErrorContains(t, err, "the disk is full")
	err = f.o.removeAfter(t.Context(), f.s, err, sessionsStay)
	require.ErrorContains(t, err, doNotDelete)
	td := f.down(t)
	requireKept(t, td)
	require.Contains(t, td.Pending[0].Reason, "the disk is full")
	require.Zero(t, *emptied)
	requireNotDeleted(t, did)
}

// Two runs on one database, and only one of them has the login. The one without it ends
// last, and does not take back what the other found.
func TestTwoRunsAtOnceDoNotForgetWhatOneOfThemFound(t *testing.T) {
	f, _, did := freshFixture(t)
	require.NoError(t, f.up(t, false))
	g := f.again(t)
	f.productionIs(firstDatabase)
	was := emptySessionsAt
	t.Cleanup(func() { emptySessionsAt = was })
	emptySessionsAt = func(context.Context, string, personas.SessionRules) (personas.EmptiedSessions, error) {
		require.Equal(t, aferrors.AFDB053, codeOf(f.start(t)))
		return personas.EmptiedSessions{}, nil
	}
	require.NoError(t, g.start(t), "nobody could tell it at its beginning")
	emptySessionsAt = func(context.Context, string, personas.SessionRules) (personas.EmptiedSessions, error) {
		return personas.EmptiedSessions{}, errors.New("nothing may be emptied any more")
	}
	require.ErrorContains(t, g.start(t), "production")
	requireKept(t, g.down(t))

	var both sync.WaitGroup
	for _, o := range []*guardFixture{f, g} {
		both.Go(func() { o.down(t) })
	}
	both.Wait()
	requireNotDeleted(t, did)
}

// A provider that can be asked for the owner resets the database it finds.
func TestAnInspectingProviderDoesNotResetWhatMayBeProduction(t *testing.T) {
	for source, kept := range map[string]bool{"same": true, "postgres://%%": true, "postgres://prod.test/shop": false, "": false} {
		for _, fresh := range []bool{false, true} {
			f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
			isolateGuardRegistry(t)
			did := &[]string{}
			f.s.runtime = &stoppingRT{guardRT: f.rt, did: did}
			f.create(t)
			id, db := f.o.envID, f.w.db
			if source == "same" {
				source = "postgres://fake/branch-" + id
			}
			f.productionIs(source)
			f.o.opts.FreshDatabase = fresh
			_, _, err := f.o.guardedBranch(t.Context(), f.s, "v1", id, true, nil)
			if !kept {
				require.NoError(t, err, source)
				require.Equal(t, 2, db.branchCalls[id])
				require.Empty(t, f.down(t).Pending)
				require.Equal(t, 1, db.destroyCalls[id])
				continue
			}
			require.Equal(t, aferrors.AFDB053, codeOf(err), source)
			require.Equal(t, 1, db.branchCalls[id], "it was not reset")
			require.Empty(t, *did, "and nothing was stopped")
			f.productionIs("")
			for range 2 {
				td := f.down(t)
				require.Len(t, td.Pending, 1)
				require.Contains(t, td.Pending[0].Reason, doNotDelete)
			}
			require.Zero(t, db.destroyCalls[id])
		}
	}
}

// A provider that says "deleted" and still has a temporary copy with sessions in it.
func TestATemporaryCopyThatIsSaidToBeGoneIsLookedFor(t *testing.T) {
	f, db, _ := freshFixture(t)
	works := sessionsFail(t)
	f.s.dbProv = ghostDB{db}
	b, err := f.o.scratchBranch(t.Context(), f.s, "v1", f.o.envID+"-rehearsal", nil)
	require.NoError(t, err)
	_, err = f.o.emptySessions(t.Context(), f.s, b, nil)
	require.Error(t, err)
	var held *HeldDatabaseError
	require.ErrorAs(t, f.o.dropCopy(t.Context(), f.s, b), &held)
	requireHeld(t, f.down(t), b.ProviderRef)
	f.s.dbProv = db
	works()
	require.Empty(t, f.down(t).Pending)
	require.Empty(t, db.branches)
}

// mailDB clears the mail settings of any database it is given.
type mailDB struct {
	*onceDB
	cleared int
}

func (d *mailDB) ClearAuthMail(context.Context, provider.Branch) error { d.cleared++; return nil }

// The mail settings are changed before the sessions are emptied, so they ask too.
func TestTheMailSettingsOfProductionStay(t *testing.T) {
	for source, kept := range map[string]bool{firstDatabase: true, "postgres://prod.test/shop": false, "": false} {
		f, once, did := freshFixture(t)
		db := &mailDB{onceDB: once}
		f.s.dbProv = db
		require.NoError(t, f.up(t, false))
		f.productionIs(source)
		err := f.o.clearMailOnBranch(t.Context(), f.s, once.branches[f.o.envID])
		if !kept {
			require.NoError(t, err)
			require.Equal(t, 1, db.cleared)
			continue
		}
		require.Equal(t, aferrors.AFDB053, codeOf(err))
		require.Zero(t, db.cleared)
		requireKept(t, f.down(t))
		requireNotDeleted(t, did)
	}
}

// The whole of af up and af down, on a database that is production.
func TestUpAndDown_LeaveProductionAlone(t *testing.T) {
	isolateGuardRegistry(t)
	emptied := countEmptied(t)
	did := []string{}
	db := &mailDB{onceDB: &onceDB{fakeDB: newFakeDB("acmedb"), did: &did}}
	env := orderFixtureWith(t, db, builtManifest)
	is := &guardFixture{o: env.o}
	is.productionIs(firstDatabase)
	said := &guardLog{}
	env.o.progress = said.add
	// Its own golden, as a machine without the login has it.
	p, err := env.o.provenanceOf()
	require.NoError(t, err)
	db.goldens = []provider.GoldenVersion{{ID: "gv_20260101000000_00000001", Verified: true, Provenance: p.digest(), Attestation: "{}"}}
	for range 2 {
		_, err = env.o.Up(t.Context())
		requireNotDeleted(t, &did)
		require.Equal(t, aferrors.AFDB053, codeOf(err))
		require.ErrorContains(t, err, doNotDelete)
		require.ErrorContains(t, err, "real people's sessions")
		td, err := env.o.Down(t.Context())
		require.NoError(t, err)
		requireKept(t, td)
		is.productionIs("")
	}
	require.NotContains(t, env.log.snapshot(), "runtime.up")
	require.Contains(t, strings.Join(said.snapshot(), "\n"), sessionsStay+", so the app copy is being removed")
	require.NotContains(t, strings.Join(said.snapshot(), "\n"), "mail could not be switched")
	require.Zero(t, *emptied)
	require.Zero(t, db.cleared)
	require.Equal(t, []string{"made database-1"}, did)
}

// One server can have several names and ports, and a list of them.
func TestSamePlaceLooksAtEveryHost(t *testing.T) {
	for name, c := range map[string]struct {
		a, b string
		is   place
	}{
		"the second host of a list":              {"postgres://u@a.test,db.test/shop", "postgres://u@db.test/shop", placeSame},
		"lists that share one":                   {"postgres://u@a.test,db.test/shop", "postgres://u@DB.test,c.test/shop", placeSame},
		"lists that share none":                  {"postgres://u@a.test,b.test/shop", "postgres://u@c.test,d.test/shop", placeOther},
		"a list with ports":                      {"postgres://u@a.test:1,db.test:2/shop", "postgres://u@db.test:2/shop", placeSame},
		"a list, and another port of one":        {"postgres://u@a.test:1,db.test:2/shop", "postgres://u@db.test:1/shop", placeOther},
		"a list, and another database":           {"postgres://u@a.test,db.test/shop", "postgres://u@db.test/copy", placeOther},
		"no database, so it is the user's":       {"postgres://shop@db.test", "postgres://u@db.test/shop", placeSame},
		"Neon through its pooler":                {"postgres://u@ep-a-1-pooler.eu.aws.neon.tech/shop", "postgres://u@ep-a-1.eu.aws.neon.tech/shop", placeSame},
		"another branch of Neon":                 {"postgres://u@ep-a-1-pooler.eu.aws.neon.tech/shop", "postgres://u@ep-b-2-pooler.eu.aws.neon.tech/shop", placeOther},
		"two projects of one Supabase pooler":    {"postgres://postgres.prod" + pooler + "5432/postgres", "postgres://postgres.copy" + pooler + "5432/postgres", placeOther},
		"one project of a Supabase pooler":       {"postgres://postgres.prod" + pooler + "6543/postgres", "postgres://app.prod" + pooler + "5432/postgres", placeSame},
		"a Supabase pooler and the project":      {"postgres://postgres.prod" + pooler + "6543/postgres", "postgres://postgres@db.prod.supabase.co:5432/postgres", placeSame},
		"a Supabase pooler, another project":     {"postgres://postgres.prod" + pooler + "6543/postgres", "postgres://postgres@db.copy.supabase.co:5432/postgres", placeOther},
		"a Supabase pooler without a project":    {"postgres://postgres" + pooler + "5432/postgres", "postgres://postgres.copy" + pooler + "5432/postgres", placeUnknown},
		"the project in the options":             {"postgres://postgres" + pooler + "5432/postgres?options=reference%3Dprod", "postgres://postgres@db.prod.supabase.co:5432/postgres", placeSame},
		"another project in the options":         {"postgres://postgres" + pooler + "5432/postgres?options=reference%3Dprod", "postgres://postgres.copy" + pooler + "5432/postgres", placeOther},
		"such a pooler and another host":         {"postgres://postgres" + pooler + "5432/postgres", "postgres://postgres@127.0.0.1/postgres", placeOther},
		"a number for a name, which is a limit":  {"postgres://u@db.test/shop", "postgres://u@10.0.0.7/shop", placeOther},
		"another port of a server, also a limit": {"postgres://u@db.test:6432/shop", "postgres://u@db.test/shop", placeOther},
	} {
		require.Equal(t, c.is, samePlace(c.a, c.b), name)
		require.Equal(t, c.is, samePlace(c.b, c.a), name)
	}
}
