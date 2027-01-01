package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// didMu guards the lists of what was done, which a database and a runtime share.
var didMu sync.Mutex

func note(did *[]string, what string) {
	didMu.Lock()
	defer didMu.Unlock()
	*did = append(*did, what)
}

// onceDB hands back the database that is there, as Docker, Neon and a Postgres server
// do, and notes what it is asked.
type onceDB struct {
	*fakeDB
	did    *[]string
	made   int
	broken error
	// between runs before the provider looks, as another run on the same database does.
	between func()
}

func (d *onceDB) Branch(_ context.Context, version, envID string) (provider.Branch, error) {
	if between := d.between; between != nil {
		d.between = nil
		between()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if b, ok := d.branches[envID]; ok {
		return b, nil
	}
	if d.broken != nil {
		return provider.Branch{}, d.broken
	}
	d.made++
	b := provider.Branch{EnvID: envID, From: version, ProviderRef: fmt.Sprintf("database-%d", d.made), CreatedAt: guardNow.Add(time.Duration(d.made) * time.Minute)}
	d.branches[envID] = b // as it is found from now on
	b.New = true
	note(d.did, "made "+b.ProviderRef)
	return b, nil
}

func (d *onceDB) held(envID string) (provider.Branch, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, there := d.branches[envID]
	return b, there
}

func (d *onceDB) Destroy(ctx context.Context, b provider.Branch) error {
	if held, there := d.held(b.EnvID); there {
		note(d.did, "deleted "+held.ProviderRef)
	}
	return d.fakeDB.Destroy(ctx, b)
}

func (d *onceDB) Inventory(context.Context) ([]provider.Resource, error) {
	out := []provider.Resource{{Kind: "golden", ID: "gv_1"}}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, b := range d.branches {
		out = append(out, provider.Resource{Kind: "branch", ID: b.ProviderRef, EnvID: b.EnvID, CreatedAt: b.CreatedAt})
	}
	return out, nil
}

// checkedDB writes the owner on what it makes, as Docker does.
type checkedDB struct {
	*onceDB
	refusal error
}

func (d *checkedDB) CheckOwner(context.Context, string) error { return d.refusal }

// serverDB is an own Postgres server, which writes the owner on a database too, and
// which other machines use.
type serverDB struct {
	*onceDB
	refusal  error
	sessions int
}

func (d *serverDB) CheckBranch(_ context.Context, envID string) (bool, error) {
	_, there := d.held(envID)
	return there, d.refusal
}
func (d *serverDB) Destroy(ctx context.Context, b provider.Branch) error {
	if _, there := d.held(b.EnvID); there && d.refusal != nil {
		return d.refusal
	}
	return d.onceDB.Destroy(ctx, b)
}
func (d *serverDB) Sessions(context.Context, string) (int, error) { return d.sessions, nil }

// ownedBy is what the owner check answers about a mark whose checkout is not here.
func ownedBy(hash string) error {
	return (&dockerutil.Owner{Hash: "mine"}).Check(context.Background(), map[string]string{dockerutil.LabelOwner: hash}, "the database")
}

func somebodyElses() error {
	return aferrors.Coded(aferrors.AFRUN057, "what", "the database", "folder", "/another/checkout")
}

// onceStore is a datastore of the same kind.
type onceStore struct {
	provider.Datastore
	db      *onceDB
	refusal error
}

func (d *onceStore) Name() string { return "store" }
func (d *onceStore) Branch(ctx context.Context, v, env string) (provider.Branch, error) {
	return d.db.Branch(ctx, v, env)
}
func (d *onceStore) Destroy(ctx context.Context, b provider.Branch) error {
	return d.db.Destroy(ctx, b)
}
func (d *onceStore) CheckBranch(_ context.Context, env string) (bool, error) {
	_, there := d.db.held(env)
	return there, d.refusal
}

type stoppingRT struct {
	*guardRT
	did     *[]string
	stopped func()
}

func (r *stoppingRT) StopServices(context.Context, string) error {
	note(r.did, "stopped the services")
	if r.stopped != nil {
		r.stopped()
	}
	return nil
}

func freshFixture(t *testing.T) (*guardFixture, *onceDB, *[]string) {
	t.Helper()
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	did := &[]string{}
	db := &onceDB{fakeDB: newFakeDB("probe"), did: did}
	f.s.dbProv = db
	f.s.runtime = &stoppingRT{guardRT: f.rt, did: did}
	old := closeWait
	closeWait = 0
	t.Cleanup(func() { closeWait = old })
	return f, db, did
}

func (f *guardFixture) up(t *testing.T, fresh bool) error {
	t.Helper()
	f.o.opts.FreshDatabase = fresh
	_, _, _, _, err := f.o.branchFrom(t.Context(), f.s, "v1", "a test")
	return err
}

// liveRecords is what this checkout's log holds as there.
// goneRecords is how many deleted ones the log has.
func (f *guardFixture) goneRecords(t *testing.T) (n int) {
	t.Helper()
	records, err := f.s.journal.All(t.Context(), f.o.envID)
	require.NoError(t, err)
	for _, r := range records {
		if r.State == journal.StateCompensated {
			n++
		}
	}
	return n
}

func (f *guardFixture) liveRecords(t *testing.T) []string {
	t.Helper()
	records, err := f.s.journal.Pending(t.Context(), f.o.envID)
	require.NoError(t, err)
	var out []string
	for _, r := range records {
		out = append(out, string(r.Kind)+" "+r.ExternalID+" "+string(r.State))
	}
	return out
}

func TestUpFresh_DeletesTheOldDatabaseAndMakesANewOne(t *testing.T) {
	for name, wrap := range map[string]func(*onceDB) provider.Database{
		"the log is the proof":           func(d *onceDB) provider.Database { return d },
		"the owner is on it":             func(d *onceDB) provider.Database { return &checkedDB{onceDB: d} },
		"the owner is on it, own server": func(d *onceDB) provider.Database { return &serverDB{onceDB: d} },
	} {
		t.Run(name, func(t *testing.T) {
			f, db, did := freshFixture(t)
			f.s.dbProv = wrap(db)
			// The first run has nothing to delete, with the flag as without it.
			require.NoError(t, f.up(t, true))
			require.Equal(t, []string{"made database-1"}, *did)

			*did = nil
			require.NoError(t, f.up(t, false))
			require.Empty(t, *did, "a plain af up keeps the database")

			require.NoError(t, f.up(t, true))
			// Nothing that uses the old one may still run when the new one is there.
			require.Equal(t, []string{"stopped the services", "deleted database-1", "made database-2"}, *did)
			require.Equal(t, []string{string(journal.KindDatabaseBranch) + " database-2 " + string(journal.StateCommitted)}, f.liveRecords(t))
			require.Equal(t, 1, f.goneRecords(t), "the log says that the old one is gone")

			*did = nil
			f.s.keep = true
			require.NoError(t, f.up(t, true))
			require.Empty(t, *did, "a run that only mends the services keeps the database")
			require.Empty(t, f.o.NotNew())
		})
	}
}

// Another checkout made the database, and af up of this one took it over, which writes a
// record into this one's log. That record is no proof.
func TestUpFresh_LeavesADatabaseThatWasOnlyFoundAlone(t *testing.T) {
	for name, wrap := range map[string]func(*onceDB) provider.Database{
		"nobody knows, log":               func(d *onceDB) provider.Database { return d },
		"nobody knows":                    func(d *onceDB) provider.Database { return &checkedDB{onceDB: d, refusal: ownedBy("")} },
		"nobody knows, own server":        func(d *onceDB) provider.Database { return &serverDB{onceDB: d, refusal: ownedBy("")} },
		"another checkout's":              func(d *onceDB) provider.Database { return &checkedDB{onceDB: d, refusal: somebodyElses()} },
		"another checkout's, own server":  func(d *onceDB) provider.Database { return &serverDB{onceDB: d, refusal: somebodyElses()} },
		"another machine's, own server":   func(d *onceDB) provider.Database { return &serverDB{onceDB: d, refusal: ownedBy("far")} },
		"nobody knows, somebody is on it": func(d *onceDB) provider.Database { return &serverDB{onceDB: d, refusal: ownedBy(""), sessions: 1} },
	} {
		t.Run(name, func(t *testing.T) {
			f, db, did := freshFixture(t)
			_, err := db.Branch(t.Context(), "v1", f.o.envID)
			require.NoError(t, err)
			f.s.dbProv = wrap(db)
			require.NoError(t, f.up(t, false))
			require.Len(t, f.liveRecords(t), 1)
			*did = nil

			err = f.up(t, true)
			require.NotNil(t, asRefusal(err), "%v", err)
			require.Empty(t, *did)
			require.Len(t, db.branches, 1)

			// af ci goes on with one that nobody knows the owner of, because what a stopped run
			// left would make every later one fail. It deletes nothing, and the report says that
			// the database is not new. With another's it would test on somebody else's data.
			f.o.MarkFreshDatabase()
			for _, here := range []bool{false, true} {
				f.rt.ready = map[string]bool{}
				if here {
					f.rt.ready["web"] = true // its connections are not told from another's
				}
				err = f.up(t, true)
				require.Empty(t, *did)
				if !strings.HasPrefix(name, "nobody knows") || strings.HasSuffix(name, "on it") {
					require.Error(t, err)
					require.Empty(t, f.o.NotNew())
					continue
				}
				require.NoError(t, err)
			}
			if err != nil {
				return
			}
			require.Contains(t, f.o.NotNew(), "did not start with a new database")
		})
	}
}

// A provider need not say later on that it only found the database, so it is said here.
func TestCI_SaysAtOnceThatTheDatabaseStays(t *testing.T) {
	f, db, did := freshFixture(t)
	_, err := db.Branch(t.Context(), "v1", f.o.envID)
	require.NoError(t, err)
	f.o.MarkFreshDatabase()
	*did = nil
	deleted, err := f.o.removeForFresh(t.Context(), f.s)
	require.NoError(t, err)
	require.False(t, deleted)
	require.Empty(t, *did)
	require.Contains(t, f.o.NotNew(), "was there already")
}

func TestCI_ADatabaseOfTheBaseCopyThatIsNotNewIsSaidToo(t *testing.T) {
	f, _, _ := freshFixture(t)
	f.o.MarkFreshDatabase()
	base, err := f.o.baselineOrchestrator(t.TempDir(), "v1", "-base")
	require.NoError(t, err)
	require.True(t, base.keepUnproven(ownedBy("")))
	base.wentOnWith("The database")
	require.Contains(t, f.o.NotNew(), "The database of "+base.envID)
}

func TestUpFresh_ANoteAboutADeletedDatabaseProvesNothingAboutTheNext(t *testing.T) {
	f, db, did := freshFixture(t)
	require.NoError(t, f.up(t, false))
	// Deleted by hand, and another checkout made one with the same name.
	b := db.branches[f.o.envID]
	b.CreatedAt = b.CreatedAt.Add(time.Hour)
	db.branches[f.o.envID] = b
	*did = nil
	require.NotNil(t, asRefusal(f.up(t, true)))
	require.Empty(t, *did)
}

func TestUpFresh_NotUnderACommandThatUsesTheAppCopy(t *testing.T) {
	f, _, did := freshFixture(t)
	require.NoError(t, f.up(t, false))
	*did = nil
	done := f.o.Using("af load")
	err := f.up(t, true)
	require.ErrorContains(t, err, "'af load' is using this app copy")
	require.Empty(t, *did)
	f.o.MarkFreshDatabase()
	require.ErrorContains(t, f.up(t, true), "'af load' is using this app copy", "af ci neither")
	require.Empty(t, *did)
	done()
	entries, err := os.ReadDir(f.o.usesDir())
	require.NoError(t, err)
	require.Empty(t, entries)

	// One whose process is gone, and one of another app copy, are not in the way.
	gone := exec.Command("true")
	require.NoError(t, gone.Run())
	host, err := os.Hostname()
	require.NoError(t, err)
	stale := filepath.Join(f.o.usesDir(), f.o.envID+".stale")
	require.NoError(t, os.WriteFile(stale, []byte(fmt.Sprintf(`{"pid":%d,"host":%q,"command":"af test"}`, gone.Process.Pid, host)), 0o600))
	other := f.o.envID
	f.o.envID += "-other"
	defer f.o.Using("af test")()
	f.o.envID = other
	require.NoError(t, f.up(t, true))
	require.NoFileExists(t, stale)
}

func TestUpFresh_NotWhileAnotherMachineHasTheDatabaseOpen(t *testing.T) {
	f, db, did := freshFixture(t)
	server := &serverDB{onceDB: db, sessions: 2}
	f.s.dbProv = server
	require.NoError(t, f.up(t, false))
	*did = nil
	err := f.up(t, true)
	requireRefused(t, err)
	require.ErrorContains(t, err, "has open connections (2)")
	var said *aferrors.Error
	require.ErrorAs(t, err, &said)
	require.Equal(t, "concepts/journal", said.Entry.Docs, "the page has to be about this")
	require.Empty(t, *did)

	f.o.MarkFreshDatabase()
	requireRefused(t, f.up(t, true))
	require.Empty(t, *did)
	require.Empty(t, f.o.NotNew())

	// These can be the services here, which are stopped first. Whoever is connected after
	// that is somebody else.
	f.o.opts.goOn = nil
	f.rt.ready["web"] = true
	err = f.up(t, true)
	requireRefused(t, err)
	require.Contains(t, reasonOf(err), "are stopped now")
	require.Equal(t, []string{"stopped the services"}, *did)
	*did = nil
	f.s.runtime.(*stoppingRT).stopped = func() { server.sessions = 0 }
	require.NoError(t, f.up(t, true))
	require.Equal(t, []string{"stopped the services", "deleted database-1", "made database-2"}, *did)
}

// A refused run has removed nothing, so what can refuse in a datastore is asked before the
// database goes.
func TestUpFresh_ADatastoreThatRefusesKeepsTheDatabaseToo(t *testing.T) {
	for name, c := range map[string]struct {
		provenance string
		refusal    error
		want       string
	}{
		"no usable copy":   {provenance: "somebody else's", want: "AF-DB-012"},
		"another checkout": {refusal: somebodyElses(), want: "/another/checkout"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, did := freshFixture(t)
			require.NoError(t, f.up(t, false))
			*did = nil
			h, store, _ := f.store(t, did)
			h.decl.SourceURLEnv = "EVENTS_URL"
			f.o.opts.Getenv = func(k string) string {
				return map[string]string{"EVENTS_URL": "clickhouse://reader:secret@events.internal:9000/app"}[k]
			}
			if c.provenance != "" {
				h.prov.(*listedStore).provenance = c.provenance
			}
			store.refusal = c.refusal
			f.s.stores = []*datastoreHandle{h}
			require.ErrorContains(t, f.up(t, true), c.want)
			require.Empty(t, *did)
		})
	}
}

