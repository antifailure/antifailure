package env

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// These tests drive guardedBranch, the decision made before the database
// provider's Branch call, which resets a branch it finds. The provider here
// is an in memory fake that records its owner annotation the way a real
// provider would, and the owner registry, the machine id and the per user
// config directory are all real files under a temp HOME.

const (
	guardLeftoverLine = "A leftover database for this environment was found and reset."
	guardKeepLine     = "Kept the existing database (the environment is already up). For a clean one run af up --fresh, or af down first."
	guardAnotherLine  = "The database left by another machine had passed its expiry, so it was reset."
)

var guardNow = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

// isolateGuardRegistry points the per user config directory, where the owner
// registry and the machine id live, at a fresh temp directory.
func isolateGuardRegistry(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	return dir
}

// ownedDB is a database provider that can report the owner of a branch.
type ownedDB struct {
	*fakeDB
	clk         clock.Clock
	mu          sync.Mutex
	existing    map[string]provider.ExistingBranch
	rows        map[string][]string
	branchCalls map[string]int
	lastOwner   map[string]provider.OwnerRecord
	rendezvous  *rendezvous
	// destroyCalls counts Destroy by environment identifier. Destroy removes the
	// stored branch and its rows, as a real provider does.
	destroyCalls map[string]int
	// existErr, when set, is returned by Existing: the branch cannot be inspected.
	existErr error
	// branchErr, when set, is returned by Branch before anything else happens,
	// as a provider does when it loses the create race for the branch.
	branchErr error
	// destroyDelay, when set, is slept in Destroy after inDestroy is closed,
	// with the mutex released, so a concurrent caller can run while it is pending.
	destroyDelay  time.Duration
	inDestroy     chan struct{}
	inDestroyOnce sync.Once
}

// rendezvous holds each caller of ownedDB.Existing until two have arrived, so
// two decisions that are not serialized both read the branch before either
// creates it. A caller that finds no partner within the timeout goes on alone,
// which is the correct path when a lock keeps the second decision out.
type rendezvous struct {
	mu   sync.Mutex
	n    int
	both chan struct{}
}

const rendezvousWait = 400 * time.Millisecond

func newRendezvous() *rendezvous {
	return &rendezvous{both: make(chan struct{})}
}

func (r *rendezvous) arrive() {
	r.mu.Lock()
	r.n++
	if r.n == 2 {
		close(r.both)
	}
	r.mu.Unlock()
	select {
	case <-r.both:
	case <-time.After(rendezvousWait):
	}
}

func newOwnedDB(c clock.Clock) *ownedDB {
	return &ownedDB{
		fakeDB:       newFakeDB("owned"),
		clk:          c,
		existing:     map[string]provider.ExistingBranch{},
		rows:         map[string][]string{},
		branchCalls:  map[string]int{},
		lastOwner:    map[string]provider.OwnerRecord{},
		destroyCalls: map[string]int{},
	}
}

// Existing reads the stored branch. When a rendezvous is set, the read is taken
// first and the caller then waits for its partner, so the value can be stale by
// the time the caller acts on it: two decisions that are not serialized both see
// "not found" and both create.
func (d *ownedDB) Existing(_ context.Context, envID string) (provider.ExistingBranch, bool, error) {
	d.mu.Lock()
	ex, ok := d.existing[envID]
	err := d.existErr
	d.mu.Unlock()
	if err != nil {
		return provider.ExistingBranch{}, false, err
	}
	if d.rendezvous != nil {
		d.rendezvous.arrive()
	}
	return ex, ok, nil
}

// Branch resets the branch: every planted row for it is gone afterwards, and
// the owner the caller passed in the context is stored on the branch.
func (d *ownedDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	if d.branchErr != nil {
		return provider.Branch{}, d.branchErr
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.branchCalls[envID]++
	delete(d.rows, envID)
	owner, ok := provider.OwnerFrom(ctx)
	b := provider.Branch{EnvID: envID, From: version, ProviderRef: "branch-" + envID, CreatedAt: d.clk.Now().UTC()}
	d.existing[envID] = provider.ExistingBranch{Branch: b, Owner: owner, HasOwner: ok}
	d.lastOwner[envID] = owner
	return b, nil
}

// Destroy removes the branch and its rows, and counts the call.
func (d *ownedDB) Destroy(_ context.Context, b provider.Branch) error {
	d.mu.Lock()
	d.destroyCalls[b.EnvID]++
	d.mu.Unlock()
	if d.inDestroy != nil {
		d.inDestroyOnce.Do(func() { close(d.inDestroy) })
	}
	if d.destroyDelay > 0 {
		time.Sleep(d.destroyDelay)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.existing, b.EnvID)
	delete(d.rows, b.EnvID)
	return nil
}

func (d *ownedDB) destroys(envID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.destroyCalls[envID]
}

func (d *ownedDB) plant(envID string, ex provider.ExistingBranch) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ex.Branch.EnvID == "" {
		ex.Branch.EnvID = envID
	}
	d.existing[envID] = ex
}

func (d *ownedDB) plantRow(envID, row string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rows[envID] = append(d.rows[envID], row)
}

func (d *ownedDB) hasRow(envID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.rows[envID]) > 0
}

func (d *ownedDB) calls(envID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.branchCalls[envID]
}

func (d *ownedDB) stored(envID string) provider.ExistingBranch {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.existing[envID]
}

