package env

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/db/neon"
	"github.com/antifailure/antifailure/engine/internal/db/xata"
	"github.com/antifailure/antifailure/engine/internal/db/xata/fakexata"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// refDB is an account where a database can get another name. It lists by name, and it
// deletes and finds by reference, as the hosted providers do.
type refDB struct {
	*onceDB
	all     map[string]provider.Branch
	renamed map[string]string
	main    string
	account string
	ids     map[string]string
	broken  error // the answer to the question for one database
	next    error // the answer when it is asked without an id
	noWay   bool  // it has no such question
}

func newRefDB(once *onceDB) *refDB {
	return &refDB{onceDB: once, all: map[string]provider.Branch{}, renamed: map[string]string{}, ids: map[string]string{}, account: "the project one"}
}

func (d *refDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	for _, b := range d.all {
		if b.EnvID == envID && d.renamed[b.ProviderRef] == "" {
			return b, nil
		}
	}
	delete(d.branches, envID)
	b, err := d.onceDB.Branch(ctx, version, envID)
	if err == nil {
		held := b
		held.New = false
		d.all[b.ProviderRef] = held
	}
	return b, err
}

func (d *refDB) Inventory(context.Context) (out []provider.Resource, err error) {
	for _, b := range d.all {
		if d.renamed[b.ProviderRef] == "" {
			out = append(out, provider.Resource{Kind: "branch", ID: b.ProviderRef, EnvID: b.EnvID, CreatedAt: b.CreatedAt})
		}
	}
	return out, nil
}

func (d *refDB) BranchByRef(_ context.Context, b provider.Branch, id string) (provider.BranchState, error) {
	if d.noWay {
		return provider.BranchState{}, provider.ErrUnsupported
	}
	if id == "" && d.next != nil {
		return provider.BranchState{}, d.next
	}
	_, there := d.all[b.ProviderRef]
	return provider.BranchState{There: there, Name: d.renamed[b.ProviderRef], Renamed: d.renamed[b.ProviderRef] != "",
		Main: d.main == b.ProviderRef, Account: d.account, ID: d.ids[b.ProviderRef]}, d.broken
}

func (d *refDB) ConnString(_ context.Context, b provider.Branch, _ provider.ConnMode) (secrets.Value, error) {
	if _, there := d.all[b.ProviderRef]; !there || d.renamed[b.ProviderRef] != "" {
		return secrets.Value{}, errors.New("could not be matched to a copy with a known parent")
	}
	return secrets.New("postgres://fake/" + b.ProviderRef), nil
}

func (d *refDB) Destroy(_ context.Context, b provider.Branch) error {
	for ref, held := range d.all {
		if b.ProviderRef == "" && held.EnvID == b.EnvID && d.renamed[ref] == "" {
			b.ProviderRef = ref
		}
	}
	if _, there := d.all[b.ProviderRef]; there {
		*d.did = append(*d.did, "deleted "+b.ProviderRef)
		delete(d.all, b.ProviderRef)
	}
	return nil
}

func refFixture(t *testing.T) (*guardFixture, *refDB, *[]string) {
	t.Helper()
	f, once, did := freshFixture(t)
	db := newRefDB(once)
	f.s.dbProv = db
	return f, db, did
}

func reasonsOf(td *Teardown) string {
	var all []string
	for _, p := range td.Pending {
		all = append(all, p.Reason)
	}
	return strings.Join(all, "\n")
}

