package env

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// second is another checkout, or another run in a folder of its own, with the same app
// copy at the same providers.
func (f *guardFixture) second(t *testing.T, db provider.Database, did *[]string) *guardFixture {
	t.Helper()
	g := newGuardFixture(t, f.w, t.TempDir())
	require.Equal(t, f.o.envID, g.o.envID)
	g.s.dbProv = db
	g.s.runtime = &stoppingRT{guardRT: g.rt, did: did}
	return g
}

func (f *guardFixture) down(t *testing.T) *Teardown {
	t.Helper()
	return f.o.teardown(t.Context(), f.s, f.o.envID, "af down")
}

// Two runs of one pull request at a hosted provider, which cannot say who made a
// database. Only the one that made it removes it, whoever comes first.
func TestDown_AHostedDatabaseGoesOnlyWithTheRunThatMadeIt(t *testing.T) {
	remove := map[string]func(*testing.T, *guardFixture){
		"af down": func(t *testing.T, g *guardFixture) {
			require.Empty(t, g.down(t).Pending)
			require.Contains(t, strings.Join(g.log.snapshot(), "\n"), "The database branch database-1 ")
			require.Equal(t, 1, strings.Count(strings.Join(g.log.snapshot(), "\n"), "database-1 has"), "named once")
		},
		"af golden gc --with-environments": func(t *testing.T, g *guardFixture) {
			n, err := g.o.destroyEnvironmentDatabasesWithin(t.Context(), g.s, []string{g.o.envID})
			require.Zero(t, n)
			require.ErrorContains(t, err, "database-1")
		},
		"the replay of the log alone": func(t *testing.T, g *guardFixture) {
			_, err := g.s.journal.Replay(t.Context(), g.o.envID, g.o.databaseDeleters(journal.NewRegistry(), g.s))
			require.NoError(t, err)
		},
	}
	for name, removes := range remove {
		for _, order := range []string{"one after the other", "at the same moment"} {
			t.Run(name+", "+order, func(t *testing.T) {
				f, db, did := freshFixture(t)
				g := f.second(t, db, did)
				if order == "at the same moment" {
					// g has its record already when f makes the database.
					db.between = func() { require.NoError(t, f.up(t, false)) }
				} else {
					require.NoError(t, f.up(t, false))
				}
				require.NoError(t, g.up(t, false))
				require.Equal(t, []string{"made database-1"}, *did)

				removes(t, g)
				require.Equal(t, []string{"made database-1"}, *did, "the second run only found it")
				require.Len(t, db.branches, 1)

				require.Empty(t, f.down(t).Pending)
				require.Equal(t, []string{"made database-1", "deleted database-1"}, *did)
			})
		}
	}

	// The maker first: the second then has nothing to remove, and makes its own next time.
	f, db, did := freshFixture(t)
	g := f.second(t, db, did)
	require.NoError(t, f.up(t, false))
	require.NoError(t, g.up(t, false))
	require.Empty(t, f.down(t).Pending)
	require.Empty(t, g.down(t).Pending)
	require.NoError(t, g.up(t, false))
	require.Empty(t, f.down(t).Pending)
	require.Len(t, db.branches, 1, "the first has none any more")
	require.Empty(t, g.down(t).Pending)
	require.Empty(t, db.branches)
}

// An older af wrote no note. What appeared right after its record is its own, and what was
// there before is not.
func TestDown_TheRecordOfAnOlderAfCountsByItsTime(t *testing.T) {
	for age, gone := range map[time.Duration]bool{time.Minute: true, -time.Minute: false, time.Hour: false} {
		f, db, _ := freshFixture(t)
		rec, err := f.s.journal.Intent(t.Context(), f.o.envID, "probe", journal.KindDatabaseBranch, f.o.envID, nil)
		require.NoError(t, err)
		_, err = f.s.db.SQL().ExecContext(t.Context(), "UPDATE journal SET compensation = '{}'")
		require.NoError(t, err)
		require.NoError(t, f.s.journal.Commit(t.Context(), rec.ID, "old"))
		db.branches[f.o.envID] = provider.Branch{EnvID: f.o.envID, ProviderRef: "old", CreatedAt: rec.CreatedAt.Add(age)}
		if gone {
			require.Empty(t, f.down(t).Pending)
			require.Empty(t, db.branches)
			continue
		}
		f.requireNamed(t, "old")
		require.Len(t, db.branches, 1, age)
	}
}