func TestUpFresh_SaysThatTheOldDatabaseIsGoneWhenNoNewOneCanBeMade(t *testing.T) {
	f, db, _ := freshFixture(t)
	for _, broken := range []error{errors.New("the disk is full"), aferrors.Coded(aferrors.AFDB006, "limit", "3")} {
		clear(db.branches)
		db.broken = broken
		err := f.up(t, true)
		require.ErrorIs(t, err, broken)
		require.NotContains(t, err.Error(), "already deleted", "there was none")

		db.broken = nil
		require.NoError(t, f.up(t, false))
		db.broken = broken
		err = f.up(t, true)
		require.ErrorIs(t, err, broken)
		require.Equal(t, codeOf(broken), codeOf(err))
		require.Contains(t, strings.Join(strings.Fields(err.Error()), " "), "The old database of this app copy is already deleted")
		// The terminal shows the message of a coded error, and nothing around it.
		var coded *aferrors.Error
		if aferrors.As(err, &coded) {
			require.Contains(t, coded.Message(), "is already deleted")
		}

		// And the next one simply works.
		db.broken = nil
		require.NoError(t, f.up(t, false))
		require.Len(t, db.branches, 1)
	}
}

// store is a datastore of f with a usable copy.
func (f *guardFixture) store(t *testing.T, did *[]string) (*datastoreHandle, *onceStore, *onceDB) {
	t.Helper()
	want, err := f.o.provenanceOf()
	require.NoError(t, err)
	db := &onceDB{fakeDB: newFakeDB("probe"), did: did}
	store := &onceStore{db: db}
	return &datastoreHandle{decl: schema.Datastore{Name: "events"}, prov: &listedStore{store, want.digest() + ":events"}}, store, db
}