func (d *ownedDB) lastOwnerOf(envID string) provider.OwnerRecord {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lastOwner[envID]
}

// guardRT is the fake runtime with a settable readiness and inventory.
type guardRT struct {
	*fakeRT
	ready     map[string]bool
	resources []provider.Resource
}

func (r *guardRT) Status(_ context.Context, envID string) (provider.Env, error) {
	env := provider.Env{EnvID: envID}
	for name, ok := range r.ready {
		env.Services = append(env.Services, provider.RunningService{Name: name, Ready: ok})
	}
	return env, nil
}

func (r *guardRT) Inventory(context.Context) ([]provider.Resource, error) {
	return r.resources, nil
}

// guardLog collects progress lines.
type guardLog struct {
	mu    sync.Mutex
	lines []string
}

func (g *guardLog) add(line string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lines = append(g.lines, line)
}

func (g *guardLog) snapshot() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.lines...)
}

// guardWorld is what the checkouts of one project share: the clock, the
// database provider and, through HOME, the owner registry.
type guardWorld struct {
	clk *clock.Fake
	db  *ownedDB
}

func newGuardWorld(t *testing.T) *guardWorld {
	t.Helper()
	clk := clock.NewFake(guardNow)
	return &guardWorld{clk: clk, db: newOwnedDB(clk)}
}

// guardFixture is one checkout: an orchestrator and a session for it.
type guardFixture struct {
	o    *Orchestrator
	s    *session
	root string
	w    *guardWorld
	rt   *guardRT
	log  *guardLog
}

func newGuardFixture(t *testing.T, w *guardWorld, root string) *guardFixture {
	t.Helper()
	ctx := context.Background()
	for name, body := range builtFiles {
		full := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "antifailure.yaml"), []byte(builtManifest+"\n"), 0o644))
	m, err := manifest.Load(filepath.Join(root, "antifailure.yaml"))
	require.NoError(t, err)

	st, err := state.Open(ctx, root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	bus := events.NewBus(w.clk)

	log := &guardLog{}
	rt := &guardRT{fakeRT: &fakeRT{name: "guardrt"}, ready: map[string]bool{}}
	o, err := New(Options{
		Root: root, Manifest: m, Branch: guardBranch,
		Clock: w.clk, Redactor: redact.New(),
		Progress: log.add,
		Getenv:   func(string) string { return "" },
	})
	require.NoError(t, err)
	s := &session{db: st, bus: bus, dbProv: w.db, journal: journal.New(st, w.clk, bus), runtime: rt}
	return &guardFixture{o: o, s: s, root: root, w: w, rt: rt, log: log}
}

const guardBranch = "feature/guard"

// create makes the branch the way af up does for a checkout that has none yet.
func (f *guardFixture) create(t *testing.T) {
	t.Helper()
	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", f.o.envID, false, nil)
	require.NoError(t, err)
	require.False(t, kept)
}

// markUp makes the environment look running: the database is journalled as
// created and every manifest service is ready.
func (f *guardFixture) markUp(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	rec, err := f.s.journal.Intent(ctx, f.o.envID, f.s.dbProv.Name(), journal.KindDatabaseBranch, f.o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, f.s.journal.Commit(ctx, rec.ID, "branch-"+f.o.envID))
	for _, svc := range f.o.opts.Manifest.Services {
		f.rt.ready[svc.Name] = true
	}
}

// guardHook counts the calls to the before hook, which runs immediately before
// any create or reset.
type guardHook struct{ calls int }

func (h *guardHook) run(context.Context) error {
	h.calls++
	return nil
}

func absOf(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	require.NoError(t, err)
	return abs
}

// guardRegistry returns the owner registry path and this machine's id.
func guardRegistry(t *testing.T) (string, string) {
	t.Helper()
	regPath, err := ownerRegistryPath()
	require.NoError(t, err)
	mid, err := machineID(regPath)
	require.NoError(t, err)
	return regPath, mid
}

// guardIdentity returns the owner and host hashes this checkout records.
func guardIdentity(t *testing.T, root string) (string, string) {
	t.Helper()
	_, mid := guardRegistry(t)
	return ownerHashFor(absOf(t, root), mid), hostHashFor(mid)
}

func guardLockPath(root, envID string) string {
	return filepath.Join(root, StateDir, envID+".lock")
}

// registerCheckout records another checkout in the owner registry, as af up
// does for it.
func registerCheckout(t *testing.T, root, ownerHash, envID string) {
	t.Helper()
	regPath, _ := guardRegistry(t)
	abs := absOf(t, root)
	require.NoError(t, recordOwner(t.Context(), regPath, ownerHash, ownerRegistryEntry{
		CheckoutPath: abs, LockPath: guardLockPath(abs, envID),
	}))
}

// holdUpLock holds the up lock of a checkout, as a running af up does. This
// test process is alive, so the lock reads as held by a live process.
func holdUpLock(t *testing.T, root, envID string) {
	t.Helper()
	l, err := lock.Acquire(guardLockPath(root, envID), clock.New(), "af up")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Release() })
}

// otherCheckoutBranch is a branch as another checkout recorded it.
func otherCheckoutBranch(envID, ownerHash, hostHash string, created, expires time.Time) provider.ExistingBranch {
	return provider.ExistingBranch{
		Branch: provider.Branch{EnvID: envID, From: "v1", ProviderRef: "branch-" + envID, CreatedAt: created},
		Owner: provider.OwnerRecord{
			OwnerHash: ownerHash, HostHash: hostHash, PID: 1, Created: created, Expires: expires,
		},
		HasOwner: true,
	}
}

