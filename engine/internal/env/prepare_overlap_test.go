package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The overlapped build is the one place af up runs two things at once. These
// tests put each ordering of the database side and the build side on its own
// path, with gates instead of sleeps, so every assertion is about what the
// code did and not about how long anything took. Every test also checks that
// no goroutine outlives prepare.

// parallelServices are the two services every overlap test builds. Their
// directories and Dockerfiles come from parallelManifest.
var parallelServices = []string{"web", "worker"}

// holdWindow is how long a correct prepare is given to return on its own while
// the build it is waiting for is held. A correct prepare cannot return in that
// window; a broken one returns at once. It is only a bound on how long the
// broken case takes to show itself.
const holdWindow = 300 * time.Millisecond

// gatedDB is the fake database with gates on Branch. before holds Branch until
// the test lets it run. enter is closed when Branch starts, and release holds
// Branch after that. failWith makes Branch fail instead of branching. Branch
// also refuses to branch when its context was cancelled while it waited, as a
// real provider would, so a cancellation that reached it shows up as an error.
type gatedDB struct {
	*fakeDB
	before   chan struct{}
	enter    chan struct{}
	release  chan struct{}
	failWith error
	enterOne sync.Once
}

func (g *gatedDB) Branch(ctx context.Context, version, envID string) (provider.Branch, error) {
	if g.enter != nil {
		g.enterOne.Do(func() { close(g.enter) })
	}
	if g.before != nil {
		<-g.before
	}
	if g.release != nil {
		<-g.release
	}
	if err := ctx.Err(); err != nil {
		return provider.Branch{}, fmt.Errorf("the branch was cancelled before it was created: %w", err)
	}
	if g.failWith != nil {
		return provider.Branch{}, g.failWith
	}
	return g.fakeDB.Branch(ctx, version, envID)
}

// gatedBuilder replaces the container builder. gate holds every build until it
// is closed, or until the build's context is cancelled. hold holds a build that
// saw its context cancelled before it returns, so a test can tell whether the
// caller waited for it. fail makes a service's build return the error.
type gatedBuilder struct {
	gate       chan struct{}
	hold       chan struct{}
	fail       map[string]error
	started    chan string
	cancelled  chan struct{}
	live       atomic.Int32
	cancelOnce sync.Once
	holdOnce   sync.Once
}

func newGatedBuilder() *gatedBuilder {
	return &gatedBuilder{started: make(chan string, 32), cancelled: make(chan struct{})}
}

func (b *gatedBuilder) build(ctx context.Context, req build.Request) (build.Result, error) {
	b.live.Add(1)
	defer b.live.Add(-1)
	b.started <- req.Service
	if err := b.fail[req.Service]; err != nil {
		return build.Result{}, err
	}
	if b.gate != nil {
		select {
		case <-b.gate:
		case <-ctx.Done():
			b.cancelOnce.Do(func() { close(b.cancelled) })
			if b.hold != nil {
				<-b.hold
			}
			return build.Result{}, ctx.Err()
		}
	}
	return build.Result{Service: req.Service, ImageRef: build.ImageRef(req)}, nil
}

// releaseHeld lets a held build return. It is safe to call more than once, and
// the tests call it from cleanup so no build is left blocked.
func (b *gatedBuilder) releaseHeld() {
	if b.hold != nil {
		b.holdOnce.Do(func() { close(b.hold) })
	}
}

// overlapFixture is an orchestrator on a manifest of parallel services, with a
// session complete enough for prepare. Every phase event the recorder emits is
// kept in order, and the completion of each phase can be waited for.
type overlapFixture struct {
	t       *testing.T
	o       *Orchestrator
	s       *session
	rec     *phasetime.Recorder
	builder *gatedBuilder

	mu     sync.Mutex
	order  []string
	doneCh map[string]chan struct{}
	closed map[string]bool
}