// requireNamed runs af down twice, which names the database both times, once each, and
// then deletes it by hand, as it says, after which nothing is left.
func (f *guardFixture) requireNamed(t *testing.T, name string) {
	t.Helper()
	for range 2 {
		pending := f.down(t).Pending
		require.Len(t, pending, 1)
		require.Equal(t, "database", pending[0].Kind)
		require.True(t, pending[0].Unproven)
		require.Contains(t, pending[0].Reason, "may have made the database "+name+",")
		require.Contains(t, pending[0].Reason, "where your databases are hosted")
		require.Contains(t, pending[0].Reason, "run 'af down' again")
	}
	hosted, err := f.s.dbProv.Inventory(t.Context())
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(hosted, func(r provider.Resource) bool { return nameOf(r) == name }), "it is still there")
	f.s.dbProv = emptied{f.s.dbProv}
	require.Empty(t, f.down(t).Pending)
	require.Empty(t, f.liveRecords(t))
	f.s.dbProv = f.s.dbProv.(emptied).Database
}

// emptied is a provider where somebody deleted everything by hand.
type emptied struct{ provider.Database }

func (emptied) Inventory(context.Context) ([]provider.Resource, error) { return nil, nil }
func (emptied) BranchByRef(context.Context, provider.Branch, string) (provider.BranchState, error) {
	return provider.BranchState{}, nil
}
func (emptied) Destroy(context.Context, provider.Branch) error { return nil }

// cancelledDB is a run that is cancelled while its provider makes the database.
type cancelledDB struct {
	*onceDB
	cancel context.CancelFunc
}

func (d cancelledDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	b, err := d.onceDB.Branch(ctx, version, envID)
	d.cancel()
	return b, err
}

func TestDown_RemovesWhatACancelledRunMade(t *testing.T) {
	f, db, did := freshFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	f.s.dbProv = cancelledDB{db, cancel}
	_, _, _, _, _ = f.o.branchFrom(ctx, f.s, "v1", "a test")
	require.Error(t, ctx.Err())
	require.Equal(t, []string{string(journal.KindDatabaseBranch) + " database-1 " + string(journal.StateCommitted)}, f.liveRecords(t))
	f.s.dbProv = db
	require.Empty(t, f.down(t).Pending)
	require.Equal(t, []string{"made database-1", "deleted database-1"}, *did)

	h, _, stored := f.store(t, did)
	ctx, cancel = context.WithCancel(t.Context())
	stored.between = cancel
	h.prov = plainStore{listedStore: h.prov.(*listedStore)}
	*did = nil
	_, _ = f.o.datastoreGolden(ctx, f.s, h)
	require.Error(t, ctx.Err())
	require.Equal(t, []string{string(journal.KindDatastoreBranch) + " database-1 " + string(journal.StateCommitted)}, f.liveRecords(t))
	f.s.stores = []*datastoreHandle{h}
	require.Empty(t, f.down(t).Pending)
	require.Equal(t, []string{"made database-1", "deleted database-1"}, *did)
}

// On an own server the database says whose it is.
func TestDown_ADatabaseOnAnOwnServerThatIsNotOursIsNoFaultOfTheRun(t *testing.T) {
	for _, refusal := range []error{ownedBy(""), somebodyElses()} {
		f, db, did := freshFixture(t)
		require.NoError(t, f.up(t, false))
		f.s.dbProv = &serverDB{onceDB: db, refusal: refusal}
		pending := f.down(t).Pending
		require.Len(t, pending, 1)
		require.True(t, pending[0].Unproven)
		require.Equal(t, []string{"made database-1"}, *did)
	}
}

// A copied log cannot prove a temporary copy either, and it says so.
func TestDown_NamesATemporaryCopyItLeaves(t *testing.T) {
	f, db, did := freshFixture(t)
	copied, err := f.o.scratchBranch(t.Context(), f.s, "v1", f.o.envID+"-verify", nil)
	require.NoError(t, err)
	g := f.second(t, db, did)
	g.s.journal, g.s.db = f.s.journal, f.s.db
	g.requireNamed(t, copied.ProviderRef)
	require.Len(t, db.branches, 1)
}