func requireRefused(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, aferrors.AFDB051, codeOf(err), "a refusal must carry AF-DB-051, got: %v", err)
}

// This checkout, and the owner decisions

func TestUpResetsALeftoverDatabaseOfThisCheckout(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Empty(t, f.log.snapshot(), "a branch that did not exist needs no progress line")

	f.w.db.plantRow(envID, "row")
	_, kept, err = f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)

	require.Equal(t, 2, hook.calls, "before runs for the create and for the reset")
	require.Equal(t, 2, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID), "the reset must clear the planted row")
	require.Equal(t, []string{guardLeftoverLine}, f.log.snapshot())

	ownerHash, hostHash := guardIdentity(t, f.root)
	stored := f.w.db.stored(envID)
	require.True(t, stored.HasOwner)
	require.Equal(t, ownerHash, stored.Owner.OwnerHash)
	require.Equal(t, hostHash, stored.Owner.HostHash)
}

func TestAPlantedRowDoesNotSurviveAReset(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	var hook guardHook
	f.create(t)

	f.w.db.plantRow(envID, "row")
	for _, svc := range f.o.opts.Manifest.Services {
		f.rt.ready[svc.Name] = false
	}
	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.False(t, kept, "services that are not ready must never keep the database")
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 2, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID))
	require.Equal(t, []string{guardLeftoverLine}, f.log.snapshot())
}

func TestUpRefusesWhenAnotherLiveCheckoutOwnsTheDatabase(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	otherRoot := absOf(t, t.TempDir())
	_, mid := guardRegistry(t)

	holdUpLock(t, otherRoot, envID)
	registerCheckout(t, otherRoot, "otherowner01", envID)
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHashFor(mid), now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Contains(t, err.Error(), otherRoot, "the refusal must name the other checkout")
	require.False(t, kept)
	require.Equal(t, 0, hook.calls, "before must not run when the branch is refused")
	require.Equal(t, 0, f.w.db.calls(envID))
	require.True(t, f.w.db.hasRow(envID), "a refused branch keeps its rows")
	require.Equal(t, "otherowner01", f.w.db.stored(envID).Owner.OwnerHash, "the recorded owner must not change")
	require.Empty(t, f.log.snapshot())
}

func TestUpRefusesWhenAnotherCheckoutsContainersStillExist(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	otherRoot := absOf(t, t.TempDir())
	_, hostHash := guardIdentity(t, f.root)

	registerCheckout(t, otherRoot, "otherowner01", envID)
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")
	f.rt.resources = []provider.Resource{{Kind: "branch", ID: "branch-" + envID, EnvID: envID}}
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.False(t, kept)
	require.Equal(t, 0, hook.calls)
	require.Equal(t, 0, f.w.db.calls(envID))
	require.True(t, f.w.db.hasRow(envID))
	require.Equal(t, "otherowner01", f.w.db.stored(envID).Owner.OwnerHash)
}

func TestUpResetsWhenTheOtherCheckoutIsGoneAndSaysSo(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	otherRoot := absOf(t, t.TempDir())
	_, hostHash := guardIdentity(t, f.root)

	registerCheckout(t, otherRoot, "otherowner01", envID)
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 1, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID))
	require.Equal(t, []string{fmt.Sprintf(
		"The database left by another checkout of this project (%s) was no longer in use, so it was reset.", otherRoot,
	)}, f.log.snapshot())

	ownerNow, _ := guardIdentity(t, f.root)
	require.Equal(t, ownerNow, f.w.db.stored(envID).Owner.OwnerHash, "the branch now belongs to this checkout")
}

func TestUpRefusesAnotherHostBeforeExpiry(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", "otherhost001", now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.False(t, kept)
	require.Equal(t, 0, hook.calls)
	require.Equal(t, 0, f.w.db.calls(envID))
	require.True(t, f.w.db.hasRow(envID))
	require.Equal(t, "otherowner01", f.w.db.stored(envID).Owner.OwnerHash)
	require.Empty(t, f.log.snapshot())
}

func TestUpResetsAnotherHostAfterExpiry(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", "otherhost001", now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")
	f.w.clk.Advance(2 * time.Hour)
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 1, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID))
	require.Equal(t, []string{guardAnotherLine}, f.log.snapshot())

	ownerNow, _ := guardIdentity(t, f.root)
	require.Equal(t, ownerNow, f.w.db.stored(envID).Owner.OwnerHash)
}

func TestUpLegacyBranchWithJournalRecordIsReset(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	created := f.w.clk.Now()
	f.w.db.plant(envID, provider.ExistingBranch{
		Branch: provider.Branch{EnvID: envID, From: "v1", ProviderRef: "branch-" + envID, CreatedAt: created},
	})
	f.w.db.plantRow(envID, "row")

	rec, err := f.s.journal.Intent(t.Context(), envID, f.s.dbProv.Name(), journal.KindDatabaseBranch, envID, nil)
	require.NoError(t, err)
	require.NoError(t, f.s.journal.Commit(t.Context(), rec.ID, "branch-"+envID))
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 1, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID), "a journalled legacy branch is reset even while young")
	require.Equal(t, []string{guardLeftoverLine}, f.log.snapshot())
}