// A copy that somebody gave another name, or made the main database of the project, can be
// production by now. It has the same reference as before, so every removal would still find it.
func TestADatabaseWithAnotherNameIsNotDeleted(t *testing.T) {
	notes := map[string]func(*testing.T, *guardFixture){
		"no note":                  func(*testing.T, *guardFixture) {},
		"it was production":        func(t *testing.T, f *guardFixture) { f.productionIs(firstDatabase); require.Error(t, f.start(t)) },
		"it could not be compared": func(t *testing.T, f *guardFixture) { f.productionIs("postgres://%%"); require.Error(t, f.start(t)) },
		"it kept its sessions": func(t *testing.T, f *guardFixture) {
			works := sessionsFail(t)
			require.Error(t, f.start(t))
			works()
		},
	}
	changes := map[string]func(*refDB){
		"renamed":          func(d *refDB) { d.renamed["database-1"] = "production" },
		"the main one":     func(d *refDB) { d.main = "database-1" },
		"renamed and main": func(d *refDB) { d.main, d.renamed["database-1"] = "database-1", "production" },
	}
	removals := map[string]func(*testing.T, *guardFixture) string{
		"af down": func(t *testing.T, f *guardFixture) string { return reasonsOf(f.down(t)) },
		"af up --fresh": func(t *testing.T, f *guardFixture) string {
			err := f.up(t, true)
			require.Error(t, err)
			return err.Error()
		},
		"the replay of the log": func(t *testing.T, f *guardFixture) string {
			out, err := f.s.journal.Replay(t.Context(), f.o.envID, f.o.databaseDeleters(journal.NewRegistry(), f.s))
			require.NoError(t, err)
			require.NotEmpty(t, out.Errors)
			return errors.Join(out.Errors...).Error()
		},
		"an expired app copy": func(t *testing.T, f *guardFixture) string {
			return reasonsOf(f.o.teardown(t.Context(), f.s, f.o.envID, "af env reap"))
		},
		"a temporary copy": func(t *testing.T, f *guardFixture) string {
			err := f.o.dropCopy(t.Context(), f.s, provider.Branch{EnvID: f.o.envID, ProviderRef: "database-1"})
			require.Error(t, err)
			return err.Error()
		},
		"af golden gc --with-environments": func(t *testing.T, f *guardFixture) string {
			_, err := f.o.destroyEnvironmentDatabasesWithin(t.Context(), f.s, []string{f.o.envID})
			require.Error(t, err)
			return err.Error()
		},
	}
	for note, write := range notes {
		for change, make := range changes {
			for removal, remove := range removals {
				if strings.Contains(removal, "gc") && change != "the main one" {
					continue // it goes by the list, and such a database is not on it
				}
				if removal == "af up --fresh" && note == "no note" && change != "the main one" {
					continue // see TestANewCopyBesideARenamedOne
				}
				for _, address := range []string{"", "postgres://prod.test/shop"} {
					t.Run(note+", "+change+", "+removal+" "+address, func(t *testing.T) {
						f, db, did := refFixture(t)
						require.NoError(t, f.up(t, false))
						write(t, f)
						make(db)
						f.productionIs(address)
						for range 2 {
							said := remove(t, f)
							name := db.renamed["database-1"]
							if name == "" {
								name = "database-1"
							}
							require.Contains(t, said, name)
							if removal != "af up --fresh" || note == "no note" {
								require.Contains(t, said, "The database "+name+" was not deleted")
								require.Contains(t, said, "If somebody uses it, leave it there")
								require.Equal(t, note != "no note", strings.Contains(said, "real people's sessions"))
							}
						}
						require.Len(t, f.down(t).Pending, 1, "it is named once")
						requireNotDeleted(t, did)
						require.NotContains(t, *did, "made database-2")

						delete(db.all, "database-1") // The provider says by its reference that it is gone.
						f.productionIs("")
						require.Empty(t, f.down(t).Pending)
						_, noted := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
						require.False(t, noted)
					})
				}
			}
		}
	}
}

// One that kept its name is found by the next af up, which would empty it.
func TestADatabaseThatIsTheMainOneNowIsNotEmptied(t *testing.T) {
	for _, address := range []string{"", "postgres://prod.test/shop"} {
		f, db, did := refFixture(t)
		emptied := countEmptied(t)
		f.productionIs(address)
		require.NoError(t, f.start(t))
		require.Equal(t, 1, *emptied)
		db.main = "database-1"
		for range 2 {
			err := f.start(t)
			require.Equal(t, aferrors.AFDB053, codeOf(err))
			require.Contains(t, reasonsOf(f.down(t)), "The database database-1 was not deleted")
		}
		require.Equal(t, 1, *emptied)
		requireNotDeleted(t, did)
	}
}

// Without a note, af up makes a new copy, because none has the name. af down removes that
// one, and never the other.
func TestANewCopyBesideARenamedOne(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		f, db, did := refFixture(t)
		require.NoError(t, f.up(t, false))
		db.renamed["database-1"] = "production"
		require.NoError(t, f.up(t, fresh))
		for range 2 {
			f.down(t)
			require.Contains(t, *did, "deleted database-2")
			require.NotContains(t, *did, "deleted database-1")
		}
	}
}

