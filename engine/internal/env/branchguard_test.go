package env

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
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
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// These tests drive guardedBranch, the decision made before the database
// provider's Branch call, which resets a branch it finds. The provider here
// is an in memory fake that records its owner annotation the way a real
// provider would, and the owner registry, the machine id and the per user
// config directory are all real files under a temp HOME.

const (
	guardLeftoverLine = "A leftover database for this app copy was found and reset."
	guardKeepLine     = "Kept the existing database (the app copy is already up). For a clean one run af up --fresh, or af down first."
	guardAnotherLine  = "The database left by another machine had passed its expiry, so it was reset."
)

var guardNow = time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

// isolateGuardRegistry points the per user config directory, where the owner
// registry and the machine id live, at a fresh temp directory.
func isolateGuardRegistry(t *testing.T) string {
	t.Helper()
	stubPlatformMachineID(t, "")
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
	// expected records, by environment, the owner hash the caller of the last
	// Branch expected (provider.ExpectedOwnerFrom), and whether it set one.
	expected map[string]expectation
	// renews records every Renew call, by environment, with the owner it was given.
	renews map[string][]provider.OwnerRecord
	// renewErr, when set, is returned by Renew.
	renewErr error
	// afterExisting, when set, runs inside Existing after the branch has been
	// read and before the read is returned, with the mutex released. A test
	// changes the stored branch here, so the caller decides against a value the
	// provider no longer holds.
	afterExisting func()
}

// expectation is the expected owner hash a caller set for one Branch call.
type expectation struct {
	hash string
	ok   bool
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
		expected:     map[string]expectation{},
		renews:       map[string][]provider.OwnerRecord{},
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
	hook := d.afterExisting
	d.mu.Unlock()
	if err != nil {
		return provider.ExistingBranch{}, false, err
	}
	if hook != nil {
		hook()
	}
	if d.rendezvous != nil {
		d.rendezvous.arrive()
	}
	return ex, ok, nil
}

// Branch resets the branch: every planted row for it is gone afterwards, and
// the owner the caller passed in the context is stored on the branch.
//
// Like the real provider, it refuses a branch that is already there unless the
// stored owner is the caller's own or the owner the caller expected (see
// provider.WithExpectedOwner). A refusal is AF-DB-051, with an empty branch,
// and changes nothing.
func (d *ownedDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	if d.branchErr != nil {
		return provider.Branch{}, d.branchErr
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	expected, hasExpected := provider.ExpectedOwnerFrom(ctx)
	d.expected[envID] = expectation{hash: expected, ok: hasExpected}
	owner, hasOwner := provider.OwnerFrom(ctx)
	if stored, found := d.existing[envID]; found {
		if err := mayTakeOverFake(owner, hasOwner, expected, hasExpected, stored); err != nil {
			return provider.Branch{}, err
		}
	}
	d.branchCalls[envID]++
	delete(d.rows, envID)
	b := provider.Branch{EnvID: envID, From: version, ProviderRef: "branch-" + envID, CreatedAt: d.clk.Now().UTC()}
	d.existing[envID] = provider.ExistingBranch{Branch: b, Owner: owner, HasOwner: hasOwner}
	d.lastOwner[envID] = owner
	return b, nil
}

// mayTakeOverFake is the provider's rule for resetting a branch it found: the
// stored owner must be the caller's own, or the owner the caller expected. An
// unowned branch matches an expectation of "", and no owner in the context
// matches nothing. The refusal is AF-DB-051, as the provider's is.
func mayTakeOverFake(owner provider.OwnerRecord, hasOwner bool, expected string, hasExpected bool, stored provider.ExistingBranch) error {
	storedHash := ""
	if stored.HasOwner {
		storedHash = stored.Owner.OwnerHash
	}
	if hasOwner && storedHash != "" && storedHash == owner.OwnerHash {
		return nil
	}
	if hasOwner && hasExpected && storedHash == expected {
		return nil
	}
	return aferrors.Coded(aferrors.AFDB051, "checkout", "another checkout", "expiry", "unknown")
}

// Renew records the call and, like the real provider, refuses when the stored
// branch belongs to somebody other than the owner given. Otherwise it stores
// the renewed owner record. Renewing an environment with no branch is a no-op.
func (d *ownedDB) Renew(_ context.Context, envID string, owner provider.OwnerRecord) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.renews[envID] = append(d.renews[envID], owner)
	if d.renewErr != nil {
		return d.renewErr
	}
	ex, found := d.existing[envID]
	if !found {
		return nil
	}
	if !ex.HasOwner || owner.OwnerHash == "" || ex.Owner.OwnerHash != owner.OwnerHash {
		return aferrors.Coded(aferrors.AFDB051, "checkout", "another checkout", "expiry", "unknown")
	}
	// Like the provider, the expiry only moves later: a keep that renews to the
	// default TTL never pulls back an extension a lease already pushed out.
	if owner.Expires.Before(ex.Owner.Expires) {
		owner.Expires = ex.Owner.Expires
	}
	ex.Owner = owner
	d.existing[envID] = ex
	return nil
}

// renewed returns every Renew call for an environment, oldest first.
func (d *ownedDB) renewed(envID string) []provider.OwnerRecord {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]provider.OwnerRecord(nil), d.renews[envID]...)
}

// expectedOf returns the owner hash the last Branch call for envID expected, and
// whether that call set an expectation at all.
func (d *ownedDB) expectedOf(envID string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e := d.expected[envID]
	return e.hash, e.ok
}

// BranchByRef looks for a stored branch by its reference.
func (d *ownedDB) BranchByRef(_ context.Context, b provider.Branch, _ string) (provider.BranchState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, ex := range d.existing {
		if ex.Branch.ProviderRef == b.ProviderRef {
			return provider.BranchState{There: true, Name: b.ProviderRef}, nil
		}
	}
	return provider.BranchState{}, nil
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

	f.w.clk.Advance(f.o.ownerTTL() + ownerExpirySkew + time.Second)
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
	did := &[]string{}
	f.s.runtime = &stoppingRT{guardRT: f.rt, did: did}
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.False(t, kept, "a CI run never keeps a database")
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 2, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID))
	require.Equal(t, []string{"stopped the services"}, *did)
}

func TestUpFreshFlagResetsAnUpEnvironment(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.markUp(t)
	f.w.db.plantRow(envID, "row")
	f.o.opts.FreshDatabase = true
	did := &[]string{}
	f.s.runtime = &stoppingRT{guardRT: f.rt, did: did}
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, hook.run)
	require.NoError(t, err)
	require.False(t, kept, "the fresh flag resets even an up environment")
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 2, f.w.db.calls(envID))
	require.False(t, f.w.db.hasRow(envID))
	require.Equal(t, []string{"stopped the services"}, *did)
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
	// made counts the branches that were asked for, which is what resets one.
	made int
}