func TestUpLegacyBranchWithoutJournalRecordIsRefusedUntilExpiry(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	created := f.w.clk.Now()
	f.w.db.plant(envID, provider.ExistingBranch{
		Branch: provider.Branch{EnvID: envID, From: "v1", ProviderRef: "branch-" + envID, CreatedAt: created},
	})
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.False(t, kept)
	require.Equal(t, 0, hook.calls)
	require.Equal(t, 0, f.w.db.calls(envID))
	require.True(t, f.w.db.hasRow(envID))
	require.Empty(t, f.log.snapshot())

	f.w.clk.Advance(f.o.ttl() + time.Second)
	_, kept, err = f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 1, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID))
	require.Equal(t, []string{guardLeftoverLine}, f.log.snapshot())
}

func TestUpUnknownOwnerFailsClosed(t *testing.T) {
	t.Run("owner on this machine missing from the registry", func(t *testing.T) {
		isolateGuardRegistry(t)
		f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
		envID := f.o.envID
		_, hostHash := guardIdentity(t, f.root)
		now := f.w.clk.Now()
		f.w.db.plant(envID, otherCheckoutBranch(envID, "ghostowner01", hostHash, now, now.Add(time.Hour)))
		f.w.db.plantRow(envID, "row")
		var hook guardHook

		_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
		requireRefused(t, err)
		require.False(t, kept)
		require.Equal(t, 0, hook.calls)
		require.Equal(t, 0, f.w.db.calls(envID))
		require.True(t, f.w.db.hasRow(envID))
		require.Equal(t, "ghostowner01", f.w.db.stored(envID).Owner.OwnerHash)
	})

	t.Run("registry file is corrupt", func(t *testing.T) {
		isolateGuardRegistry(t)
		f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
		envID := f.o.envID
		regPath, _ := guardRegistry(t)
		_, hostHash := guardIdentity(t, f.root)
		now := f.w.clk.Now()
		f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
		f.w.db.plantRow(envID, "row")
		require.NoError(t, os.WriteFile(regPath, []byte("{ this is not json"), 0o600))
		var hook guardHook

		_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
		requireRefused(t, err)
		require.False(t, kept)
		require.Equal(t, 0, hook.calls)
		require.Equal(t, 0, f.w.db.calls(envID))
		require.True(t, f.w.db.hasRow(envID))
		require.Equal(t, "otherowner01", f.w.db.stored(envID).Owner.OwnerHash)
	})

	t.Run("registered checkout whose lock file is garbage", func(t *testing.T) {
		isolateGuardRegistry(t)
		f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
		envID := f.o.envID
		otherRoot := absOf(t, t.TempDir())
		_, hostHash := guardIdentity(t, f.root)
		registerCheckout(t, otherRoot, "otherowner01", envID)
		now := f.w.clk.Now()
		f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
		f.w.db.plantRow(envID, "row")
		lp := guardLockPath(otherRoot, envID)
		require.NoError(t, os.MkdirAll(filepath.Dir(lp), 0o700))
		require.NoError(t, os.WriteFile(lp, []byte("\x00 not a lock file"), 0o600))
		var hook guardHook

		_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
		requireRefused(t, err)
		require.False(t, kept)
		require.Equal(t, 0, hook.calls)
		require.Equal(t, 0, f.w.db.calls(envID))
		require.True(t, f.w.db.hasRow(envID))
		require.Equal(t, "otherowner01", f.w.db.stored(envID).Owner.OwnerHash)
	})
}

// Keeping a running environment's database

func TestCiNeverReusesADatabase(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.markUp(t)
	f.w.db.plantRow(envID, "row")
	f.o.MarkFreshDatabase()
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.False(t, kept, "a CI run never keeps a database")
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 2, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID))
}

func TestUpFreshFlagResetsAnUpEnvironment(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.markUp(t)
	f.w.db.plantRow(envID, "row")
	f.o.opts.FreshDatabase = true
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.False(t, kept, "the fresh flag resets even an up environment")
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 2, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID))
}

func TestUpKeepsTheDatabaseWhenTheEnvironmentIsUpAndHealthy(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.markUp(t)
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	b, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.True(t, kept)
	require.Equal(t, envID, b.EnvID)
	require.Equal(t, 0, hook.calls, "before must not run when the database is kept")
	require.Equal(t, 1, f.w.db.calls(envID), "Branch must not be called again")
	require.True(t, f.w.db.hasRow(envID), "a kept database keeps its rows")
	require.Equal(t, []string{guardKeepLine}, f.log.snapshot())
}

func TestUpResetsWhenAServiceIsNotReady(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.markUp(t)
	f.rt.ready[f.o.opts.Manifest.Services[0].Name] = false
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 2, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID))
	require.Equal(t, []string{guardLeftoverLine}, f.log.snapshot())
}

func TestKeepIsNeverOfferedToAnotherCheckoutsDatabase(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	otherRoot := absOf(t, t.TempDir())
	_, hostHash := guardIdentity(t, f.root)
	registerCheckout(t, otherRoot, "otherowner01", envID)
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
	f.markUp(t)
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.False(t, kept, "a database another checkout owns is never kept")
	require.Equal(t, 1, hook.calls)
	require.False(t, f.w.db.hasRow(envID))
	require.Equal(t, []string{fmt.Sprintf(
		"The database left by another checkout of this project (%s) was no longer in use, so it was reset.", otherRoot,
	)}, f.log.snapshot())
}

// Two checkouts on one branch name