func TestUpFresh_ReplacesWhatADatastoreHolds(t *testing.T) {
	f, _, did := freshFixture(t)
	h, store, db := f.store(t, did)
	up := func(fresh bool) error {
		f.o.opts.FreshDatabase = fresh
		_, err := f.o.datastoreGolden(t.Context(), f.s, h)
		return err
	}
	require.NoError(t, up(true))
	require.Equal(t, []string{"made database-1"}, *did)
	*did = nil
	require.NoError(t, up(false))
	require.Empty(t, *did)
	require.NoError(t, up(true))
	require.Equal(t, []string{"stopped the services", "deleted database-1", "made database-2"}, *did)
	require.Equal(t, []string{string(journal.KindDatastoreBranch) + " database-2 " + string(journal.StateCommitted)}, f.liveRecords(t))
	require.Equal(t, 1, f.goneRecords(t), "the log says that the old one is gone")

	*did = nil
	store.refusal = somebodyElses()
	require.ErrorContains(t, up(true), "/another/checkout")
	require.Empty(t, *did)

	store.refusal, db.broken = nil, errors.New("the disk is full")
	require.ErrorContains(t, up(true), "The old database of this app copy is already deleted")
}

// plainStore is a registered datastore, which cannot say who made a database.
type plainStore struct {
	provider.Datastore
	*listedStore
}