// The copy for the previous release has a fixed name, and another checkout has a database
// under it. The check makes one of its own under another name, which must not outlive it.
func TestPreviousRelease_LeavesOnlyTheDatabaseOfTheOtherCheckout(t *testing.T) {
	stop := errors.New("the migration failed")
	for name, c := range map[string]struct {
		wrap    func(*onceDB, context.CancelFunc) provider.Database
		apply   error
		killed  bool
		release bool
	}{
		"it works":                   {release: true},
		"it fails":                   {apply: stop, release: true},
		"it is cancelled":            {wrap: func(d *onceDB, stop context.CancelFunc) provider.Database { return cancelledDB{d, stop} }, release: true},
		"the answer is lost":         {wrap: func(d *onceDB, _ context.CancelFunc) provider.Database { return unsureDB{d} }},
		"it is killed, and af down":  {killed: true, release: true},
		"it is killed, and af down.": {killed: true, apply: stop, release: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, db, did := freshFixture(t)
			in := previousRelease{
				envID: f.o.envID + rollingSuffix, tree: f.o.opts.Root, manifest: f.o.opts.Manifest, golden: "v1",
				applyFn: func(context.Context, provider.Branch) error { return c.apply },
			}
			_, err := db.Branch(t.Context(), "v1", in.envID)
			require.NoError(t, err)
			for range 2 { // the second run is in the same folder
				ctx, cancel := context.WithCancel(t.Context())
				f.s.dbProv = db
				if c.wrap != nil {
					f.s.dbProv = c.wrap(db, cancel)
				}
				_, release, err := f.o.bringUpPreviousRelease(ctx, f.s, in)
				if c.apply != nil || !c.release {
					require.Error(t, err)
				}
				require.Equal(t, c.release, release != nil, "%v", err)
				if release != nil && !c.killed {
					release()
				}
				cancel()
			}
			f.s.dbProv = db
			if c.killed {
				require.Len(t, db.branches, 3)
				require.Empty(t, f.down(t).Pending)
			}
			require.Len(t, *did, 5, "made one, and then twice made one and deleted it")
			require.Len(t, db.branches, 1)
			require.Contains(t, db.branches, in.envID)
			require.Empty(t, f.liveRecords(t))
			require.NotContains(t, strings.Join(f.log.snapshot(), "\n"), "could not be removed")
		})
	}
}

// This version was killed after its record and before the note. Another run may have made
// the database in that moment, so the time is no proof.
func TestDown_ARecordOfThisVersionWithoutANoteProvesNothing(t *testing.T) {
	f, db, did := freshFixture(t)
	rec, err := f.s.journal.Intent(t.Context(), f.o.envID, "probe", journal.KindDatabaseBranch, f.o.envID, nil)
	require.NoError(t, err)
	db.branches[f.o.envID] = provider.Branch{EnvID: f.o.envID, ProviderRef: "unnoted", CreatedAt: rec.CreatedAt.Add(time.Minute)}
	f.requireNamed(t, "unnoted")
	require.Len(t, db.branches, 1)
	require.NotContains(t, strings.Join(f.log.snapshot(), "\n"), "was not made by this checkout")
	db.branches = map[string]provider.Branch{}

	h, _, stored := f.store(t, did)
	h.prov = plainStore{listedStore: h.prov.(*listedStore)}
	rec, err = f.s.journal.Intent(t.Context(), f.o.envID, "plain", journal.KindDatastoreBranch, f.o.envID+"/events", nil)
	require.NoError(t, err)
	stored.branches[f.o.envID] = provider.Branch{EnvID: f.o.envID, ProviderRef: "unnoted", CreatedAt: rec.CreatedAt.Add(time.Minute)}
	f.s.stores = []*datastoreHandle{h}
	pending := f.down(t).Pending
	require.Len(t, pending, 1)
	require.Contains(t, pending[0].Reason, "does not say that this checkout made unnoted")
	require.True(t, pending[0].Unproven)
	require.Len(t, stored.branches, 1)
}