// raceOneRound starts two checkouts on the same environment name at once. Each
// holds its own up lock until both decisions are over, as a running af up
// does, so the loser always sees the winner as alive.
func raceOneRound(t *testing.T) {
	t.Helper()
	w := newGuardWorld(t)
	w.db.rendezvous = newRendezvous()
	fixtures := []*guardFixture{
		newGuardFixture(t, w, t.TempDir()),
		newGuardFixture(t, w, t.TempDir()),
	}
	envID := fixtures[0].o.envID
	for _, f := range fixtures {
		holdUpLock(t, f.root, envID)
	}

	start := make(chan struct{})
	errs := make([]error, len(fixtures))
	var wg sync.WaitGroup
	for i, f := range fixtures {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, errs[i] = f.o.guardedBranch(context.Background(), f.s, "v1", envID, false, nil)
		}()
	}
	close(start)
	wg.Wait()

	winner := -1
	winners := 0
	for i, err := range errs {
		if err == nil {
			winners++
			winner = i
			continue
		}
		require.Equal(t, aferrors.AFDB051, codeOf(err), "the losing checkout must be refused with AF-DB-051, got: %v", err)
	}
	require.Equal(t, 1, winners, "exactly one checkout may proceed, errors: %v", errs)
	require.Equal(t, 1, w.db.calls(envID), "the branch may be created once")
	winnerOwner, _ := guardIdentity(t, fixtures[winner].root)
	require.Equal(t, winnerOwner, w.db.stored(envID).Owner.OwnerHash, "the stored owner must be the winner's")
}

func TestTwoCheckoutsRacingOnOneBranchNameExactlyOneProceeds(t *testing.T) {
	for round := 0; round < 10; round++ {
		t.Run(fmt.Sprintf("round %d", round), func(t *testing.T) {
			isolateGuardRegistry(t)
			raceOneRound(t)
		})
	}
}

// What the provider is told

func TestOwnerNeverReachesTheProviderAsAPath(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)

	owner := f.w.db.lastOwnerOf(envID)
	dump := fmt.Sprintf("%+v", owner)
	host, err := os.Hostname()
	require.NoError(t, err)
	u, err := user.Current()
	require.NoError(t, err)
	forbidden := map[string]string{
		"checkout root": f.root,
		"hostname":      host,
		"home dir":      os.Getenv("HOME"),
		"user name":     u.Username,
	}
	for what, s := range forbidden {
		if s == "" {
			continue
		}
		require.NotContains(t, dump, s, "the owner record handed to the provider must not carry the %s", what)
	}

	hex12 := regexp.MustCompile(`^[0-9a-f]{12}$`)
	require.Regexp(t, hex12, owner.OwnerHash)
	require.Regexp(t, hex12, owner.HostHash)
}

func TestNoDatabaseInspectorKeepsTheOldBehavior(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	plain := newFakeDB("plain")
	f.s.dbProv = plain
	var hook guardHook

	b, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.Equal(t, envID, b.EnvID)
	require.Contains(t, plain.branches, envID)

	regPath, err := ownerRegistryPath()
	require.NoError(t, err)
	_, statErr := os.Stat(regPath)
	require.True(t, os.IsNotExist(statErr), "a provider that cannot inspect must not touch the owner registry")
}

// End to end through Up

// ownedOrderDB is the mail clearing provider, able to report the branches it
// has created, so a second Up finds the first Up's branch.
type ownedOrderDB struct {
	*orderDB
	mu       sync.Mutex
	existing map[string]provider.ExistingBranch
}

func (d *ownedOrderDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	b, err := d.orderDB.Branch(ctx, version, envID)
	if err != nil {
		return b, err
	}
	owner, has := provider.OwnerFrom(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.existing[envID] = provider.ExistingBranch{Branch: b, Owner: owner, HasOwner: has}
	return b, nil
}

func (d *ownedOrderDB) Existing(_ context.Context, envID string) (provider.ExistingBranch, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	ex, ok := d.existing[envID]
	return ex, ok, nil
}

func eventIndex(events []string, name string) int {
	for i, e := range events {
		if e == name {
			return i
		}
	}
	return -1
}

func TestResetBranchStillClearsMailBeforeAnyStart(t *testing.T) {
	isolateGuardRegistry(t)
	db := &ownedOrderDB{
		orderDB:  &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}},
		existing: map[string]provider.ExistingBranch{},
	}
	env := orderFixture(t, db)
	db.log = env.log

	_, err := env.o.Up(t.Context())
	require.NoError(t, err, "the first Up must succeed")

	env.o.MarkFreshDatabase()
	before := len(env.log.snapshot())
	_, err = env.o.Up(t.Context())
	require.NoError(t, err, "the second Up must reset the first Up's branch and succeed")

	second := steps(env.log.snapshot()[before:])
	for _, name := range []string{"database", "clear", "readback", "runtime.up"} {
		require.NotEqual(t, -1, eventIndex(second, name), "the second Up must run %q, steps: %v", name, second)
	}
	require.Less(t, eventIndex(second, "database"), eventIndex(second, "clear"), "steps: %v", second)
	require.Less(t, eventIndex(second, "clear"), eventIndex(second, "readback"), "steps: %v", second)
	require.Less(t, eventIndex(second, "readback"), eventIndex(second, "runtime.up"), "steps: %v", second)
}

// Refusals that depend on the owner registry and the runtime

// inventoryErrRT is the fake runtime whose inventory cannot be read.
type inventoryErrRT struct{ *guardRT }