// A note is about one database, and without a word of the provider about that very one
// nothing takes it back: no other name, port or number of the server, and no new setting.
func TestTheAddressOfProductionIsNotTakenBackByAnotherAddress(t *testing.T) {
	for _, address := range []string{"postgres://10.0.0.7/database-1", "postgres://fake:6432/database-1", "postgres://staging.test/shop", ""} {
		f, db, did := refFixture(t)
		emptied := countEmptied(t)
		f.productionIs(firstDatabase)
		err := f.o.removeAfter(t.Context(), f.s, f.start(t), sessionsStay)
		for _, says := range []string{doNotDelete, "If it is one, delete it where your databases are hosted and run the command again",
			"If it may be production, leave it there, correct your settings, and use another git branch"} {
			require.ErrorContains(t, err, says)
		}
		require.NotContains(t, err.Error(), "Correct the address")
		f.productionIs(address)
		for range 2 {
			require.Equal(t, aferrors.AFDB053, codeOf(f.start(t)))
			require.Equal(t, aferrors.AFDB053, codeOf(f.up(t, true)))
			requireKept(t, f.down(t))
		}
		require.Zero(t, *emptied)
		requireNotDeleted(t, did)

		// Another name of the app copy is the way out where it is production, and the old
		// one is still named under its own.
		was := f.o.envID
		f.o.envID = "another"
		require.NoError(t, f.start(t))
		require.Empty(t, f.down(t).Pending)
		f.o.envID = was
		requireKept(t, f.down(t))
		require.Equal(t, []string{"made database-1", "made database-2", "deleted database-2"}, *did)

		// And where it is a copy, to delete it by hand, with af down before the next start or not.
		*did, *emptied = nil, 0
		delete(db.all, "database-1")
		if address == "" {
			require.Empty(t, f.down(t).Pending)
		}
		require.NoError(t, f.start(t))
		require.Equal(t, 1, *emptied)
		require.Empty(t, f.down(t).Pending)
		require.Empty(t, f.liveRecords(t))
		_, noted := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
		require.False(t, noted)
	}
}

// "Could not be compared" never takes the place of "the same", whichever comes last.
func TestTheSameAddressOutlivesOneThatCannotBeCompared(t *testing.T) {
	f, _, did := refFixture(t)
	f.productionIs("postgres://%%")
	require.Error(t, f.start(t))
	f.productionIs(firstDatabase)
	require.Error(t, f.start(t))
	f.productionIs("postgres://%%")
	require.Error(t, f.start(t))
	f.productionIs("postgres://prod.test/shop")
	require.Error(t, f.start(t))
	requireKept(t, f.down(t))
	requireNotDeleted(t, did)
	// Nor when another run had compared, and writes that down after this one.
	require.NoError(t, f.o.noteHeld(t.Context(), f.s, f.o.envID, &heldNote{Ref: "database-1", Source: true, Unsure: true}))
	requireKept(t, f.down(t))

	// A note that an older af wrote does not say which of the two it was.
	require.NoError(t, f.s.db.SetMeta(t.Context(), sourceKey(f.o.envID), "yes"))
	requireKept(t, f.down(t))
}