// brokenList cannot say what it holds.
type brokenList struct{ *onceDB }

func (brokenList) Inventory(context.Context) ([]provider.Resource, error) {
	return nil, errors.New("no answer")
}

func TestDown_DeletesNothingWhenTheDatabasesCannotBeListed(t *testing.T) {
	f, db, did := freshFixture(t)
	require.NoError(t, f.up(t, false))
	f.s.dbProv = brokenList{db}
	require.NotEmpty(t, f.down(t).Pending)
	require.Equal(t, []string{"made database-1"}, *did)
}

// The folder .antifailure was copied into another checkout, with the log in it.
func TestACopiedLogProvesNothing(t *testing.T) {
	f, db, did := freshFixture(t)
	require.NoError(t, f.up(t, false))
	copied, err := f.o.scratchBranch(t.Context(), f.s, "v1", f.o.envID+"-verify", nil)
	require.NoError(t, err)
	g := f.second(t, db, did)
	g.s.journal, g.s.db = f.s.journal, f.s.db
	*did = nil
	require.NotNil(t, asRefusal(g.up(t, true)))
	require.True(t, unproven(g.o.destroyDatabase(t.Context(), g.s, g.o.envID)))
	var left *provider.LeftAloneError
	require.ErrorAs(t, g.o.dropCopy(t.Context(), g.s, copied), &left)
	require.Empty(t, *did)
	require.Len(t, db.branches, 2)
}

func TestDown_ADatastoreGoesOnlyWithTheRunThatMadeIt(t *testing.T) {
	for _, order := range []string{"one after the other", "at the same moment"} {
		f, _, did := freshFixture(t)
		h, _, db := f.store(t, did)
		h.prov = plainStore{listedStore: h.prov.(*listedStore)}
		g := f.second(t, f.s.dbProv, did)
		start := func(x *guardFixture) {
			_, err := x.o.datastoreGolden(t.Context(), x.s, h)
			require.NoError(t, err)
		}
		if order == "at the same moment" {
			db.between = func() { start(f) }
		} else {
			start(f)
		}
		start(g)
		*did = nil
		for _, x := range []*guardFixture{g, f} {
			x.s.stores = []*datastoreHandle{h}
			h.kept = false
			pending := x.down(t).Pending
			if x == g {
				require.Len(t, pending, 1, order)
				require.Contains(t, pending[0].Reason, "does not say that this checkout made database-1")
				require.Empty(t, *did, order)
				continue
			}
			require.Empty(t, pending, order)
			require.Equal(t, []string{"deleted database-1"}, *did, order)
		}
	}
}

// bothStores lists the databases of every store at its provider.
type bothStores struct {
	plainStore
	other *onceDB
}

func (d bothStores) Inventory(ctx context.Context) ([]provider.Resource, error) {
	own, _ := d.db.Inventory(ctx)
	others, err := d.other.Inventory(ctx)
	return append(own, others...), err
}

func TestDown_TwoDatastoresAtOneProvider(t *testing.T) {
	for name, c := range map[string]struct {
		othersFirst, listsBoth, foreign bool
		gone                            []string
	}{
		"both made here":                       {gone: []string{"deleted database-1", "deleted database-2"}},
		"both made here, one list":             {listsBoth: true, gone: []string{"deleted database-1", "deleted database-2"}},
		"one is another's":                     {foreign: true, gone: []string{"deleted database-1"}},
		"one is another's, and comes first":    {foreign: true, othersFirst: true, gone: []string{"deleted database-1"}},
		"one is another's, one list":           {foreign: true, listsBoth: true},
		"one is another's, one list, reversed": {foreign: true, listsBoth: true, othersFirst: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, did := freshFixture(t)
			events, _, first := f.store(t, did)
			visits, _, second := f.store(t, did)
			second.made = 1 // so that its database has a number of its own
			mine := plainStore{listedStore: events.prov.(*listedStore)}
			other := plainStore{listedStore: visits.prov.(*listedStore)}
			visits.decl.Name = "visits"
			other.provenance = strings.TrimSuffix(other.provenance, "events") + "visits"
			events.prov, visits.prov = mine, other
			if c.listsBoth {
				events.prov, visits.prov = bothStores{mine, second}, bothStores{other, first}
			}
			if c.foreign {
				_, err := second.Branch(t.Context(), "gv_1", f.o.envID)
				require.NoError(t, err)
			}
			f.s.stores = []*datastoreHandle{events, visits}
			if c.othersFirst {
				f.s.stores = []*datastoreHandle{visits, events}
			}
			for _, h := range f.s.stores {
				_, err := f.o.datastoreGolden(t.Context(), f.s, h)
				require.NoError(t, err)
			}
			if !c.foreign {
				f.o.opts.FreshDatabase = true
				for _, h := range f.s.stores {
					there, err := f.o.ownStore(t.Context(), f.s, h)
					require.NoError(t, err)
					require.True(t, there)
				}
				f.o.opts.FreshDatabase = false
			}
			*did = nil
			pending := f.down(t).Pending
			require.Equal(t, c.gone, *did)
			if !c.foreign {
				require.Empty(t, pending)
				return
			}
			require.NotEmpty(t, pending)
			for _, p := range pending {
				require.Contains(t, p.Reason, "does not say that this checkout made database-2")
			}
		})
	}
}