func (d *ownedOrderDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	d.mu.Lock()
	d.made++
	d.mu.Unlock()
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

	err := f.o.guardedDestroy(t.Context(), f.s, scratch, "", func(c context.Context) error {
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
		errA = a.o.guardedDestroy(t.Context(), a.s, envID, "", func(c context.Context) error {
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

// withCIEnv gives a checkout's orchestrator the environment of a hosted CI job.
func withCIEnv(f *guardFixture, env map[string]string) {
	f.o.opts.Getenv = func(k string) string { return env[k] }
}

// ghEnv is the environment of a GitHub Actions job in acme/app.
func ghEnv(ref, workflow string) map[string]string {
	return map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "acme/app", "GITHUB_REF": ref, "GITHUB_WORKFLOW": workflow,
	}
}

// unusableConfigDir points the per user config directory at a regular file, so
// the owner registry and the machine id cannot be created under it.
func unusableConfigDir(t *testing.T) {
	t.Helper()
	stubPlatformMachineID(t, "")
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(blocked, []byte("x"), 0o600))
	t.Setenv("HOME", blocked)
	t.Setenv("XDG_CONFIG_HOME", blocked)
	t.Setenv("APPDATA", blocked)
}

// countRegistryNotes counts the progress lines that say the registry is unavailable.
func countRegistryNotes(lines []string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "The owner registry is not available here") {
			n++
		}
	}
	return n
}

// TestIdentityStampsAnExpiryEvenWithoutARuntimeBlock tests that a manifest with
// no runtime block still stamps an expiry on this checkout's owner record, so a
// foreign host can eventually reset the branch.
func TestIdentityStampsAnExpiryEvenWithoutARuntimeBlock(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	f.o.opts.Manifest.Runtime = nil

	self, _, _, _, now, _, err := f.o.branchIdentity()
	require.NoError(t, err)
	require.False(t, self.Expires.IsZero(), "a zero expiry makes a foreign host refuse forever")
	require.Equal(t, now.Add(defaultOwnerTTL), self.Expires)
}

// TestLegacyBranchIsNotResetEarlyWhenTheManifestHasNoTTL tests that a young legacy
// branch is refused when the manifest has no TTL, instead of counting as expired.
func TestLegacyBranchIsNotResetEarlyWhenTheManifestHasNoTTL(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	f.o.opts.Manifest.Runtime = nil
	envID := f.o.envID
	// Created a minute ago: young, so it must not count as past a zero TTL.
	created := f.w.clk.Now().Add(-time.Minute)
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

	f.w.clk.Advance(defaultOwnerTTL + ownerExpirySkew + time.Second)
	_, _, err = f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.False(t, f.w.db.hasRow(envID))
}

// TestCIRerunOfTheSameRefAfterACancelledRunIsResetAtOnce tests that a rerun of the
// same workflow on the same ref, on a new runner with a new HOME and a new
// checkout, takes over the branch a cancelled run left behind.
func TestCIRerunOfTheSameRefAfterACancelledRunIsResetAtOnce(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	a := newGuardFixture(t, w, t.TempDir())
	withCIEnv(a, ghEnv("refs/pull/7/merge", "ci"))
	a.create(t)
	envID := a.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	b := newGuardFixture(t, w, t.TempDir())
	withCIEnv(b, ghEnv("refs/pull/7/merge", "ci"))
	require.Equal(t, envID, b.o.envID)

	var hook guardHook
	_, kept, err := b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
	require.Equal(t, []string{guardLeftoverLine}, b.log.snapshot())
}

// TestCIRunOfADifferentRefIsRefusedWhileTheOwnerIsLive tests that another ref
// of the same repository is another host: refused until the owner's expiry plus
// the skew margin, then reset.
func TestCIRunOfADifferentRefIsRefusedWhileTheOwnerIsLive(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	a := newGuardFixture(t, w, t.TempDir())
	withCIEnv(a, ghEnv("refs/heads/main", "ci"))
	a.create(t)
	envID := a.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	b := newGuardFixture(t, w, t.TempDir())
	withCIEnv(b, ghEnv("refs/pull/7/merge", "ci"))
	var hook guardHook

	_, _, err := b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)
	require.True(t, w.db.hasRow(envID))

	w.clk.Advance(a.o.ownerTTL() + ownerExpirySkew - time.Minute)
	_, _, err = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)

	w.clk.Advance(2 * time.Minute)
	_, _, err = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
	require.Equal(t, []string{guardAnotherLine}, b.log.snapshot())
}

// TestCIRunOfADifferentRepositoryIsRefused tests that a job in another repository
// never takes over a branch while its owner is live.
func TestCIRunOfADifferentRepositoryIsRefused(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	a := newGuardFixture(t, w, t.TempDir())
	withCIEnv(a, ghEnv("refs/heads/main", "ci"))
	a.create(t)
	envID := a.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	b := newGuardFixture(t, w, t.TempDir())
	other := ghEnv("refs/heads/main", "ci")
	other["GITHUB_REPOSITORY"] = "acme/other"
	withCIEnv(b, other)
	var hook guardHook

	_, _, err := b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)
	require.True(t, w.db.hasRow(envID))
}

// TestCIIdentityIgnoresAnIncompleteEnvironment tests that a CI variable set with
// no ref falls back to this machine's identity.
func TestCIIdentityIgnoresAnIncompleteEnvironment(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	withCIEnv(f, map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "acme/app"})

	_, ok := ciIdentity(f.o.getenv)
	require.False(t, ok)
	self, _, _, _, _, _, err := f.o.branchIdentity()
	require.NoError(t, err)
	ownerWant, hostWant := guardIdentity(t, f.root)
	require.Equal(t, ownerWant, self.OwnerHash)
	require.Equal(t, hostWant, self.HostHash)
}

// TestUpWorksWithoutAUsableConfigDirectory tests that create and reset still work
// when the owner registry cannot be created, each printing the note once.
func TestUpWorksWithoutAUsableConfigDirectory(t *testing.T) {
	unusableConfigDir(t)
	fakeHostname(t, "runner")
	fakeMachineID(t, "machine-a")
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	require.Equal(t, 1, countRegistryNotes(f.log.snapshot()))

	require.Equal(t, ownerHashFor(absOf(t, f.root), fallbackMID("machine-a", "runner")), f.w.db.stored(envID).Owner.OwnerHash)

	f.w.db.plantRow(envID, "row")
	var hook guardHook
	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.False(t, f.w.db.hasRow(envID))
	require.Equal(t, 2, countRegistryNotes(f.log.snapshot()), "each operation prints the note once")
	require.Equal(t, guardLeftoverLine, f.log.snapshot()[len(f.log.snapshot())-1])
}

// TestDownOfOwnBranchWorksWithoutAUsableConfigDirectory tests that a checkout can
// tear down the branch it created when the owner registry is unavailable.
func TestDownOfOwnBranchWorksWithoutAUsableConfigDirectory(t *testing.T) {
	unusableConfigDir(t)
	fakeMachineID(t, "machine-a")
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)

	destroyed := 0
	err := f.o.guardedDestroy(t.Context(), f.s, envID, "", func(context.Context) error {
		destroyed++
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, destroyed)
	require.Equal(t, 2, countRegistryNotes(f.log.snapshot()), "each operation prints the note once")
}

// TestOtherCheckoutIsStillRefusedWithoutAUsableConfigDirectory tests that another
// checkout on this machine, which has no registry entry the policy can read, is
// refused even though the registry is unavailable.
func TestOtherCheckoutIsStillRefusedWithoutAUsableConfigDirectory(t *testing.T) {
	unusableConfigDir(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	host, err := os.Hostname()
	require.NoError(t, err)
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHashFor("nohome|"+host), now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.False(t, kept)
	require.Equal(t, 0, hook.calls)
	require.Equal(t, 0, f.w.db.calls(envID))
	require.True(t, f.w.db.hasRow(envID))
}

// The provider refuses a branch it finds unless the stored owner is the caller's
// own or the one the caller decided against.

// TestTakeoverCarriesTheOwnerItWasDecidedAgainst tests that a reset of a found
// branch passes the owner that the decision looked at: "" for an unowned legacy
// branch, and the other checkout's hash when that checkout is gone.
func TestTakeoverCarriesTheOwnerItWasDecidedAgainst(t *testing.T) {
	t.Run("legacy branch expects the unowned owner", func(t *testing.T) {
		isolateGuardRegistry(t)
		f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
		envID := f.o.envID
		self, _ := guardIdentity(t, f.root)
		f.w.db.plant(envID, provider.ExistingBranch{
			Branch: provider.Branch{EnvID: envID, From: "v1", ProviderRef: "branch-" + envID, CreatedAt: f.w.clk.Now()},
		})
		f.w.db.plantRow(envID, "row")
		rec, err := f.s.journal.Intent(t.Context(), envID, f.s.dbProv.Name(), journal.KindDatabaseBranch, envID, nil)
		require.NoError(t, err)
		require.NoError(t, f.s.journal.Commit(t.Context(), rec.ID, "branch-"+envID))

		_, _, err = f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, nil)
		require.NoError(t, err)
		expected, ok := f.w.db.expectedOf(envID)
		require.True(t, ok, "a reset of a found branch must carry the expectation")
		require.Equal(t, "", expected)
		require.Equal(t, self, f.w.db.stored(envID).Owner.OwnerHash)
	})

	t.Run("other checkout gone expects that checkout's hash", func(t *testing.T) {
		isolateGuardRegistry(t)
		f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
		envID := f.o.envID
		self, _ := guardIdentity(t, f.root)
		otherRoot := absOf(t, t.TempDir())
		_, hostHash := guardIdentity(t, f.root)
		registerCheckout(t, otherRoot, "otherowner01", envID)
		now := f.w.clk.Now()
		f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
		f.w.db.plantRow(envID, "row")

		_, _, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, nil)
		require.NoError(t, err)
		expected, ok := f.w.db.expectedOf(envID)
		require.True(t, ok)
		require.Equal(t, "otherowner01", expected)
		require.Equal(t, self, f.w.db.stored(envID).Owner.OwnerHash)
	})
}