// No answer is not the answer that it is gone.
func TestADatabaseThatNobodyCanLookForIsNotGone(t *testing.T) {
	for name, c := range map[string]struct {
		before, after func(*testing.T, *guardFixture, *refDB)
		says          string
	}{
		"the provider does not answer": {nil, func(_ *testing.T, _ *guardFixture, d *refDB) { d.broken = errors.New("no route to host") }, "no route to host"},
		"another account":              {nil, func(_ *testing.T, _ *guardFixture, d *refDB) { d.account = "the project two"; clear(d.all) }, "it is in the project one, and the settings name the project two now"},
		"another provider": {nil, func(_ *testing.T, f *guardFixture, d *refDB) {
			clear(d.all)
			d.name = "elsewhere"
		}, "it is at probe, and antifailure.yaml names elsewhere now"},
		"no way to ask for one": {func(_ *testing.T, _ *guardFixture, d *refDB) { d.noWay = true },
			func(_ *testing.T, _ *guardFixture, d *refDB) { d.renamed["database-1"] = "production" }, "cannot be asked for one database"},
		"no reference is known": {nil, func(t *testing.T, f *guardFixture, d *refDB) {
			clear(d.all)
			require.NoError(t, f.s.db.SetMeta(t.Context(), heldKey(f.o.envID), "not what we write"))
			f.o.closeBranchRecords(t.Context(), f.s, f.o.envID)
		}, "does not know any more which database it was"},
	} {
		t.Run(name, func(t *testing.T) {
			f, db, did := refFixture(t)
			if c.before != nil {
				c.before(t, f, db)
			}
			f.productionIs(firstDatabase)
			require.Error(t, f.start(t))
			held := db.all["database-1"]
			c.after(t, f, db)
			f.productionIs("postgres://prod.test/shop")
			for range 2 {
				require.Equal(t, aferrors.AFDB053, codeOf(f.start(t)))
				td := f.down(t)
				require.NotEmpty(t, td.Pending)
				require.True(t, td.Pending[0].Sessions)
				require.Contains(t, td.Pending[0].Reason, "Nobody can say now whether it is still there")
				require.Contains(t, td.Pending[0].Reason, c.says)
				require.Contains(t, td.Pending[0].Reason, doNotDelete)
			}
			requireNotDeleted(t, did)
			_, noted := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
			require.True(t, noted)

			if name == "no reference is known" {
				f.o.envID = "another" // which is what the message says
				require.NoError(t, f.start(t))
				return
			}
			// It can be asked again, and is still there. Then somebody deletes it.
			db.broken, db.account, db.name, db.noWay = nil, "the project one", "probe", false
			db.all["database-1"] = held
			require.Contains(t, reasonsOf(f.down(t)), doNotDelete)
			delete(db.all, "database-1")
			require.Empty(t, f.down(t).Pending)
		})
	}
}

// A database can be the main one of its project by now, so af up empties nothing before the
// provider has answered. One that has no such question is not one that does not answer.
func TestNothingIsEmptiedWithoutAnAnswer(t *testing.T) {
	f, db, did := refFixture(t)
	emptied := countEmptied(t)
	require.NoError(t, f.start(t))
	db.noWay = true
	require.NoError(t, f.start(t))
	require.Equal(t, 2, *emptied)
	db.noWay, db.broken = false, errors.New("no route to host")
	for range 2 {
		err := f.start(t)
		require.Equal(t, aferrors.AFDB053, codeOf(err))
		require.ErrorContains(t, err, "no route to host")
	}
	require.Equal(t, 2, *emptied)
	requireNotDeleted(t, did)
	db.broken = nil
	require.NoError(t, f.start(t))
	require.Equal(t, 3, *emptied)
}

// The first look can fail, and then the settings of that run say where the database is.
func TestANoteSaysWhereTheDatabaseIsAlsoWithoutAnAnswer(t *testing.T) {
	f, db, did := refFixture(t)
	f.productionIs(firstDatabase)
	db.broken = errors.New("no route to host")
	require.Error(t, f.start(t))
	db.broken, db.account = nil, "the project two"
	db.ids["database-1"] = "2" // One of the same name is there, and it is another one.
	for range 2 {
		td := f.down(t)
		note, _ := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
		require.Empty(t, note.ID)
		requireKept(t, td)
		require.Contains(t, td.Pending[0].Reason, "it is in the project one, and the settings name the project two now")
	}
	requireNotDeleted(t, did)
}

// A provider that did not even say where it looked leaves a note without that. "Not there"
// is no answer for such a note, and the next look that finds the database completes it.
func TestANoteWithoutAnAccountIsCompletedLater(t *testing.T) {
	f, db, did := refFixture(t)
	db.ids["database-1"] = "16401"
	f.productionIs(firstDatabase)
	db.broken, db.account = errors.New("no route to host"), ""
	require.Error(t, f.start(t))
	held := db.all["database-1"]
	noteSays := func(account, id string) {
		t.Helper()
		note, _ := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
		require.Equal(t, []string{account, id}, []string{note.Account, note.ID})
	}
	noteSays("", "")

	db.broken, db.account = nil, "the project two"
	clear(db.all)
	for range 2 {
		require.Equal(t, aferrors.AFDB053, codeOf(f.start(t)))
		td := f.down(t)
		requireKept(t, td)
		require.Contains(t, td.Pending[0].Reason, "it is not in the project two, and an earlier start could not find out where it is")
		noteSays("", "")
	}

	db.account, db.all["database-1"] = "the project one", held
	requireKept(t, f.down(t))
	noteSays("the project one", "16401")
	requireNotDeleted(t, did)
	db.account = "the project two"
	clear(db.all)
	require.Contains(t, reasonsOf(f.down(t)), "it is in the project one")
	noteSays("the project one", "16401")
	db.account = "the project one" // Somebody deleted it by hand.
	require.Empty(t, f.down(t).Pending)
}