func (d plainStore) Name() string { return "plain" }
func (d plainStore) Branch(ctx context.Context, v, env string) (provider.Branch, error) {
	return d.db.Branch(ctx, v, env)
}
func (d plainStore) Destroy(ctx context.Context, b provider.Branch) error {
	return d.db.Destroy(ctx, b)
}
func (d plainStore) Inventory(ctx context.Context) ([]provider.Resource, error) {
	return d.db.Inventory(ctx)
}
func (d plainStore) ListGoldens(ctx context.Context) ([]provider.GoldenVersion, error) {
	return d.listedStore.ListGoldens(ctx)
}
func (d plainStore) ConnString(ctx context.Context, b provider.Branch) (secret.Value, error) {
	return d.listedStore.ConnString(ctx, b)
}
func (d plainStore) CheckBranch() {}

func TestUpFresh_ADatastoreThatCannotNameTheOwnerIsProvenByTheLog(t *testing.T) {
	for _, found := range []bool{false, true} {
		f, _, did := freshFixture(t)
		h, _, db := f.store(t, did)
		h.prov = plainStore{listedStore: h.prov.(*listedStore)}
		if found {
			_, err := db.Branch(t.Context(), "gv_1", f.o.envID)
			require.NoError(t, err)
		}
		_, err := f.o.datastoreGolden(t.Context(), f.s, h)
		require.NoError(t, err)
		*did = nil
		f.o.opts.FreshDatabase = true
		_, err = f.o.datastoreGolden(t.Context(), f.s, h)
		if found {
			require.NotNil(t, asRefusal(err), "%v", err)
			require.Empty(t, *did)
			require.Contains(t, reasonOf(err), "where your databases are hosted")
			f.o.MarkFreshDatabase()
			_, err = f.o.datastoreGolden(t.Context(), f.s, h)
			require.NotNil(t, asRefusal(err), "af ci neither: %v", err)
			require.Empty(t, *did)
			require.Empty(t, f.o.NotNew())
			continue
		}
		require.NoError(t, err)
		require.Equal(t, []string{"stopped the services", "deleted database-1", "made database-2"}, *did)
	}
}