// TestAFoundBranchThatChangedOwnerAfterTheDecisionIsRefusedByTheProvider tests
// that a branch whose owner changes between the read and the reset is refused
// by the provider, which leaves the branch and its rows as they were.
func TestAFoundBranchThatChangedOwnerAfterTheDecisionIsRefusedByTheProvider(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	otherRoot := absOf(t, t.TempDir())
	_, hostHash := guardIdentity(t, f.root)
	registerCheckout(t, otherRoot, "otherowner01", envID)
	now := f.w.clk.Now()
	f.w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", hostHash, now, now.Add(time.Hour)))
	f.w.db.plantRow(envID, "row")

	// The decision reads "otherowner01", which is gone, so it resets. Between
	// the read and the reset, a third checkout takes the branch.
	f.w.db.afterExisting = func() {
		f.w.db.mu.Lock()
		defer f.w.db.mu.Unlock()
		ex := f.w.db.existing[envID]
		ex.Owner.OwnerHash = "thirdowner01"
		f.w.db.existing[envID] = ex
	}
	var hook guardHook

	b, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.False(t, kept)
	require.Empty(t, b.ProviderRef, "a refused reset returns no branch")
	require.Equal(t, 0, f.w.db.calls(envID), "a refused reset changes nothing")
	require.True(t, f.w.db.hasRow(envID))
	require.Equal(t, "thirdowner01", f.w.db.stored(envID).Owner.OwnerHash)
}

// The owner record is refreshed on every keep and every extension, so the
// lease the checkout holds keeps another machine from resetting its branch.

// TestKeepRefreshesTheOwnerExpiry tests that keeping an up environment's
// database renews its owner record to now plus the owner TTL, once.
func TestKeepRefreshesTheOwnerExpiry(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.markUp(t)
	f.w.clk.Advance(time.Minute)

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, nil)
	require.NoError(t, err)
	require.True(t, kept)

	renews := f.w.db.renewed(envID)
	require.Len(t, renews, 1)
	self, _ := guardIdentity(t, f.root)
	require.Equal(t, self, renews[0].OwnerHash)
	require.True(t, renews[0].Expires.Equal(f.w.clk.Now().UTC().Add(f.o.ownerTTL())),
		"the renewed expiry is the fixture clock plus the owner TTL, got %s", renews[0].Expires)
}

// TestExtendRefreshesTheOwnerExpiry tests renewOwner with the lease expiry that
// Extend returns, and that Extend calls renewOwner for its own environment.
// Extend itself opens the real provider, so the fake cannot stand in for it
// there: the wiring is checked from the source, and the renewal is run directly.
func TestExtendRefreshesTheOwnerExpiry(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)

	leaseExpiry := f.w.clk.Now().UTC().Add(3 * time.Hour)
	f.o.renewOwner(t.Context(), f.s, envID, leaseExpiry)
	renews := f.w.db.renewed(envID)
	require.Len(t, renews, 1)
	require.True(t, renews[0].Expires.Equal(leaseExpiry))

	fset, files := parsePackage(t)
	_, extendCallsRenew := funcsCalling(fset, files, "renewOwner", "")["Extend"]
	require.True(t, extendCallsRenew, "Extend must refresh the owner record after it extends the lease")
}

// TestRenewFailureIsNotFatal tests that a failed owner refresh is reported and
// the keep still succeeds.
func TestRenewFailureIsNotFatal(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.markUp(t)
	f.w.db.renewErr = fmt.Errorf("provider unreachable")

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, nil)
	require.NoError(t, err)
	require.True(t, kept)
	require.Len(t, f.w.db.renewed(envID), 1)
	found := false
	for _, l := range f.log.snapshot() {
		if strings.HasPrefix(l, "Could not refresh the database owner record: ") {
			found = true
		}
	}
	require.True(t, found, "the failed refresh must be reported, got %v", f.log.snapshot())
}

// Destroy names the branch it would delete. A recorded reference that is not the
// branch now named for the environment is refused before the owner comparison.

// TestDestroyRefusesWhenTheRecordedReferenceIsNotTheNamedBranch tests that a
// destroy whose recorded reference differs from the branch now there deletes
// nothing, and the message names both references.
func TestDestroyRefusesWhenTheRecordedReferenceIsNotTheNamedBranch(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.w.db.plantRow(envID, "row")
	var destroyed bool
	destroy := func(c context.Context) error {
		destroyed = true
		return f.w.db.Destroy(c, provider.Branch{EnvID: envID, ProviderRef: "journal-ref"})
	}

	err := f.o.guardedDestroy(t.Context(), f.s, envID, "journal-ref", destroy)
	require.Error(t, err)
	require.Contains(t, err.Error(), "journal-ref")
	require.Contains(t, err.Error(), "branch-"+envID)
	require.False(t, destroyed)
	require.Equal(t, 0, f.w.db.destroys(envID))
	require.True(t, f.w.db.hasRow(envID))
}

// TestDestroyWithTheSameReferenceProceeds tests that a destroy whose recorded
// reference is the branch now there goes ahead.
func TestDestroyWithTheSameReferenceProceeds(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.w.db.plantRow(envID, "row")

	err := f.o.guardedDestroy(t.Context(), f.s, envID, "branch-"+envID, func(c context.Context) error {
		return f.w.db.Destroy(c, provider.Branch{EnvID: envID})
	})
	require.NoError(t, err)
	require.Equal(t, 1, f.w.db.destroys(envID))
	require.False(t, f.w.db.hasRow(envID))
}

// TestDestroyWithAnEmptyReferenceIsDecidedByOwnerOnly tests that with no
// recorded reference the owner decides: this checkout's own branch goes, and
// another live checkout's branch is refused.
func TestDestroyWithAnEmptyReferenceIsDecidedByOwnerOnly(t *testing.T) {
	t.Run("own branch proceeds", func(t *testing.T) {
		isolateGuardRegistry(t)
		f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
		envID := f.o.envID
		f.create(t)

		err := f.o.guardedDestroy(t.Context(), f.s, envID, "", func(c context.Context) error {
			return f.w.db.Destroy(c, provider.Branch{EnvID: envID})
		})
		require.NoError(t, err)
		require.Equal(t, 1, f.w.db.destroys(envID))
	})

	t.Run("another live checkout is refused", func(t *testing.T) {
		isolateGuardRegistry(t)
		f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
		envID := f.o.envID
		now := f.w.clk.Now()
		f.w.db.plant(envID, otherCheckoutBranch(envID, "remoteowner01", "remotehost01", now, now.Add(time.Hour)))

		err := f.o.guardedDestroy(t.Context(), f.s, envID, "", func(c context.Context) error {
			return f.w.db.Destroy(c, provider.Branch{EnvID: envID})
		})
		requireRefused(t, err)
		require.Equal(t, 0, f.w.db.destroys(envID))
	})
}

// The wiring guard: every database destroy must be inside a guardedDestroy closure.

// guardedDestroyClosures returns the source ranges of the function literals
// that are passed as an argument to guardedDestroy.
func guardedDestroyClosures(files []*ast.File) [][2]token.Pos {
	var out [][2]token.Pos
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || exprName(call.Fun) != "guardedDestroy" {
				return true
			}
			for _, arg := range call.Args {
				if lit, ok := arg.(*ast.FuncLit); ok {
					out = append(out, [2]token.Pos{lit.Pos(), lit.End()})
				}
			}
			return true
		})
	}
	return out
}

// unguardedDestroys returns the positions of every dbProv.Destroy call in files
// that is not lexically inside a closure passed to guardedDestroy.
func unguardedDestroys(fset *token.FileSet, files []*ast.File) []string {
	closures := guardedDestroyClosures(files)
	var out []string
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Destroy" || exprName(sel.X) != "dbProv" {
				return true
			}
			for _, c := range closures {
				if call.Pos() >= c[0] && call.End() <= c[1] {
					return true
				}
			}
			out = append(out, fset.Position(call.Pos()).String())
			return true
		})
	}
	return out
}

// TestEveryDatabaseDestroyIsInsideGuardedDestroy tests that the package's own
// source has no dbProv.Destroy call outside the owner guard, and that the check
// sees real destroys, so it is not passing on nothing.
func TestEveryDatabaseDestroyIsInsideGuardedDestroy(t *testing.T) {
	fset, files := parsePackage(t)
	require.NotEmpty(t, callsByFunc(files, "Destroy", "dbProv"), "the check must see the real destroys")
	require.Empty(t, unguardedDestroys(fset, files), "every database destroy goes through guardedDestroy")
}