// The manifest no longer has the store. Its database goes only through a provider that
// can say whose it is.
func TestDown_ADatastoreThatLeftTheManifest(t *testing.T) {
	for _, knows := range []bool{true, false} {
		f, _, did := freshFixture(t)
		h, _, db := f.store(t, did)
		if !knows {
			h.prov = plainStore{listedStore: h.prov.(*listedStore)}
		}
		_, err := f.o.datastoreGolden(t.Context(), f.s, h)
		require.NoError(t, err)
		h.decl.Name = "renamed"
		reg := f.o.datastoreDeleters(journal.NewRegistry(), &session{stores: []*datastoreHandle{h}})
		result, err := f.s.journal.Replay(t.Context(), f.o.envID, reg)
		require.NoError(t, err)
		require.Empty(t, result.Errors)
		if knows {
			require.Empty(t, db.branches)
			continue
		}
		require.Len(t, db.branches, 1)
		require.Len(t, result.Skipped, 1)
		require.Len(t, f.liveRecords(t), 1, "the record stays")
	}
}

// A CI machine can run two folders of one repository, which are one owner.
func TestUpFresh_SeesTheCommandOfAnotherFolder(t *testing.T) {
	f, db, did := freshFixture(t)
	marked := &checkedDB{onceDB: db} // one machine has one owner
	f.s.dbProv = marked
	g := f.second(t, marked, did)
	require.NoError(t, f.up(t, false))
	*did = nil
	for i, pair := range [][2]*guardFixture{{g, f}, {f, g}} {
		done := pair[0].o.Using("af test")
		require.ErrorContains(t, pair[1].up(t, true), "'af test' is using this app copy", "%d", i)
		require.Empty(t, *did)
		done()
	}
	require.NoError(t, f.up(t, true))
}

// Kubernetes cannot stop the services and keep the rest.
func TestUpFresh_NotWhileServicesRunThatCannotBeStopped(t *testing.T) {
	f, _, did := freshFixture(t)
	require.NoError(t, f.up(t, false))
	*did = nil
	f.s.runtime = f.rt
	f.rt.ready["web"] = false // also one that is not ready writes
	for range 2 {
		require.Contains(t, reasonOf(f.up(t, true)), "'af down' first")
		require.Empty(t, *did)
		f.o.MarkFreshDatabase()
	}
	delete(f.rt.ready, "web")
	require.NoError(t, f.up(t, true))
	require.Equal(t, []string{"deleted database-1", "made database-2"}, *did)
}

func TestUpFresh_SaysWhatToDoWithADatabaseOfAHostedProvider(t *testing.T) {
	f, db, _ := freshFixture(t)
	_, err := db.Branch(t.Context(), "v1", f.o.envID)
	require.NoError(t, err)
	err = f.up(t, true)
	require.NotNil(t, asRefusal(err))
	said := reasonOf(err)
	require.Contains(t, said, "delete database-1 where your databases are hosted")
	require.Contains(t, said, "another git branch")
	require.NotContains(t, said, "take-over", "that does nothing here")
}