func (r inventoryErrRT) Inventory(context.Context) ([]provider.Resource, error) {
	return nil, fmt.Errorf("inventory unavailable")
}

// plantOtherCheckoutBranch plants a branch owned by another checkout on this
// machine. That checkout holds no up lock, so only the runtime can tell whether
// its environment is still in use.
func plantOtherCheckoutBranch(t *testing.T, f *guardFixture) {
	t.Helper()
	envID := f.o.envID
	otherRoot := absOf(t, t.TempDir())
	_, hostHash := guardIdentity(t, f.root)
	registerCheckout(t, otherRoot, "otherowner01", envID)
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")
}

func TestUpRefusesWhenTheOtherCheckoutIsRegisteredWithNoPath(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	regPath, _ := guardRegistry(t)
	_, hostHash := guardIdentity(t, f.root)
	require.NoError(t, recordOwner(t.Context(), regPath, "otherowner01", ownerRegistryEntry{}))
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.False(t, kept)
	require.Equal(t, 0, hook.calls)
	require.Equal(t, 0, f.w.db.calls(envID))
	require.True(t, f.w.db.hasRow(envID))
	require.Equal(t, "otherowner01", f.w.db.stored(envID).Owner.OwnerHash)
	require.Empty(t, f.log.snapshot())
}

func TestUpRefusesWhenTheRuntimeCannotBeAsked(t *testing.T) {
	check := func(t *testing.T, f *guardFixture) {
		t.Helper()
		envID := f.o.envID
		var hook guardHook

		_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
		requireRefused(t, err)
		require.False(t, kept)
		require.Equal(t, 0, hook.calls)
		require.Equal(t, 0, f.w.db.calls(envID))
		require.True(t, f.w.db.hasRow(envID))
		require.Equal(t, "otherowner01", f.w.db.stored(envID).Owner.OwnerHash)
		require.Empty(t, f.log.snapshot())
	}

	t.Run("no runtime to ask", func(t *testing.T) {
		isolateGuardRegistry(t)
		f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
		plantOtherCheckoutBranch(t, f)
		f.s.runtime = nil
		check(t, f)
	})

	t.Run("inventory fails", func(t *testing.T) {
		isolateGuardRegistry(t)
		f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
		plantOtherCheckoutBranch(t, f)
		f.s.runtime = inventoryErrRT{f.rt}
		check(t, f)
	})
}

func TestScratchBranchIsNotResetOnTheStrengthOfTheMainJournal(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	scratch := envID + "-publish"
	created := f.w.clk.Now()
	f.w.db.plant(scratch, provider.ExistingBranch{
		Branch: provider.Branch{EnvID: scratch, From: "v1", ProviderRef: "branch-" + scratch, CreatedAt: created},
	})
	f.w.db.plantRow(scratch, "row")

	rec, err := f.s.journal.Intent(t.Context(), envID, f.s.dbProv.Name(), journal.KindDatabaseBranch, envID, nil)
	require.NoError(t, err)
	require.NoError(t, f.s.journal.Commit(t.Context(), rec.ID, "branch-"+envID))
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", scratch, false, hook.run)
	requireRefused(t, err)
	require.False(t, kept)
	require.Equal(t, 0, hook.calls)
	require.Equal(t, 0, f.w.db.calls(scratch))
	require.True(t, f.w.db.hasRow(scratch), "the journal of the main environment proves nothing about the scratch branch")
	require.Empty(t, f.log.snapshot())
}

func TestUpDoesNotKeepWithoutAJournalRecord(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	ownerHash, hostHash := guardIdentity(t, f.root)
	now := f.w.clk.Now()
	f.w.db.plant(envID, provider.ExistingBranch{
		Branch: provider.Branch{EnvID: envID, From: "v1", ProviderRef: "branch-" + envID, CreatedAt: now},
		Owner: provider.OwnerRecord{
			OwnerHash: ownerHash, HostHash: hostHash, PID: 1, Created: now, Expires: now.Add(time.Hour),
		},
		HasOwner: true,
	})
	for _, svc := range f.o.opts.Manifest.Services {
		f.rt.ready[svc.Name] = true
	}
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.False(t, kept, "a running environment without a journalled database is reset, never kept")
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 1, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID), "the row must be gone after the reset")
	require.Equal(t, []string{guardLeftoverLine}, f.log.snapshot())
}

// plantLiveOtherCheckout makes another checkout on this machine own the branch
// for branchEnvID, with its up lock held as a running af up holds it. The
// decision reads the lock for this checkout's environment, so the lock is held
// for f.o.envID.
func plantLiveOtherCheckout(t *testing.T, f *guardFixture, branchEnvID string) {
	t.Helper()
	otherRoot := absOf(t, t.TempDir())
	_, mid := guardRegistry(t)
	holdUpLock(t, otherRoot, f.o.envID)
	registerCheckout(t, otherRoot, "otherowner01", f.o.envID)
	now := f.w.clk.Now()
	f.w.db.plant(branchEnvID, otherCheckoutBranch(branchEnvID, "otherowner01", hostHashFor(mid), now, now.Add(time.Hour)))
}