// Somebody changes the provider or the project on purpose. One af down with the old
// settings removes the old database, and then the new ones work.
func TestSettingsChangedOnPurpose(t *testing.T) {
	for name, change := range map[string]func(*refDB){
		"another provider": func(d *refDB) { d.name = "elsewhere" },
		"another project":  func(d *refDB) { d.account = "the project two" },
	} {
		t.Run(name, func(t *testing.T) {
			f, db, did := refFixture(t)
			works := sessionsFail(t)
			require.Error(t, f.start(t))
			works()
			old := db.all
			change(db)
			db.all = map[string]provider.Branch{}
			for range 2 {
				err := f.start(t)
				require.Equal(t, aferrors.AFDB053, codeOf(err))
				require.ErrorContains(t, err, useOldSettings)
				require.Contains(t, reasonsOf(f.down(t)), "Nobody can say now whether it is still there. "+useOldSettings)
			}
			requireNotDeleted(t, did)

			db.name, db.account, db.all = "probe", "the project one", old
			require.Empty(t, f.down(t).Pending)
			require.Contains(t, *did, "deleted database-1")
			change(db)
			db.all = map[string]provider.Branch{}
			require.NoError(t, f.start(t))
			require.Empty(t, f.down(t).Pending)
		})
	}
}

// Without a note, a provider that does not answer keeps the database for now as well.
func TestARemovalWaitsForAnAnswer(t *testing.T) {
	f, db, did := refFixture(t)
	require.NoError(t, f.up(t, false))
	db.broken = errors.New("no route to host")
	td := f.down(t)
	require.Len(t, td.Pending, 1)
	require.Contains(t, td.Pending[0].Reason, "no route to host")
	require.Error(t, f.up(t, true))
	requireNotDeleted(t, did)
	db.broken = nil
	require.Empty(t, f.down(t).Pending)
	require.Contains(t, *did, "deleted database-1")
}

// On an own server the reference is the name of the database, and the next one gets it as
// well. Somebody deletes the old one by hand, and another run makes a new one before this
// checkout looks.
func TestTheNextDatabaseWithTheSameReferenceIsAnotherOne(t *testing.T) {
	f, db, did := refFixture(t)
	emptied := countEmptied(t)
	db.ids["database-1"] = "16401"
	f.productionIs(firstDatabase)
	require.Error(t, f.start(t))
	require.Error(t, f.start(t))
	db.ids["database-1"] = "16977"
	f.productionIs("postgres://%%") // Of the next one nobody knows either whether it is production.
	requireKept(t, f.down(t))
	require.Equal(t, aferrors.AFDB053, codeOf(f.start(t)))
	requireKept(t, f.down(t))
	requireNotDeleted(t, did)
	f.productionIs("postgres://prod.test/shop")
	require.NoError(t, f.start(t))
	require.Equal(t, 1, *emptied)
	require.Empty(t, f.down(t).Pending)
	require.Contains(t, *did, "deleted database-1")
}

// The old one is gone for sure, and about the next one there is no answer yet.
func TestNothingIsForgottenBeforeTheNextDatabaseWasLookedFor(t *testing.T) {
	f, db, did := refFixture(t)
	db.ids["database-1"] = "16401"
	f.productionIs(firstDatabase)
	require.Error(t, f.start(t))
	db.ids["database-1"], db.next = "16977", errors.New("no route to host")
	f.productionIs("postgres://prod.test/shop")
	for range 2 {
		td := f.down(t)
		requireKept(t, td)
		require.Contains(t, td.Pending[0].Reason, "no route to host")
		note, noted := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
		require.True(t, noted)
		require.Equal(t, "16401", note.ID)
	}
	requireNotDeleted(t, did)
	db.next = nil
	require.Empty(t, f.down(t).Pending)
	require.Contains(t, *did, "deleted database-1")
}