type listedStore struct {
	*onceStore
	provenance string
}

func (d *listedStore) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	return []provider.GoldenVersion{{ID: "gv_1", Verified: true, Provenance: d.provenance}}, nil
}

func (d *listedStore) ConnString(ctx context.Context, b provider.Branch) (secret.Value, error) {
	return d.db.ConnString(ctx, b, provider.ConnDirect)
}

// A temporary copy of an interrupted run stays behind with what that run had done to it.
// The next one neither starts from it nor deletes it: it can be another checkout's.
func TestATemporaryCopyThatWasLeftBehindIsNotUsedAgain(t *testing.T) {
	f, db, did := freshFixture(t)
	id := f.o.envID + "-rehearsal"
	_, err := db.Branch(t.Context(), "v1", id)
	require.NoError(t, err)
	*did = nil
	b, err := f.o.scratchBranch(t.Context(), f.s, "v1", id, nil)
	require.NoError(t, err)
	require.Equal(t, "database-2", b.ProviderRef)
	require.Equal(t, []string{"made database-2"}, *did)
	require.Contains(t, db.branches, id)

	// A copy that af down has to find keeps its name. One that this checkout made is
	// replaced, and another's stays.
	before := func(c context.Context) error {
		_, err := f.s.journal.Intent(c, id, f.s.dbProv.Name(), journal.KindDatabaseBranch, id, nil)
		return err
	}
	*did = nil
	b, err = f.o.scratchBranch(t.Context(), f.s, "v1", id, before)
	require.NoError(t, err)
	require.Equal(t, []string{"made database-3"}, *did)
	require.NotEqual(t, id, b.EnvID)

	id += "-own"
	for _, want := range [][]string{{"made database-4"}, {"deleted database-4", "made database-5"}} {
		*did = nil
		b, err = f.o.scratchBranch(t.Context(), f.s, "v1", id, before)
		require.NoError(t, err)
		require.Equal(t, want, *did)
		require.Equal(t, id, b.EnvID)
	}
}