func TestRefusedUpThenItsRollbackLeavesTheOtherCheckoutsBranchIntact(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	plantLiveOtherCheckout(t, f, envID)
	f.w.db.plantRow(envID, "row")

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, nil)
	requireRefused(t, err)
	require.False(t, kept)

	requireRefused(t, f.o.destroyDatabase(t.Context(), f.s, envID))
	require.Equal(t, 0, f.w.db.destroys(envID), "a refused teardown must not reach Destroy")
	require.True(t, f.w.db.hasRow(envID), "the other checkout's row must survive the rollback")
	require.Equal(t, "otherowner01", f.w.db.stored(envID).Owner.OwnerHash, "the branch must still be the other checkout's")

	pending, err := f.s.journal.Pending(t.Context(), envID)
	require.NoError(t, err)
	require.Empty(t, pending, "no live journal record may remain for the refused branch")
}

func TestDownInAnotherCheckoutDoesNotRemoveALiveBranch(t *testing.T) {
	t.Run("the owning checkout holds its up lock", func(t *testing.T) {
		isolateGuardRegistry(t)
		w := newGuardWorld(t)
		a := newGuardFixture(t, w, absOf(t, t.TempDir()))
		envID := a.o.envID
		a.create(t)
		holdUpLock(t, a.root, envID)
		w.db.plantRow(envID, "row")
		ownerA := w.db.stored(envID).Owner.OwnerHash

		b := newGuardFixture(t, w, absOf(t, t.TempDir()))
		requireRefused(t, b.o.destroyDatabase(t.Context(), b.s, envID))
		require.Equal(t, 0, w.db.destroys(envID))
		require.True(t, w.db.hasRow(envID))
		require.Equal(t, ownerA, w.db.stored(envID).Owner.OwnerHash)
	})

	t.Run("the owning checkout's containers still exist", func(t *testing.T) {
		isolateGuardRegistry(t)
		w := newGuardWorld(t)
		a := newGuardFixture(t, w, absOf(t, t.TempDir()))
		envID := a.o.envID
		a.create(t)
		w.db.plantRow(envID, "row")
		ownerA := w.db.stored(envID).Owner.OwnerHash

		b := newGuardFixture(t, w, absOf(t, t.TempDir()))
		b.rt.resources = []provider.Resource{{Kind: "branch", ID: "branch-" + envID, EnvID: envID}}
		requireRefused(t, b.o.destroyDatabase(t.Context(), b.s, envID))
		require.Equal(t, 0, w.db.destroys(envID))
		require.True(t, w.db.hasRow(envID))
		require.Equal(t, ownerA, w.db.stored(envID).Owner.OwnerHash)
	})
}

func TestDestroyOfThisCheckoutsOwnBranchProceeds(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.w.db.plantRow(envID, "row")

	require.NoError(t, f.o.destroyDatabase(t.Context(), f.s, envID))
	require.Equal(t, 1, f.w.db.destroys(envID))
	require.False(t, f.w.db.hasRow(envID))
}

func TestDestroyProceedsWhenTheOtherCheckoutIsGone(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	otherRoot := absOf(t, t.TempDir())
	_, hostHash := guardIdentity(t, f.root)
	registerCheckout(t, otherRoot, "otherowner01", envID)
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")

	require.NoError(t, f.o.destroyDatabase(t.Context(), f.s, envID))
	require.Equal(t, 1, f.w.db.destroys(envID))
	require.False(t, f.w.db.hasRow(envID))
}

func TestDestroyOfAnAbsentBranchProceeds(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID

	require.NoError(t, f.o.destroyDatabase(t.Context(), f.s, envID))
	require.Equal(t, 1, f.w.db.destroys(envID), "an absent branch is handed to Destroy, which treats it as gone")
}

func TestDestroyWhenTheBranchCannotBeInspectedFailsClosed(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.w.db.plantRow(envID, "row")
	f.w.db.existErr = fmt.Errorf("provider unreachable")

	require.Error(t, f.o.destroyDatabase(t.Context(), f.s, envID))
	require.Equal(t, 0, f.w.db.destroys(envID), "a branch that cannot be inspected must not be destroyed")
	require.True(t, f.w.db.hasRow(envID))
}

func TestDestroyOfALegacyBranchWithoutAJournalRecordIsRefused(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.w.db.plant(envID, provider.ExistingBranch{
		Branch: provider.Branch{EnvID: envID, From: "v1", ProviderRef: "branch-" + envID, CreatedAt: f.w.clk.Now()},
	})
	f.w.db.plantRow(envID, "row")

	requireRefused(t, f.o.destroyDatabase(t.Context(), f.s, envID))
	require.Equal(t, 0, f.w.db.destroys(envID))
	require.True(t, f.w.db.hasRow(envID))
}

func TestDestroyOfALegacyBranchWithAJournalRecordProceeds(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.w.db.plant(envID, provider.ExistingBranch{
		Branch: provider.Branch{EnvID: envID, From: "v1", ProviderRef: "branch-" + envID, CreatedAt: f.w.clk.Now()},
	})
	f.w.db.plantRow(envID, "row")
	rec, err := f.s.journal.Intent(t.Context(), envID, f.s.dbProv.Name(), journal.KindDatabaseBranch, envID, nil)
	require.NoError(t, err)
	require.NoError(t, f.s.journal.Commit(t.Context(), rec.ID, "branch-"+envID))

	require.NoError(t, f.o.destroyDatabase(t.Context(), f.s, envID))
	require.Equal(t, 1, f.w.db.destroys(envID))
	require.False(t, f.w.db.hasRow(envID))
}