// TestTheDestroyGuardTestCatchesAnUnguardedCall tests that the matcher reports
// an unguarded destroy in a snippet, and passes a guarded one.
func TestTheDestroyGuardTestCatchesAnUnguardedCall(t *testing.T) {
	parse := func(src string) (*token.FileSet, []*ast.File) {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "snippet.go", src, 0)
		require.NoError(t, err)
		return fset, []*ast.File{f}
	}

	fset, files := parse(`package env

func unguarded(ctx context.Context, s *session, b provider.Branch) error {
	return s.dbProv.Destroy(ctx, b)
}
`)
	require.Len(t, unguardedDestroys(fset, files), 1, "an unguarded destroy must be reported")

	fset, files = parse(`package env

func guarded(ctx context.Context, o *Orchestrator, s *session, b provider.Branch) error {
	return o.guardedDestroy(ctx, s, "env", "ref", func(c context.Context) error {
		return s.dbProv.Destroy(c, b)
	})
}
`)
	require.Empty(t, unguardedDestroys(fset, files), "a destroy inside guardedDestroy is not reported")
}

// TestCIRunOfADifferentWorkflowOnTheSameRefIsRefusedUntilExpiry tests that a
// different workflow on the same ref is another host, not the same job: refused
// while the owner is live, reset once its expiry plus the skew has passed.
func TestCIRunOfADifferentWorkflowOnTheSameRefIsRefusedUntilExpiry(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	a := newGuardFixture(t, w, t.TempDir())
	withCIEnv(a, ghEnv("refs/heads/main", "ci"))
	a.create(t)
	envID := a.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	b := newGuardFixture(t, w, t.TempDir())
	withCIEnv(b, ghEnv("refs/heads/main", "release"))
	var hook guardHook

	_, _, err := b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)
	require.True(t, w.db.hasRow(envID))

	w.clk.Advance(a.o.ownerTTL() + ownerExpirySkew - time.Minute)
	_, _, err = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)

	w.clk.Advance(2 * time.Minute)
	_, _, err = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
	require.Equal(t, []string{guardAnotherLine}, b.log.snapshot())
}

// fakeMachineID makes the machine id files read as id, so the fallback identity
// used without a config directory is distinctive. An empty id makes both files
// unreadable, which leaves the identity unknown. Cleanup restores the reader.
func fakeMachineID(t *testing.T, id string) {
	t.Helper()
	prev := readMachineIDFile
	t.Cleanup(func() { readMachineIDFile = prev })
	readMachineIDFile = func(string) ([]byte, error) {
		if id == "" {
			return nil, os.ErrNotExist
		}
		return []byte(id + "\n"), nil
	}
}

// fakeHostname makes this machine's hostname host, for the fallback identity.
func fakeHostname(t *testing.T, host string) {
	t.Helper()
	prev := hostnameFunc
	t.Cleanup(func() { hostnameFunc = prev })
	hostnameFunc = func() (string, error) { return host, nil }
}

// fallbackMID is the machine name the fallback identity gives a machine with
// machine id id and hostname host.
func fallbackMID(id, host string) string {
	return "nohome|" + digest12(id) + "|" + host
}

// journalBranch journals this checkout's database branch as committed with the
// given external id, as af up does after a create.
func journalBranch(t *testing.T, f *guardFixture, externalID string) {
	t.Helper()
	ctx := t.Context()
	rec, err := f.s.journal.Intent(ctx, f.o.envID, f.s.dbProv.Name(), journal.KindDatabaseBranch, f.o.envID, nil)
	require.NoError(t, err)
	require.NoError(t, f.s.journal.Commit(ctx, rec.ID, externalID))
}

// hintLines returns the progress lines that tell the user the config directory
// is the reason a refusal cannot be proved.
func hintLines(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.Contains(l, "HOME or XDG_CONFIG_HOME") {
			out = append(out, l)
		}
	}
	return out
}

// refusalMessage returns the rendered message of a coded refusal.
func refusalMessage(t *testing.T, err error) string {
	t.Helper()
	var ae *aferrors.Error
	require.ErrorAs(t, err, &ae)
	return ae.Message()
}

// TestSameHostnameOnTwoMachinesWithDifferentMachineIDsAreDifferentOwners tests that
// two machines with the same hostname and the same checkout path do not share an
// owner when their machine ids differ, so the second is refused until expiry.
func TestSameHostnameOnTwoMachinesWithDifferentMachineIDsAreDifferentOwners(t *testing.T) {
	unusableConfigDir(t)
	fakeHostname(t, "runner")
	w := newGuardWorld(t)
	root := t.TempDir()

	fakeMachineID(t, "machine-a")
	a := newGuardFixture(t, w, root)
	a.create(t)
	envID := a.o.envID
	w.db.plantRow(envID, "row")
	ownerA := w.db.stored(envID).Owner.OwnerHash

	fakeMachineID(t, "machine-b")
	b := newGuardFixture(t, w, root)
	require.Equal(t, envID, b.o.envID)
	selfB, _, _, _, _, _, err := b.o.branchIdentity()
	require.NoError(t, err)
	require.NotEqual(t, ownerA, selfB.OwnerHash, "the machine id must tell the two owners apart")

	var hook guardHook
	_, _, err = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Contains(t, refusalMessage(t, err), "another machine")
	require.Equal(t, 0, hook.calls)
	require.True(t, w.db.hasRow(envID))

	w.clk.Advance(a.o.ownerTTL() + ownerExpirySkew)
	_, _, err = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
}

// TestUnknownIdentityCreatesWhenNothingExists tests that with no usable config
// directory and no distinctive machine id, a checkout still creates a branch that
// does not exist yet.
func TestUnknownIdentityCreatesWhenNothingExists(t *testing.T) {
	unusableConfigDir(t)
	fakeMachineID(t, "")
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.Equal(t, 1, f.w.db.calls(envID))
	require.Equal(t, 1, countRegistryNotes(f.log.snapshot()))
	require.Contains(t, f.log.snapshot()[0], "cannot be told apart from another one")
	require.Empty(t, hintLines(f.log.snapshot()), "a create is not a refusal, so no hint")
}

// TestUnknownIdentityRefusesAFoundBranchAndNeverCallsTheProvider tests that an
// unknown checkout refuses a database that already exists, without calling the
// provider, running before, or touching the rows, and says why once.
func TestUnknownIdentityRefusesAFoundBranchAndNeverCallsTheProvider(t *testing.T) {
	unusableConfigDir(t)
	fakeMachineID(t, "")
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	require.Equal(t, 1, f.w.db.calls(envID))
	f.w.db.plantRow(envID, "row")
	var hook guardHook

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.False(t, kept)
	require.Contains(t, refusalMessage(t, err), "a checkout whose identity could not be established")
	require.Equal(t, 0, hook.calls, "before must not run")
	require.Equal(t, 1, f.w.db.calls(envID), "the provider must not be called")
	require.True(t, f.w.db.hasRow(envID))
	require.Len(t, hintLines(f.log.snapshot()), 1, "the hint is printed once")
}

// TestUnknownIdentityDestroysABranchItsJournalProves tests that an unknown checkout
// removes a branch only when its own journal records it as made by this checkout.
func TestUnknownIdentityDestroysABranchItsJournalProves(t *testing.T) {
	unusableConfigDir(t)
	fakeMachineID(t, "")
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	journalBranch(t, f, "branch-"+envID)

	err := f.o.guardedDestroy(t.Context(), f.s, envID, "", func(ctx context.Context) error {
		return f.w.db.Destroy(ctx, provider.Branch{EnvID: envID})
	})
	require.NoError(t, err)
	require.Equal(t, 1, f.w.db.destroys(envID))
	require.Empty(t, hintLines(f.log.snapshot()))
}

// TestUnknownIdentityRefusesToDestroyABranchWithoutJournalProof tests that an
// unknown checkout does not remove a branch when its journal records a different
// branch, or records none.
func TestUnknownIdentityRefusesToDestroyABranchWithoutJournalProof(t *testing.T) {
	cases := []struct {
		name    string
		journal string // external id of a committed record; empty journals nothing
	}{
		{"a committed record names a different branch", "branch-someone-else"},
		{"no record at all", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			unusableConfigDir(t)
			fakeMachineID(t, "")
			f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
			envID := f.o.envID
			f.create(t)
			if c.journal != "" {
				journalBranch(t, f, c.journal)
			}
			f.w.db.plantRow(envID, "row")
			destroyed := 0

			err := f.o.guardedDestroy(t.Context(), f.s, envID, "", func(ctx context.Context) error {
				destroyed++
				return f.w.db.Destroy(ctx, provider.Branch{EnvID: envID})
			})
			requireRefused(t, err)
			require.Equal(t, 0, destroyed)
			require.Equal(t, 0, f.w.db.destroys(envID))
			require.True(t, f.w.db.hasRow(envID))
			require.Len(t, hintLines(f.log.snapshot()), 1, "the hint is printed once")
		})
	}
}