// The database was there when af up came, so af down leaves it, names it once, and says
// what a person can do.
func TestDown_LeavesADatabaseThatThisCheckoutDidNotMake(t *testing.T) {
	for _, unsure := range []error{nil, errors.New("docker does not answer")} {
		f, db, did := freshFixture(t)
		_, err := db.Branch(t.Context(), "v1", f.o.envID)
		require.NoError(t, err)
		server := &serverDB{onceDB: db, refusal: somebodyElses()}
		f.s.dbProv = server
		require.NoError(t, f.up(t, false))
		*did = nil
		f.s.unsure = unsure
		td := f.o.teardown(t.Context(), f.s, f.o.envID, "af down")
		require.Empty(t, *did)
		require.Len(t, db.branches, 1)
		var said []string
		for _, p := range td.Pending {
			if p.Kind == "database" || p.Kind == "journal" {
				said = append(said, p.Reason)
			}
		}
		require.Len(t, said, 1)
		require.Contains(t, said[0], "/another/checkout")
		require.Empty(t, f.liveRecords(t))

		// Its own goes, also while Docker does not answer.
		server.refusal = nil
		f.o.teardown(t.Context(), f.s, f.o.envID, "af down")
		require.Equal(t, []string{"deleted database-1"}, *did)
	}
}