// Between the check and the request another run makes the database.
func TestUpFresh_ADatabaseThatAppearedInBetweenIsNotNew(t *testing.T) {
	for name, wrap := range map[string]func(*onceDB) provider.Database{
		"hosted":                 func(d *onceDB) provider.Database { return d },
		"our own mark":           func(d *onceDB) provider.Database { return &checkedDB{onceDB: d} },
		"no mark":                func(d *onceDB) provider.Database { return &lateDB{&serverDB{onceDB: d}, ownedBy(""), 0} },
		"another checkout's":     func(d *onceDB) provider.Database { return &lateDB{&serverDB{onceDB: d}, somebodyElses(), 0} },
		"somebody is on it":      func(d *onceDB) provider.Database { return &lateDB{&serverDB{onceDB: d}, ownedBy(""), 1} },
		"ours, and one is on it": func(d *onceDB) provider.Database { return &lateDB{&serverDB{onceDB: d}, nil, 1} },
	} {
		for _, had := range []bool{false, true} {
			for _, ci := range []bool{false, true} {
				t.Run(name, func(t *testing.T) {
					f, db, did := freshFixture(t)
					if had {
						require.NoError(t, f.up(t, false))
					}
					f.s.dbProv = wrap(db)
					if ci {
						f.o.MarkFreshDatabase()
					}
					*did = nil
					db.between = func() {
						_, err := db.Branch(t.Context(), "v1", f.o.envID)
						require.NoError(t, err)
						if late, ok := f.s.dbProv.(*lateDB); ok {
							late.serverDB.refusal, late.serverDB.sessions = late.refusal, late.sessions
						}
					}
					err := f.up(t, true)
					require.Len(t, db.branches, 1)
					if ci && !strings.Contains(name, "on it") && name != "another checkout's" {
						require.NoError(t, err)
						require.Contains(t, f.o.NotNew(), "was there already")
						return
					}
					require.Error(t, err)
					require.Empty(t, f.o.NotNew())
					require.Equal(t, had, strings.Contains(strings.Join(strings.Fields(err.Error()), " "), "is already deleted"))
					require.Empty(t, f.liveRecords(t), "nothing of ours is there")
				})
			}
		}
	}
}

// lateDB gets its owner and its connections with the database that appears.
type lateDB struct {
	*serverDB
	refusal  error
	sessions int
}

func TestUpFresh_ADatastoreThatAppearedInBetweenIsRefused(t *testing.T) {
	f, _, did := freshFixture(t)
	h, _, db := f.store(t, did)
	f.o.MarkFreshDatabase()
	db.between = func() {
		_, err := db.Branch(t.Context(), "gv_1", f.o.envID)
		require.NoError(t, err)
	}
	_, err := f.o.datastoreGolden(t.Context(), f.s, h)
	requireRefused(t, err)
	require.Empty(t, f.liveRecords(t))
}

// A registered provider may leave New out, so there the age of the database tells.
func TestWasFound_ARegisteredProviderIsJudgedByTheAge(t *testing.T) {
	for _, c := range []struct {
		b          provider.Branch
		registered bool
		want       bool
	}{
		{provider.Branch{New: true}, false, false},
		{provider.Branch{}, false, true},
		{provider.Branch{}, true, false},
		{provider.Branch{CreatedAt: guardNow}, true, false},
		{provider.Branch{CreatedAt: guardNow.Add(-time.Minute)}, true, true},
		{provider.Branch{CreatedAt: guardNow.Add(-time.Minute), New: true}, true, false},
	} {
		require.Equal(t, c.want, wasFound(c.b, c.registered, guardNow), "%+v", c)
	}
}

// oldStyleDB is a registered provider from before New.
type oldStyleDB struct{ *onceDB }

func (d oldStyleDB) Name() string { return "acmedb" }
func (d oldStyleDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	b, err := d.onceDB.Branch(ctx, version, envID)
	b.New = false
	return b, err
}