// TestBranchCreatedWithTheConfigDirIdThenHomeLostGivesAClearRefusal tests that a
// branch made while the config directory worked, and found after it stopped
// working, is refused with a message that says how to fix it.
func TestBranchCreatedWithTheConfigDirIdThenHomeLostGivesAClearRefusal(t *testing.T) {
	isolateGuardRegistry(t)
	fakeMachineID(t, "machine-a")
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	envID := f.o.envID
	f.create(t)
	f.w.db.plantRow(envID, "row")

	unusableConfigDir(t)
	var hook guardHook
	_, _, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)
	hints := hintLines(f.log.snapshot())
	require.Len(t, hints, 1)
	require.Contains(t, hints[0], "This checkout cannot prove it made that database")
	require.Contains(t, hints[0], "wait until")
}

// TestCIIdentityIsNeverUsedWithoutGitHubActionsTrue tests that the CI identity
// needs GITHUB_ACTIONS to be "true": the repository and ref variables alone do not
// make a job's identity, which stays this machine's.
func TestCIIdentityIsNeverUsedWithoutGitHubActionsTrue(t *testing.T) {
	for _, actions := range []string{"", "false"} {
		t.Run("GITHUB_ACTIONS="+actions, func(t *testing.T) {
			isolateGuardRegistry(t)
			f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
			env := map[string]string{"GITHUB_REPOSITORY": "acme/app", "GITHUB_REF": "refs/heads/main", "GITHUB_WORKFLOW": "ci"}
			if actions != "" {
				env["GITHUB_ACTIONS"] = actions
			}
			withCIEnv(f, env)

			_, ok := ciIdentity(f.o.getenv)
			require.False(t, ok)
			self, _, _, _, _, _, err := f.o.branchIdentity()
			require.NoError(t, err)
			ownerWant, hostWant := guardIdentity(t, f.root)
			require.Equal(t, ownerWant, self.OwnerHash)
			require.Equal(t, hostWant, self.HostHash)
		})
	}
}

// TestTwoConcurrentRunsOfTheSameRefShareOneOwner tests that two invocations with
// no run id in their environment share one owner, so the later one resets what
// the earlier one left. With run ids, overlapping runs are ordered instead: see
// TestCIMatrixOfTwoJobsInOneRunSecondIsRefusedAndFirstSurvives and
// TestCIWorkflowDispatchOnTheSameRefIsDecidedByRunID.
func TestTwoConcurrentRunsOfTheSameRefShareOneOwner(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	a := newGuardFixture(t, w, t.TempDir())
	withCIEnv(a, ghEnv("refs/heads/main", "ci"))
	a.create(t)
	envID := a.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	b := newGuardFixture(t, w, t.TempDir())
	withCIEnv(b, ghEnv("refs/heads/main", "ci"))
	selfA, _, _, _, _, _, err := a.o.branchIdentity()
	require.NoError(t, err)
	selfB, _, _, _, _, _, err := b.o.branchIdentity()
	require.NoError(t, err)
	require.Equal(t, selfA.OwnerHash, selfB.OwnerHash)

	var hook guardHook
	_, _, err = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
	require.Equal(t, []string{guardLeftoverLine}, b.log.snapshot())
}

// TestRenewIsANoOpForAProviderWithoutTheInterface tests that a database provider
// without Renew makes the owner refresh a silent no-op.
func TestRenewIsANoOpForAProviderWithoutTheInterface(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	f.s.dbProv = newFakeDB("plain")
	_, isRenewer := f.s.dbProv.(provider.OwnerRenewer)
	require.False(t, isRenewer)

	require.NotPanics(t, func() {
		f.o.renewOwner(t.Context(), f.s, f.o.envID, guardNow.Add(time.Hour))
	})
	require.Empty(t, f.log.snapshot(), "no warning for a provider that cannot renew")
}

// Lines and helpers for the CI owner family: a run, an attempt and a job tell the
// owners of one workflow's environment apart, and only a newer run or attempt may
// take over a live owner's branch.

const (
	earlierRunLine  = "A database left by an earlier run of this workflow was found and reset."
	supersededHint  = "Another job of this workflow run is using this app copy's database. These jobs have to run one at a time for now: set max-parallel: 1 on the matrix, or put them in a concurrency group."
	supersededQuiet = "The database of this app copy now belongs to another run or job of this workflow, so it was left alone."
	olderRunQuiet   = "The database of this app copy belongs to an earlier run of this workflow, which may still be using it, so it was left alone."
	notOursQuiet    = "The database of this app copy was not made by this job, so it was left alone."
)

// ghRunEnv is the environment of one job of one run of a GitHub Actions workflow.
func ghRunEnv(ref, workflow, runID, attempt, job, runner string) map[string]string {
	env := ghEnv(ref, workflow)
	env["GITHUB_RUN_ID"] = runID
	env["GITHUB_RUN_ATTEMPT"] = attempt
	env["GITHUB_JOB"] = job
	env["RUNNER_NAME"] = runner
	return env
}

// glEnv is the environment of one GitLab CI job of acme/app on main.
func glEnv(jobName, jobID string) map[string]string {
	return map[string]string{
		"GITLAB_CI": "true", "CI_PROJECT_PATH": "acme/app", "CI_COMMIT_REF_NAME": "main",
		"CI_JOB_NAME": jobName, "CI_JOB_ID": jobID,
	}
}

// destroyBranch is the teardown closure a caller hands guardedDestroy.
func destroyBranch(w *guardWorld, envID string) func(context.Context) error {
	return func(ctx context.Context) error {
		return w.db.Destroy(ctx, provider.Branch{EnvID: envID})
	}
}

// TestCIMatrixOfTwoJobsInOneRunSecondIsRefusedAndFirstSurvives tests that a second
// job of one run cannot reset the database of the first, and that its teardown
// leaves the database alone, while the first job's teardown still removes it.
func TestCIMatrixOfTwoJobsInOneRunSecondIsRefusedAndFirstSurvives(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	a := newGuardFixture(t, w, t.TempDir())
	withCIEnv(a, ghRunEnv("refs/heads/main", "ci", "5", "1", "build", "runner-1"))
	a.create(t)
	envID := a.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	b := newGuardFixture(t, w, t.TempDir())
	withCIEnv(b, ghRunEnv("refs/heads/main", "ci", "5", "1", "test", "runner-2"))
	var hook guardHook

	_, _, err := b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Contains(t, refusalMessage(t, err), "another job or run")
	require.NotContains(t, refusalMessage(t, err), "--branch", "the refusal names no flag")
	require.Equal(t, 0, hook.calls)
	require.True(t, w.db.hasRow(envID), "the first job's rows must survive the second job's refusal")
	require.Contains(t, b.log.snapshot(), supersededHint)
	require.NotContains(t, strings.Join(b.log.snapshot(), "\n"), "--branch", "the hint names no flag")

	require.NoError(t, b.o.guardedDestroy(t.Context(), b.s, envID, "", destroyBranch(w, envID)))
	require.Equal(t, 0, w.db.destroys(envID), "the second job's teardown deletes nothing")
	require.True(t, w.db.hasRow(envID))
	require.Contains(t, b.log.snapshot(), supersededQuiet)

	require.NoError(t, a.o.guardedDestroy(t.Context(), a.s, envID, "", destroyBranch(w, envID)))
	require.Equal(t, 1, w.db.destroys(envID), "the owner's own teardown still deletes")
	require.False(t, w.db.hasRow(envID))
}

// TestCIRerunAfterCancelTakesOverAtOnce tests that a later run of one workflow on
// one ref resets the branch an earlier, cancelled run left, at once, and that the
// branch is then owned by the later run.
func TestCIRerunAfterCancelTakesOverAtOnce(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	a := newGuardFixture(t, w, t.TempDir())
	withCIEnv(a, ghRunEnv("refs/pull/7/merge", "ci", "5", "1", "build", "runner-1"))
	a.create(t)
	envID := a.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	b := newGuardFixture(t, w, t.TempDir())
	withCIEnv(b, ghRunEnv("refs/pull/7/merge", "ci", "6", "1", "build", "runner-2"))
	selfB, _, _, _, _, _, err := b.o.branchIdentity()
	require.NoError(t, err)
	var hook guardHook

	_, kept, err := b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
	require.Equal(t, []string{earlierRunLine}, b.log.snapshot())
	require.Equal(t, selfB.OwnerHash, w.db.lastOwnerOf(envID).OwnerHash, "the branch is now owned by the later run")
	require.Equal(t, int64(6), w.db.lastOwnerOf(envID).RunID)
}