func TestDestroyOfAnotherMachinesBranchIsRefusedUntilExpiry(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "remoteowner01", "remotehost01", now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")

	requireRefused(t, f.o.destroyDatabase(t.Context(), f.s, envID))
	require.Equal(t, 0, f.w.db.destroys(envID))
	require.True(t, f.w.db.hasRow(envID))

	f.w.clk.Advance(2 * time.Hour)
	require.NoError(t, f.o.destroyDatabase(t.Context(), f.s, envID))
	require.Equal(t, 1, f.w.db.destroys(envID))
	require.False(t, f.w.db.hasRow(envID))
}

func TestScratchBranchTeardownIsGuardedToo(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	scratch := f.o.envID + "-publish"
	plantLiveOtherCheckout(t, f, scratch)
	f.w.db.plantRow(scratch, "row")

	err := f.o.guardedDestroy(t.Context(), f.s, scratch, func(c context.Context) error {
		return f.w.db.Destroy(c, provider.Branch{EnvID: scratch})
	})
	requireRefused(t, err)
	require.Equal(t, 0, f.w.db.destroys(scratch))
	require.True(t, f.w.db.hasRow(scratch))
}

func TestJournalReplayDoesNotDeleteAnotherOwnersBranch(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	plantLiveOtherCheckout(t, f, envID)
	f.w.db.plantRow(envID, "row")

	reg := f.o.databaseDeleters(journal.NewRegistry(), f.s)
	deleter, ok := reg.Lookup(f.s.dbProv.Name(), journal.KindDatabaseBranch)
	require.True(t, ok, "the database branch deleter must be registered")
	err := deleter.Delete(t.Context(), journal.Record{
		Env: envID, Provider: f.s.dbProv.Name(), Kind: journal.KindDatabaseBranch, ExternalID: "branch-" + envID,
	})
	requireRefused(t, err)
	require.Equal(t, 0, f.w.db.destroys(envID))
	require.True(t, f.w.db.hasRow(envID))
	require.Equal(t, "otherowner01", f.w.db.stored(envID).Owner.OwnerHash)
}

func TestARefusedBranchIntentIsMarkedCompensated(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	plantLiveOtherCheckout(t, f, envID)
	f.w.db.plantRow(envID, "row")

	_, _, _, _, err := f.o.branchFrom(t.Context(), f.s, "v1", "the test origin")
	requireRefused(t, err)
	require.Equal(t, 0, f.w.db.calls(envID), "a refused branch must not be created or reset")
	require.Equal(t, 0, f.w.db.destroys(envID))
	require.True(t, f.w.db.hasRow(envID))

	pending, err := f.s.journal.Pending(t.Context(), envID)
	require.NoError(t, err)
	require.Empty(t, pending)
}

// intentState returns the state of every journal record for envID.
func intentStates(t *testing.T, f *guardFixture, envID string) []journal.State {
	t.Helper()
	recs, err := f.s.journal.All(t.Context(), envID)
	require.NoError(t, err)
	var states []journal.State
	for _, r := range recs {
		states = append(states, r.State)
	}
	return states
}

func TestAProviderRaceRefusalMarksTheIntentCompensated(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.w.db.branchErr = aferrors.Coded(aferrors.AFDB051, "checkout", "another checkout", "expiry", "unknown")

	_, _, _, _, err := f.o.branchFrom(t.Context(), f.s, "v1", "the test origin")
	requireRefused(t, err)

	pending, err := f.s.journal.Pending(t.Context(), envID)
	require.NoError(t, err)
	require.Empty(t, pending, "a refused create must not leave a live intent behind")
	require.Equal(t, []journal.State{journal.StateCompensated}, intentStates(t, f, envID))
}

func TestAnOrdinaryBranchFailureKeepsTheIntentLive(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.w.db.branchErr = fmt.Errorf("boom")

	_, _, _, _, err := f.o.branchFrom(t.Context(), f.s, "v1", "the test origin")
	require.Error(t, err)
	require.NotEqual(t, aferrors.AFDB051, codeOf(err))

	pending, err := f.s.journal.Pending(t.Context(), envID)
	require.NoError(t, err)
	require.Len(t, pending, 1, "an ordinary failure keeps its intent for replay, as before")
	require.Equal(t, journal.StateIntent, pending[0].State)
}

func TestATeardownAndATakeoverAreSerialized(t *testing.T) {
	isolateGuardRegistry(t)
	w := newGuardWorld(t)
	a := newGuardFixture(t, w, absOf(t, t.TempDir()))
	b := newGuardFixture(t, w, absOf(t, t.TempDir()))
	envID := a.o.envID
	a.create(t)
	ownerA := w.db.stored(envID).Owner.OwnerHash
	ownerB, _ := guardIdentity(t, b.root)
	require.NotEqual(t, ownerA, ownerB)

	w.db.destroyDelay = 300 * time.Millisecond
	w.db.inDestroy = make(chan struct{})

	var errA, errB error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		errA = a.o.guardedDestroy(t.Context(), a.s, envID, func(c context.Context) error {
			return w.db.Destroy(c, provider.Branch{EnvID: envID})
		})
	}()
	go func() {
		defer wg.Done()
		<-w.db.inDestroy
		_, _, errB = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, nil)
	}()
	wg.Wait()

	require.NoError(t, errA)
	require.NoError(t, errB)
	require.Equal(t, 1, w.db.destroys(envID))
	require.Equal(t, ownerB, w.db.stored(envID).Owner.OwnerHash,
		"B must wait for A's destroy, then create its own branch; the destroy must not delete B's branch")
}