func TestDown_ARegisteredProviderThatDoesNotSayNew(t *testing.T) {
	f, db, did := freshFixture(t)
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(loudDBProvider{}) // named acmedb
	f.s.dbProv = oldStyleDB{db}
	g := f.second(t, f.s.dbProv, did)
	f.o.opts.Extensions, g.o.opts.Extensions = reg, reg
	require.NoError(t, f.up(t, true), "a first run is not refused")
	f.w.clk.Advance(time.Hour)
	require.NoError(t, g.up(t, false))
	require.Empty(t, g.down(t).Pending)
	require.Len(t, db.branches, 1)
	f.requireNamed(t, "database-1")
	require.Len(t, db.branches, 1, "nobody said who made it")
}

// The provider did not hear whether its database was made, and gave the reference with the
// proof of its attempt behind it.
type unsureDB struct{ *onceDB }

func (d unsureDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	b, err := d.onceDB.Branch(ctx, version, envID)
	b.ProviderRef += "#attempt"
	return b, errors.Join(err, errors.New("the answer was lost"))
}

func TestDown_RemovesADatabaseWhoseMakingWasNotConfirmed(t *testing.T) {
	f, db, did := freshFixture(t)
	f.s.dbProv = unsureDB{db}
	require.Error(t, f.up(t, false))
	require.Len(t, db.branches, 1)
	*did = nil
	require.Empty(t, f.down(t).Pending)
	require.Equal(t, []string{"deleted database-1"}, *did)
}

// The process was killed while it had a temporary copy.
func TestDown_FindsATemporaryCopyThatAKilledRunLeft(t *testing.T) {
	f, db, did := freshFixture(t)
	copied, err := f.o.scratchBranch(t.Context(), f.s, "v1", f.o.envID+"-verify", nil)
	require.NoError(t, err)
	require.Len(t, f.liveRecords(t), 1)

	// One that ends as it should leaves neither a copy nor a record.
	other, err := f.o.scratchBranch(t.Context(), f.s, "v1", f.o.envID+"-publish", nil)
	require.NoError(t, err)
	require.NoError(t, f.o.dropCopy(t.Context(), f.s, other))
	require.Len(t, f.liveRecords(t), 1)
	require.Contains(t, db.branches, copied.EnvID)

	*did = nil
	require.Empty(t, f.down(t).Pending)
	require.Equal(t, []string{"deleted database-1"}, *did)
	require.Empty(t, f.liveRecords(t))

	// Killed before the provider answered, so the log has only the name.
	db.broken = errors.New("killed")
	_, err = f.o.scratchBranch(t.Context(), f.s, "v1", f.o.envID+"-verify", nil)
	require.Error(t, err)
	records, err := f.s.journal.Pending(t.Context(), f.o.envID)
	require.NoError(t, err)
	require.Len(t, records, 1)
	db.broken, db.branches[records[0].IdemKey] = nil, provider.Branch{EnvID: records[0].IdemKey, ProviderRef: "late"}
	require.Empty(t, f.down(t).Pending)
	require.Empty(t, db.branches)
}

type loudDestroy struct{ *onceDB }

func (loudDestroy) Destroy(context.Context, provider.Branch) error { return loudError() }

func TestDown_ShowsNoAddressOfWhatItCouldNotRemove(t *testing.T) {
	f, db, did := freshFixture(t)
	f.s.dbProv = loudDestroy{db}
	h, _, stored := f.store(t, did)
	h.prov = loudOwned{&onceStore{db: stored}}
	h.decl.SourceURLEnv = "EVENTS_URL"
	f.o.opts.Manifest.Datastores = append(f.o.opts.Manifest.Datastores, h.decl)
	f.o.opts.Getenv = func(k string) string { return map[string]string{"EVENTS_URL": loudAddress}[k] }
	require.NoError(t, f.up(t, false))
	_, err := stored.Branch(t.Context(), "v1", f.o.envID)
	require.NoError(t, err)
	f.s.stores = []*datastoreHandle{h}
	pending := f.down(t).Pending
	require.GreaterOrEqual(t, len(pending), 3, "the database, the datastore and the replay")
	for _, p := range pending {
		require.NotContains(t, p.Reason, loudPassword, p.Kind)
		require.NotContains(t, p.Reason, "events.internal.test", p.Kind)
		require.False(t, p.Unproven, "this checkout made it, so it counts against the run")
	}
}

type loudOwned struct{ *onceStore }

func (loudOwned) Destroy(context.Context, provider.Branch) error { return loudError() }