// TestCINewerRunTakesOverFromALiveOlderRunThenTheOlderRunsTeardownDeletesNothing
// tests that a newer run takes over from an older run that is still live, and that
// the older run's teardown then leaves the newer run's database alone.
func TestCINewerRunTakesOverFromALiveOlderRunThenTheOlderRunsTeardownDeletesNothing(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	older := newGuardFixture(t, w, t.TempDir())
	withCIEnv(older, ghRunEnv("refs/heads/main", "ci", "5", "1", "build", "runner-1"))
	older.create(t)
	envID := older.o.envID

	isolateGuardRegistry(t)
	newer := newGuardFixture(t, w, t.TempDir())
	withCIEnv(newer, ghRunEnv("refs/heads/main", "ci", "6", "1", "build", "runner-2"))
	_, _, err := newer.o.guardedBranch(t.Context(), newer.s, "v1", envID, false, nil)
	require.NoError(t, err)
	w.db.plantRow(envID, "row-of-the-newer-run")

	require.NoError(t, older.o.guardedDestroy(t.Context(), older.s, envID, "", destroyBranch(w, envID)))
	require.Equal(t, 0, w.db.destroys(envID))
	require.True(t, w.db.hasRow(envID), "the newer run's rows must survive the older run's teardown")
	require.Contains(t, older.log.snapshot(), supersededQuiet)
}