func newOverlapFixture(
	t *testing.T, db provider.Database, services []string,
	b *gatedBuilder, predict func(*schema.Manifest) []string,
) *overlapFixture {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	body := parallelManifest(services...)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(body), 0o644))
	for _, name := range services {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, name), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name, "Dockerfile"), []byte("FROM scratch\n"), 0o644))
	}
	m, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)

	// Where the engine keeps it, which a build never reads. In the root itself it
	// was part of the build's context, and Windows refused the read whenever
	// SQLite held the file at that moment.
	stateDir := filepath.Join(dir, StateDir)
	require.NoError(t, os.MkdirAll(stateDir, 0o755))
	st, err := state.Open(ctx, stateDir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	c := clock.New()
	bus := events.NewBus(c)

	f := &overlapFixture{
		t: t, builder: b,
		doneCh: map[string]chan struct{}{},
		closed: map[string]bool{},
	}
	for _, name := range []string{"database", "datastores", "platform-env", "build"} {
		f.doneCh[name] = make(chan struct{})
	}
	f.o, err = New(Options{
		Root: dir, Manifest: m, Branch: "feature/overlap",
		Clock: c, Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			return ""
		},
	})
	require.NoError(t, err)
	f.o.buildWith = b.build
	f.o.predictStores = predict
	f.s = &session{db: st, bus: bus, dbProv: db, journal: journal.New(st, c, bus)}
	f.rec = phasetime.New(c, f.emit)
	return f
}

// emit records each phase as it starts and ends, and closes the completion
// channel of a phase the first time it finishes.
func (f *overlapFixture) emit(ev phasetime.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.order = append(f.order, ev.Kind+":"+ev.Phase)
	if ev.Kind != "finished" {
		return
	}
	if ch, ok := f.doneCh[ev.Phase]; ok && !f.closed[ev.Phase] {
		f.closed[ev.Phase] = true
		close(ch)
	}
}

func (f *overlapFixture) finished(phase string) <-chan struct{} {
	return f.doneCh[phase]
}

func (f *overlapFixture) eventOrder() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.order...)
}

func (f *overlapFixture) timing(phase string) phasetime.Timing {
	f.t.Helper()
	for _, tm := range f.rec.Timings() {
		if tm.Phase == phase {
			return tm
		}
	}
	f.t.Fatalf("no timing recorded for phase %s", phase)
	return phasetime.Timing{}
}

type prepareResult struct {
	p   *prepared
	err error
}

// prepareAsync runs prepare in its own goroutine. Its result arrives on the
// returned channel, so a test can gate the phases and still time out.
func (f *overlapFixture) prepareAsync() <-chan prepareResult {
	ret := make(chan prepareResult, 1)
	go func() {
		p, err := f.o.prepare(f.t.Context(), f.s, f.rec)
		ret <- prepareResult{p: p, err: err}
	}()
	return ret
}

func awaitPrepare(t *testing.T, ret <-chan prepareResult) prepareResult {
	t.Helper()
	select {
	case res := <-ret:
		return res
	case <-time.After(failsafe):
		t.Fatal("prepare did not return")
		return prepareResult{}
	}
}

func awaitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(failsafe):
		t.Fatalf("%s did not happen", what)
	}
}

func awaitStarted(t *testing.T, b *gatedBuilder) string {
	t.Helper()
	select {
	case svc := <-b.started:
		return svc
	case <-time.After(failsafe):
		t.Fatal("no build started")
		return ""
	}
}