// The settings can name no database for a while. Where the old one is stays known.
func TestWhereADatabaseIsStaysKnownWithoutSettings(t *testing.T) {
	f, db, did := refFixture(t)
	db.ids["database-1"] = "16401"
	f.productionIs(firstDatabase)
	require.Error(t, f.start(t))
	before, _ := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
	require.Equal(t, []string{"probe", "the project one", "16401"}, []string{before.Provider, before.Account, before.ID})
	f.s.dbProv = nil
	for range 2 {
		require.NoError(t, f.o.noteHeld(t.Context(), f.s, f.o.envID, &heldNote{Ref: "database-1", Source: true}))
		require.NotEmpty(t, f.down(t).Pending)
		after, _ := f.o.heldNoteOf(t.Context(), f.s, f.o.envID)
		require.Equal(t, before, after)
	}
	f.s.dbProv, db.account = db, "the project two"
	clear(db.all)
	require.Contains(t, reasonsOf(f.down(t)), "it is in the project one, and the settings name the project two now")
	requireNotDeleted(t, did)
}

// A removal that worked settles it also where one database cannot be asked for.
func TestAProviderThatCannotLookForOneDatabase(t *testing.T) {
	f, db, _ := refFixture(t)
	db.noWay = true
	works := sessionsFail(t)
	require.Error(t, f.start(t))
	works()
	require.Empty(t, f.down(t).Pending)
	require.Empty(t, db.all)
	require.NoError(t, f.up(t, false))
	require.Empty(t, f.down(t).Pending)

	// For one that may be production that is not enough.
	require.NoError(t, f.s.db.SetMeta(t.Context(), heldKey(f.o.envID), `{"ref":"database-1"}`))
	require.NoError(t, f.s.db.SetMeta(t.Context(), sourceKey(f.o.envID), "same"))
	require.ErrorContains(t, f.o.stillHeld(t.Context(), f.s, f.o.envID, nil), doNotDelete)
}

// neonProject is a Neon project that lists, reads and deletes branches.
type neonProject struct {
	order    []string
	branches map[string]map[string]any
}