// TestCIAttemptTwoTakesOverFromAttemptOne tests that a second attempt of one run
// takes over the branch its first attempt left.
func TestCIAttemptTwoTakesOverFromAttemptOne(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	first := newGuardFixture(t, w, t.TempDir())
	withCIEnv(first, ghRunEnv("refs/heads/main", "ci", "5", "1", "build", "runner-1"))
	first.create(t)
	envID := first.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	second := newGuardFixture(t, w, t.TempDir())
	withCIEnv(second, ghRunEnv("refs/heads/main", "ci", "5", "2", "build", "runner-2"))
	var hook guardHook

	_, _, err := second.o.guardedBranch(t.Context(), second.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
	require.Equal(t, []string{earlierRunLine}, second.log.snapshot())
}

// TestCIAttemptOneIsRefusedByAttemptTwosBranch tests that a first attempt cannot
// reset the branch a later attempt of the same run has taken.
func TestCIAttemptOneIsRefusedByAttemptTwosBranch(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	second := newGuardFixture(t, w, t.TempDir())
	withCIEnv(second, ghRunEnv("refs/heads/main", "ci", "5", "2", "build", "runner-2"))
	second.create(t)
	envID := second.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	first := newGuardFixture(t, w, t.TempDir())
	withCIEnv(first, ghRunEnv("refs/heads/main", "ci", "5", "1", "build", "runner-1"))
	var hook guardHook

	_, _, err := first.o.guardedBranch(t.Context(), first.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)
	require.True(t, w.db.hasRow(envID))
	require.Contains(t, first.log.snapshot(), supersededHint)
}

// TestCIWorkflowDispatchOnTheSameRefIsDecidedByRunID tests that two runs of one
// workflow on one ref are ordered by run id: the higher id takes over, the lower
// one is refused.
func TestCIWorkflowDispatchOnTheSameRefIsDecidedByRunID(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	nine := newGuardFixture(t, w, t.TempDir())
	withCIEnv(nine, ghRunEnv("refs/heads/main", "dispatch", "9", "1", "deploy", "runner-1"))
	nine.create(t)
	envID := nine.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	eight := newGuardFixture(t, w, t.TempDir())
	withCIEnv(eight, ghRunEnv("refs/heads/main", "dispatch", "8", "1", "deploy", "runner-2"))
	var hook guardHook
	_, _, err := eight.o.guardedBranch(t.Context(), eight.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)
	require.True(t, w.db.hasRow(envID))

	isolateGuardRegistry(t)
	ten := newGuardFixture(t, w, t.TempDir())
	withCIEnv(ten, ghRunEnv("refs/heads/main", "dispatch", "10", "1", "deploy", "runner-3"))
	_, _, err = ten.o.guardedBranch(t.Context(), ten.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.Equal(t, []string{earlierRunLine}, ten.log.snapshot())
}

// TestCIRunIDThatIsNotANumberFailsClosed tests that when either side's run id
// cannot be read as a number, the two jobs are not ordered and the later one is
// refused, never reset.
func TestCIRunIDThatIsNotANumberFailsClosed(t *testing.T) {
	cases := []struct{ creator, checker string }{
		{"5", ""},
		{"5", "abc"},
		{"", "5"},
		{"abc", "5"},
	}
	for _, c := range cases {
		t.Run("creator="+c.creator+"/checker="+c.checker, func(t *testing.T) {
			w := newGuardWorld(t)
			isolateGuardRegistry(t)
			a := newGuardFixture(t, w, t.TempDir())
			withCIEnv(a, ghRunEnv("refs/heads/main", "ci", c.creator, "1", "build", "runner-1"))
			a.create(t)
			envID := a.o.envID
			w.db.plantRow(envID, "row")

			isolateGuardRegistry(t)
			b := newGuardFixture(t, w, t.TempDir())
			withCIEnv(b, ghRunEnv("refs/heads/main", "ci", c.checker, "1", "test", "runner-2"))
			var hook guardHook
			_, _, err := b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
			requireRefused(t, err)
			require.Equal(t, 0, hook.calls)
			require.True(t, w.db.hasRow(envID))
		})
	}
}

// TestCISeparateInvocationsInOneJobAreOneOwner tests that two af invocations in
// one job, which share the job's environment, share one owner: the second resets
// the first's database, without a refusal.
func TestCISeparateInvocationsInOneJobAreOneOwner(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	first := newGuardFixture(t, w, t.TempDir())
	withCIEnv(first, ghRunEnv("refs/heads/main", "ci", "5", "1", "build", "runner-1"))
	first.create(t)
	envID := first.o.envID
	w.db.plantRow(envID, "row")

	second := newGuardFixture(t, w, t.TempDir())
	withCIEnv(second, ghRunEnv("refs/heads/main", "ci", "5", "1", "build", "runner-1"))
	var hook guardHook
	_, _, err := second.o.guardedBranch(t.Context(), second.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
	require.Equal(t, []string{guardLeftoverLine}, second.log.snapshot())
}

// TestGitLabRetryOfAJobTakesOverFromTheOlderJobID tests that a retried GitLab job,
// which has a new and higher job id, takes over from the attempt it retries.
func TestGitLabRetryOfAJobTakesOverFromTheOlderJobID(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	first := newGuardFixture(t, w, t.TempDir())
	withCIEnv(first, glEnv("test", "100"))
	first.create(t)
	envID := first.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	retry := newGuardFixture(t, w, t.TempDir())
	withCIEnv(retry, glEnv("test", "101"))
	var hook guardHook
	_, _, err := retry.o.guardedBranch(t.Context(), retry.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
	require.Equal(t, []string{earlierRunLine}, retry.log.snapshot())
}

// TestGitLabMatrixJobsWithDifferentNamesAreDifferentFamilies tests that two GitLab
// matrix jobs with different names are different families, so one is another host:
// refused while the other's owner is live, and reset after its expiry.
func TestGitLabMatrixJobsWithDifferentNamesAreDifferentFamilies(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	a := newGuardFixture(t, w, t.TempDir())
	withCIEnv(a, glEnv("test: [a]", "100"))
	a.create(t)
	envID := a.o.envID
	w.db.plantRow(envID, "row")

	isolateGuardRegistry(t)
	b := newGuardFixture(t, w, t.TempDir())
	withCIEnv(b, glEnv("test: [b]", "101"))
	var hook guardHook

	_, _, err := b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)
	require.True(t, w.db.hasRow(envID))

	w.clk.Advance(a.o.ownerTTL() + ownerExpirySkew - time.Minute)
	_, _, err = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	requireRefused(t, err)
	require.Equal(t, 0, hook.calls)

	w.clk.Advance(2 * time.Minute)
	_, _, err = b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.Equal(t, 1, hook.calls)
	require.Equal(t, []string{guardAnotherLine}, b.log.snapshot())
}

// TestNotCIShellWithVariablesExportedIsNotCI tests that run variables exported in
// an ordinary shell, without GITHUB_ACTIONS=true, do not turn the checkout into a
// CI job: it keeps its machine identity and has no family.
func TestNotCIShellWithVariablesExportedIsNotCI(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	withCIEnv(f, map[string]string{
		"GITHUB_REPOSITORY": "acme/app", "GITHUB_REF": "refs/heads/main", "GITHUB_WORKFLOW": "ci",
		"GITHUB_RUN_ID": "5", "GITHUB_RUN_ATTEMPT": "1", "GITHUB_JOB": "build",
	})

	_, ok := ciIdentity(f.o.getenv)
	require.False(t, ok)
	self, _, _, _, _, _, err := f.o.branchIdentity()
	require.NoError(t, err)
	require.Empty(t, self.Family)
	require.Zero(t, self.RunID)
	require.Zero(t, self.Attempt)
	require.Empty(t, self.Job)
	ownerWant, hostWant := guardIdentity(t, f.root)
	require.Equal(t, ownerWant, self.OwnerHash)
	require.Equal(t, hostWant, self.HostHash)
}

// TestKeepNeverShortensAnExtendedExpiry tests that keeping a running database
// does not pull its owner expiry back to the default TTL after a lease extension
// has pushed it further out.
func TestKeepNeverShortensAnExtendedExpiry(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	f.o.opts.Manifest.Runtime = nil
	envID := f.o.envID
	f.create(t)
	f.markUp(t)

	extended := guardNow.Add(168 * time.Hour)
	stored := f.w.db.stored(envID)
	stored.Owner.Expires = extended
	f.w.db.plant(envID, stored)

	_, kept, err := f.o.guardedBranch(t.Context(), f.s, "v1", envID, true, nil)
	require.NoError(t, err)
	require.True(t, kept)
	require.True(t, f.w.db.stored(envID).Owner.Expires.Equal(extended),
		"the stored expiry must stay at the extension, got %s", f.w.db.stored(envID).Owner.Expires)
}

// TestExtendRenewsAnyEnvironmentID tests that renewing the owner of an environment
// other than this checkout's own asks the provider for that environment, and that
// a branch this checkout does not own reports the refusal instead of passing
// silently.
func TestExtendRenewsAnyEnvironmentID(t *testing.T) {
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	f.create(t)
	expires := guardNow.Add(3 * time.Hour)

	other := "env-of-another-branch"
	f.o.renewOwner(t.Context(), f.s, other, expires)
	renews := f.w.db.renewed(other)
	require.Len(t, renews, 1, "the other environment's branch must be renewed")
	require.True(t, renews[0].Expires.Equal(expires))
	require.Empty(t, f.log.snapshot(), "a branch with no owner record is a no-op, not a warning")

	owned := "env-owned-by-someone-else"
	f.w.db.plant(owned, otherCheckoutBranch(owned, "someoneelse", "someonehost", guardNow, guardNow.Add(time.Hour)))
	f.o.renewOwner(t.Context(), f.s, owned, expires)
	require.Len(t, f.w.db.renewed(owned), 1)
	require.Len(t, f.log.snapshot(), 1, "a branch this checkout does not own is reported, not skipped")
	require.Contains(t, f.log.snapshot()[0], "Could not refresh the database owner record:")
}

// TestExtendMovesTheStoredExpiryEndToEnd drives the real Extend against fakes: a
// registered database and runtime, with a runtime that names the environment on
// this machine. The stored owner expiry of the branch must follow the lease.
func TestExtendMovesTheStoredExpiryEndToEnd(t *testing.T) {
	isolateGuardRegistry(t)
	dir := t.TempDir()
	for name, body := range builtFiles {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(builtManifest+"\n"), 0o644))
	m, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	now := time.Now().UTC()
	other := "env-extended-on-this-machine"
	db := newOwnedDB(clock.New())
	rt := &inventoryRT{fakeRT: &fakeRT{name: "acmert"}, res: []provider.Resource{
		{EnvID: other, CreatedAt: now.Add(-time.Minute)},
	}}
	reg := extension.NewRegistry()
	reg.AddDatabaseProvider(&anyDBProvider{name: "acmedb", db: db})
	reg.AddRuntimeProvider(&inventoryRTProvider{name: "acmert", rt: rt})
	o, err := New(Options{
		Root: dir, Manifest: m, Branch: "feature/extend",
		Clock: clock.New(), Redactor: redact.New(),
		Progress:   func(string) {},
		Extensions: reg,
		Getenv:     func(string) string { return "" },
	})
	require.NoError(t, err)

	ownerHash, hostHash := guardIdentity(t, dir)
	db.plant(other, provider.ExistingBranch{
		Branch: provider.Branch{EnvID: other, From: "v1", ProviderRef: "branch-" + other, CreatedAt: now.Add(-time.Hour)},
		Owner: provider.OwnerRecord{
			OwnerHash: ownerHash, HostHash: hostHash, PID: 1, Created: now.Add(-time.Hour), Expires: now.Add(time.Hour),
		},
		HasOwner: true,
	})

	l, err := o.Extend(t.Context(), other, now.Add(3*time.Hour), "end to end test")
	require.NoError(t, err)
	require.False(t, l.ExpiresAt.IsZero())
	require.True(t, db.stored(other).Owner.Expires.Equal(l.ExpiresAt),
		"the stored expiry %s must equal the lease expiry %s", db.stored(other).Owner.Expires, l.ExpiresAt)
}

// inventoryRT is the fake runtime with an inventory that names the environments
// on this machine.
type inventoryRT struct {
	*fakeRT
	res []provider.Resource
}

func (r *inventoryRT) Inventory(context.Context) ([]provider.Resource, error) {
	return r.res, nil
}

// inventoryRTProvider registers inventoryRT as a runtime provider.
type inventoryRTProvider struct {
	name string
	rt   *inventoryRT
}

func (p *inventoryRTProvider) Name() string { return p.name }

func (p *inventoryRTProvider) Open(context.Context, extension.RuntimeConfig) (provider.Runtime, error) {
	return p.rt, nil
}

// TestCISupersededRecordPastExpiryPlusSkewIsDestroyed tests that a teardown whose
// branch now belongs to a newer run of the same family, whose record has passed
// expiry plus the skew margin, is treated as reclaimable: the destroy proceeds
// rather than being quietly skipped.
func TestCISupersededRecordPastExpiryPlusSkewIsDestroyed(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	older := newGuardFixture(t, w, t.TempDir())
	withCIEnv(older, ghRunEnv("refs/heads/main", "ci", "5", "1", "build", "runner-1"))
	older.create(t)
	envID := older.o.envID

	isolateGuardRegistry(t)
	newer := newGuardFixture(t, w, t.TempDir())
	withCIEnv(newer, ghRunEnv("refs/heads/main", "ci", "6", "1", "build", "runner-2"))
	_, _, err := newer.o.guardedBranch(t.Context(), newer.s, "v1", envID, false, nil)
	require.NoError(t, err)
	w.db.plantRow(envID, "row-of-the-newer-run")

	// The newer run dies: its record ages past expiry plus the skew margin.
	w.clk.Advance(newer.o.ownerTTL() + ownerExpirySkew)
	require.NoError(t, older.o.guardedDestroy(t.Context(), older.s, envID, "", destroyBranch(w, envID)))
	require.Equal(t, 1, w.db.destroys(envID), "a dead newer record is reclaimable, so the teardown proceeds")
	require.False(t, w.db.hasRow(envID))
}

// TestACINewerRunsTeardownDoesNotDeleteAnOlderLiveRunsDatabase tests that run 11,
// which failed before it touched the database, cannot delete the database run 10
// is still using when its deferred teardown finds that database with no reference.
func TestACINewerRunsTeardownDoesNotDeleteAnOlderLiveRunsDatabase(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	older := newGuardFixture(t, w, t.TempDir())
	withCIEnv(older, ghRunEnv("refs/heads/main", "ci", "10", "1", "build", "runner-1"))
	older.create(t)
	envID := older.o.envID
	w.db.plantRow(envID, "row-of-run-10")

	isolateGuardRegistry(t)
	newer := newGuardFixture(t, w, t.TempDir())
	withCIEnv(newer, ghRunEnv("refs/heads/main", "ci", "11", "1", "build", "runner-2"))

	require.NoError(t, newer.o.guardedDestroy(t.Context(), newer.s, envID, "", destroyBranch(w, envID)))
	require.Equal(t, 0, w.db.destroys(envID), "the older live run's branch is not deleted")
	require.True(t, w.db.hasRow(envID), "the older live run's rows must survive")
	_, found, err := w.db.Existing(t.Context(), envID)
	require.NoError(t, err)
	require.True(t, found, "the older live run's branch must still exist")
	require.Equal(t, int64(10), w.db.lastOwnerOf(envID).RunID, "the branch is still owned by run 10")
	require.Equal(t, []string{olderRunQuiet}, newer.log.snapshot())
}

// TestACIRunsTeardownDeletesItsOwnDatabase tests that the exact owner of a branch
// still deletes it in its own teardown.
func TestACIRunsTeardownDeletesItsOwnDatabase(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	run := newGuardFixture(t, w, t.TempDir())
	withCIEnv(run, ghRunEnv("refs/heads/main", "ci", "10", "1", "build", "runner-1"))
	run.create(t)
	envID := run.o.envID
	w.db.plantRow(envID, "row")

	require.NoError(t, run.o.guardedDestroy(t.Context(), run.s, envID, "", destroyBranch(w, envID)))
	require.Equal(t, 1, w.db.destroys(envID))
	require.False(t, w.db.hasRow(envID))
}

// TestCIExpiredRecordOfAnotherRunIsStillDestroyed tests that an older run's
// teardown still reclaims a newer run's record once it has passed its expiry plus
// the skew margin, since that record is dead.
func TestCIExpiredRecordOfAnotherRunIsStillDestroyed(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	older := newGuardFixture(t, w, t.TempDir())
	withCIEnv(older, ghRunEnv("refs/heads/main", "ci", "5", "1", "build", "runner-1"))
	older.create(t)
	envID := older.o.envID

	isolateGuardRegistry(t)
	newer := newGuardFixture(t, w, t.TempDir())
	withCIEnv(newer, ghRunEnv("refs/heads/main", "ci", "6", "1", "build", "runner-2"))
	_, _, err := newer.o.guardedBranch(t.Context(), newer.s, "v1", envID, false, nil)
	require.NoError(t, err)
	w.db.plantRow(envID, "row-of-the-newer-run")

	w.clk.Advance(newer.o.ownerTTL() + ownerExpirySkew)
	require.NoError(t, older.o.guardedDestroy(t.Context(), older.s, envID, "", destroyBranch(w, envID)))
	require.Equal(t, 1, w.db.destroys(envID))
	require.False(t, w.db.hasRow(envID))
}

// TestCINewerRunStillTakesOverWhenItUsesTheDatabase tests that a newer run still
// resets an older run's branch when it takes the database itself.
func TestCINewerRunStillTakesOverWhenItUsesTheDatabase(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	older := newGuardFixture(t, w, t.TempDir())
	withCIEnv(older, ghRunEnv("refs/heads/main", "ci", "10", "1", "build", "runner-1"))
	older.create(t)
	envID := older.o.envID
	w.db.plantRow(envID, "row-of-run-10")

	isolateGuardRegistry(t)
	newer := newGuardFixture(t, w, t.TempDir())
	withCIEnv(newer, ghRunEnv("refs/heads/main", "ci", "11", "1", "build", "runner-2"))
	selfNewer, _, _, _, _, _, err := newer.o.branchIdentity()
	require.NoError(t, err)
	var hook guardHook

	_, kept, err := newer.o.guardedBranch(t.Context(), newer.s, "v1", envID, false, hook.run)
	require.NoError(t, err)
	require.False(t, kept)
	require.Equal(t, 1, hook.calls)
	require.False(t, w.db.hasRow(envID))
	require.Equal(t, []string{earlierRunLine}, newer.log.snapshot())
	require.Equal(t, selfNewer.OwnerHash, w.db.lastOwnerOf(envID).OwnerHash)
}

// TestCIUnreferencedTeardownLeavesAnotherMachinesExpiredBranchAlone tests that a CI
// teardown with no reference never deletes a branch whose owner is not this job,
// even one past its expiry: only the family reclaim of a dead CI record may delete
// it, because a CI job does not own a foreign machine's database.
func TestCIUnreferencedTeardownLeavesAnotherMachinesExpiredBranchAlone(t *testing.T) {
	w := newGuardWorld(t)
	isolateGuardRegistry(t)
	run := newGuardFixture(t, w, t.TempDir())
	withCIEnv(run, ghRunEnv("refs/heads/main", "ci", "11", "1", "build", "runner-2"))
	envID := run.o.envID
	now := w.clk.Now()
	w.db.plant(envID, otherCheckoutBranch(envID, "otherowner01", "otherhost001", now, now.Add(time.Hour)))
	w.db.plantRow(envID, "row")
	w.clk.Advance(2 * time.Hour)

	require.NoError(t, run.o.guardedDestroy(t.Context(), run.s, envID, "", destroyBranch(w, envID)))
	require.Equal(t, 0, w.db.destroys(envID))
	require.True(t, w.db.hasRow(envID))
	require.Equal(t, []string{notOursQuiet}, run.log.snapshot())
}

// TestCIWithoutARunnerNameIsNeverOrdered tests that a job whose runner name or job
// name cannot be read is never ordered against a same-family branch: it is refused
// rather than taking over a branch of an earlier run.
func TestCIWithoutARunnerNameIsNeverOrdered(t *testing.T) {
	cases := []struct{ name, job, runner string }{
		{"empty runner name", "build", ""},
		{"empty job name", "", "runner-2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newGuardWorld(t)
			isolateGuardRegistry(t)
			a := newGuardFixture(t, w, t.TempDir())
			withCIEnv(a, ghRunEnv("refs/heads/main", "ci", "5", "1", "build", "runner-1"))
			a.create(t)
			envID := a.o.envID
			w.db.plantRow(envID, "row")

			isolateGuardRegistry(t)
			b := newGuardFixture(t, w, t.TempDir())
			withCIEnv(b, ghRunEnv("refs/heads/main", "ci", "6", "1", c.job, c.runner))
			var hook guardHook

			_, _, err := b.o.guardedBranch(t.Context(), b.s, "v1", envID, false, hook.run)
			requireRefused(t, err)
			require.Equal(t, 0, hook.calls)
			require.True(t, w.db.hasRow(envID), "the earlier run's rows must survive")
		})
	}
}

func TestActualBranchVersion(t *testing.T) {
	for _, pin := range []string{"", "second"} {
		t.Run("pin"+pin, func(t *testing.T) {
			f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
			db := newFakeDB("probe")
			f.s.dbProv = db
			f.o.opts.PinGolden = pin
			if pin != "" {
				f.rt.ready["app"] = true
			}
			ctx := t.Context()
			var out bytes.Buffer
			sink := events.NewJSONSink("test", &out, redact.New(), events.LevelInfo)
			f.s.bus.AddSink(sink)
			_, err := db.Branch(ctx, "first", f.o.envID)
			require.NoError(t, err)
			got, _, _, _, err := f.o.branchFrom(ctx, f.s, "second", "test")
			require.NoError(t, f.s.bus.Settle(ctx))
			require.NoError(t, sink.Flush())
			require.NotContains(t, out.String(), "made from database copy second")
			if pin != "" {
				require.ErrorContains(t, err, "af down")
				require.Equal(t, "first", db.branches[f.o.envID].From)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "first", got)
			require.Contains(t, out.String(), "made from database copy first")
			require.Contains(t, strings.Join(f.log.snapshot(), "\n"), "still the copy of first, so this run tests that one")
		})
	}
}

// Nothing runs here, which says nothing about another machine that uses the
// same copy.
func TestPinnedRunNeverReplacesAStoppedCopy(t *testing.T) {
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	db := newFakeDB("probe")
	f.s.dbProv = db
	f.o.opts.PinGolden = "second"
	_, err := db.Branch(t.Context(), "first", f.o.envID)
	require.NoError(t, err)
	_, _, _, _, err = f.o.branchFrom(t.Context(), f.s, "second", "test")
	require.ErrorContains(t, err, "Run af down")
	require.Equal(t, "first", db.branches[f.o.envID].From)
}

// af down finds this checkout's copy by its record, so a pinned run that
// refuses the copy must leave that record as it was.
func TestPinnedRunKeepsTheRecordOfThisCheckoutsCopy(t *testing.T) {
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	db := newFakeDB("probe")
	f.s.dbProv = db
	_, _, _, _, err := f.o.branchFrom(t.Context(), f.s, "first", "test")
	require.NoError(t, err)

	f.o.opts.PinGolden = "second"
	_, _, _, _, err = f.o.branchFrom(t.Context(), f.s, "second", "test")
	require.ErrorContains(t, err, "Run af down")
	made, err := f.o.mayHaveMadeBranch(t.Context(), f.s, f.o.envID)
	require.NoError(t, err)
	require.True(t, made)
	require.NoError(t, f.o.destroyDatabase(t.Context(), f.s, f.o.envID))
	require.NotContains(t, db.branches, f.o.envID)
}