// requireNoGoroutineLeak waits, for up to two seconds, for the goroutine count
// to drop back to the count from before the test. Polling absorbs scheduler
// lag; a goroutine that is really stuck never gets back.
func requireNoGoroutineLeak(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		now := runtime.NumGoroutine()
		if now <= before {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines did not return: %d before the test, %d after", before, now)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// withoutImages returns the specs with their image names cleared.
func withoutImages(specs []provider.ServiceSpec) []provider.ServiceSpec {
	out := make([]provider.ServiceSpec, len(specs))
	for i, spec := range specs {
		spec.Image = ""
		out[i] = spec
	}
	return out
}

// a. The build starts while the database branch is still in flight, and it
// finishes after the branch does. The result is the same as the serial path's.
func TestOverlap_BuildRunsBesideTheDatabaseAndTheResultIsTheSerialOne(t *testing.T) {
	db := &gatedDB{fakeDB: newFakeDB("acmedb"), enter: make(chan struct{}), release: make(chan struct{})}
	b := newGatedBuilder()
	b.gate = make(chan struct{})
	f := newOverlapFixture(t, db, parallelServices, b, nil)
	before := runtime.NumGoroutine()
	t.Cleanup(func() { requireNoGoroutineLeak(t, before) })

	ret := f.prepareAsync()
	awaitClosed(t, db.enter, "the database branch to start")
	// The build has to start while Branch is still blocked on release. If the
	// build waited for the database, no build would start and this would fail.
	awaitStarted(t, b)
	close(db.release)
	awaitClosed(t, f.finished("database"), "the database phase to finish")
	close(b.gate)

	res := awaitPrepare(t, ret)
	require.NoError(t, res.err)
	require.Equal(t, int32(0), b.live.Load(), "no build may outlive prepare")

	dbTiming, buildTiming := f.timing("database"), f.timing("build")
	// Start+Seconds is a float sum, so two moments on the same clock tick can
	// differ in the last bit. Windows ticks are coarse enough to hit that, and to
	// put the start of the build and the end of the database on one tick. That the
	// build really started first is proven by the gates above.
	const rounding = 1e-9
	require.LessOrEqual(t, buildTiming.Start, dbTiming.Start+dbTiming.Seconds+rounding,
		"the build must start before the database phase ends")
	require.GreaterOrEqual(t, buildTiming.Start+buildTiming.Seconds+rounding, dbTiming.Start+dbTiming.Seconds,
		"the build finishes after the database phase, because it was released after it")

	// The serial reference: the same two steps, in the order the serial path runs
	// them, on an identical fresh fixture with nothing gated.
	ref := newOverlapFixture(t, newFakeDB("acmedb"), parallelServices, newGatedBuilder(), nil)
	ref.o.envID = f.o.envID // the folder is part of the name, and these are two
	refP := &prepared{}
	require.NoError(t, ref.o.prepareDatabases(ref.t.Context(), ref.s, ref.rec, refP))
	require.NoError(t, ref.o.prepareBuild(ref.t.Context(), ref.s, ref.rec, refP))

	require.Equal(t, refP.golden, res.p.golden)
	require.Equal(t, refP.emptySource, res.p.emptySource)
	require.Equal(t, refP.branch, res.p.branch)
	require.Equal(t, refP.providedStores, res.p.providedStores)
	require.Equal(t, refP.platform, res.p.platform)
	// The image names carry a digest of the build context, and the two fixtures
	// have different directories, so only the images' presence is compared here.
	require.Equal(t, withoutImages(refP.specs), withoutImages(res.p.specs))
	for _, svc := range res.p.specs {
		require.NotEmpty(t, svc.Image)
	}
	require.Equal(t, refP.built, res.p.built)
	require.Equal(t, refP.cached, res.p.cached)
	require.Equal(t, []string{"web", "worker"}, specNames(res.p.specs))
	require.Equal(t, 2, res.p.built)
	require.Equal(t, 0, res.p.cached)
}

// b. The database fails while the build is blocked. prepare cancels the build,
// waits for it to return, and returns the database's error, not the build's
// cancellation.
func TestOverlap_DatabaseFailsWhileTheBuildIsBlocked(t *testing.T) {
	dbErr := errors.New("the database refused the branch")
	db := &gatedDB{fakeDB: newFakeDB("acmedb"), before: make(chan struct{}), failWith: dbErr}
	b := newGatedBuilder()
	b.gate = make(chan struct{})
	b.hold = make(chan struct{})
	f := newOverlapFixture(t, db, parallelServices, b, nil)
	before := runtime.NumGoroutine()
	t.Cleanup(func() { requireNoGoroutineLeak(t, before) })
	t.Cleanup(b.releaseHeld)

	ret := f.prepareAsync()
	awaitStarted(t, b)
	close(db.before)
	awaitClosed(t, b.cancelled, "the failed database to cancel the build")

	var res prepareResult
	select {
	case res = <-ret:
		// A prepare that returns here has left a build running.
		require.Zero(t, b.live.Load(), "prepare returned while a build was still running")
		t.Fatal("prepare returned before the build it cancelled had returned")
	case <-time.After(holdWindow):
		b.releaseHeld()
		res = awaitPrepare(t, ret)
	}
	require.Zero(t, b.live.Load(), "no build may be running when prepare returns")
	require.ErrorIs(t, res.err, dbErr, "the database's error is the one returned")
	require.NotErrorIs(t, res.err, context.Canceled)
}

// c. The build fails while the database branch is slow. prepare waits for the
// branch to finish, which leaves a branch the journal knows about, and returns
// the build's error.
func TestOverlap_BuildFailsWhileTheDatabaseIsSlow(t *testing.T) {
	buildErr := errors.New("the web image would not build")
	db := &gatedDB{fakeDB: newFakeDB("acmedb"), release: make(chan struct{})}
	b := newGatedBuilder()
	b.fail = map[string]error{"web": buildErr}
	f := newOverlapFixture(t, db, parallelServices, b, nil)
	before := runtime.NumGoroutine()
	t.Cleanup(func() { requireNoGoroutineLeak(t, before) })
	t.Cleanup(func() {
		select {
		case <-db.release:
		default:
			close(db.release)
		}
	})

	ret := f.prepareAsync()
	// The build has failed and returned. The database has not, because it is
	// held, so prepare cannot have returned.
	awaitClosed(t, f.finished("build"), "the failing build to finish")
	select {
	case <-ret:
		t.Fatal("prepare returned while the database branch was still in flight")
	default:
	}
	close(db.release)

	res := awaitPrepare(t, ret)
	require.ErrorIs(t, res.err, buildErr, "the build's error is returned as it is")
	require.Zero(t, b.live.Load())

	records, err := f.s.journal.Pending(f.t.Context(), f.o.envID)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, journal.KindDatabaseBranch, records[0].Kind)
	require.Equal(t, journal.StateCommitted, records[0].State,
		"the branch was created, so its journal record holds the provider's reference, not an intent")
	require.Equal(t, "branch-"+f.o.envID, records[0].ExternalID)
	require.Contains(t, db.branches, f.o.envID, "the branch the database made is still there")
}

// d. A provider that exposes platform variables keeps the serial order: the
// build starts only after platform-env has finished, and it gets the platform.
func TestOverlap_PlatformProviderKeepsTheSerialOrder(t *testing.T) {
	db := &platformDB{fakeDB: newFakeDB("acmedb")}
	b := newGatedBuilder()
	f := newOverlapFixture(t, db, parallelServices, b, nil)
	before := runtime.NumGoroutine()
	t.Cleanup(func() { requireNoGoroutineLeak(t, before) })

	res := awaitPrepare(t, f.prepareAsync())
	require.NoError(t, res.err)
	require.NotNil(t, res.p.platform, "the build is given the branch's platform values")
	require.NotEmpty(t, res.p.platform.Vars)

	order := f.eventOrder()
	idx := func(want string) int {
		for i, got := range order {
			if got == want {
				return i
			}
		}
		t.Fatalf("event %q never happened; the order was %v", want, order)
		return -1
	}
	require.Less(t, idx("finished:platform-env"), idx("started:build"),
		"a build of a platform provider starts only after the platform values exist; order %v", order)
	require.Equal(t, []string{"web", "worker"}, specNames(res.p.specs))
}

// e. The stores predicted from the manifest are not the stores the database
// side opened. The speculative build is discarded and the build runs again
// serially with the real values, so the service the prediction wrongly skipped
// is built.
func TestOverlap_AMispredictedStoreListDiscardsTheSpeculativeBuild(t *testing.T) {
	db := newFakeDB("acmedb")
	b := newGatedBuilder()
	predict := func(*schema.Manifest) []string { return []string{"web"} }
	f := newOverlapFixture(t, db, parallelServices, b, predict)
	before := runtime.NumGoroutine()
	t.Cleanup(func() { requireNoGoroutineLeak(t, before) })

	res := awaitPrepare(t, f.prepareAsync())
	require.NoError(t, res.err)
	require.Empty(t, res.p.providedStores, "the manifest declares no datastores")
	require.Equal(t, []string{"web", "worker"}, specNames(res.p.specs),
		"web was skipped by the speculative build and must be built by the serial one")
	require.Equal(t, 2, res.p.built)
	require.Equal(t, int32(0), b.live.Load())
}