func (n *neonProject) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/projects/proj"), "/"), "/")
	answer := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	list, notes := []any{}, map[string]any{}
	for _, id := range n.order {
		if b := n.branches[id]; b != nil {
			list, notes[id] = append(list, b), map[string]any{"value": b["note"]}
		}
	}
	switch {
	case path[0] == "branches" && len(path) == 1 && r.Method == http.MethodGet:
		answer(200, map[string]any{"branches": list, "annotations": notes})
	case path[0] == "branches" && len(path) == 1:
		var body struct {
			Branch struct {
				Name   string `json:"name"`
				Parent string `json:"parent_id"`
			} `json:"branch"`
			Note map[string]string `json:"annotation_value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		id := "br-copy" + strings.Repeat("-more", len(n.order)-2)
		n.order = append(n.order, id)
		n.branches[id] = map[string]any{"id": id, "name": body.Branch.Name, "parent_id": body.Branch.Parent, "note": body.Note, "created_at": time.Now()}
		answer(200, map[string]any{"branch": n.branches[id]})
	case path[0] == "branches" && len(path) == 2 && n.branches[path[1]] != nil && r.Method == http.MethodGet:
		answer(200, map[string]any{"branch": n.branches[path[1]]})
	case path[0] == "branches" && len(path) == 2 && n.branches[path[1]] != nil && r.Method == http.MethodDelete:
		delete(n.branches, path[1])
		answer(200, map[string]any{})
	default:
		answer(404, map[string]string{"code": "not_found", "message": "not found"})
	}
}

// madeNeon has a login for each branch, although no server is behind the project that could
// prove one. So nothing but the name and the place of the branch can keep it.
type madeNeon struct{ *neon.Provider }

func (p madeNeon) ConnString(_ context.Context, b provider.Branch, _ provider.ConnMode) (secrets.Value, error) {
	return secrets.New("postgres://" + b.ProviderRef + ".example.test/shop"), nil
}

func (p madeNeon) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	b, err := p.Provider.Branch(ctx, version, envID)
	if b.ProviderRef != "" {
		return b, nil
	}
	return b, err
}

// The real providers of Neon and Xata, and a branch that af up made and somebody promoted.
func TestAPromotedBranchOfNeonAndXataIsNotDeleted(t *testing.T) {
	type account struct {
		db      provider.Database
		there   func() bool
		promote func(rename, main bool)
	}
	providers := map[string]func(*testing.T) account{
		"neon": func(t *testing.T) account {
			project := &neonProject{order: []string{"br-main", "br-gold"}, branches: map[string]map[string]any{
				"br-main": {"id": "br-main", "name": "main", "default": true},
				"br-gold": {"id": "br-gold", "name": "af-gv-v1", "parent_id": "br-main"},
			}}
			server := httptest.NewServer(project)
			t.Cleanup(server.Close)
			p, err := neon.New(neon.Options{APIKey: secrets.New("k"), ProjectID: "proj", BaseURL: server.URL, Clock: clock.New(),
				PollInterval: time.Millisecond, PollTimeout: 5 * time.Second})
			require.NoError(t, err)
			return account{madeNeon{p}, func() bool { return project.branches["br-copy"] != nil }, func(rename, main bool) {
				if rename {
					project.branches["br-copy"]["name"] = "production"
				}
				project.branches["br-copy"]["default"], project.branches["br-main"]["default"] = main, !main
			}}
		},
		"xata": func(t *testing.T) account {
			api, err := fakexata.New(fakexata.Options{AdminURL: seedServer(t)})
			require.NoError(t, err)
			t.Cleanup(func() { api.Close() })
			call := func(method, path string, body any) map[string]any {
				raw, _ := json.Marshal(body)
				req, err := http.NewRequestWithContext(t.Context(), method,
					api.URL()+"/organizations/"+api.Org()+"/projects/"+api.Project()+"/branches"+path, bytes.NewReader(raw))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer k")
				res, err := http.DefaultClient.Do(req)
				require.NoError(t, err)
				defer func() { _ = res.Body.Close() }()
				out := map[string]any{}
				_ = json.NewDecoder(res.Body).Decode(&out)
				require.Less(t, res.StatusCode, 300, "%v", out)
				return out
			}
			named := func(is func(string) bool) (id string) {
				for _, b := range call("GET", "", nil)["branches"].([]any) {
					if b := b.(map[string]any); is(b["name"].(string)) {
						id = b["id"].(string)
					}
				}
				return id
			}
			call("POST", "", map[string]any{"name": xata.PrefixGolden + "v1", "parentID": named(func(string) bool { return true }), "mode": "inherit"})
			p, err := xata.New(xata.Options{APIKey: secrets.New("k"), OrgID: api.Org(), ProjectID: api.Project(), BaseURL: api.URL(), Clock: clock.New(),
				PollInterval: 10 * time.Millisecond, PollTimeout: 10 * time.Second})
			require.NoError(t, err)
			promoted := false
			ours := func(n string) bool { return !promoted && strings.HasPrefix(n, xata.PrefixEnv) || n == "production" }
			return account{p, func() bool { return named(ours) != "" }, func(bool, bool) {
				call("PATCH", "/"+named(ours), map[string]any{"name": "production"})
				promoted = true
			}}
		},
	}
	for name, open := range providers {
		for _, noted := range []bool{false, true} {
			for _, c := range []struct{ rename, main bool }{{true, false}, {true, true}, {false, true}} {
				if name == "xata" && !c.rename {
					continue // Xata has no way to make another branch the main one
				}
				for _, fresh := range []bool{false, true} {
					t.Run(strings.Join([]string{name, map[bool]string{true: "noted"}[noted], map[bool]string{true: "renamed"}[c.rename],
						map[bool]string{true: "main"}[c.main], map[bool]string{true: "fresh"}[fresh]}, " "), func(t *testing.T) {
						f, _, _ := freshFixture(t)
						a := open(t)
						f.s.dbProv = a.db
						f.productionIs("postgres://prod.test/shop")
						require.NoError(t, f.up(t, false))
						require.True(t, a.there())
						if noted {
							b := f.o.branchFor(t.Context(), f.s, f.o.envID)
							require.NoError(t, f.o.noteHeld(t.Context(), f.s, f.o.envID, &heldNote{Ref: b.ProviderRef, Source: true}))
						}
						a.promote(c.rename, c.main)
						if fresh {
							err := f.up(t, true)
							require.True(t, a.there())
							if noted || !c.rename {
								require.Error(t, err)
							}
						}
						for range 2 {
							// Without a note, --fresh made a new copy, and the log knows only that one.
							if said := reasonsOf(f.down(t)); noted || !c.rename || !fresh {
								require.Contains(t, said, " was not deleted")
							}
							require.True(t, a.there())
						}
					})
				}
			}
			t.Run(name+" as it was made", func(t *testing.T) {
				f, _, _ := freshFixture(t)
				a := open(t)
				f.s.dbProv = a.db
				require.NoError(t, f.up(t, false))
				require.Empty(t, f.down(t).Pending)
				require.False(t, a.there())
			})
		}
	}
}
